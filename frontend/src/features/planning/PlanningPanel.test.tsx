import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { currentSession, installSessionIsolation } from '../../api/session'
import { useAuthStore } from '../../stores/authStore'
import { isUpdateBlocked } from '../../pwa/updateGuard'
import { deferred, userA, userB } from '../../test/fixtures'
import { GapNotice, PlanningPanel } from './PlanningPanel'
import { baselineSchema, money } from './contract'
import { usePlanning } from './usePlanning'

const today = '2027-07-01'
const tomorrow = '2027-07-02'
const pay = '2027-07-03'
const goal = {
  goal_id: '33333333-3333-4333-8333-333333333333', name: 'Отпуск', balance_kopecks: '1000000',
  target_kopecks: '1000000', monthly_kopecks: null, deadline: '2027-08-01', status: 'reached',
  remaining_kopecks: '0', contributions: 1, required_kopecks: '0',
}
const goals = { items: [goal], required_kopecks: '0', complete: true, first_gap: null }
const day = (date: string, balance_kopecks: string) => ({ date, balance_kopecks })
const base = {
  today, through: '2028-06-30', free_kopecks: '500000', simulation: null, goals,
  cash: {
    days: [day(today, '500000'), day(tomorrow, '500000'), day(pay, '900000')],
    minimum: day(today, '500000'), end_kopecks: '900000', daily_kopecks: '2459', first_gap: null,
  },
}
const gap = {
  date: tomorrow, recovery_date: pay, shortfall_kopecks: '100000',
  causes: [{ date: tomorrow, kind: 'required', name: 'Аренда', amount_kopecks: '600000' }],
}
const simulation = {
  days: [day(today, '200000'), day(tomorrow, '-100000'), day(pay, '300000')],
  minimum: day(tomorrow, '-100000'), end_kopecks: '300000', daily_kopecks: '0', first_gap: gap,
  safe_purchase_index: 0, safe_date: pay, goals, runways: [],
}
let client: QueryClient
let stop: () => void
const read = vi.fn()
const open = vi.fn()
function Screen({ date = today }: { date?: string }) {
  const planning = usePlanning(date)
  return <><GapNotice planning={planning} open={open} /><PlanningPanel planning={planning} /></>
}
const view = (date?: string) => <QueryClientProvider client={client}><Screen date={date} /></QueryClientProvider>
const compare = () => fireEvent.click(screen.getByRole('button', { name: 'Сравнить' }))
const amounts = () => screen.getAllByLabelText(/Сумма, ₽/)
const enter = (field: HTMLElement, value: string) => fireEvent.change(field, { target: { value } })

async function purchases() {
  render(view())
  fireEvent.click(await screen.findByText('Могу ли я себе это позволить?'))
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useAuthStore.getState().setAuth('A', userA)
  stop = installSessionIsolation(client)
  vi.stubGlobal('fetch', read.mockReset().mockImplementation(async () => Response.json(base)))
})

afterEach(() => {
  stop()
  client.clear()
  vi.unstubAllGlobals()
  useAuthStore.getState().logout()
})

it('exposes the first shortfall before a positive end, cause, minimum and recovery', async () => {
  const days = [day(today, '500000'), day(tomorrow, '-100000'), day(pay, '-150000'), day('2027-07-04', '650000')]
  const first_gap = { ...gap, recovery_date: '2027-07-04',
    causes: [...gap.causes, { date: pay, kind: 'required', name: 'Связь', amount_kopecks: '50000' }] }
  read.mockResolvedValueOnce(Response.json({ ...base, cash: { days, minimum: days[2], end_kopecks: '650000', daily_kopecks: '0', first_gap } }))
  render(view())
  const notice = await screen.findByRole('button', { name: /Кассовый разрыв · 2 июля 2027/ })
  expect(notice).toHaveTextContent('Не хватает 1 000 ₽')
  fireEvent.click(notice)
  expect(open).toHaveBeenCalledOnce()
  expect(screen.getByText(/Аренда/).parentElement).toHaveTextContent('6 000 ₽')
  expect(screen.getByText(/Связь/).parentElement).toHaveTextContent('500 ₽')
  expect(screen.getByText(/Минимум · 3 июля/).parentElement).toHaveTextContent('-1 500 ₽')
  expect(screen.getByText(/Восстановление/)).toHaveTextContent('4 июля 2027 · 6 500 ₽')
  fireEvent.click(screen.getByText('Свободно к вечеру по дням'))
  expect(await screen.findByLabelText('Месяц прогноза')).toHaveValue('2027-07')
})

