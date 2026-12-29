import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryKeys } from '../../api/hooks'
import { savingsStateSchema, type SavingsState } from '../../api/savings'
import type { Occurrence } from '../../api/schemas'
import { currentSession, installSessionIsolation } from '../../api/session'
import { isUpdateBlocked } from '../../pwa/updateGuard'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { deferred, occurrenceFixture, receipt, userA, userB } from '../../test/fixtures'
import { OccurrenceCard } from '../calendar/OccurrenceCard'
import { EventModal } from './EventModal'

const money = (amount: number) => ({ amount, currency: 'RUB' as const })
const date = '2026-07-10'
const archived = '2026-07-09T12:00:00Z'
const vacation = { id: userA.id, name: 'Отпуск', balance: money(3000000), forecast: money(2000000), archived_at: null }
const reserve = { id: userB.id, name: 'Резерв', balance: money(500000), forecast: money(500000), archived_at: null }
const expense: Occurrence = {
  ...occurrenceFixture, kind: 'EXPENSE', comment: 'Билеты', scheduled_date: date,
  planned_goal_id: vacation.id, amount: money(1000000),
}
const paid: Occurrence = {
  ...expense, status: 'CONFIRMED', funded_goal_id: reserve.id, effective_at: '2026-07-09T08:00:00Z',
}
const previous = {
  operation_id: 'old', goal_id: vacation.id, comment: 'Отель', scheduled_date: '2026-07-09',
  necessity: 'REQUIRED' as const, amount: money(300000), category_id: null,
}
const snapshot: SavingsState = {
  as_of: '2026-07-10T09:00:00Z', financial_date: date, revision: '17', version: 'state:17',
  free: money(10000000), in_goals: money(3500000), total: money(13500000),
  horizon_date: '2026-07-31', needs_balance_review: false, status: 'AVAILABLE',
  goals: [vacation, reserve], plans: [previous],
}
const archivedState: SavingsState = {
  ...snapshot, goals: snapshot.goals.map(goal => ({ ...goal, balance: money(0), forecast: null, archived_at: archived })),
  plans: [], in_goals: money(0), total: snapshot.free,
}

let client: QueryClient
let stop: () => void
let state: SavingsState
let commands: { path: string; body: string }[]
let previews: unknown[]
let post: () => Promise<Response>
let preview: () => Promise<Response>

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date(snapshot.as_of))
  useAuthStore.getState().setAuth('A', userA)
  useUIStore.getState().setSelectedDate(date)
  client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  stop = installSessionIsolation(client)
  state = snapshot
  commands = []
  previews = []
  post = async () => Response.json(receipt)
  preview = async () => Response.json({ forecast: money(-100000), plans: [previous] })
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url.endsWith('/savings/state')) return Response.json(state)
    if (url.endsWith('/categories')) return Response.json({ categories: [] })
    if (url.endsWith('/savings/preview')) {
      previews.push(JSON.parse(options.body as string))
      return preview()
    }
    if (!url.includes('/operations/')) throw Error('Unexpected URL ' + url)
    commands.push({ path: url, body: options.body as string })
    return post()
  }))
})

