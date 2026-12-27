import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { addDays, parseISO } from 'date-fns'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryKeys, useCalendar } from '../../api/hooks'
import { today, toApiDate } from '../../lib/dates'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { occurrenceFixture, receipt, userA } from '../../test/fixtures'
import { Dashboard } from './Dashboard'

const cost = { amount: 140000, currency: 'RUB' }
const totals = { expected_balance: cost, income_total: cost, optional_total: cost, required_total: cost, money_for_life: cost }
const failure = (code: string) => Response.json({ error: { code, message: 'Ошибка чтения' } }, { status: 409 })
let client: QueryClient
const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-11-14T21:15:00Z'))
  useAuthStore.getState().setAuth('A', userA)
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
})
afterEach(() => {
  client.clear()
  useAuthStore.getState().logout()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('calendar without computed totals', () => {
  it.each([3660, 3661])('chooses the view by the last displayed date at Moscow day + %i', async days => {
    const to = toApiDate(addDays(parseISO(today()), days))
    const from = toApiDate(addDays(parseISO(to), -34))
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ version: '4', summary: null, days: [] }))
    vi.stubGlobal('fetch', fetchMock)
    const view = renderHook(() => useCalendar(from, to), { wrapper })
    await waitFor(() => expect(view.result.current.data?.version).toBe('4'))
    expect(fetchMock).toHaveBeenCalledOnce()
    expect(fetchMock.mock.calls[0][0]).toBe(`/api/v1/calendar?${days === 3660 ? '' : 'view=operations&'}from=${from}&to=${to}`)
  })

  it('does not turn unrelated errors into an operations-only calendar', async () => {
    const fetchMock = vi.fn().mockResolvedValue(failure('CONFLICT'))
    vi.stubGlobal('fetch', fetchMock)
    const view = renderHook(() => useCalendar(today(), today()), { wrapper })
    await waitFor(() => expect(view.result.current.error).toMatchObject({ code: 'CONFLICT' }))
    expect(fetchMock).toHaveBeenCalledOnce()
    expect(view.result.current.data).toBeUndefined()
  })

  it('does not reuse old data when the fallback request also fails', async () => {
    const key = queryKeys.calendar(useAuthStore.getState().sessionId, today(), today())
    client.setQueryData(key, { version: '3', days: [{ date: today(), day_cost: cost, events: [], ...totals }], summary: null })
    const fetchMock = vi.fn().mockResolvedValueOnce(failure('CALCULATION_OVERFLOW')).mockResolvedValueOnce(failure('CONFLICT'))
    vi.stubGlobal('fetch', fetchMock)
    const view = renderHook(() => useCalendar(today(), today()), { wrapper })
    expect(view.result.current.data?.version).toBe('3')
    await act(async () => { await client.invalidateQueries({ queryKey: key }) })
    await waitFor(() => expect(view.result.current.error).toMatchObject({ code: 'CONFLICT' }))
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(view.result.current.data).toBeUndefined()
  })

  it('keeps access to a plan after overflow, removes stale numbers and resumes calculation after deletion', async () => {
    let mode: 'valid' | 'overflow' | 'repaired' = 'valid'
    const day = { date: today(), day_cost: cost, events: [occurrenceFixture] }
    const fetchMock = vi.fn(async (url: string, _options: RequestInit) => {
      if (url.endsWith('/operations/delete')) {
        mode = 'repaired'
        return Response.json(receipt)
      }
      if (url.endsWith('/settings')) return Response.json({ base_day_cost: cost, currency: 'RUB', horizon_policy: 'END_OF_MONTH', horizon_custom_date: null, updated_at: 'now' })
      if (url.endsWith('/day-cost-overrides')) return Response.json({ overrides: [] })
      if (url.includes('view=operations')) return Response.json({ version: '17', summary: null, days: [day] })
      if (mode === 'overflow') return failure('CALCULATION_OVERFLOW')
      if (url.endsWith('/balance')) return Response.json({ computed_balance: cost, needs_balance_review: false, anchor: { amount: cost, anchored_at: '2026-11-14T22:00:00Z', id: userA.id }, as_of: 'now' })
      if (url.endsWith('/forecast')) return Response.json({ current_balance: cost, money_for_life: cost, horizon_date: today(), horizon_policy: 'END_OF_MONTH', required_remaining: cost, day_cost_remaining: cost, optional_remaining: cost, days_until_horizon: 1 })
      return Response.json({ version: '18', summary: null, days: [{ ...day, ...totals, events: mode === 'repaired' ? [] : day.events }] })
    })
    vi.stubGlobal('fetch', fetchMock)
    useUIStore.getState().setSelectedDate(today())
    render(<Dashboard />, { wrapper })
    const income = () => screen.getByText('Доходы').parentElement!
    await waitFor(() => expect(income()).toHaveTextContent('1 400 ₽'))
    expect(screen.getByText('Деньги на жизнь')).toBeInTheDocument()
    mode = 'overflow'
    await act(async () => { await client.invalidateQueries() })
    await screen.findByText(/Итоги месяца недоступны.*диапазон/)
    expect(screen.queryByText('Деньги на жизнь')).not.toBeInTheDocument()
    expect(income()).toHaveTextContent('Доходы—')
    expect(screen.getByText('Баланс вечером').parentElement).toHaveTextContent('Баланс вечером—')
    await waitFor(() => expect(screen.getByText('Стоимость дня').parentElement).toHaveTextContent('1 400 ₽'))
    expect(screen.getByRole('button', { name: /^Изменить операцию/ })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: /^Удалить операцию/ }))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Удалить' }))
    await waitFor(() => expect(screen.queryByText(/Итоги месяца недоступны/)).not.toBeInTheDocument())
    await waitFor(() => expect(income()).toHaveTextContent('1 400 ₽'))
    expect(screen.getByText('Деньги на жизнь')).toBeInTheDocument()
    expect(screen.queryByText('Зарплата')).not.toBeInTheDocument()
    const deletion = fetchMock.mock.calls.find(([url]) => url.endsWith('/operations/delete'))!
    expect(JSON.parse(deletion[1].body as string)).toMatchObject({ operation_id: occurrenceFixture.operation_id, expected_version: '17' })
  })
})