it('keeps individual one-off and partial estimates when no free balance is known', async () => {
  const items = [
    { ...goal, status: 'lump_sum', required_kopecks: null, remaining_kopecks: '600000', balance_kopecks: '400000', deadline: tomorrow },
    { ...goal, goal_id: userB.id, name: 'Ремонт', status: 'missing_target', target_kopecks: null, deadline: null, required_kopecks: null },
  ]
  read.mockResolvedValueOnce(Response.json({ ...base, cash: null, free_kopecks: null, goals: { ...goals, items, complete: false } }))
  render(view())
  expect(await screen.findByText(/укажите остаток при сверке/)).toBeVisible()
  fireEvent.click(screen.getByText('Цели вместе'))
  expect(screen.getByText(/Одной суммой/)).toHaveTextContent('6 000 ₽')
  expect(screen.getByText('Задайте сумму и дату цели')).toBeVisible()
  expect(screen.getByText(/Оценка неполная/)).toBeVisible()
  expect(screen.queryByText(/разрывов нет/)).toBeNull()
})

it('shows the joint monthly requirement and shortfall including a negative goal balance', async () => {
  const items = [
    { ...goal, status: 'monthly', balance_kopecks: '-5000', target_kopecks: '595000', required_kopecks: '600000', remaining_kopecks: '600000' },
    { ...goal, goal_id: userB.id, name: 'Ремонт', status: 'monthly', balance_kopecks: '0', required_kopecks: '400000', remaining_kopecks: '400000' },
  ]
  read.mockResolvedValueOnce(Response.json({ ...base, goals: { items, required_kopecks: '1000000', complete: true, first_gap: { ...gap, recovery_date: null } } }))
  render(view())
  fireEvent.click(await screen.findByText('Цели вместе'))
  expect(screen.getByText(/По известным срокам/)).toHaveTextContent('10 000 ₽')
  expect(screen.getByText(/Сейчас -50/)).toBeVisible()
  expect(screen.getByText('6 000 ₽ в месяц')).toBeVisible()
  expect(screen.getByText(/уменьшить сумму цели/)).toBeVisible()
  expect(screen.getByText(/остаток останется отрицательным/)).toHaveTextContent('30 июня 2028')
})

it('preserves input order, identifies the one movable row, compares days and resets without writing', async () => {
  await purchases()
  enter(amounts()[0], '3 000')
  enter(screen.getByLabelText('Дата покупки'), tomorrow)
  fireEvent.click(screen.getByText('Добавить покупку'))
  expect(amounts()[1]).toHaveFocus()
  enter(amounts()[1], '3000,00')
  read.mockResolvedValueOnce(Response.json({ ...base, simulation }))
  compare()
  expect(await screen.findByText(/Перенесите покупку №1 на 3 июля 2027/)).toBeVisible()
  expect(read.mock.calls[1][0]).toBe('/api/v1/planning')
  expect(read.mock.calls[1][1]).toMatchObject({ method: 'POST', cache: 'no-store', headers: { Authorization: 'Bearer A' } })
  expect(JSON.parse(read.mock.calls[1][1].body)).toEqual({ purchases: [
    { date: tomorrow, amount_kopecks: 300000, goal_id: null }, { date: today, amount_kopecks: 300000, goal_id: null },
  ] })
  expect(screen.getByText(/К вечеру · 1 июля/).parentElement).toHaveTextContent('5 000 ₽ → 2 000 ₽')
  expect(screen.getByText(/К вечеру · 2 июля/).parentElement).toHaveTextContent('5 000 ₽ → -1 000 ₽')
  expect(screen.getByText('Без покупок → с покупками').parentElement).toHaveTextContent('24,59 ₽ → 0 ₽')
  fireEvent.click(screen.getByText('Сбросить'))
  expect(amounts()).toHaveLength(1)
  expect(amounts()[0]).toHaveValue('')
  expect(screen.queryByText(/Перенесите покупку/)).toBeNull()
  await waitFor(() => expect(read).toHaveBeenCalledTimes(3))
  expect(read.mock.calls[2][1].body).toBeUndefined()
  expect(isUpdateBlocked(client)).toBe(false)
})

it('distinguishes no safe date from no deficit and removes stale results on edits', async () => {
  await purchases()
  enter(amounts()[0], '0,01')
  read.mockResolvedValueOnce(Response.json({ ...base, simulation: { ...simulation, safe_purchase_index: null, safe_date: null } }))
  compare()
  expect(await screen.findByText(/Переноса одной покупки недостаточно/)).toBeVisible()
  enter(amounts()[0], '')
  expect(screen.queryByText(/Переноса одной покупки/)).toBeNull()
  compare()
  expect(amounts()[0]).toHaveFocus()
  expect(read).toHaveBeenCalledTimes(2)
  expect(JSON.parse(read.mock.calls[1][1].body).purchases[0].amount_kopecks).toBe(1)
})

