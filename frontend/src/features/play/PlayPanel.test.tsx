import { focusManager, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryKeys } from '../../api/hooks'
import { installSessionIsolation } from '../../api/session'
import { isUpdateBlocked } from '../../pwa/updateGuard'
import { useAuthStore } from '../../stores/authStore'
import { deferred, userA, userB } from '../../test/fixtures'
import { PlayPanel } from './PlayPanel'
import type { Challenge, PlayState } from './usePlay'

const goalId = '33333333-3333-4333-8333-333333333333'
const reserve = '44444444-4444-4444-8444-444444444444'
const money = (amount: number) => ({ currency: 'RUB', amount })
const day = '2026-07-10'
const goal = { id: goalId, name: 'Поход', balance: money(75000), archived_at: null, forecast: money(0) }
const savings = {
  version: 'finance-1', revision: '17', status: 'AVAILABLE', financial_date: day, as_of: day + 'T15:00:00Z',
  needs_balance_review: false, horizon_date: '2026-07-31', free: money(100000), in_goals: money(75000),
  total: money(175000), goals: [goal, { ...goal, id: reserve, name: 'Запас', balance: money(0) }], plans: [],
}
const target = { goal_id: goalId, sequence: '2', target_kopecks: '100000', remaining_kopecks: '25000', percent: 75, reached: false }
const progress = { version: savings.version, goals: [target] }
const settings: PlayState = {
  version: '0', financial_version: savings.version, today: day, available: { achievements: true, boss: true, challenges: true },
  enabled: true, boss_goal_id: null, challenges: [], badges: [],
}
const save: Challenge = { kind: 'save', goal_id: goalId, deadline: day, target_kopecks: '100000', status: 'active' }
const runway: Challenge = { kind: 'runway', goal_id: reserve, initial_days: 10, extra_days: 3, current_days: 12, status: 'active' }
const badges = (['quarter', 'half', 'complete', 'first', 'five'] as const).map(kind => ({
  kind, goal_id: goalId, earned_at: '2026-07-09T21:15:00Z',
}))

let client: QueryClient
let stop: () => void
let state: PlayState
let post: (body: Record<string, string>) => Promise<Response>
let readProgress: () => Response
let readSavings: () => Response
let readPlay: () => Response
let writes: string[]
let reads: string[]

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  useAuthStore.getState().setAuth('test', userA)
  stop = installSessionIsolation(client)
  state = { ...settings }
  writes = []
  reads = []
  readPlay = () => Response.json(state)
  readSavings = () => Response.json(savings)
  readProgress = () => Response.json(progress)
  post = async body => Response.json({ command_id: body.command_id, version: 'updated' })
  vi.stubGlobal('fetch', vi.fn(async (path: string, request: RequestInit) => {
    if (request.method === 'POST') {
      if (path !== '/api/v1/play') throw new Error('Unexpected write')
      writes.push(request.body as string)
      return post(JSON.parse(request.body as string))
    }
    reads.push(path)
    if (path.endsWith('/savings/state')) return readSavings()
    if (path.endsWith('/savings/progress')) return readProgress()
    if (path.endsWith('/play')) return readPlay()
    throw new Error('Unexpected read')
  }))
})

afterEach(() => {
  stop()
  client.clear()
  act(() => useAuthStore.getState().logout())
  vi.unstubAllGlobals()
  focusManager.setFocused(undefined)
})

const button = (name: string) => screen.getByRole('button', { name })
const click = (name: string) => fireEvent.click(button(name))
function mount() {
  render(<QueryClientProvider client={client}><PlayPanel /></QueryClientProvider>)
  expect(button('Игровой режим')).toHaveAttribute('aria-expanded', 'false')
  expect(reads).toEqual([])
  click('Игровой режим')
}
const choose = async (label: string, value = goalId) => fireEvent.change(await screen.findByLabelText(label), { target: { value } })
const submitted = async () => {
  await waitFor(() => expect(writes).toHaveLength(1))
  return JSON.parse(writes[0])
}
const refresh = async () => act(async () => { await client.invalidateQueries() })

