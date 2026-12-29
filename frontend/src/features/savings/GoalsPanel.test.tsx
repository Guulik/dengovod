import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { queryKeys } from '../../api/hooks'
import type { SavingsState } from '../../api/savings'
import { currentSession, installSessionIsolation } from '../../api/session'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { deferred, occurrenceFixture, userA, userB } from '../../test/fixtures'
import { GoalsPanel } from './GoalsPanel'

vi.mock('./Progress', () => ({ Progress: () => <input aria-label="Ориентир" /> }))

const money = (amount: number) => ({ amount, currency: 'RUB' as const })
const rent = { id: userA.id, name: 'Аренда', balance: money(0), forecast: money(0), archived_at: null }
const trip = { ...rent, id: userB.id, name: 'Отпуск' }
const asOf = '2026-11-15T10:00:00Z'
const initial: SavingsState = {
  version: 'v1', revision: '17', status: 'AVAILABLE', as_of: asOf, needs_balance_review: false,
  financial_date: '2026-11-15', horizon_date: '2026-11-30', plans: [], goals: [rent, trip],
  free: money(1000000), total: money(1000000), in_goals: money(0),
}

let client: QueryClient
let stop: () => void
let state: SavingsState
const post = vi.fn<(url: string, body: string) => Promise<Response>>()
const key = () => queryKeys.savings(currentSession().sessionId)
function show(changes: Partial<SavingsState> = {}) {
  state = { ...initial, ...changes }
  client.setQueryData(key(), state)
  render(<QueryClientProvider client={client}><GoalsPanel financialDate={state.financial_date} /></QueryClientProvider>)
}
function receipt(body: string, created: string | null = null) {
  return Response.json({ version: state.version, command_id: JSON.parse(body).command_id, created_goal_id: created, executed_at: asOf })
}

