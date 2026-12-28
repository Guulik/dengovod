import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { addDays, parseISO } from 'date-fns'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryKeys, useCalendar } from '../../api/hooks'
import { today, toApiDate } from '../../lib/dates'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { deferred, occurrenceFixture, receipt, userA } from '../../test/fixtures'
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

  it.each(['range', 'to', 'from'])('limits operations-only recovery to the range validation error, received %s', async field => {
    const fetchMock = vi.fn().mockResolvedValueOnce(Response.json({
      error: { code: 'VALIDATION_ERROR', message: 'Ошибка периода', details: [{ field, message: 'Ошибка периода' }] },
    }, { status: 400 })).mockResolvedValueOnce(Response.json({ version: '17', days: [{ date: today(), day_cost: cost, events: [occurrenceFixture] }], summary: null }))
    vi.stubGlobal('fetch', fetchMock)
    const view = renderHook(() => useCalendar(today(), today()), { wrapper })
    if (field === 'range') {
      await waitFor(() => expect(view.result.current.data?.days[0].events).toEqual([occurrenceFixture]))
      expect(view.result.current.reason).toBe('limit')
      expect(fetchMock.mock.calls[1][0]).toBe(`/api/v1/calendar?view=operations&from=${today()}&to=${today()}`)
    } else {
      await waitFor(() => expect(view.result.current.error).toMatchObject({ code: 'VALIDATION_ERROR' }))
      expect(fetchMock).toHaveBeenCalledOnce()
    }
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

  it('moves the same plan to the final day of 9999, then opens and moves it back without querying year 10000', async () => {
    const far = '9999-12-31'
    const initial = today()
    let date = initial
    let version = '17'
    const windows: string[] = []
    const edits: string[] = []
    vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
      if (url.endsWith('/categories')) return Response.json({ categories: [] })
      if (url.endsWith('/operations/edit')) {
        const body = JSON.parse(options.body as string)
        edits.push(body.expected_version)
        date = body.plan.date
        version = String(Number(version) + 1)
        return Response.json({ ...receipt, version })
      }
      if (!url.includes('/calendar?')) return failure('ANCHOR_REQUIRED')
      windows.push(url)
      const query = new URLSearchParams(url.split('?')[1])
      const inside = query.get('from')! <= date && date <= query.get('to')!
      const day = { date, day_cost: cost, events: [{ ...occurrenceFixture, scheduled_date: date, version }] }
      return Response.json({ version, summary: null, days: inside ? [query.has('view') ? day : { ...day, ...totals }] : [] })
    }))
    useUIStore.getState().setSelectedDate(initial)
    render(<Dashboard />, { wrapper })
    async function move(from: string, to: string) {
      fireEvent.click(await screen.findByRole('button', { name: /^Изменить операцию/ }))
      const field = screen.getByLabelText('Дата операции')
      expect(field).toHaveValue(from)
      fireEvent.change(field, { target: { value: to } })
      fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(useUIStore.getState().selectedDate).toBe(to)
    }
    await move(initial, far)
    await screen.findByText(/Итоги месяца недоступны.*3660/)
    expect(windows.some(url => url.includes('view=operations&from=9999-') && url.endsWith('&to=9999-12-31'))).toBe(true)
    expect(windows.some(url => url.includes('10000-'))).toBe(false)
    expect(screen.getByText('Доходы').parentElement).toHaveTextContent('Доходы—')
    await move(far, initial)
    await waitFor(() => expect(screen.getByText('Доходы').parentElement).toHaveTextContent('1 400 ₽'))
    expect(screen.queryByText(/Итоги месяца недоступны/)).not.toBeInTheDocument()
    expect(edits).toEqual(['17', '18'])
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

describe('first unconfirm response after a concurrent payment', () => {
  it.each(['restored', 'confirmed again', 'read failed', 'no plan'])('uses only a matching refreshed calendar for navigation and notice: %s', async scenario => {
    const response = deferred<Response>()
    const planDate = '2026-11-10'
    const payment = { ...occurrenceFixture, status: 'CONFIRMED', scheduled_date: planDate, effective_at: today() + 'T00:00:00+03:00', plan_available: scenario !== 'no plan' }
    let submitted = false
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      if (url.endsWith('/operations/unconfirm')) {
        submitted = true
        return response.promise
      }
      if (!url.includes('/calendar?')) return failure('ANCHOR_REQUIRED')
      if (submitted && scenario === 'read failed') return failure('CONFLICT')
      const version = !submitted ? '17' : scenario === 'confirmed again' ? '19' : '18'
      return Response.json({ version, summary: null, days: [
        { date: today(), day_cost: cost, ...totals, events: !submitted || scenario === 'confirmed again' ? [{ ...payment, version }] : [] },
        { date: planDate, day_cost: cost, ...totals, events: submitted && scenario === 'restored' ? [{ ...occurrenceFixture, version, scheduled_date: planDate }] : [] },
      ] })
    }))
    useUIStore.getState().setSelectedDate(today())
    render(<Dashboard />, { wrapper })
    fireEvent.click(await screen.findByRole('button', { name: 'Снять подтверждение' }))
    await waitFor(() => expect(submitted).toBe(true))
    await act(async () => { response.resolve(Response.json({ ...receipt, plan_restored: scenario !== 'no plan' })) })
    await waitFor(() => expect(useUIStore.getState().notice).not.toBeNull())
    expect(useUIStore.getState().selectedDate).toBe(scenario === 'restored' ? planDate : today())
    if (scenario === 'restored') {
      expect(useUIStore.getState().notice).toContain('План восстановлен')
      expect(await screen.findByRole('button', { name: /^Изменить операцию/ })).toBeEnabled()
    } else if (scenario === 'no plan') {
      expect(useUIStore.getState().notice).toContain('Исходного плана больше нет')
    } else {
      expect(useUIStore.getState().notice).toContain('Исходная команда принята')
      expect(screen.queryByText(/План восстановлен/)).not.toBeInTheDocument()
      if (scenario === 'confirmed again') expect(await screen.findByRole('button', { name: 'Снять подтверждение' })).toBeEnabled()
    }
  })
})