describe('personal preferences', () => {
  it('reads on expansion and on tab return, enables on request and hides awards without dropping preferences', async () => {
    state = { ...settings, enabled: false, badges }
    post = async body => {
      state = { ...state, version: '1', enabled: body.action === 'enable' }
      return Response.json({ command_id: body.command_id, version: '1' })
    }
    mount()
    await screen.findByText('Включить игру')
    expect(screen.queryByText('Босс цели')).toBeNull()
    expect(screen.queryByText('Первая собранная цель')).toBeNull()
    expect(reads).toEqual(['/api/v1/play'])
    click('Включить игру')
    expect(await submitted()).toEqual({ action: 'enable', command_id: expect.any(String), expected_version: '0' })
    await screen.findByText('Первая собранная цель')
    expect(screen.getAllByText('10 июля 2026')).toHaveLength(5)
    for (const label of ['25 % цели', '50 % цели', '100 % цели', 'Пять разных целей']) expect(screen.getByText(label)).toBeVisible()
    state = { ...state, available: { ...state.available, achievements: false } }
    act(() => { focusManager.setFocused(false); focusManager.setFocused(true) })
    await waitFor(() => expect(screen.queryByText('Первая собранная цель')).toBeNull())
    expect(screen.getByText('Босс цели')).toBeVisible()
    click('Выключить игру')
    await screen.findByText('Включить игру')
    expect(JSON.parse(writes[1])).toMatchObject({ action: 'disable', expected_version: '1' })
    click('Игровой режим')
    state = { ...settings, badges }
    click('Игровой режим')
    await screen.findByText('Первая собранная цель')
    expect(writes).toHaveLength(2)
  })

  it('keeps the budget independent when no option is available', async () => {
    state = { ...settings, enabled: false, available: { achievements: false, challenges: false, boss: false } }
    mount()
    expect(await screen.findByText(/возможности сейчас недоступны/)).toBeInTheDocument()
    expect(screen.queryByText('Включить игру')).toBeNull()
    expect(reads).toEqual(['/api/v1/play'])
    expect(writes).toEqual([])
  })

  it.each([
    ['Отключить босса', 'stop_boss'],
    ['Отказаться от испытания на сумму', 'stop_save'],
    ['Отказаться от испытания на дни', 'stop_runway'],
  ])('permits %s with flags off and no disclosed results', async (name, action) => {
    state = { ...settings, available: { achievements: false, boss: false, challenges: false }, boss_goal_id: goalId,
      badges, challenges: [{ kind: 'save', goal_id: goalId }, { kind: 'runway', goal_id: reserve }] }
    mount()
    await screen.findByText(name)
    expect(screen.queryByText(/Победа|Пять разных целей|Результат пока/)).toBeNull()
    click(name)
    expect(await submitted()).toEqual({ action, expected_version: '0', command_id: expect.any(String) })
    expect(reads.every(path => path.endsWith('/play'))).toBe(true)
  })

  it('still permits opting out with the personal switch off and all server flags on', async () => {
    state = { ...settings, enabled: false, boss_goal_id: goalId, challenges: [save, runway] }
    mount()
    await screen.findByText('Отключить босса')
    expect(button('Отказаться от испытания на сумму')).toBeEnabled()
    expect(button('Отказаться от испытания на дни')).toBeEnabled()
    expect(screen.queryByText(/На старте|Накопить 1|HP/)).toBeNull()
  })

  it('never infers achievements when their history is unavailable', async () => {
    state = { ...settings, badge_error: true, badges, boss_goal_id: goalId }
    mount()
    await screen.findByText(/Историю достижений/)
    expect(screen.queryByText('100 % цели')).toBeNull()
    await screen.findByText(/HP · 250/)
  })
})

