import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { goalPlanSchema, type GoalPlan, type PlanChange } from '../../api/goalPlan'
import { queryKeys } from '../../api/hooks'
import type { SavingsState } from '../../api/savings'
import { currentSession, installSessionIsolation } from '../../api/session'
import { isUpdateBlocked } from '../../pwa/updateGuard'
import { useAuthStore } from '../../stores/authStore'
import { deferred, userA, userB } from '../../test/fixtures'
import { Dashboard } from '../calendar/Dashboard'
import { GoalsPanel } from './GoalsPanel'

// Keep Dashboard's real midnight/resume lifecycle without measuring FullCalendar in JSDOM.
vi.mock('@fullcalendar/react', () => ({ default: () => null }))

const money = (amount: number) => ({ amount, currency: 'RUB' as const })
const trip = { id: userA.id, name: 'Отпуск', balance: money(1000000), forecast: money(-100), archived_at: null }
const repair = { ...trip, id: userB.id, name: 'Ремонт' }
const initial: SavingsState = {
  version: 'fin', revision: '7', financial_date: '2026-01-01', horizon_date: '2026-01-31',
  status: 'ANCHOR_REQUIRED', as_of: '2026-01-01T01:00:00Z', needs_balance_review: false,
  free: null, total: null, in_goals: money(2000000), goals: [trip, repair], plans: [],
}
const empty: GoalPlan = {
  goal_id: trip.id, version: 'fin', sequence: '0', target_sequence: '0',
  today: initial.financial_date, created_date: '2025-12-01', balance_kopecks: '1000000',
  target_kopecks: null, monthly_kopecks: null, deadline: null, projections: [], from_creation: null, from_today: null,
}
const monthly: GoalPlan = {
  ...empty, sequence: '1', monthly_kopecks: '5000000',
  projections: [
    { months: 6, amount_kopecks: '31000000' }, { months: 12, amount_kopecks: '61000000' },
    { months: 24, amount_kopecks: '121000000' },
  ],
}
const target = {
  target_sequence: '3', target_kopecks: '31000000', deadline: '2026-07-01',
  from_creation: { start_date: empty.created_date, status: 'monthly', contributions: 7, remaining_kopecks: '31000000', monthly_kopecks: '4428572' },
  from_today: { start_date: empty.today, status: 'monthly', contributions: 6, remaining_kopecks: '30000000', monthly_kopecks: '5000000' },
} as const