it('keeps a lost confirmation retry when another operation is added for tomorrow', async () => {
  const date = today()
  const next = toApiDate(addDays(parseISO(date), 1))
  const attempts: string[] = []
  let version = '17'
  const money = { amount: 0, currency: 'RUB' }
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url.endsWith('/operations/confirm')) {
      attempts.push(options.body as string)
      if (attempts.length === 1) throw new TypeError('Lost receipt')
      return Response.json(receipt)
    }
    if (url.endsWith('/operations/create')) {
      expect(JSON.parse(options.body as string).plan.date).toBe(next)
      version = '19'
      return Response.json({ ...receipt, version, operation_id: 'another' })
    }
    if (url.includes('/calendar?')) return Response.json({
      version, summary: null, days: [{ date, day_cost: cost, ...totals, events: [
        { ...occurrenceFixture, version, status: version === '17' ? 'PLANNED' : 'CONFIRMED' },
      ] }],
    })
    if (url.endsWith('/savings/state')) return Response.json({
      version: 'v' + version, revision: version, financial_date: date, horizon_date: next, as_of: new Date().toISOString(),
      status: 'ANCHOR_REQUIRED', needs_balance_review: false, free: null, total: null, in_goals: money, goals: [], plans: [],
    })
    if (url.endsWith('/categories')) return Response.json({ categories: [] })
    return failure('ANCHOR_REQUIRED')
  }))
  useUIStore.getState().setSelectedDate(date)
  render(<Dashboard />, { wrapper })
  fireEvent.click(await screen.findByRole('button', { name: 'Подтвердить исполнение' }))
  fireEvent.click(screen.getByRole('button', { name: 'Подтвердить факт' }))
  const repeat = await screen.findByRole('button', { name: 'Повторить подтверждение' })
  fireEvent.click(screen.getByRole('button', { name: 'Добавить' }))
  fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '25' } })
  fireEvent.change(screen.getByLabelText('Дата операции'), { target: { value: next } })
  fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(version).toBe('19')
  expect(useUIStore.getState().selectedDate).toBe(date)
  expect(repeat).toBeVisible()
  fireEvent.click(repeat)
  await waitFor(() => expect(attempts).toHaveLength(2))
  expect(attempts[1]).toBe(attempts[0])
})