describe('goal and challenge displays', () => {
  it('uses the matched target sequence, supports a zero-HP win and removes it after a later expense', async () => {
    mount()
    await choose('Цель для босса')
    click('Выбрать босса')
    expect(await submitted()).toEqual({
      action: 'boss', goal_id: goalId, expected_financial_version: 'finance-1', expected_target_sequence: '2',
      expected_version: '0', command_id: expect.any(String),
    })
    state = { ...settings, boss_goal_id: goalId }
    readProgress = () => Response.json({ ...progress, goals: [{ ...target, percent: 100, reached: true, remaining_kopecks: '0' }] })
    await refresh()
    expect(await screen.findByText(/Победа!/)).toHaveTextContent('HP · 0 ₽')
    readProgress = () => Response.json({ ...progress, goals: [{ ...target, remaining_kopecks: '18014398509481982', percent: 0 }] })
    await refresh()
    expect(await screen.findByText(/HP · 180/)).toHaveTextContent('180 143 985 094 819,82 ₽')
    expect(screen.queryByText(/Победа!/)).toBeNull()
  })

  it.each(['mismatch', 'archive', 'no target', 'no progress'])('never awards victory for %s', async problem => {
    state = { ...settings, boss_goal_id: goalId }
    if (problem === 'archive') readSavings = () => Response.json({ ...savings, goals: [{ ...goal, archived_at: '2026-07-09T09:00:00Z' }] })
    readProgress = () => problem === 'no progress' ? Response.json({}, { status: 503 }) :
      Response.json({ version: problem === 'mismatch' ? 'older' : savings.version,
        goals: [{ ...target, reached: true, remaining_kopecks: '0', percent: 100, target_kopecks: problem === 'no target' ? null : '75000' }] })
    mount()
    await screen.findByText(/Нет актуального прогресса/)
    await waitFor(() => expect(reads).toContain('/api/v1/savings/progress'))
    await refresh()
    expect(screen.queryByText(/Победа!/)).toBeNull()
    expect(button('Отключить босса')).toBeEnabled()
  })

  it('fixes a threshold by sequence and accepts the current financial day but not yesterday', async () => {
    mount()
    await choose('Цель для накопления')
    const date = screen.getByLabelText(/Дата включительно/)
    fireEvent.change(date, { target: { value: '2026-07-09' } })
    expect(button('Начать испытание на сумму')).toBeDisabled()
    fireEvent.change(date, { target: { value: day } })
    click('Начать испытание на сумму')
    expect(await submitted()).toEqual({
      action: 'save', goal_id: goalId, deadline: day, expected_financial_version: 'finance-1',
      expected_target_sequence: '2', command_id: expect.any(String), expected_version: '0',
    })
  })

  it('keeps the original amount even after the current threshold is changed and never claims expired success', async () => {
    state = { ...settings, challenges: [save] }
    readProgress = () => Response.json({ ...progress, goals: [{ ...target, target_kopecks: '65000' }] })
    mount()
    expect(await screen.findByText(/Накопить 1/)).toHaveTextContent('1 000 ₽ по 10 июля 2026')
    await screen.findByText('Испытание продолжается')
    state = { ...settings, challenges: [{ ...save, status: 'success', deadline: '2026-07-09' }] }
    await refresh()
    await screen.findByText(/Срок истёк, результат не подтверждён/)
    expect(screen.queryByText('Сумма достигнута')).toBeNull()
  })

  it.each([
    [360, 366, 5, 'success', 'Условие выполнено'],
    [10, 12, 3, 'active', 'Осталось добавить 1 день'],
    [10, null, 3, 'unavailable', 'Текущий запас неизвестен.'],
    [366, 366, 1, 'success', 'Не хватает данных для сравнения запаса.'],
  ] as const)('distinguishes exact coverage from lower bounds and unavailable values (%s to %s)', async (initial, now, extra, status, message) => {
    state = { ...settings, challenges: [{ ...runway, initial_days: initial, extra_days: extra, current_days: now, status }] }
    mount()
    await screen.findByText(new RegExp(message))
    if (initial === 360) expect(screen.getByText(/Сейчас не менее 366 дней/)).toBeVisible()
    else expect(screen.queryByText('Условие выполнено')).toBeNull()
  })
})