beforeEach(() => {
  useAuthStore.getState().setAuth('A', userA)
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  stop = installSessionIsolation(client)
  post.mockReset().mockImplementation(async (_, body) => receipt(body))
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url.startsWith('/api/v1/calendar?')) return Response.json({ version: '18', days: [], summary: null })
    if (url === '/api/v1/savings/state') return Response.json(state)
    if (url === '/api/v1/savings/preview') return Response.json({ forecast: money(-1000), plans: state.plans })
    if (options.method === 'POST') return post(url, String(options.body))
    throw new Error('Unexpected read: ' + url)
  }))
})
afterEach(() => {
  cleanup()
  stop()
  client.clear()
  useAuthStore.getState().logout()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const dialog = () => within(screen.getByRole('dialog'))
const click = (name: string | RegExp) => fireEvent.click(dialog().getByRole('button', { name }))
const open = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
const card = () => within(screen.getByRole('article', { name: rent.name }))
const change = (input: HTMLElement, value: string) => fireEvent.change(input, { target: { value } })

it('creates an independent goal in row two, keeps row one and repeats the exact reviewed distribution after a lost response', async () => {
  show({ goals: [rent] })
  post.mockImplementationOnce(async (_, body) => {
    state = { ...state, version: 'v2', goals: [rent, trip] }
    return receipt(body, trip.id)
  }).mockRejectedValueOnce(new TypeError('lost'))
  open('Распределить деньги')
  change(dialog().getByRole('combobox'), rent.id)
  change(dialog().getByRole('textbox'), '6000,01')
  click('Ещё цель')
  click(/Создать цель.*строка 2/)
  change(dialog().getByRole('textbox'), '  Отпуск  ')
  click('Создать цель')
  expect(await dialog().findByRole('combobox', { name: 'Цель 2' })).toHaveValue(trip.id)
  expect(JSON.parse(post.mock.calls[0][1])).toEqual({ command_id: expect.any(String), expected_version: 'v1', name: trip.name })
  expect(dialog().getByRole('textbox', { name: /Аренда/ })).toHaveValue('6000,01')
  change(dialog().getByRole('textbox', { name: /Отпуск/ }), '3999,99')
  click('Проверить')
  click(/^Распределить 10/)
  await dialog().findByText(/Результат пока неизвестен/)
  expect(dialog().getByRole('button', { name: 'Проверить' })).toBeDisabled()
  state = { ...state, free: money(0), in_goals: money(1000000), version: 'v3' }
  act(() => { client.setQueryData(key(), state) })
  click('Повторить действие')
  await screen.findByText(/Действие принято/)
  expect(post).toHaveBeenCalledTimes(3)
  expect(post.mock.calls[2]).toEqual(post.mock.calls[1])
  expect(post.mock.calls[1][0]).toBe('/api/v1/savings/allocate')
  expect(JSON.parse(post.mock.calls[1][1])).toEqual({
    expected_version: 'v2', command_id: expect.any(String),
    lines: [{ goal_id: rent.id, amount: 600001 }, { goal_id: trip.id, amount: 399999 }],
  })
  expect(screen.getByRole('button', { name: 'Распределить деньги' })).toBeDisabled()
})

it('never replays an abandoned command and requires a successful read before allowing a new one', async () => {
  show()
  post.mockRejectedValueOnce(new TypeError('lost'))
  open('Распределить деньги')
  change(dialog().getByRole('combobox'), rent.id)
  change(dialog().getByRole('textbox'), '30')
  click('Проверить')
  click(/^Распределить 30/)
  await dialog().findByText(/Результат пока неизвестен/)
  click('Закрыть')
  vi.mocked(fetch).mockRejectedValueOnce(new TypeError('failed read'))
  click('Закрыть без сохранения')
  await screen.findByText(/Не удалось получить остатки по целям/)
  const checked = screen.getByRole('button', { name: 'Суммы проверены' })
  const allocate = screen.getByRole('button', { name: 'Распределить деньги' })
  expect(checked).toBeDisabled()
  expect(allocate).toBeDisabled()
  state = { ...state, version: 'v2', free: money(997000), in_goals: money(3000), goals: [{ ...rent, balance: money(3000) }] }
  open('Повторить чтение')
  await waitFor(() => expect(checked).toBeEnabled())
  expect(screen.getByText('Свободно сейчас').parentElement).toHaveTextContent('9 970 ₽')
  expect(allocate).toBeDisabled()
  fireEvent.click(checked)
  expect(allocate).toBeEnabled()
  fireEvent.click(allocate)
  expect(dialog().getByRole('textbox')).toHaveValue('')
  expect(post).toHaveBeenCalledOnce()
})

it('keeps an archived name reserved, allowing explicit restoration without creating a duplicate', async () => {
  show({ goals: [rent, { ...trip, archived_at: asOf }] })
  open('Создать цель')
  const name = dialog().getByRole('textbox')
  change(name, 'я'.repeat(81))
  expect(dialog().getByText(/не больше 80/)).toBeInTheDocument()
  change(name, '  аРЕНДа  ')
  expect(dialog().getByText(/Название занято/)).toBeInTheDocument()
  change(name, 'отпуск')
  expect(dialog().getByRole('button', { name: 'Создать цель' })).toBeDisabled()
  expect(post).not.toHaveBeenCalled()
  click('Восстановить цель')
  await screen.findByText(/Действие принято/)
  expect(post.mock.calls[0][0]).toBe('/api/v1/savings/restore')
  expect(JSON.parse(post.mock.calls[0][1]).goal_id).toBe(trip.id)
})

it('allows moving to a different goal from a negative balance, with an explicit check after refetch', async () => {
  show({ free: null, total: null, status: 'ANCHOR_REQUIRED', in_goals: money(-1), goals: [{ ...rent, balance: money(-1) }, trip] })
  expect(card().getByRole('button', { name: 'Вернуть' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Распределить деньги' })).toBeDisabled()
  fireEvent.click(card().getByRole('button', { name: 'Переместить' }))
  change(dialog().getByRole('combobox'), trip.id)
  change(dialog().getByRole('textbox'), '10,02')
  expect(screen.getByRole('dialog')).toHaveTextContent(/минус −10,03/)
  state = { ...state, version: 'v2' }
  act(() => { client.setQueryData(key(), state) })
  await dialog().findByText(/Данные изменились/)
  expect(dialog().getByRole('button', { name: /^Переместить/ })).toBeDisabled()
  expect(dialog().getByRole('textbox')).toHaveValue('10,02')
  click('Продолжить с новыми данными')
  click(/^Переместить/)
  await screen.findByText(/Действие принято/)
  expect(JSON.parse(post.mock.calls[0][1])).toEqual({
    command_id: expect.any(String), expected_version: 'v2', from_goal_id: rent.id, to_goal_id: trip.id, amount: 1002,
  })
})

it('restores keyboard focus inside the allocation editor on both ways back from discard', () => {
  show()
  open('Распределить деньги')
  const input = dialog().getByRole('textbox')
  input.focus()
  change(input, '90,25')
  fireEvent.keyDown(input, { key: 'Escape' })
  expect(dialog().getByRole('button', { name: 'Продолжить ввод' })).toHaveFocus()
  click('Продолжить ввод')
  expect(input).toHaveFocus()
  expect(input).toHaveValue('90,25')
  fireEvent.keyDown(input, { key: 'Escape' })
  fireEvent.keyDown(dialog().getByRole('button', { name: 'Продолжить ввод' }), { key: 'Escape' })
  expect(input).toHaveFocus()
})

it('caps a return at the goal balance, keeps input on Escape and requires an explicit discard', () => {
  show({ goals: [{ ...rent, balance: money(1) }], in_goals: money(1), total: money(1000001) })
  open('Вернуть')
  const input = dialog().getByRole('textbox')
  change(input, '0,02')
  expect(dialog().getByRole('button', { name: /Вернуть в свободные/ })).toBeDisabled()
  change(input, '0,01')
  fireEvent.keyDown(input, { key: 'Escape' })
  click('Продолжить ввод')
  expect(input).toHaveValue('0,01')
  click('Закрыть')
  click('Закрыть без сохранения')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(post).not.toHaveBeenCalled()
})

it('does not lose an open progress editor when a background read fails, and blocks new writes', async () => {
  show()
  const target = card().getByLabelText('Ориентир')
  change(target, '25000')
  vi.mocked(fetch).mockRejectedValueOnce(new TypeError('failed read'))
  await act(async () => { await client.invalidateQueries({ queryKey: key() }) })
  await screen.findByText(/Не удалось получить остатки по целям/)
  expect(target).toBeVisible()
  expect(target).toHaveValue('25000')
  expect(target).toBeDisabled()
  expect(card().getByRole('button', { name: 'Переименовать' })).toBeDisabled()
  open('Повторить чтение')
  await waitFor(() => expect(target).toBeEnabled())
  expect(target).toHaveValue('25000')
})

it('retains a confirmation retry when the plan disappears from both the goal and calendar', async () => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date(asOf))
  const plan = {
    operation_id: occurrenceFixture.operation_id, goal_id: rent.id, scheduled_date: initial.financial_date,
    amount: money(1000), category_id: null, necessity: 'REQUIRED' as const, comment: 'Билеты',
  }
  const item = { ...occurrenceFixture, ...plan, planned_goal_id: rent.id, kind: 'EXPENSE' }
  const calendar = queryKeys.calendar(currentSession().sessionId, plan.scheduled_date, plan.scheduled_date)
  client.setQueryData(calendar, { days: [{ date: plan.scheduled_date, events: [item] }] })
  show({ plans: [plan] })
  post.mockRejectedValueOnce(new TypeError('lost')).mockResolvedValueOnce(Response.json({
    operation_id: plan.operation_id, version: '18', plan_restored: false,
  }))
  fireEvent.click(card().getByRole('button', { name: 'Потратить' }))
  click(/Билеты/)
  click('Подтвердить факт')
  const retry = await dialog().findByRole('button', { name: 'Повторить подтверждение' })
  state = { ...state, plans: [], revision: '18', version: 'v2' }
  await act(async () => {
    client.setQueryData(key(), state)
    client.setQueryData(calendar, { days: [] })
  })
  await waitFor(() => expect(card().queryByRole('button', { name: /Какие платежи учтены/ })).toBeNull())
  expect(retry).toBeVisible()
  fireEvent.click(retry)
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(post.mock.calls[1]).toEqual(post.mock.calls[0])
  expect(post.mock.calls[0][0]).toBe('/api/v1/operations/confirm')
})

it('includes overdue required and distant optional blockers and edits exactly the chosen operation', async () => {
  const plan = {
    operation_id: occurrenceFixture.operation_id, goal_id: rent.id, scheduled_date: '2026-11-13',
    amount: money(1000), category_id: null, necessity: 'REQUIRED' as const, comment: 'Билеты',
  }
  const optional = { ...plan, comment: '', operation_id: 'another', scheduled_date: '2031-01-01', necessity: 'OPTIONAL' as const }
  const item = { ...occurrenceFixture, ...plan, planned_goal_id: rent.id, kind: 'EXPENSE' }
  client.setQueryData(queryKeys.calendar(currentSession().sessionId, plan.scheduled_date, plan.scheduled_date), {
    days: [{ date: plan.scheduled_date, events: [{ ...item, operation_id: 'wrong' }, item] }],
  })
  show({ plans: [plan, optional] })
  fireEvent.click(card().getByRole('button', { name: /Какие платежи учтены/ }))
  expect(dialog().queryByText('Расход без описания')).toBeNull()
  click('Закрыть')
  fireEvent.click(card().getByRole('button', { name: 'Архивировать' }))
  expect(dialog().queryByRole('button', { name: 'Архивировать' })).toBeNull()
  expect(dialog().getByRole('button', { name: /Расход без описания.*Необязательный/ })).toBeInTheDocument()
  click(/Билеты.*Обязательный.*Просрочено/)
  click(/^Изменить операцию/)
  expect(useUIStore.getState().editingOperation).toEqual(item)
  expect(post).not.toHaveBeenCalled()
})

it('clears an in-flight form at account change and ignores its late receipt', async () => {
  const response = deferred<Response>()
  post.mockReturnValueOnce(response.promise)
  show()
  open('Создать цель')
  change(dialog().getByRole('textbox'), 'Секрет')
  click('Создать цель')
  await waitFor(() => expect(post).toHaveBeenCalledOnce())
  state = { ...initial, goals: [] }
  act(() => useAuthStore.getState().setAuth('B', userB))
  await act(async () => response.resolve(receipt(post.mock.calls[0][1], trip.id)))
  await screen.findByText('Свободно сейчас')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByText(/Действие принято/)).toBeNull()
  expect(screen.queryByRole('article')).toBeNull()
})

function openPlanForPayment() {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date(asOf))
  const plan = {
    operation_id: occurrenceFixture.operation_id, goal_id: rent.id, scheduled_date: initial.financial_date,
    amount: money(1000), category_id: null, necessity: 'REQUIRED' as const, comment: 'Билеты',
  }
  const item = { ...occurrenceFixture, ...plan, planned_goal_id: rent.id, kind: 'EXPENSE' }
  client.setQueryData(queryKeys.calendar(currentSession().sessionId, plan.scheduled_date, plan.scheduled_date),
    { days: [{ date: plan.scheduled_date, events: [item] }] })
  show({ plans: [plan] })
  fireEvent.click(card().getByRole('button', { name: 'Потратить' }))
  click(/Билеты/)
}

it('discards an unsent payment from the goal without requiring a balance check', () => {
  openPlanForPayment()
  expect(dialog().getByRole('button', { name: 'Подтвердить факт' })).toBeEnabled()
  click('Закрыть')
  click('Закрыть без сохранения')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Суммы проверены' })).toBeNull()
  expect(card().getByRole('button', { name: 'Потратить' })).toBeEnabled()
  expect(post).not.toHaveBeenCalled()
})

it.each(['card', 'dialog'])('requires verification after abandoning a lost goal payment via %s', async exit => {
  openPlanForPayment()
  const response = deferred<Response>()
  post.mockReturnValueOnce(response.promise)
  click('Подтвердить факт')
  await waitFor(() => expect(dialog().queryByRole('button', { name: 'Закрыть' })).toBeNull())
  await act(async () => response.reject(new TypeError('Lost receipt')))
  await dialog().findByRole('button', { name: 'Повторить подтверждение' })
  if (exit === 'card') {
    click('Закрыть форму')
    click('Отказаться от ввода')
  } else {
    click('Закрыть')
    click('Закрыть без сохранения')
  }
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(card().getByRole('button', { name: 'Потратить' })).toBeDisabled()
  const checked = screen.getByRole('button', { name: 'Суммы проверены' })
  await waitFor(() => expect(checked).toBeEnabled())
  fireEvent.click(checked)
  expect(card().getByRole('button', { name: 'Потратить' })).toBeEnabled()
  expect(post).toHaveBeenCalledTimes(1)
})

it('shows a period through its last day in the goal, including archive blockers and payment', async () => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date(asOf))
  const plan = {
    operation_id: occurrenceFixture.operation_id, goal_id: rent.id,
    scheduled_date: '2026-11-13', date_to: initial.financial_date,
    amount: money(180000), amount_min: money(130000), comment: 'Warcraft',
    category_id: null, necessity: 'REQUIRED' as const,
  }
  const item = { ...occurrenceFixture, ...plan, planned_goal_id: rent.id, kind: 'EXPENSE' }
  const calendar = queryKeys.calendar(currentSession().sessionId, plan.scheduled_date, plan.scheduled_date)
  client.setQueryData(calendar, { days: [{ date: plan.scheduled_date, events: [item] }] })
  show({ plans: [plan] })
  expect(card().getByRole('button', { name: /Какие платежи учтены/ })).not.toHaveTextContent('Просрочено')
  fireEvent.click(card().getByRole('button', { name: 'Архивировать' }))
  const blocker = dialog().getByRole('button', { name: /Warcraft/ })
  expect(blocker).toHaveTextContent('1 300–1 800 ₽')
  expect(blocker).toHaveTextContent('13 ноября 2026 – 15 ноября 2026')
  expect(blocker).not.toHaveTextContent('Просрочено')
  click('Закрыть')
  fireEvent.click(card().getByRole('button', { name: 'Потратить' }))
  click(/Warcraft/)
  const price = dialog().getByLabelText(/Фактическая сумма/)
  expect(price).toHaveFocus()
  change(price, '1500')
  click('Подтвердить факт')
  await waitFor(() => expect(post).toHaveBeenCalledOnce())
  expect(JSON.parse(post.mock.calls[0][1])).toMatchObject({
    operation_id: plan.operation_id, fact: { goal_id: rent.id, amount: money(150000), counts_toward_day_budget: false },
  })
})