afterEach(() => {
  stop()
  client.clear()
  useAuthStore.getState().logout()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function show(item?: Occurrence) {
  client.setQueryData(queryKeys.savings(currentSession().sessionId), state)
  client.setQueryData(queryKeys.categories(currentSession().sessionId), { categories: [] })
  if (!item && !useUIStore.getState().eventOpen) useUIStore.getState().openEvent()
  return render(<QueryClientProvider client={client}>
    {item && <OccurrenceCard occurrence={item} anchor="2026-07-10T07:00:00Z" />}
    <EventModal />
  </QueryClientProvider>)
}
const button = (name: string | RegExp) => screen.getByRole('button', { name })
const input = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
const command = async (action: string) => {
  await waitFor(() => expect(commands).toHaveLength(1))
  expect(commands[0].path).toBe('/api/v1/operations/' + action)
  const data = JSON.parse(commands[0].body)
  expect(data).toMatchObject({ funding_aware: true, command_id: expect.any(String) })
  return data
}

describe('goal sources in the calendar', () => {
  it('keeps null totals and signed balances, rejects a lossy or incomplete snapshot', () => {
    const noAnchor = { ...snapshot, status: 'ANCHOR_REQUIRED', free: null, total: null, in_goals: money(-100) }
    expect(savingsStateSchema.parse(noAnchor)).toEqual(noAnchor)
    expect(savingsStateSchema.safeParse({ ...snapshot, revision: 17 }).success).toBe(false)
    expect(savingsStateSchema.safeParse({ ...snapshot, goals: [{ ...vacation, balance: money(1.5) }] }).success).toBe(false)
    expect(savingsStateSchema.safeParse({ ...snapshot, plans: [{ ...previous, goal_id: null }] }).success).toBe(false)
  })

  it('previews an explicit goal to the selected date, lists overdue items and saves despite a deficit', async () => {
    show()
    expect(screen.getByLabelText('Источник')).toHaveValue('')
    input('Сумма, ₽', '28000')
    input('Комментарий', 'Билеты')
    input('Источник', vacation.id)
    expect(await screen.findByText(/К дате платежа не хватает/)).toHaveTextContent('1 000 ₽')
    expect(previews).toEqual([{ goal_id: vacation.id, amount: 2800000, scheduled_date: date, expected_version: 'state:17', necessity: 'REQUIRED' }])
    fireEvent.click(screen.getByText('Какие платежи учтены'))
    expect(screen.getByText(/Отель/)).toHaveTextContent('Отель · 9 июля 2026 · 3 000 ₽ · Просрочено')
    expect(screen.getByText(/Билеты ·/)).toHaveTextContent('Билеты · 10 июля 2026 · 28 000 ₽')
    expect(screen.getByText('минус')).toBeInTheDocument()
    expect(commands).toHaveLength(0)
    fireEvent.click(button('Сохранить'))
    const body = await command('create')
    expect(body.plan.goal_id).toBe(vacation.id)
    expect(body.fact).toBeUndefined()
    expect(body.operation_id).toBeUndefined()
  })

  it('replaces only the original key, retaining the goal on movement, and never warns on OPTIONAL', async () => {
    useUIStore.getState().openEvent(expense)
    show()
    expect(screen.getByLabelText('Источник')).toHaveValue(vacation.id)
    input('Важность', 'OPTIONAL')
    input('Дата операции', '9999-12-31')
    await screen.findByText(/Прогноз на 31 декабря 9999/)
    expect(screen.queryByText(/не хватает/)).not.toBeInTheDocument()
    expect(screen.getByText(/только после оплаты/)).toBeVisible()
    expect(previews.at(-1)).toMatchObject({ operation_id: expense.operation_id, scheduled_date: '9999-12-31', necessity: 'OPTIONAL' })
    fireEvent.click(button('Сохранить'))
    expect(await command('edit')).toMatchObject({ operation_id: expense.operation_id, expected_version: '17', plan: { goal_id: vacation.id, date: '9999-12-31', necessity: 'OPTIONAL' } })
  })

  it('does not display stale forecasts while the next amount is loading or invalid', async () => {
    const pending = deferred<Response>()
    show()
    input('Сумма, ₽', '1')
    input('Источник', vacation.id)
    await screen.findByText(/К дате платежа не хватает/)
    preview = () => pending.promise
    input('Сумма, ₽', '2')
    expect(screen.queryByText(/К дате платежа не хватает/)).not.toBeInTheDocument()
    expect(button('Сохранить')).toBeDisabled()
    input('Сумма, ₽', '2,000')
    await act(async () => pending.resolve(Response.json({ forecast: money(-1), plans: [] })))
    expect(screen.queryByText(/Прогноз на/)).not.toBeInTheDocument()
    expect(commands).toHaveLength(0)
  })

  it('requires an explicit replacement when the goal disappears and retains edits', async () => {
    useUIStore.getState().openEvent(expense)
    show()
    input('Комментарий', 'Изменение источника')
    await act(async () => client.setQueryData(queryKeys.savings(currentSession().sessionId), archivedState))
    expect(await screen.findByText(/Цель недоступна/)).toBeInTheDocument()
    expect(screen.getByLabelText('Источник')).toHaveValue(vacation.id)
    expect(button('Сохранить')).toBeDisabled()
    input('Источник', '')
    fireEvent.click(button('Сохранить'))
    expect(await command('edit')).toMatchObject({ plan: { goal_id: null, comment: 'Изменение источника' } })
  })

  it('starts a purchase from a named goal today and protects the draft on Escape', async () => {
    useUIStore.getState().setSelectedDate('9999-12-31')
    useUIStore.getState().openEvent(null, reserve.id)
    show()
    expect(screen.getByLabelText('Состояние')).toHaveValue('CONFIRMED')
    expect(screen.getByLabelText('Дата операции')).toHaveValue(date)
    expect(screen.getByLabelText('Источник')).toHaveValue(reserve.id)
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    input('Сумма, ₽', '6000')
    expect(screen.getByText('минус').parentElement).toHaveTextContent('1 000 ₽')
    fireEvent.keyDown(button('Сохранить'), { key: 'Escape' })
    expect(button('Продолжить ввод')).toHaveFocus()
    expect(isUpdateBlocked(client)).toBe(true)
    fireEvent.click(button('Продолжить ввод'))
    expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('6000')
    fireEvent.click(button('Сохранить'))
    expect(await command('create')).toMatchObject({
      plan: { goal_id: reserve.id },
      fact: { goal_id: reserve.id, counts_toward_day_budget: false, effective_at: new Date().toISOString() },
    })
    await waitFor(() => expect(useUIStore.getState().spendingGoalId).toBeNull())
    expect(previews).toHaveLength(0)
  })

  it('clears a day budget check when switching to a goal and sends explicit nulls for income', async () => {
    show()
    input('Сумма, ₽', '100')
    input('Состояние', 'CONFIRMED')
    fireEvent.click(screen.getByRole('checkbox'))
    input('Источник', reserve.id)
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    input('Источник', '')
    expect(screen.getByRole('checkbox')).not.toBeChecked()
    input('Источник', vacation.id)
    fireEvent.click(screen.getByLabelText('Доход'))
    expect(screen.queryByLabelText('Источник')).not.toBeInTheDocument()
    fireEvent.click(button('Сохранить'))
    expect(await command('create')).toMatchObject({ plan: { kind: 'INCOME', goal_id: null }, fact: { goal_id: null, counts_toward_day_budget: false } })
  })

  it('shows an overdue OPTIONAL payment with separate signed balance and projection', async () => {
    show({ ...expense, necessity: 'OPTIONAL', scheduled_date: '2026-07-09' })
    expect(screen.getByText('Просрочено')).toBeVisible()
    expect(screen.getByText(/План · Необязательный расход/)).toBeVisible()
    expect(screen.getByText(/Сейчас/)).toHaveTextContent('30 000 ₽')
    expect(await screen.findByText(/Прогноз на 9 июля/)).toHaveTextContent('−1 000 ₽')
    expect(screen.queryByText(/не хватает/)).not.toBeInTheDocument()
    expect(screen.getByText(/Из цели «Отпуск»/)).toBeVisible()
    fireEvent.click(button(/^Отменить план Билеты/))
    expect(await command('cancel')).toMatchObject({ expected_version: '17', operation_id: expense.operation_id })
  })

  it.each([vacation.id, reserve.id, ''])('pays one plan from the selected source %s with a fresh day-budget choice', async source => {
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    show(expense)
    fireEvent.click(button(/^Подтвердить исполнение/))
    expect(screen.getByLabelText('Откуда оплатить')).toHaveValue(vacation.id)
    input('Откуда оплатить', '')
    fireEvent.click(screen.getByRole('checkbox'))
    expect(screen.getByText(/^Свободно /)).toHaveTextContent('100 000 ₽ → 90 000 ₽')
    expect(screen.getByText(/^Всего денег/)).toHaveTextContent('135 000 ₽ → 125 000 ₽')
    if (source) {
      input('Откуда оплатить', source)
      expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    }
    if (source === reserve.id) expect(screen.getByText(/^В цели «Резерв»/)).toHaveTextContent('−5 000 ₽')
    fireEvent.click(button('Подтвердить факт'))
    const body = await command('confirm')
    expect(body).toMatchObject({ expected_version: '17', operation_id: expense.operation_id, fact: { goal_id: source || null, counts_toward_day_budget: !source } })
    expect(body.plan).toBeUndefined()
    await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.session(currentSession().sessionId) }))
  })
})