describe('reliable personal commands', () => {
  it('locks on submit, keeps changes local to the open form and retries only the original request', async () => {
    const result = deferred<Response>()
    post = () => result.promise
    mount()
    await choose('Цель для подушки', reserve)
    const field = screen.getByLabelText('На сколько дней увеличить запас')
    for (const invalid of ['0', '367', '1.5', '-2', '1e2']) {
      fireEvent.change(field, { target: { value: invalid } })
      expect(button('Начать испытание на дни')).toBeDisabled()
    }
    fireEvent.change(field, { target: { value: '3' } })
    click('Начать испытание на дни')
    click('Начать испытание на дни')
    expect(await submitted()).toEqual({
      action: 'runway', extra_days: 3, goal_id: reserve, expected_financial_version: 'finance-1',
      command_id: expect.any(String), expected_version: '0',
    })
    expect(field).toBeDisabled()
    await act(async () => result.reject(new TypeError('Lost receipt')))
    await screen.findByText('Повторить действие')
    expect(isUpdateBlocked(client)).toBe(true)
    expect(field).toHaveValue('3')
    expect(localStorage.getItem('dengovod-auth')).not.toContain(reserve)
    state = { ...settings, version: 'updated', challenges: [runway] }
    post = async data => Response.json({ command_id: data.command_id, version: 'updated' })
    click('Повторить действие')
    await screen.findByText('Осталось добавить 1 день')
    expect(writes).toEqual([writes[0], writes[0]])
    expect(screen.queryByText('Повторить действие')).toBeNull()
    click('Игровой режим')
    expect(isUpdateBlocked(client)).toBe(false)
  })

  it('retains the unknown command on reopening and never automatically retries a mismatched receipt', async () => {
    state = { ...settings, enabled: false }
    post = async () => Response.json({ version: '1', command_id: goalId })
    mount()
    await screen.findByText('Включить игру')
    click('Включить игру')
    await screen.findByText('Повторить действие')
    click('Игровой режим')
    state = settings
    click('Игровой режим')
    await screen.findByText('Выключить игру')
    expect(writes).toHaveLength(1)
    expect(button('Выключить игру')).toBeDisabled()
    post = async data => Response.json({ command_id: data.command_id, version: '1' })
    click('Повторить действие')
    await waitFor(() => expect(button('Выключить игру')).toBeEnabled())
    expect(writes).toEqual([writes[0], writes[0]])
  })

  it('explains the remaining calendar limit and lets the user correct an excessive increase', async () => {
    post = async () => Response.json({ error: {
      code: 'VALIDATION_ERROR', message: 'Invalid amount', details: [{ field: 'extra_days', message: 'Limit' }],
    } }, { status: 400 })
    mount()
    await choose('Цель для подушки')
    await choose('На сколько дней увеличить запас', '150')
    click('Начать испытание на дни')
    expect(await screen.findByRole('alert')).toHaveTextContent('Уменьшите прибавку')
    expect(screen.getByLabelText('На сколько дней увеличить запас')).toHaveValue('150')
    expect(screen.getByLabelText('На сколько дней увеличить запас')).toBeEnabled()
    expect(writes).toHaveLength(1)
  })

  it('keeps the deadline after a conflict and submits again only with explicit confirmation', async () => {
    post = async () => {
      state = { ...settings, version: 'new' }
      readProgress = () => Response.json({ ...progress, goals: [{ ...target, target_kopecks: '120000', sequence: '3' }] })
      return Response.json({ error: { code: 'STALE_VERSION', message: 'Old' } }, { status: 409 })
    }
    mount()
    await choose('Цель для накопления')
    const date = screen.getByLabelText(/Дата включительно/)
    fireEvent.change(date, { target: { value: day } })
    click('Начать испытание на сумму')
    expect(await screen.findByRole('alert')).toHaveTextContent('Данные изменились')
    expect(date).toHaveValue(day)
    await screen.findByText(/цель 1 200 ₽/)
    expect(writes).toHaveLength(1)
    click('Начать испытание на сумму')
    await waitFor(() => expect(writes).toHaveLength(2))
    expect(JSON.parse(writes[1])).toMatchObject({ expected_target_sequence: '3', deadline: day, expected_version: 'new' })
    expect(JSON.parse(writes[1]).command_id).not.toEqual(JSON.parse(writes[0]).command_id)
  })

  it('clears the UI, drafts and errors when the owner changes during a command', async () => {
    const response = deferred<Response>()
    state = { ...settings, badges }
    post = () => response.promise
    mount()
    await choose('Цель для босса')
    click('Выбрать босса')
    await submitted()
    act(() => useAuthStore.getState().setAuth('test-B', userB))
    expect(screen.queryByText('Пять разных целей')).toBeNull()
    expect(button('Игровой режим')).toHaveAttribute('aria-expanded', 'false')
    state = { ...settings, enabled: false }
    click('Игровой режим')
    await screen.findByText('Включить игру')
    await act(async () => response.reject(new TypeError('Late reply')))
    expect(screen.queryByText('Повторить действие')).toBeNull()
    expect(screen.queryByText(/Поход/)).toBeNull()
    expect(writes).toHaveLength(1)
  })

  it('keeps a GET failure separate from money and retries reading without a write', async () => {
    readPlay = () => Response.json({ error: { code: 'UNAVAILABLE', message: 'Temporary' } }, { status: 503 })
    mount()
    await screen.findByText('Повторить чтение')
    readPlay = () => Response.json({ ...settings, enabled: false })
    click('Повторить чтение')
    await screen.findByText('Включить игру')
    expect(writes).toHaveLength(0)
  })
})

