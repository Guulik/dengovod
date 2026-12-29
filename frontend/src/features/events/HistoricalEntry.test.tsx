import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client'
import { queryKeys } from '../../api/hooks'
import { currentSession, installSessionIsolation } from '../../api/session'
import { usePwaState } from '../../pwa/state'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { occurrenceFixture, receipt, userA } from '../../test/fixtures'
import { OccurrenceCard } from '../calendar/OccurrenceCard'
import { EventModal } from './EventModal'

const december = '2026-12-20'
const january = '2027-01-05'
const anchor = january + 'T09:00:00Z'
const zero = { amount: 0, currency: 'RUB' as const }
const free = { ...zero, amount: 5_000_000 }
const expense = { ...occurrenceFixture, kind: 'EXPENSE' as const, scheduled_date: december, amount: { ...zero, amount: 200000 } }
const goal = { id: userA.id, name: 'Поездка', balance: free, archived_at: null }
const balanceKey = () => queryKeys.balance(currentSession().sessionId)
const button = (name: string) => screen.getByRole('button', { name })
const time = () => screen.getByLabelText(/Фактические дата и время/)
const enterTime = (value: string) => fireEvent.change(time(), { target: { value } })
const change = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
let client: QueryClient
let stop: () => void
let requests: RequestInit[]

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date(january + 'T11:00:00Z'))
  useAuthStore.getState().setAuth('history', userA)
  useUIStore.getState().setSelectedDate(december)
  client = new QueryClient({ defaultOptions: { queries: { staleTime: 'static', retry: false } } })
  stop = installSessionIsolation(client)
  client.setQueryData(balanceKey(), { anchor: { anchored_at: anchor }, needs_balance_review: false })
  client.setQueryData(queryKeys.categories(currentSession().sessionId), { categories: [] })
  client.setQueryData(queryKeys.savings(currentSession().sessionId), {
    free, total: free, goals: [goal], in_goals: zero, status: 'AVAILABLE',
    financial_date: january, as_of: january + 'T11:00:00Z', revision: '17', version: '1',
  })
  requests = []
  vi.stubGlobal('fetch', vi.fn(async (_url: string, req: RequestInit) => {
    requests.push(req)
    return Response.json(receipt)
  }))
})
afterEach(() => {
  stop()
  client.clear()
  act(() => {
    useAuthStore.getState().logout()
    usePwaState.setState({ offline: false })
  })
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function create() {
  useUIStore.getState().openEvent()
  render(<QueryClientProvider client={client}><EventModal /></QueryClientProvider>)
  change('Сумма, ₽', '2000')
  expect(screen.getByText(/Для записи в историю/)).toBeVisible()
  change('Состояние', 'CONFIRMED')
}

async function submit(name: string) {
  fireEvent.click(button(name))
  await waitFor(() => expect(requests).toHaveLength(1))
  expect(requests[0].method).toBe('POST')
  return JSON.parse(requests[0].body as string)
}

it('keeps Fact and the explicit Moscow time across edits, sends plan and actual separately', async () => {
  create()
  expect(time()).toHaveValue(december + 'T12:00')
  expect(button('Указать дату и время')).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByText(/До сверки/)).toHaveTextContent('Повторного списания не будет')
  expect(screen.getByText(/До сверки/)).toHaveTextContent('Текущий свободный остаток не изменится')
  expect(screen.queryByText(/Свободные деньги и общая сумма пересчитаются/)).toBeNull()
  change('Дата операции', '2026-12-21')
  expect(screen.getByLabelText('Состояние')).toHaveValue('CONFIRMED')
  expect(time()).toHaveValue('2026-12-21T12:00')
  enterTime('2026-12-31T23:59')
  change('Дата операции', '2026-12-22')
  expect(time()).toHaveValue('2026-12-31T23:59')
  expect(screen.getByText('Дата плана · 2026-12-22')).toBeVisible()
  fireEvent.click(button('Сейчас'))
  expect(time()).toHaveValue('')
  expect(screen.getByText(/После сверки/)).toHaveTextContent('Расход уменьшит свободные деньги')
  fireEvent.click(button('Указать дату и время'))
  expect(time()).toHaveFocus()
  expect(time()).toHaveValue('2026-12-31T23:59')
  expect(await submit('Сохранить')).toMatchObject({
    plan: { date: '2026-12-22' }, fact: { effective_at: '2026-12-31T20:59:00.000Z', goal_id: null },
  })
  await waitFor(() => expect(useUIStore.getState().selectedDate).toBe('2026-12-31'))
})

it('distinguishes an explicit now from an incomplete edit', async () => {
  create()
  enterTime('')
  fireEvent.click(button('Сохранить'))
  expect(await screen.findByRole('alert')).toHaveTextContent('Укажите дату и время исполнения')
  expect(requests).toHaveLength(0)
  fireEvent.click(button('Сейчас'))
  change('Дата операции', '2026-12-23')
  expect(button('Сейчас')).toHaveAttribute('aria-pressed', 'true')
  vi.setSystemTime(new Date(january + 'T11:01:00.123Z'))
  expect((await submit('Сохранить')).fact.effective_at).toBe(january + 'T11:01:00.123Z')
})

it('compares the full timestamp and updates a displayed boundary without changing the draft', async () => {
  create()
  enterTime(january + 'T12:00')
  expect(screen.getByText(/Время совпадает/)).toHaveTextContent('Новую запись учтём после сверки')
  act(() => { client.setQueryData(balanceKey(), { anchor: { anchored_at: january + 'T09:00:00.000000001Z' } }) })
  expect(screen.getByText(/Последняя сверка/)).toHaveTextContent('12:00:00,000000001')
  expect(screen.getByText(/До сверки/)).toBeVisible()
  expect(time()).toHaveValue(january + 'T12:00')
  fireEvent.click(screen.getByLabelText(/Повседневная трата/))
  expect(screen.getByText(/Пересчитаем остаток стоимости дня/)).toBeVisible()
  expect(screen.queryByText(/Текущий свободный остаток не изменится/)).toBeNull()
  enterTime(january + 'T12:01')
  expect(screen.getByText(/После сверки/)).toBeVisible()
  expect(screen.queryByText(/Повторного списания/)).toBeNull()
  enterTime('2027-01-04T23:59')
  expect(screen.queryByText(/Пересчитаем остаток стоимости дня/)).toBeNull()
  act(() => { client.setQueryData(balanceKey(), { anchor: { anchored_at: '2027-01-03T12:00:00+03:00' } }) })
  expect(screen.getByText(/После сверки/)).toBeVisible()
  expect(screen.getByText(/Если день уже завершён/)).toBeVisible()
  expect(requests).toHaveLength(0)
})

it('distinguishes absent, invalidated, offline and missing balance data for income without blocking the user', async () => {
  create()
  fireEvent.click(screen.getByLabelText('Доход'))
  expect(screen.getByText(/До сверки/)).toHaveTextContent('Повторного зачисления не будет')
  await act(async () => client.invalidateQueries({ queryKey: balanceKey(), refetchType: 'none' }))
  expect(screen.getByText(/Время последней сверки недоступно/)).toBeVisible()
  act(() => usePwaState.setState({ offline: true }))
  expect(screen.getByText(/Нет актуальных данных о сверке/)).toBeVisible()
  act(() => usePwaState.setState({ offline: false }))
  await act(async () => {
    await client.fetchQuery({
      queryKey: balanceKey(), retry: false, staleTime: 0,
      queryFn: () => Promise.reject(new ApiError(409, 'ANCHOR_REQUIRED', 'no anchor')),
    }).catch(() => {})
  })
  expect(screen.getByText(/Сверок ещё нет/)).toBeVisible()
  expect((await submit('Сохранить')).plan.kind).toBe('INCOME')
})

it('offers now for an open range, then describes a December payment from a different source', async () => {
  render(<QueryClientProvider client={client}><OccurrenceCard occurrence={{ ...expense, date_to: '2027-01-06' }} /></QueryClientProvider>)
  fireEvent.click(button('Подтвердить исполнение'))
  expect(button('Сейчас')).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByText(/После сверки/)).toBeVisible()
  fireEvent.click(button('Указать дату и время'))
  fireEvent.click(button('Подтвердить факт'))
  expect(screen.getByRole('alert')).toHaveTextContent('Завершите ввод')
  expect(requests).toHaveLength(0)
  enterTime('2026-12-31T20:00')
  expect(screen.getByText(/До сверки/)).toBeVisible()
  expect(screen.getByText(/Подтверждение заменит план одним фактом/)).toBeVisible()
  change('Откуда оплатить', goal.id)
  expect(screen.getByText(/независимо от сверки/)).toBeVisible()
  expect(screen.queryByText(/Повторного списания/)).toBeNull()
  expect(screen.queryByLabelText(/Повседневная трата/)).toBeNull()
  expect((await submit('Подтвердить факт')).fact).toEqual({
    effective_at: '2026-12-31T17:00:00.000Z', counts_toward_day_budget: false, goal_id: goal.id,
  })
})