describe('corrections and explicit consent', () => {
  it.each([
    { action: 'unconfirm', opener: /^Снять подтверждение/, submit: 'Восстановить обе цели и снять подтверждение', item: paid, ids: [reserve.id, vacation.id] },
    { action: 'unconfirm', opener: /^Снять подтверждение/, submit: 'Восстановить цель и снять подтверждение', item: { ...paid, planned_goal_id: reserve.id }, ids: [reserve.id] },
    { action: 'unconfirm', opener: /^Снять подтверждение/, submit: 'Восстановить цель и снять подтверждение', item: { ...paid, plan_available: false, series_deleted: true }, ids: [reserve.id] },
    { action: 'unconfirm', opener: /^Снять подтверждение/, submit: 'Восстановить цель и снять подтверждение', item: { ...paid, funded_goal_id: null }, ids: [vacation.id] },
    { action: 'delete', opener: /^Удалить операцию/, submit: 'Восстановить «Резерв» и удалить операцию', item: paid, ids: [reserve.id] },
    { action: 'delete', opener: /^Удалить операцию/, submit: 'Удалить', item: { ...paid, funded_goal_id: null }, ids: [] },
    { action: 'restore', opener: /^Восстановить план/, submit: 'Восстановить цель и план', item: { ...expense, status: 'CANCELLED' as const }, ids: [vacation.id] },
  ])('discloses effects and retries $action for $ids without adding or substituting goals', async ({ action, opener, submit, item, ids }) => {
    state = archivedState
    post = async () => { throw new TypeError('Lost') }
    show(item)
    expect(screen.queryByLabelText('Откуда оплатить')).not.toBeInTheDocument()
    const open = button(opener)
    open.focus()
    fireEvent.click(open)
    expect(screen.getByRole('dialog')).toHaveTextContent('Билеты · Расход 10 000 ₽')
    expect(button('Отмена')).toHaveFocus()
    fireEvent.click(button('Отмена'))
    expect(commands).toHaveLength(0)
    expect(open).toHaveFocus()
    fireEvent.click(open)
    const dialog = screen.getByRole('dialog')
    if (item.funded_goal_id) {
      expect(dialog).toHaveTextContent('В «Резерв» вернутся 10 000 ₽')
      expect(dialog).toHaveTextContent('0 ₽ → 10 000 ₽')
      expect(dialog).not.toHaveTextContent('только если была после сверки')
    }
    if (action === 'delete') {
      expect(dialog).toHaveTextContent('«Отпуск» останется в архиве')
      expect(dialog).toHaveTextContent('без возврата плана')
    } else if (!item.plan_available) {
      expect(dialog).toHaveTextContent('Исходного плана нет')
      expect(dialog).not.toHaveTextContent('Отпуск')
    } else if (item.planned_goal_id === vacation.id) {
      expect(dialog).toHaveTextContent('Цель «Отпуск» снова станет активной')
      expect(dialog).toHaveTextContent('Прогноз на 10 июля 2026 · минус −10 000 ₽')
    } else {
      expect(within(dialog).getAllByText(/снова станет активной/)).toHaveLength(1)
    }
    fireEvent.click(within(dialog).getByRole('button', { name: submit }))
    const payload = await command(action)
    expect(payload.restore_archived_goal_ids ?? []).toEqual(ids)
    expect(payload).toMatchObject({ operation_id: item.operation_id, expected_version: '17' })
    const repeat = await screen.findByRole('button', { name: action === 'delete' ? 'Повторить удаление' : 'Повторить действие' })
    state = snapshot
    await act(async () => client.setQueryData(queryKeys.savings(currentSession().sessionId), state))
    post = async () => Response.json({ ...receipt, plan_restored: true })
    fireEvent.click(repeat)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(commands).toHaveLength(2)
    expect(commands[1]).toEqual(commands[0])
    expect(useUIStore.getState().notice).toContain('Исходная команда принята')
    expect(useUIStore.getState().notice).not.toContain('План восстановлен')
  })

  it('returns to the actual source only, showing the unaffected plan goal and signed balance', () => {
    state = { ...snapshot, goals: [vacation, { ...reserve, balance: money(-10000) }] }
    show(paid)
    expect(screen.getByText(/Из цели «Резерв»/)).toBeVisible()
    fireEvent.click(button(/^Удалить операцию/))
    const dialog = screen.getByRole('dialog')
    expect(dialog).toHaveTextContent('Источник оплаты · Резерв')
    expect(dialog).toHaveTextContent('9 июля 2026')
    expect(dialog).toHaveTextContent('−100 ₽ → 9 900 ₽')
    expect(dialog).toHaveTextContent('«Отпуск» не изменится')
    expect(dialog).toHaveTextContent('Свободные деньги, сверка и бюджет дня сохранятся')
  })

  it('requires another review after a stale archive consent and keeps the old request blocked', async () => {
    state = archivedState
    post = async () => {
      state = { ...snapshot, revision: '18' }
      return Response.json({ error: { code: 'STALE_VERSION', message: 'Stale' } }, { status: 409 })
    }
    const view = show(paid)
    fireEvent.click(button(/^Снять подтверждение/))
    const confirm = button('Восстановить обе цели и снять подтверждение')
    fireEvent.click(confirm)
    expect(await screen.findByRole('alert')).toHaveTextContent('Данные изменились')
    expect(confirm).toBeDisabled()
    fireEvent.click(button('Отмена'))
    view.rerender(<QueryClientProvider client={client}><OccurrenceCard occurrence={{ ...paid, version: '18' }} /><EventModal /></QueryClientProvider>)
    fireEvent.click(button(/^Снять подтверждение/))
    expect(screen.getByRole('dialog')).not.toHaveTextContent('снова станет активной')
    expect(commands).toHaveLength(1)
    post = async () => Response.json(receipt)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Снять подтверждение' }))
    await waitFor(() => expect(commands).toHaveLength(2))
    const next = JSON.parse(commands[1].body)
    expect(next).not.toHaveProperty('restore_archived_goal_ids')
    expect(next.command_id).not.toBe(JSON.parse(commands[0].body).command_id)
    expect(next.expected_version).toBe('18')
  })

  it('preserves the exact choice across a lost payment response and guards Escape', async () => {
    const pending = deferred<Response>()
    post = () => pending.promise
    show(expense)
    fireEvent.click(button(/^Подтвердить исполнение/))
    input('Откуда оплатить', reserve.id)
    fireEvent.keyDown(button('Подтвердить факт'), { key: 'Escape' })
    expect(button('Продолжить ввод')).toHaveFocus()
    fireEvent.click(button('Продолжить ввод'))
    fireEvent.click(button('Подтвердить факт'))
    await act(async () => pending.reject(new TypeError('Lost')))
    const repeat = await screen.findByRole('button', { name: 'Повторить подтверждение' })
    expect(screen.getByLabelText('Откуда оплатить')).toBeDisabled()
    expect(screen.getByLabelText('Откуда оплатить')).toHaveValue(reserve.id)
    post = async () => Response.json(receipt)
    fireEvent.click(repeat)
    await waitFor(() => expect(commands).toHaveLength(2))
    expect(commands[1]).toEqual(commands[0])
  })

  it('clears the selected goal and draft on profile change, ignoring late replies', async () => {
    const pending = deferred<Response>()
    post = () => pending.promise
    useUIStore.getState().openEvent(null, reserve.id)
    show()
    input('Сумма, ₽', '350')
    fireEvent.click(button('Сохранить'))
    await command('create')
    act(() => useAuthStore.getState().setAuth('B', userB))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(useUIStore.getState().spendingGoalId).toBeNull()
    await act(async () => pending.resolve(Response.json(receipt)))
    expect(useUIStore.getState().notice).toBeNull()
    expect(useUIStore.getState().selectedDate).toBeNull()
    expect(localStorage.getItem('dengovod-auth')).not.toContain(reserve.name)
  })
})