describe('financial snapshot unavailable', () => {
  it.each([
    ['Выключить игру', 'disable'],
    ['Отключить босса', 'stop_boss'],
    ['Отказаться от испытания на сумму', 'stop_save'],
    ['Отказаться от испытания на дни', 'stop_runway'],
  ])('keeps %s without substituting old metrics or requiring financial queries', async (label, action) => {
    state = {
      ...settings, finance_unavailable: true, financial_version: '', boss_goal_id: goalId,
      challenges: [{ kind: 'save', goal_id: goalId }, { kind: 'runway', goal_id: reserve }],
    }
    mount()
    expect(await screen.findByText(/Финансовые данные недоступны/)).toBeVisible()
    expect(screen.queryByText(/HP|На старте|Достижения за пополнения|Победа/)).toBeNull()
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(reads).toEqual(['/api/v1/play'])
    click(label)
    expect(await submitted()).toEqual({ command_id: expect.any(String), expected_version: '0', action })
  })

  it('drops previously displayed metrics and start forms until an explicit healthy read', async () => {
    state = { ...settings, badges, boss_goal_id: goalId }
    mount()
    await screen.findByText(/HP · 250/)
    expect(screen.getByText('Пять разных целей')).toBeVisible()
    expect(button('Начать испытание на сумму')).toBeInTheDocument()
    state = { ...settings, financial_version: '', finance_unavailable: true, boss_goal_id: goalId }
    await refresh()
    await screen.findByText(/Финансовые данные недоступны/)
    expect(screen.queryByText(/HP|Пять разных целей|Начать испытание/)).toBeNull()
    state = settings
    click('Обновить данные')
    await screen.findByText('Начать испытание на сумму')
    expect(writes).toHaveLength(0)
  })
})

describe('background reads and late responses', () => {
  const unavailable = () => Response.json({ error: { code: 'UNAVAILABLE', message: 'Temporary' } }, { status: 503 })

  it('keeps a command sent before collapse and retries the identical body even during a GET outage', async () => {
    const pending = deferred<Response>()
    post = () => pending.promise
    mount()
    await choose('Цель для подушки', reserve)
    await choose('На сколько дней увеличить запас', '14')
    click('Начать испытание на дни')
    await submitted()
    click('Игровой режим')
    await act(async () => pending.reject(new TypeError('Lost after collapse')))
    expect(isUpdateBlocked(client)).toBe(true)
    readPlay = unavailable
    click('Игровой режим')
    await screen.findByText('Повторить чтение')
    expect(writes).toHaveLength(1)
    expect(button('Выключить игру')).toBeDisabled()
    expect(button('Повторить действие')).toBeEnabled()
    post = async data => Response.json({ command_id: data.command_id, version: '1' })
    click('Повторить действие')
    await waitFor(() => expect(writes).toHaveLength(2))
    expect(writes[1]).toBe(writes[0])
    expect(JSON.parse(writes[1])).toMatchObject({ goal_id: reserve, extra_days: 14 })
  })

  it('keeps the goal and date after a failed background read and blocks both direct and form submission', async () => {
    mount()
    await choose('Цель для накопления')
    const date = screen.getByLabelText(/Дата включительно/)
    fireEvent.change(date, { target: { value: day } })
    readPlay = unavailable
    await refresh()
    await screen.findByText('Повторить чтение')
    expect(screen.getByLabelText('Цель для накопления')).toHaveValue(goalId)
    expect(screen.getByLabelText(/Дата включительно/)).toHaveValue(day)
    expect(button('Выключить игру')).toBeDisabled()
    expect(button('Начать испытание на сумму')).toBeDisabled()
    fireEvent.submit(date.closest('form')!)
    expect(writes).toHaveLength(0)
    readPlay = () => Response.json({ ...settings, version: 'fresh' })
    click('Повторить чтение')
    await waitFor(() => expect(button('Начать испытание на сумму')).toBeEnabled())
    click('Начать испытание на сумму')
    expect(await submitted()).toMatchObject({ goal_id: goalId, deadline: day, expected_version: 'fresh' })
  })

  it('never steals focus from an active financial dialog on a late error', async () => {
    const pending = deferred<Response>()
    post = () => pending.promise
    mount()
    await screen.findByText('Выключить игру')
    button('Выключить игру').focus()
    click('Выключить игру')
    await submitted()
    render(<div role="dialog" aria-modal="true"><label>Сумма операции<input autoFocus /></label></div>)
    const input = screen.getByLabelText('Сумма операции')
    expect(input).toHaveFocus()
    await act(async () => pending.reject(new TypeError('Response lost')))
    await screen.findByText('Повторить действие')
    expect(input).toHaveFocus()
  })
})