it('shows the goal deadline and cushion impact without treating the goal payment as free spending', async () => {
  await purchases()
  enter(amounts()[0], '3000')
  enter(screen.getByLabelText('Источник оплаты'), goal.goal_id)
  const item = { ...goal, status: 'monthly', balance_kopecks: '700000', remaining_kopecks: '300000', required_kopecks: '300000' }
  read.mockResolvedValueOnce(Response.json({ ...base, simulation: {
    ...base.cash, safe_date: null, safe_purchase_index: null,
    goals: { ...goals, items: [item], required_kopecks: '300000' },
    runways: [{ goal_id: goal.goal_id, before_days: 10, after_days: 7 }],
  } }))
  compare()
  expect(await screen.findByText(/Отпуск · 10 дней/)).toHaveTextContent('10 дней → 7 дней')
  expect(screen.getByText(/Станет ·/)).toHaveTextContent('3 000 ₽ в месяц')
  expect(screen.getByText(/К вечеру · 1 июля/).parentElement).toHaveTextContent('5 000 ₽ → 5 000 ₽')
  expect(JSON.parse(read.mock.calls[1][1].body).purchases[0].goal_id).toBe(goal.goal_id)
})

it.each(['edit', 'session', 'reset'])('ignores a late comparison after %s', async action => {
  await purchases()
  const pending = deferred<Response>()
  enter(amounts()[0], '123,45')
  read.mockReturnValueOnce(pending.promise)
  compare()
  expect(isUpdateBlocked(client)).toBe(true)
  if (action === 'session') {
    act(() => useAuthStore.getState().setAuth('B', userB))
    fireEvent.click(await screen.findByText('Могу ли я себе это позволить?'))
  } else if (action === 'edit') enter(amounts()[0], '999')
  else fireEvent.click(screen.getByText('Сбросить'))
  await act(async () => pending.resolve(Response.json({ ...base, simulation })))
  expect(read.mock.calls[1][1].signal.aborted).toBe(true)
  expect(screen.queryByText(/Без покупок → с покупками/)).toBeNull()
  expect(amounts()[0]).toHaveValue(action === 'edit' ? '999' : '')
})

it('retains the draft and blocks an outdated date across an error and midnight', async () => {
  const screenView = render(view())
  fireEvent.click(await screen.findByText('Могу ли я себе это позволить?'))
  enter(amounts()[0], '123')
  read.mockRejectedValueOnce(new TypeError('offline'))
  fireEvent.click(screen.getByText('Обновить прогноз'))
  expect(await screen.findByText(/Не удалось получить расчёт/)).toBeVisible()
  expect(screen.getByText('Сравнить')).toBeDisabled()
  expect(amounts()[0]).toHaveValue('123')
  screenView.rerender(view(tomorrow))
  read.mockResolvedValueOnce(Response.json({ ...base, today: tomorrow }))
  fireEvent.click(screen.getByText('Обновить прогноз'))
  expect(await screen.findByText(/Выберите дату с 2 июля/)).toBeVisible()
  expect(amounts()[0]).toHaveValue('123')
  compare()
  expect(read).toHaveBeenCalledTimes(3)
})

it('refreshes after a plan or target setting changes outside the financial version', async () => {
  await purchases()
  enter(amounts()[0], '123')
  const key = ['private', currentSession().sessionId]
  await act(async () => {
    await client.fetchQuery({ queryKey: [...key, 'goal-plan', goal.goal_id, '2'], queryFn: () => ({}) })
    client.setQueryData([...key, 'goal-progress', '1'], {})
    await client.invalidateQueries({ queryKey: [...key, 'goal-progress'] })
  })
  expect(read).toHaveBeenCalledTimes(3)
  expect(amounts()[0]).toHaveValue('123')
})

it('preserves exact string kopecks and rejects numeric or malformed responses', () => {
  expect(money('9007199254740993').replace(/\s/g, '')).toBe('90071992547409,93₽')
  expect(baselineSchema.safeParse({ ...base, free_kopecks: 1 }).success).toBe(false)
  expect(baselineSchema.safeParse({ ...base, free_kopecks: '1.01' }).success).toBe(false)
})

it('advances the untouched default date without blocking an update at midnight', async () => {
  const screenView = render(view())
  await screen.findByText('Могу ли я себе это позволить?')
  screenView.rerender(view(tomorrow))
  read.mockResolvedValueOnce(Response.json({ ...base, today: tomorrow }))
  fireEvent.click(screen.getByText('Обновить прогноз'))
  await waitFor(() => expect(screen.getByLabelText('Дата покупки')).toHaveValue(tomorrow))
  expect(isUpdateBlocked(client)).toBe(false)
})