it('keeps the editor gated after discarding an unknown result until the day and balances agree', async () => {
  useUIStore.getState().openEvent(null, reserve.id)
  show()
  post = async () => { throw new TypeError('connection lost') }
  input('Сумма, ₽', '600')
  fireEvent.click(button('Сохранить'))
  const retry = await screen.findByRole('button', { name: 'Повторить сохранение' })
  fireEvent.keyDown(retry, { key: 'Escape' })
  fireEvent.click(button('Отказаться от ввода'))
  expect(screen.queryByRole('dialog')).toBeNull()
  let revision = '16'
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (options.method === 'POST') throw Error('unexpected write')
    if (url.endsWith('/savings/state')) return Response.json(state)
    if (url.endsWith('/categories')) return Response.json({ categories: [] })
    return Response.json({ version: revision, days: [{ date, day_cost: money(0), events: [{ ...paid, comment: 'Билет в музей' }] }], summary: null })
  }))
  act(() => useUIStore.getState().openEvent())
  await screen.findByText(/Не удалось сверить данные/)
  expect(screen.queryByText('Сохранить')).toBeNull()
  revision = state.revision
  fireEvent.click(button('Обновить данные'))
  expect(await screen.findByText(/Билет в музей/)).toBeVisible()
  fireEvent.click(button('Сверил, продолжить ввод'))
  expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('')
  expect(commands).toHaveLength(1)
})