describe('keyboard feedback', () => {
  it('restores focus on the switch, then on the resulting boss and challenge controls', async () => {
    state = { ...settings, enabled: false }
    post = async body => {
      if (body.action === 'enable' || body.action === 'disable') state = { ...settings, enabled: body.action === 'enable' }
      if (body.action === 'boss') state = { ...settings, boss_goal_id: goalId }
      if (body.action === 'runway') state = { ...state, challenges: [runway] }
      return Response.json({ command_id: body.command_id, version: '1' })
    }
    const send = async (label: string, next: string) => {
      const current = await screen.findByRole('button', { name: label })
      current.focus()
      fireEvent.click(current)
      current.blur()
      await waitFor(() => expect(button(next)).toHaveFocus())
    }
    mount()
    await send('Включить игру', 'Выключить игру')
    await choose('Цель для босса')
    await send('Выбрать босса', 'Отключить босса')
    await choose('Цель для подушки', reserve)
    await choose('На сколько дней увеличить запас', '3')
    await send('Начать испытание на дни', 'Отказаться от испытания на дни')
    await send('Выключить игру', 'Включить игру')
  })

  it('announces only additions made while the collection is visible', async () => {
    state = { ...settings, badges: badges.slice(0, 2) }
    mount()
    await screen.findByText('50 % цели')
    expect(screen.queryByText(/Новые достижения/)).toBeNull()
    state = { ...settings, badges }
    await refresh()
    await screen.findByText('Новые достижения · 3')
  })
})