it('pays a fixed December plan now and shows both the plan date and its January effect', async () => {
  render(<QueryClientProvider client={client}><OccurrenceCard occurrence={expense} /></QueryClientProvider>)
  fireEvent.click(button('Подтвердить исполнение'))
  expect(time()).toHaveValue(december + 'T12:00')
  expect(screen.getByText(/Дата плана · 2026-12-20/)).toBeVisible()
  expect(screen.getByText(/До сверки/)).toBeVisible()
  fireEvent.click(button('Сейчас'))
  expect(screen.getByText(/Последняя сверка/)).toHaveTextContent('2027-01-05 12:00:00')
  expect(screen.getByText(/После сверки/)).toHaveTextContent('Расход уменьшит свободные деньги')
  expect((await submit('Подтвердить факт')).fact.effective_at).toBe(january + 'T11:00:00.000Z')
})

it.each(['Сохранить', 'Подтвердить факт'])('blocks a year the calendar would redirect into the 1900s before %s', async name => {
  if (name === 'Сохранить') create()
  else {
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={expense} /></QueryClientProvider>)
    fireEvent.click(button('Подтвердить исполнение'))
  }
  expect(time()).toHaveAttribute('min', '0100-01-01T00:00')
  for (const value of ['0001-12-15T12:00', '0099-12-31T23:59']) {
    enterTime(value)
    fireEvent.click(button(name))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Календарь поддерживает даты с 0100 года')
    await waitFor(() => expect(alert.parentElement).toHaveFocus())
    expect(time()).toHaveValue(value)
    expect(requests).toHaveLength(0)
  }
  enterTime('0100-01-01T00:00')
  expect((await submit(name)).fact.effective_at).toBe('0099-12-31T21:00:00.000Z')
})

it('records a historical payment online without IndexedDB or a purchase template', async () => {
  vi.stubGlobal('indexedDB', undefined)
  create()
  expect(screen.getByText(/Шаблоны недоступны/)).toBeVisible()
  expect(button('Сохранить')).toBeEnabled()
  expect((await submit('Сохранить')).fact.effective_at).toBe(december + 'T09:00:00.000Z')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})