it('refreshes a conflicting preview before saving and keeps the draft', async () => {
  preview = async () => Response.json({ error: { code: 'STALE_VERSION', message: 'conflict' } }, { status: 409 })
  show()
  input('Сумма, ₽', '100')
  input('Источник', vacation.id)
  await screen.findByText(/Прогноз недоступен/)
  expect(button('Сохранить')).toBeDisabled()
  state = { ...state, version: 'state:18', revision: '18' }
  preview = async () => Response.json({ forecast: money(-100), plans: [] })
  fireEvent.click(button('Обновить данные'))
  await screen.findByText(/К дате платежа не хватает/)
  await waitFor(() => expect(button('Сохранить')).toBeEnabled())
  expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('100')
  expect(previews.at(-1)).toMatchObject({ expected_version: 'state:18' })
})

it.each(['confirm', 'create'])('never subtracts the payment twice when a new snapshot precedes a lost %s response', async action => {
  const response = deferred<Response>()
  post = () => response.promise
  state = { ...snapshot, goals: [{ ...reserve, balance: money(100000) }], in_goals: money(100000), total: money(10100000) }
  if (action === 'create') {
    useUIStore.getState().openEvent(null, reserve.id)
    show()
    input('Сумма, ₽', '600')
  } else {
    show({ ...expense, planned_goal_id: reserve.id, amount: money(60000) })
    fireEvent.click(button(/^Подтвердить исполнение/))
  }
  expect(screen.getByText(/^В цели «Резерв»/)).toHaveTextContent('1 000 ₽ → 400 ₽')
  fireEvent.click(button(action === 'create' ? 'Сохранить' : 'Подтвердить факт'))
  await command(action)
  state = { ...state, version: 'state:18', revision: '18', goals: [{ ...reserve, balance: money(40000) }], in_goals: money(40000), total: money(10040000) }
  await act(async () => client.setQueryData(queryKeys.savings(currentSession().sessionId), state))
  await screen.findByRole('option', { name: /Резерв · 400/ })
  expect(screen.queryByText(/^После покупки на/)).toBeNull()
  await act(async () => response.reject(new TypeError('Lost receipt')))
  const repeat = await screen.findByRole('button', { name: action === 'create' ? 'Повторить сохранение' : 'Повторить подтверждение' })
  expect(screen.queryByText(/^В цели «Резерв»/)).toBeNull()
  post = async () => Response.json(receipt)
  fireEvent.click(repeat)
  await waitFor(() => expect(commands).toHaveLength(2))
  expect(commands[1]).toEqual(commands[0])
})