describe('confirmed preferences and temporary outages', () => {
  it('hides results as soon as disabling succeeds even if the following GET fails', async () => {
    state = { ...settings, badges, boss_goal_id: goalId, challenges: [runway] }
    mount()
    await screen.findByText(/HP · 250/)
    expect(screen.getByText('Пять разных целей')).toBeVisible()
    expect(screen.getByText('Осталось добавить 1 день')).toBeVisible()
    readPlay = () => Response.json({ error: { code: 'UNAVAILABLE', message: 'Temporary' } }, { status: 503 })
    click('Выключить игру')
    expect(await submitted()).toMatchObject({ action: 'disable' })
    await screen.findByText('Повторить чтение')
    expect(screen.queryByText(/Пять разных целей|HP ·|Осталось добавить|Начать испытание|Выключить игру/)).toBeNull()
    click('Игровой режим')
    click('Игровой режим')
    await screen.findByText('Повторить чтение')
    expect(screen.queryByText(/Пять разных целей|HP ·|Осталось добавить|Начать испытание|Выключить игру/)).toBeNull()
    readPlay = () => Response.json({ ...state, enabled: false, version: 'updated' })
    click('Повторить чтение')
    await waitFor(() => expect(button('Включить игру')).toBeEnabled())
    expect(writes).toHaveLength(1)
  })

  it('does not replace a newer read with an old disable receipt after a lost response', async () => {
    post = async () => { throw new TypeError('Lost disable receipt') }
    mount()
    await screen.findByText('Выключить игру')
    click('Выключить игру')
    await screen.findByText('Повторить действие')
    // Another device already enabled the game after the first command.
    state = { ...settings, enabled: true, version: 'newer', badges }
    await refresh()
    await screen.findByText('Пять разных целей')
    post = async body => Response.json({ command_id: body.command_id, version: 'older' })
    readPlay = () => Response.json({ error: { code: 'UNAVAILABLE', message: 'Temporary' } }, { status: 503 })
    click('Повторить действие')
    await screen.findByText('Повторить чтение')
    expect(writes).toEqual([writes[0], writes[0]])
    const key = [...queryKeys.session(useAuthStore.getState().sessionId), 'play']
    expect(client.getQueryData<PlayState>(key)?.version).toBe('newer')
    expect(screen.queryByText('Пять разных целей')).toBeNull()
    expect(screen.queryByText('Включить игру')).toBeNull()
    expect(screen.queryByText('Выключить игру')).toBeNull()
    readPlay = () => Response.json(state)
    click('Повторить чтение')
    await screen.findByText('Пять разных целей')
    expect(button('Выключить игру')).toBeEnabled()
    expect(writes).toHaveLength(2)
  })

  it('keeps goal and date across unavailable finances without showing results or losing stop controls', async () => {
    state = { ...settings, badges, challenges: [runway] }
    mount()
    await choose('Цель для накопления')
    await choose('Цель для босса')
    fireEvent.change(screen.getByLabelText(/Дата включительно/), { target: { value: day } })
    state = { ...state, financial_version: '', finance_unavailable: true, challenges: [{ kind: 'runway', goal_id: reserve }] }
    await refresh()
    await screen.findByText(/Финансовые данные недоступны/)
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(screen.queryByText(/На старте|Осталось добавить|Пять разных целей|Начать испытание/)).toBeNull()
    expect(button('Отказаться от испытания на дни')).toBeEnabled()
    state = { ...settings, version: 'recovered', challenges: [runway] }
    click('Обновить данные')
    expect(await screen.findByLabelText('Цель для накопления')).toHaveValue(goalId)
    expect(screen.getByLabelText('Цель для босса')).toHaveValue(goalId)
    expect(screen.getByLabelText(/Дата включительно/)).toHaveValue(day)
    expect(writes).toHaveLength(0)
    click('Начать испытание на сумму')
    expect(await submitted()).toMatchObject({ action: 'save', goal_id: goalId, deadline: day, expected_version: 'recovered' })
  })

  it('retains a runway draft during an outage only for the same session', async () => {
    mount()
    await choose('Цель для подушки', reserve)
    await choose('На сколько дней увеличить запас', '14')
    state = { ...settings, financial_version: '', finance_unavailable: true }
    await refresh()
    await screen.findByText(/Финансовые данные недоступны/)
    state = settings
    await refresh()
    expect(await screen.findByLabelText('Цель для подушки')).toHaveValue(reserve)
    expect(screen.getByLabelText('На сколько дней увеличить запас')).toHaveValue('14')

    state = { ...settings, financial_version: '', finance_unavailable: true }
    await refresh()
    await screen.findByText(/Финансовые данные недоступны/)
    act(() => useAuthStore.getState().setAuth('test-B', userB))
    expect(button('Игровой режим')).toHaveAttribute('aria-expanded', 'false')
    state = settings
    click('Игровой режим')
    expect(await screen.findByLabelText('Цель для подушки')).toHaveValue('')
    expect(screen.getByLabelText('На сколько дней увеличить запас')).toHaveValue('')
    expect(writes).toHaveLength(0)
  })

  it('discards an interrupted badge announcement on recovery with the same count', async () => {
    mount()
    await screen.findByText(/Здесь появятся первые рубежи/)
    state = { ...settings, badges: badges.slice(0, 1) }
    await refresh()
    await screen.findByText('Получено новое достижение')
    state = { ...state, badge_error: true }
    await refresh()
    await screen.findByText(/Историю достижений пока/)
    state = { ...state, badge_error: false }
    await refresh()
    await screen.findByText('25 % цели')
    expect(screen.queryByText('Получено новое достижение')).toBeNull()
  })
})