let client: QueryClient
let stop: () => void
let plan: GoalPlan
let state: SavingsState
const savings = vi.fn<() => Promise<Response>>()
const reads = vi.fn<(id: string) => Promise<Response>>()
const post = vi.fn<(body: string) => Promise<Response>>()
const progress = () => ({ version: state.version, goals: state.goals.map(goal => ({
  goal_id: goal.id, target_kopecks: plan.target_kopecks, sequence: plan.target_sequence,
  reached: false, remaining_kopecks: plan.from_today?.remaining_kopecks ?? null, percent: null,
})) })
const sessionKey = () => queryKeys.session(currentSession().sessionId)
const receipt = (body: string) => {
  const data: PlanChange = JSON.parse(body)
  return Response.json({ command_id: data.command_id, sequence: String(BigInt(data.expected_sequence) + 1n) })
}
beforeEach(() => {
  state = initial
  plan = empty
  useAuthStore.getState().setAuth('a', userA)
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  stop = installSessionIsolation(client)
  savings.mockReset().mockImplementation(async () => Response.json(state))
  reads.mockReset().mockImplementation(async id => Response.json({ ...plan, goal_id: id }))
  post.mockReset().mockImplementation(async body => receipt(body))
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url === '/api/v1/savings/state') return savings()
    if (url === '/api/v1/savings/progress' && options.method === 'POST') {
      const body = String(options.body)
      expect(JSON.parse(body)).toMatchObject({ goal_id: trip.id, target_kopecks: null, expected_sequence: '3' })
      plan = { ...empty, target_sequence: '4' }
      return receipt(body)
    }
    if (url === '/api/v1/savings/progress') return Response.json(progress())
    if (url.startsWith('/api/v1/savings/plan?goal_id=')) return reads(url.split('=')[1])
    if (url === '/api/v1/savings/plan' && options.method === 'POST') return post(String(options.body))
    if (!url.startsWith('/api/v1/savings/') && !options.body) {
      return Response.json({ error: { code: 'ANCHOR_REQUIRED', message: 'Need anchor' } }, { status: 409 })
    }
    throw new Error('Unexpected request ' + url)
  }))
})
afterEach(() => {
  cleanup()
  stop()
  client.clear()
  useAuthStore.getState().logout()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const view = () => <QueryClientProvider client={client}><GoalsPanel financialDate={state.financial_date} /></QueryClientProvider>
const mount = () => render(view())
const dialog = () => within(screen.getByRole('dialog', { name: 'План накоплений' }))
// JSDOM doesn't move focus for Tab. Verify that the modal handles the boundary
// itself and cancels the browser's default move to the page underneath.
function tabBoundary(destination: HTMLElement | null, shiftKey = false) {
  expect(fireEvent.keyDown(document.activeElement!, { key: 'Tab', shiftKey })).toBe(false)
  if (destination) expect(destination).toHaveFocus()
  expect(screen.getByRole('dialog').contains(document.activeElement)).toBe(true)
}

const monthlyField = () => dialog().getByLabelText(/^Взнос в месяц/)
const dateField = () => dialog().getByLabelText(/^Дата цели/)
const enter = (field: HTMLElement, value: string) => fireEvent.change(field, { target: { value } })
const click = (name: string) => fireEvent.click(dialog().getByRole('button', { name }))
async function open(goal = trip) {
  const card = await screen.findByRole('article', { name: goal.name })
  const opener = within(card).getByRole('button', { name: 'План накоплений' })
  opener.focus()
  fireEvent.click(opener)
  await dialog().findByLabelText(/^Взнос в месяц/)
  return opener
}

it('loads one active goal on demand and opens its existing target editor without changing money', async () => {
  mount()
  await screen.findByRole('article', { name: repair.name })
  expect(reads).not.toHaveBeenCalled()
  const opener = await open()
  expect(dialog().getByText(/Для расчёта укажите сумму цели и срок/)).toBeVisible()
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
  expect(opener).toHaveFocus()
  plan = monthly
  await open(repair)
  expect(reads.mock.calls).toEqual([[trip.id], [repair.id]])
  expect(monthlyField()).toHaveValue('50000')
  click('Задать сумму цели')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(within(screen.getByRole('article', { name: repair.name })).getByLabelText(/^Сумма цели/)).toHaveFocus()
  expect(post).not.toHaveBeenCalled()
})

it('edits each field independently, clears both explicitly and reads fresh server results', async () => {
  plan = { ...empty, target_sequence: '3', target_kopecks: target.target_kopecks }
  mount()
  await open()
  for (const invalid of ['0', '-1', '0,001', '90071992547409,92']) {
    enter(monthlyField(), invalid)
    expect(dialog().getByRole('button', { name: 'Сохранить план' })).toBeDisabled()
  }
  enter(monthlyField(), '50 000')
  enter(dateField(), '2025-11-30')
  expect(dialog().getByRole('button', { name: 'Сохранить план' })).toBeDisabled()
  enter(dateField(), '')
  plan = { ...monthly, target_sequence: '3', target_kopecks: target.target_kopecks }
  click('Сохранить план')
  await dialog().findByText('Через 6 месяцев')
  expect(screen.getByRole('dialog')).toHaveTextContent('310 000 ₽')
  expect(screen.getByRole('dialog')).toHaveTextContent('610 000 ₽')
  expect(screen.getByRole('dialog')).toHaveTextContent('1 210 000 ₽')
  enter(monthlyField(), '')
  enter(dateField(), target.deadline)
  plan = { ...empty, sequence: '2', ...target }
  click('Сохранить план')
  await dialog().findByText(/С сегодняшнего дня · 1 января 2026/)
  expect(screen.getByRole('dialog')).toHaveTextContent('С даты создания · 1 декабря 2025')
  expect(screen.getByRole('dialog')).toHaveTextContent('44 285,72 ₽ в месяц')
  expect(screen.getByRole('dialog')).toHaveTextContent('50 000 ₽ в месяц')
  expect(dialog().queryByText('Через 6 месяцев')).toBeNull()
  enter(dateField(), '')
  plan = { ...plan, deadline: null, sequence: '3', from_today: null, from_creation: null }
  click('Сохранить план')
  await dialog().findByText('Для расчёта укажите срок.')
  expect(dialog().queryByText(/С даты создания/)).toBeNull()
  expect(post.mock.calls.map(([body]) => JSON.parse(body))).toEqual([
    { expected_sequence: '0', monthly_kopecks: 5000000, deadline: null },
    { expected_sequence: '1', monthly_kopecks: null, deadline: target.deadline },
    { expected_sequence: '2', monthly_kopecks: null, deadline: null },
  ].map(row => ({ ...row, command_id: expect.any(String), goal_id: trip.id })))
})

it.each([
  ['lump_sum', '2026-01-15', 'Одной суммой к сроку · 300 000 ₽'],
  ['due_today', '2026-01-01', 'Нужно сегодня · 300 000 ₽'],
  ['overdue', '2025-12-31', 'Срок прошёл · сейчас не хватает 300 000 ₽'],
  ['reached', '2025-12-31', 'Цель достигнута · осталось 0 ₽'],
] as const)('explains %s with no invented monthly payment', async (status, deadline, text) => {
  const reached = status === 'reached'
  const noDates = { status: 'lump_sum' as const, contributions: 0, monthly_kopecks: null }
  if (reached) state = { ...state, goals: [{ ...trip, balance: money(31000000) }] }
  plan = {
    ...empty, ...target, deadline, balance_kopecks: reached ? '31000000' : empty.balance_kopecks,
    from_creation: deadline < empty.today ? { ...target.from_creation, ...noDates }
      : { ...target.from_creation, contributions: 1, monthly_kopecks: target.target_kopecks },
    from_today: { ...target.from_today, ...noDates, status,
      monthly_kopecks: reached ? '0' : null, remaining_kopecks: reached ? '0' : '30000000' },
  }
  mount()
  await open()
  const current = dialog().getByRole('heading', { name: /^С сегодняшнего дня/ }).parentElement!
  expect(current).toHaveTextContent(text)
  expect(current).not.toHaveTextContent('₽ в месяц')
})

it('displays exact signed and above-safe results and rejects incomplete or imprecise responses', async () => {
  state = { ...state, goals: [{ ...trip, balance: money(-Number.MAX_SAFE_INTEGER) }] }
  plan = {
    ...monthly, ...target, monthly_kopecks: '9007199254740991', balance_kopecks: '-9007199254740991',
    target_kopecks: '9007199254740991', deadline: '2026-02-01',
    projections: [
      { months: 6, amount_kopecks: '45035996273704955' }, { months: 12, amount_kopecks: '99079191802150901' },
      { months: 24, amount_kopecks: '207165582859042793' },
    ],
    from_creation: { ...target.from_creation, contributions: 2, remaining_kopecks: '9007199254740991', monthly_kopecks: '4503599627370496' },
    from_today: { ...target.from_today, contributions: 1, remaining_kopecks: '18014398509481982', monthly_kopecks: '18014398509481982' },
  }
  expect(goalPlanSchema.safeParse({ ...plan, projections: [] }).success).toBe(false)
  expect(goalPlanSchema.safeParse({ ...plan, target_kopecks: 100 }).success).toBe(false)
  expect(goalPlanSchema.safeParse({ ...plan, from_today: null }).success).toBe(false)
  mount()
  await open()
  expect(monthlyField()).toHaveValue('90071992547409,91')
  const panel = screen.getByRole('dialog')
  expect(panel).toHaveTextContent('-90 071 992 547 409,91 ₽')
  expect(panel).toHaveTextContent('180 143 985 094 819,82 ₽ в месяц')
  expect(panel).toHaveTextContent('2 071 655 828 590 427,93 ₽')
  expect(panel).toHaveTextContent('Можно сделать 1 взнос')
})

it('keeps the draft and replays exactly once after a lost response without reverting a later edit', async () => {
  const confirm = vi.fn().mockReturnValue(false)
  vi.stubGlobal('confirm', confirm)
  plan = { ...empty, ...target }
  const pending = deferred<Response>()
  post.mockReturnValueOnce(pending.promise)
  mount()
  await open()
  enter(monthlyField(), '0,01')
  enter(dateField(), empty.created_date)
  expect(isUpdateBlocked(client)).toBe(true)
  fireEvent.keyDown(monthlyField(), { key: 'Escape' })
  expect(confirm).toHaveBeenCalledOnce()
  expect(monthlyField()).toHaveValue('0,01')
  click('Сохранить план')
  fireEvent.submit(monthlyField().closest('form')!)
  expect(post).toHaveBeenCalledOnce()
  expect(JSON.parse(post.mock.calls[0][0])).toMatchObject({ monthly_kopecks: 1, deadline: empty.created_date })
  await act(async () => pending.resolve(Response.json({}, { status: 503 })))
  expect(monthlyField()).toBeDisabled()
  const retry = dialog().getByRole('button', { name: 'Повторить команду' })
  const close = dialog().getByRole('button', { name: 'Закрыть' })
  tabBoundary(retry, true)
  tabBoundary(close)
  tabBoundary(retry, true)
  plan = { ...monthly, ...target, sequence: '2' }
  fireEvent.click(retry)
  const result = await dialog().findByText('Показана более новая версия плана.')
  expect(result).toHaveFocus()
  tabBoundary(dialog().getByRole('button', { name: 'Закрыть' }))
  tabBoundary(result, true)
  expect(post).toHaveBeenCalledTimes(2)
  expect(post.mock.calls[0][0]).toBe(post.mock.calls[1][0])
  expect(monthlyField()).toHaveValue('50000')
  click('Закрыть')
  expect(isUpdateBlocked(client)).toBe(false)
})

it('prevents overwriting a concurrent version and retains the draft through a failed read', async () => {
  mount()
  await open()
  enter(monthlyField(), '105')
  reads.mockRejectedValueOnce(new TypeError('offline'))
  await act(async () => { await client.invalidateQueries({ queryKey: sessionKey() }) })
  await dialog().findByText(/Не удалось сверить данные/)
  expect(monthlyField()).toHaveValue('105')
  expect(dialog().getByRole('button', { name: 'Сохранить план' })).toBeDisabled()
  click('Обновить данные')
  await waitFor(() => expect(dialog().getByRole('button', { name: 'Сохранить план' })).toBeEnabled())
  plan = monthly
  post.mockResolvedValueOnce(Response.json({ error: { code: 'STALE_VERSION', message: 'Conflict' } }, { status: 409 }))
  click('Сохранить план')
  await dialog().findByText(/С другой страницы/)
  expect(monthlyField()).toHaveValue('105')
  expect(dialog().getByRole('button', { name: 'Сохранить план' })).toBeDisabled()
  click('Сбросить ввод')
  expect(monthlyField()).toHaveValue('50000')
  expect(post).toHaveBeenCalledOnce()
})

it('drops a delayed calculation after a target-only change and refreshes after a balance change and midnight', async () => {
  plan = { ...empty, ...target }
  mount()
  await open()
  const delayed = deferred<Response>()
  const stale = plan
  reads.mockReturnValueOnce(delayed.promise)
  const old = client.invalidateQueries({ queryKey: [...sessionKey(), 'goal-plan'] })
  await waitFor(() => expect(reads).toHaveBeenCalledTimes(2))
  plan = { ...plan, target_sequence: '4', target_kopecks: null, from_creation: null, from_today: null }
  act(() => { client.setQueryData([...sessionKey(), 'goal-progress', state.version], progress()) })
  await dialog().findByText('Для расчёта укажите сумму цели.')
  await act(async () => { delayed.resolve(Response.json(stale)); await old })
  expect(dialog().queryByText(/С сегодняшнего дня/)).toBeNull()
  state = { ...state, version: 'fin2', goals: [{ ...trip, balance: money(-1) }] }
  plan = { ...monthly, version: 'fin2', target_sequence: '4', balance_kopecks: '-1',
    projections: [{ months: 6, amount_kopecks: '29999999' }, { months: 12, amount_kopecks: '59999999' }, { months: 24, amount_kopecks: '119999999' }] }
  act(() => { client.setQueryData(queryKeys.savings(currentSession().sessionId), state) })
  await dialog().findByText(/Сейчас -0,01/)
  expect(screen.getByRole('dialog')).toHaveTextContent('299 999,99 ₽')
  act(() => { client.setQueryData(queryKeys.savings(currentSession().sessionId), { ...state, financial_date: '2026-01-02' }) })
  await dialog().findByText(/Не удалось сверить данные/)
  expect(dialog().queryByText('Через 6 месяцев')).toBeNull()
})

it('does not carry form data or a delayed receipt over to a different profile', async () => {
  const late = deferred<Response>()
  post.mockReturnValueOnce(late.promise)
  mount()
  await open()
  enter(monthlyField(), '50000')
  click('Сохранить план')
  act(() => useAuthStore.getState().setAuth('b', userB))
  await act(async () => late.resolve(receipt(post.mock.calls[0][0])))
  expect(screen.queryByRole('dialog')).toBeNull()
  await open()
  expect(monthlyField()).toHaveValue('')
  expect(dialog().queryByText('План сохранён.')).toBeNull()
  expect(post).toHaveBeenCalledOnce()
})

it('keeps keyboard focus during the save and the following read, then Escape returns to the goal', async () => {
  plan = { ...empty, ...target }
  const sent = deferred<Response>()
  const read = deferred<Response>()
  mount()
  const opener = await open()
  post.mockReturnValueOnce(sent.promise)
  reads.mockReturnValueOnce(read.promise)
  enter(monthlyField(), '50000')
  monthlyField().focus()
  fireEvent.submit(monthlyField().closest('form')!)
  const panel = screen.getByRole('dialog')
  tabBoundary(panel)
  tabBoundary(panel, true)
  await act(async () => sent.resolve(receipt(post.mock.calls[0][0])))
  await dialog().findByText('Обновляем план…')
  expect(panel).toHaveFocus()
  await act(async () => read.resolve(Response.json({ ...monthly, ...target })))
  const status = await dialog().findByText('План сохранён.')
  expect(status).toHaveFocus()
  tabBoundary(dialog().getByRole('button', { name: 'Закрыть' }))
  tabBoundary(status, true)
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(opener).toHaveFocus()
})

it('uses the new day for the current estimate but retains the creation reference', async () => {
  state = { ...state, financial_date: '2026-04-01' }
  plan = { ...empty, ...target, today: state.financial_date,
    from_today: { ...target.from_today, start_date: state.financial_date, contributions: 3, monthly_kopecks: '10000000' } }
  const { rerender } = mount()
  await open()
  expect(dialog().getByText('Можно сделать 3 взноса')).toBeVisible()
  expect(dialog().getByText(/Первый взнос через месяц/)).toBeVisible()
  state = { ...state, financial_date: '2026-04-02' }
  plan = { ...plan, today: state.financial_date,
    from_today: { ...target.from_today, start_date: state.financial_date, contributions: 2, monthly_kopecks: '15000000' } }
  act(() => { client.setQueryData(queryKeys.savings(currentSession().sessionId), state) })
  rerender(view())
  expect(await dialog().findByText('Можно сделать 2 взноса')).toBeVisible()
  expect(dialog().queryByText('Можно сделать 3 взноса')).toBeNull()
  expect(dialog().getByText('Можно сделать 7 взносов')).toBeVisible()
  expect(dialog().getByText(/С сегодняшнего дня · 2 апреля 2026/)).toBeVisible()
  expect(screen.getByRole('dialog')).toHaveTextContent('150 000 ₽ в месяц')
})

it('contains forward and backward navigation after a rejected save', async () => {
  post.mockResolvedValueOnce(Response.json({ error: { code: 'VALIDATION_ERROR', message: 'Rejected' } }, { status: 400 }))
  mount()
  await open()
  enter(monthlyField(), '100')
  click('Сохранить план')
  await dialog().findByText('Проверьте сумму и дату цели.')
  const close = await dialog().findByRole('button', { name: 'Закрыть' })
  tabBoundary(close)
  // JSDOM may order mixed button/input selectors by tag. Verify containment in either order.
  tabBoundary(null, true)
  expect(close).not.toHaveFocus()
  tabBoundary(close)
  expect(monthlyField()).toHaveValue('100')
})

it.each(['midnight', 'pageshow'])('hides yesterday’s estimate and keeps unsaved fields while Dashboard refreshes at %s', async event => {
  vi.useFakeTimers().setSystemTime(new Date('2026-01-01T20:59:59Z'))
  const tick = async (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
  plan = { ...empty, ...target, deadline: empty.today, from_today: {
    ...target.from_today, status: 'due_today', monthly_kopecks: null, contributions: 0,
  } }
  render(<QueryClientProvider client={client}><Dashboard /></QueryClientProvider>)
  await tick(10)
  const card = screen.getByRole('article', { name: trip.name })
  fireEvent.click(within(card).getByRole('button', { name: 'План накоплений' }))
  await tick(10)
  expect(dialog().getByText(/Нужно сегодня/)).toBeVisible()
  monthlyField().focus()
  const snapshot = deferred<Response>()
  savings.mockReturnValueOnce(snapshot.promise)
  if (event === 'pageshow') {
    vi.setSystemTime(new Date('2026-01-02T03:00:00Z'))
    fireEvent(window, new Event('pageshow'))
  }
  await tick(1000)
  expect(dialog().queryByText(/Нужно сегодня/)).toBeNull()
  expect(dialog().getByText('Обновляем план…')).toBeVisible()
  expect(screen.getByRole('dialog')).toHaveFocus()
  const close = dialog().getByRole('button', { name: 'Закрыть' })
  tabBoundary(close)
  tabBoundary(close, true)
  state = { ...state, financial_date: '2026-01-02' }
  plan = { ...plan, today: state.financial_date, from_today: {
    ...target.from_today, start_date: state.financial_date, status: 'overdue', monthly_kopecks: null, contributions: 0,
  } }
  snapshot.resolve(Response.json(state))
  await tick(10)
  await tick(10)
  expect(dialog().getByText(/Срок прошёл/)).toBeVisible()
  expect(close).toHaveFocus()
  enter(monthlyField(), '123,45')
  enter(dateField(), '2026-04-15')
  dateField().focus()
  const next = deferred<Response>()
  savings.mockReturnValueOnce(next.promise)
  if (event === 'pageshow') {
    vi.setSystemTime(new Date('2026-01-03T03:00:00Z'))
    fireEvent(window, new Event('pageshow'))
    await tick(10)
  } else await tick(86400000)
  expect(monthlyField()).toHaveValue('123,45')
  expect(dateField()).toHaveValue('2026-04-15')
  expect(dateField()).toHaveFocus()
  expect(dialog().getByRole('button', { name: 'Сохранить план' })).toBeDisabled()
  state = { ...state, financial_date: '2026-01-03' }
  plan = { ...plan, today: state.financial_date, from_today: { ...plan.from_today!, start_date: state.financial_date } }
  next.resolve(Response.json(state))
  await tick(10)
  await tick(10)
  expect(monthlyField()).toHaveValue('123,45')
  expect(dateField()).toHaveValue('2026-04-15')
  expect(dateField()).toHaveFocus()
  expect(dialog().getByRole('button', { name: 'Сохранить план' })).toBeEnabled()
  expect(post).not.toHaveBeenCalled()
})

it.each([true, false])('keeps Escape in the panel when retrying a failed read (success: %s)', async success => {
  const pending = deferred<Response>()
  reads.mockRejectedValueOnce(new TypeError('lost')).mockReturnValueOnce(pending.promise)
  mount()
  const opener = within(await screen.findByRole('article', { name: trip.name })).getByRole('button', { name: 'План накоплений' })
  opener.focus()
  fireEvent.click(opener)
  const retry = await dialog().findByRole('button', { name: 'Обновить данные' })
  retry.focus()
  fireEvent.click(retry)
  await dialog().findByText('Обновляем план…')
  expect(screen.getByRole('dialog')).toHaveFocus()
  await act(async () => pending.resolve(success ? Response.json(empty) : Response.json({}, { status: 503 })))
  const destination = success ? await dialog().findByLabelText(/^Взнос в месяц/) :
    await dialog().findByRole('button', { name: 'Обновить данные' })
  await waitFor(() => expect(destination).toHaveFocus())
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(opener).toHaveFocus()
})

it('never steals focus from the plan button after the target editor closes', async () => {
  const frames: FrameRequestCallback[] = []
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => frames.push(callback))
  plan = { ...empty, ...target }
  mount()
  const card = within(await screen.findByRole('article', { name: trip.name }))
  fireEvent.click(await card.findByRole('button', { name: 'Изменить сумму цели' }))
  fireEvent.click(card.getByRole('button', { name: 'Убрать ориентир' }))
  const edit = await card.findByRole('button', { name: 'Задать сумму цели' })
  const opener = card.getByRole('button', { name: 'План накоплений' })
  opener.focus()
  act(() => { frames.splice(0).forEach(callback => callback(0)) })
  expect(opener).toHaveFocus()
  fireEvent.click(opener)
  fireEvent.click(await dialog().findByRole('button', { name: 'Задать сумму цели' }))
  expect(card.getByLabelText(/^Сумма цели/)).toHaveFocus()
  expect(edit).not.toBeInTheDocument()
  fireEvent.click(card.getByRole('button', { name: 'Отмена' }))
  expect(card.getByRole('button', { name: 'Задать сумму цели' })).toHaveFocus()
})

it('does not move focus back to a field when the user tabs away while the plan is reloading', async () => {
  const pending = deferred<Response>()
  reads.mockRejectedValueOnce(new TypeError('lost')).mockReturnValueOnce(pending.promise)
  mount()
  const card = await screen.findByRole('article', { name: trip.name })
  fireEvent.click(within(card).getByRole('button', { name: 'План накоплений' }))
  fireEvent.click(await dialog().findByRole('button', { name: 'Обновить данные' }))
  await dialog().findByText('Обновляем план…')
  const close = dialog().getByRole('button', { name: 'Закрыть' })
  tabBoundary(close)
  await act(async () => pending.resolve(Response.json(monthly)))
  await dialog().findByLabelText(/^Взнос в месяц/)
  expect(close).toHaveFocus()
})

it('keeps Escape on the panel when midnight removes the saved status and ignores late reads after closing', async () => {
  vi.useFakeTimers().setSystemTime(new Date('2026-01-01T20:59:59Z'))
  const tick = async (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
  plan = { ...empty, ...target }
  render(<QueryClientProvider client={client}><Dashboard /></QueryClientProvider>)
  await tick(10)
  const opener = within(screen.getByRole('article', { name: trip.name })).getByRole('button', { name: 'План накоплений' })
  opener.focus()
  fireEvent.click(opener)
  await tick(10)
  enter(monthlyField(), '50000')
  plan = { ...monthly, ...target }
  click('Сохранить план')
  await tick(10)
  await tick(10)
  expect(dialog().getByText('План сохранён.')).toHaveFocus()
  const snapshot = deferred<Response>()
  savings.mockReturnValueOnce(snapshot.promise)
  await tick(1000)
  expect(dialog().queryByText('План сохранён.')).toBeNull()
  expect(screen.getByRole('dialog')).toHaveFocus()
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(opener).toHaveFocus()
  const next = within(screen.getByRole('article', { name: repair.name })).getByRole('button', { name: 'План накоплений' })
  next.focus()
  snapshot.resolve(Response.json({ ...state, financial_date: '2026-01-02' }))
  await tick(10)
  expect(next).toHaveFocus()
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('falls back to the panel if a background read disables the focused action', async () => {
  mount()
  await open()
  enter(monthlyField(), '75')
  dialog().getByRole('button', { name: 'Сохранить план' }).focus()
  reads.mockRejectedValueOnce(new TypeError('offline'))
  await act(async () => { await client.invalidateQueries({ queryKey: sessionKey() }) })
  await dialog().findByText(/Не удалось сверить данные/)
  expect(screen.getByRole('dialog')).toHaveFocus()
  expect(monthlyField()).toHaveValue('75')
  tabBoundary(dialog().getByRole('button', { name: 'Закрыть' }))
})