it('allows correcting a separate optional plan even when the goal forecast is below the supported limit', async () => {
  state = { ...snapshot, goals: [{ ...vacation, balance: money(-1), forecast: null }], plans: [{ ...previous, amount: money(Number.MAX_SAFE_INTEGER) }] }
  preview = async () => Response.json({ error: { code: 'CALCULATION_OVERFLOW', message: 'overflow' } }, { status: 409 })
  useUIStore.getState().openEvent({ ...expense, necessity: 'OPTIONAL' })
  show()
  await screen.findByText(/Сумма выходит за пределы расчёта/)
  expect(screen.queryByText(/Прогноз на/)).toBeNull()
  input('Комментарий', 'Другая поездка')
  expect(button('Сохранить')).toBeEnabled()
  fireEvent.click(button('Сохранить'))
  expect(await command('edit')).toMatchObject({
    operation_id: expense.operation_id, expected_version: expense.version,
    plan: { goal_id: vacation.id, comment: 'Другая поездка', necessity: 'OPTIONAL' },
  })
})

describe('variable expense confirmation', () => {
  const game = {
    ...expense, comment: 'Warcraft', scheduled_date: '2026-07-08', date_to: date,
    amount_min: money(130000), amount: money(180000),
  }
  it('keeps both preview ranges in the UI, sending just the start and maximum, and dates overdue by the end', async () => {
    const previousRange = { ...previous, amount_min: money(155000), date_to: date }
    state = savingsStateSchema.parse({ ...snapshot, plans: [previousRange] })
    expect(state.plans[0]).toEqual(previousRange)
    preview = async () => Response.json({ forecast: money(-10000), plans: [previousRange] })
    show(game)
    await screen.findByText(/К дате платежа не хватает/)
    expect(previews).toEqual([{
      expected_version: snapshot.version, operation_id: game.operation_id, goal_id: vacation.id,
      scheduled_date: game.scheduled_date, amount: game.amount.amount, necessity: 'REQUIRED',
    }])
    fireEvent.click(screen.getByText('Какие платежи учтены'))
    const [old, current] = screen.getAllByRole('listitem')
    expect(old).toHaveTextContent('Отель · 9 июля 2026 – 10 июля 2026 · 1 550–3 000 ₽')
    expect(current).toHaveTextContent('Warcraft · 8 июля 2026 – 10 июля 2026 · 1 300–1 800 ₽')
    expect(screen.queryByText(/Просрочено/)).toBeNull()
  })

  it('shows the original payment time and period on retry across Moscow midnight', async () => {
    const instant = '2026-07-10T20:59:58.123Z'
    vi.setSystemTime(new Date(instant))
    post = vi.fn().mockRejectedValueOnce(new TypeError('lost')).mockResolvedValueOnce(Response.json(receipt))
    show({ ...game, planned_goal_id: null })
    fireEvent.click(button('Подтвердить исполнение'))
    fireEvent.change(screen.getByRole('textbox', { name: /Фактическая сумма/ }), { target: { value: '1500' } })
    fireEvent.click(screen.getByRole('checkbox'))
    expect(screen.getByLabelText(/Фактические дата/)).toHaveValue('')
    fireEvent.click(button('Подтвердить факт'))
    await screen.findByRole('button', { name: 'Повторить подтверждение' })
    expect((await command('confirm')).fact).toEqual({
      amount: money(150000), effective_at: instant, goal_id: null, counts_toward_day_budget: true,
    })

    vi.setSystemTime(new Date('2026-07-10T21:00:03Z'))
    fireEvent.click(button('Закрыть форму'))
    fireEvent.click(button('Продолжить ввод'))
    expect(screen.queryByText(/Дата вне запланированного периода/)).toBeNull()
    expect(screen.getByText(/2026-07-10 23:59:58 \(Москва\)/)).toBeVisible()
    expect(screen.getByLabelText(/Фактические дата/)).toHaveValue('2026-07-10T23:59:58.000')
    fireEvent.click(button('Повторить подтверждение'))
    await waitFor(() => expect(commands).toHaveLength(2))
    expect(commands[1]).toEqual(commands[0])
  })

  it('requires a precise price, accepts an overrun and repeats the original source, amount and time', async () => {
    post = vi.fn().mockRejectedValueOnce(new TypeError('lost')).mockResolvedValueOnce(Response.json(receipt))
    show(game)
    fireEvent.click(button(/^Подтвердить исполнение/))
    const price = screen.getByRole('textbox', { name: /Фактическая сумма/ })
    const submit = button('Подтвердить факт')
    expect(price).toHaveFocus()
    for (const value of ['', '0', '-1', '0,001', '90071992547409,92']) {
      fireEvent.change(price, { target: { value } })
      expect(submit).toBeDisabled()
      expect(screen.queryByText(/После покупки/)).toBeNull()
    }
    expect(commands).toHaveLength(0)
    fireEvent.change(price, { target: { value: '1950,01' } })
    expect(screen.getByText(/Сумма вне диапазона/)).toBeVisible()
    expect(screen.getByText(/В цели «Отпуск»/)).toHaveTextContent('30 000 ₽ → 28 049,99 ₽')
    expect(screen.getByText(/Бюджет дня/)).toBeVisible()
    expect(screen.getByLabelText(/Фактические дата/)).toHaveValue('')
    fireEvent.keyDown(price, { key: 'Escape' })
    fireEvent.click(button('Продолжить ввод'))
    expect(price).toHaveFocus()
    expect(price).toHaveValue('1950,01')
    fireEvent.click(button('Подтвердить факт'))
    const retry = await screen.findByRole('button', { name: 'Повторить подтверждение' })
    const payload = await command('confirm')
    expect(payload.range_aware).toBeUndefined()
    expect(payload.fact).toEqual({
      amount: money(195001), goal_id: vacation.id, effective_at: snapshot.as_of.replace('Z', '.000Z'), counts_toward_day_budget: false,
    })
    expect(price).toBeDisabled()
    vi.setSystemTime(new Date('2026-07-11T13:30:00Z'))
    fireEvent.click(retry)
    await waitFor(() => expect(commands).toHaveLength(2))
    expect(commands[1]).toEqual(commands[0])
  })

  it.each(['1200', '1300', '1800'])('accepts %s with only a price range and allows switching to free money', async value => {
    show({ ...game, scheduled_date: date, date_to: undefined })
    fireEvent.click(button(/^Подтвердить исполнение/))
    input('Откуда оплатить', '')
    fireEvent.change(screen.getByRole('textbox', { name: /Фактическая сумма/ }), { target: { value } })
    expect(!!screen.queryByText(/Сумма вне диапазона/)).toBe(value === '1200')
    fireEvent.click(screen.getByRole('checkbox'))
    fireEvent.click(button('Подтвердить факт'))
    expect((await command('confirm')).fact).toMatchObject({
      goal_id: null, amount: money(Number(value) * 100), counts_toward_day_budget: true,
    })
  })

  it('keeps a fixed price and permits a real date before the period but never in the future', async () => {
    show({ ...game, amount_min: undefined })
    fireEvent.click(button(/^Подтвердить исполнение/))
    expect(screen.queryByRole('textbox', { name: /Фактическая сумма/ })).toBeNull()
    const time = screen.getByLabelText(/Фактические дата/)
    fireEvent.change(time, { target: { value: '2026-07-11T11:00' } })
    fireEvent.click(button('Подтвердить факт'))
    expect(screen.getByText(/не может быть в будущем/)).toBeVisible()
    expect(commands).toHaveLength(0)
    fireEvent.change(time, { target: { value: '2026-07-07T11:00' } })
    expect(screen.getByText(/Дата вне запланированного периода/)).toBeVisible()
    fireEvent.click(button('Подтвердить факт'))
    expect((await command('confirm')).fact).toEqual({
      goal_id: vacation.id, effective_at: '2026-07-07T08:00:00.000Z', counts_toward_day_budget: false,
    })
  })

  it('shows the real refund and original projection separately when restoring an archived goal', async () => {
    state = archivedState
    show({ ...game, status: 'CONFIRMED', effective_at: '2026-07-10T08:00:00Z', amount: money(155000),
      planned_amount: game.amount, funded_goal_id: vacation.id })
    fireEvent.click(button(/^Снять подтверждение/))
    const dialog = within(screen.getByRole('dialog'))
    expect(dialog.getByText(/вернутся/)).toHaveTextContent('1 550 ₽')
    expect(dialog.getByText(/Вернётся план/)).toHaveTextContent('8 июля 2026 – 10 июля 2026 · 1 300–1 800 ₽')
    expect(dialog.getByText(/Прогноз на/)).toHaveTextContent('−250 ₽')
    fireEvent.click(dialog.getByRole('button', { name: 'Восстановить цель и снять подтверждение' }))
    expect((await command('unconfirm')).restore_archived_goal_ids).toEqual([vacation.id])
  })
})

it('marks a period overdue only after the final Moscow day while keeping confirmation available', async () => {
  show({ ...expense, scheduled_date: '2026-07-08', date_to: '2026-07-09' })
  expect(screen.getByText('Просрочено')).toBeVisible()
  fireEvent.click(button(/^Подтвердить исполнение/))
  expect(screen.getByText(/Дата вне запланированного периода/)).toBeVisible()
  expect(button('Подтвердить факт')).toBeEnabled()
  fireEvent.click(button('Подтвердить факт'))
  expect((await command('confirm')).fact.amount).toBeUndefined()
})
