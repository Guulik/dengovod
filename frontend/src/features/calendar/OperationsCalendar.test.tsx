import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { addDays, parseISO } from 'date-fns'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryKeys, useCalendar } from '../../api/hooks'
import { formatDate, today, toApiDate } from '../../lib/dates'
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

it.each([false, true])('keeps a lost confirmation retry after another operation is added (second day of a range: %s)', async ranged => {
  const date = today()
  const earlier = toApiDate(addDays(parseISO(date), -1))
  const plan = ranged ? {
    ...occurrenceFixture, scheduled_date: earlier, occurrence_date: earlier, kind: 'EXPENSE',
    operation_id: 'game:' + earlier, comment: 'Warcraft', date_to: date,
    amount_min: { amount: 130000, currency: 'RUB' }, amount: { amount: 180000, currency: 'RUB' },
  } : occurrenceFixture
  const next = toApiDate(addDays(parseISO(date), 1))
  const attempts: string[] = []
  let version = '17'
  const money = { amount: 0, currency: 'RUB' }
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url.endsWith('/operations/confirm')) {
      attempts.push(options.body as string)
      if (attempts.length === 1) throw new TypeError('Lost receipt')
      return Response.json({ ...receipt, operation_id: plan.operation_id })
    }
    if (url.endsWith('/operations/create')) {
      expect(JSON.parse(options.body as string).plan.date).toBe(next)
      version = '19'
      return Response.json({ ...receipt, version, operation_id: 'another' })
    }
    if (url.includes('/calendar?')) return Response.json({
      version, summary: null, days: [
        { date: earlier, day_cost: cost, ...totals, events: ranged && version === '17' ? [plan] : [] },
        { date, day_cost: cost, ...totals, events: version === '17' ? (ranged ? [] : [plan]) : [{
          ...plan, version, status: 'CONFIRMED',
          ...(ranged && { effective_at: new Date().toISOString(), amount: { amount: 150000, currency: 'RUB' }, planned_amount: plan.amount }),
        }] },
      ],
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
  if (ranged) fireEvent.change(screen.getByLabelText(/Фактическая сумма/), { target: { value: '1500' } })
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
  if (ranged) {
    expect(screen.getByLabelText(/Фактическая сумма/)).toHaveValue('1500')
    expect(screen.getAllByRole('article', { name: /Warcraft/ })).toHaveLength(1)
    expect(JSON.parse(attempts[0])).toMatchObject({
      operation_id: plan.operation_id, expected_version: '17', fact: { amount: { amount: 150000, currency: 'RUB' } },
    })
  }
  fireEvent.click(repeat)
  await waitFor(() => expect(attempts).toHaveLength(2))
  expect(attempts[1]).toBe(attempts[0])
})

it.each([false, true])('reads ongoing, cancelled and confirmed ranges through the calendar API (fallback %s)', async fallback => {
  const game = {
    ...occurrenceFixture, kind: 'EXPENSE', comment: 'Warcraft', scheduled_date: '2026-10-31', date_to: '2026-11-15',
    amount_min: { amount: 130000, currency: 'RUB' }, amount: { amount: 180000, currency: 'RUB' },
  }
  const cancelled = { ...game, operation_id: 'cancelled', scheduled_date: '2026-11-01', status: 'CANCELLED' }
  const fact = {
    ...game, operation_id: 'paid', status: 'CONFIRMED', amount: { amount: 120000, currency: 'RUB' },
    effective_at: '2026-11-01T08:15:00Z', planned_amount: game.amount,
  }
  const response = {
    version: '17', summary: null, ongoing_ranges: [game],
    days: [{ date: '2026-11-01', day_cost: cost, events: [cancelled, fact], ...(!fallback && totals) }],
  }
  const fetcher = vi.fn()
  if (fallback) fetcher.mockResolvedValueOnce(failure('CALCULATION_OVERFLOW'))
  fetcher.mockResolvedValueOnce(Response.json(response))
  vi.stubGlobal('fetch', fetcher)
  const { result } = renderHook(() => useCalendar('2026-11-01', '2026-11-30'), { wrapper })
  await waitFor(() => expect(result.current.data).toEqual(response))
  expect(fetcher).toHaveBeenCalledTimes(fallback ? 2 : 1)
})

it.each(['2026-11-14', '2026-10-15'])('returns to the start %s after mid-period cancellation and preserves keyboard navigation and restore', async start => {
  const plan = {
    ...occurrenceFixture, kind: 'EXPENSE', comment: 'Warcraft', scheduled_date: start, date_to: '2026-11-16',
    amount_min: { amount: 130000, currency: 'RUB' }, amount: { amount: 180000, currency: 'RUB' },
  }
  const actions: string[] = []
  const version = () => String(17 + actions.length)
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url.includes('/operations/')) {
      const body = JSON.parse(options.body as string)
      actions.push(url.split('/').pop() + ':' + body.operation_id + ':' + body.expected_version)
      return Response.json({ ...receipt, version: version() })
    }
    if (!url.includes('/calendar?')) return failure('ANCHOR_REQUIRED')
    const item = { ...plan, version: version(), status: actions.length === 1 ? 'CANCELLED' : 'PLANNED' }
    const params = new URLSearchParams(url.split('?')[1])
    const from = params.get('from')!
    const to = params.get('to')!
    return Response.json({
      version: version(), summary: null,
      ongoing_ranges: start < from && item.status === 'PLANNED' ? [item] : [],
      days: [
        ...(start >= from ? [{ date: start, ...totals, day_cost: cost, events: [item] }] : []),
        ...(today() <= to ? [{ date: today(), ...totals, day_cost: cost, events: [] }] : []),
      ],
    })
  }))
  useUIStore.getState().setSelectedDate(today())
  render(<Dashboard />, { wrapper })
  const cancel = await screen.findByRole('button', { name: 'Отменить план' })
  cancel.focus()
  fireEvent.click(cancel)
  await screen.findByRole('button', { name: 'Восстановить план' })
  expect(useUIStore.getState().selectedDate).toBe(start)
  const cancelled = screen.getByRole('article', { name: /Warcraft/ })
  expect(cancelled).toHaveTextContent('1 300–1 800 ₽')
  expect(cancelled).toHaveTextContent(formatDate(start) + ' – 16 ноября 2026')
  const notice = screen.getByText('План отменён. Восстановить его можно в записях за ' + formatDate(start) + '.')
  expect(notice.closest('[role="status"]')).toHaveFocus()
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
  expect(screen.queryByRole('complementary')).toBeNull()
  const selected = document.querySelector('td[data-date="' + start + '"] button')!
  expect(selected).toHaveFocus()
  fireEvent.click(selected)
  fireEvent.click(await screen.findByRole('button', { name: 'Восстановить план' }))
  await screen.findByRole('button', { name: 'Отменить план' })
  expect(await screen.findByText('План восстановлен.')).toBeVisible()
  expect(actions).toEqual(['cancel:' + plan.operation_id + ':17', 'restore:' + plan.operation_id + ':18'])
  act(() => useUIStore.getState().setSelectedDate(today()))
  expect(await screen.findAllByRole('article', { name: /Warcraft/ })).toHaveLength(1)
})

it.each([false, true])('keeps a historical payment on the server day at UTC+03 (lost response: %s)', async lost => {
  const start = '2013-07-30'
  const end = '2013-07-31'
  const plan = { ...occurrenceFixture, kind: 'EXPENSE', scheduled_date: start, date_to: end, comment: 'Warcraft' }
  const attempts: string[] = []
  const effective_at = '2013-07-31T20:30:00.000Z'
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url.endsWith('/operations/confirm')) {
      attempts.push(options.body as string)
      if (lost && attempts.length === 1) throw new TypeError('Lost receipt')
      return Response.json(receipt)
    }
    if (!url.includes('/calendar?')) return failure('ANCHOR_REQUIRED')
    const paid = attempts.length > 0
    return Response.json({ version: paid ? '18' : '17', summary: null, days: [
      { date: start, ...totals, day_cost: cost, events: paid ? [] : [plan] },
      { date: end, ...totals, day_cost: cost, events: paid ? [{ ...plan, version: '18', status: 'CONFIRMED', effective_at }] : [] },
    ] })
  }))
  useUIStore.getState().setSelectedDate(start)
  render(<Dashboard />, { wrapper })
  fireEvent.click(await screen.findByRole('button', { name: 'Подтвердить исполнение' }))
  fireEvent.change(screen.getByLabelText(/Фактические дата/), { target: { value: '2013-07-31T23:30' } })
  fireEvent.click(screen.getByRole('button', { name: 'Подтвердить факт' }))
  if (lost) {
    const repeat = await screen.findByRole('button', { name: 'Повторить подтверждение' })
    expect(screen.queryByText(/Дата вне запланированного периода/)).toBeNull()
    expect(screen.getByText(/2013-07-31 23:30:00 \(Москва\)/)).toBeVisible()
    fireEvent.click(repeat)
    await screen.findByText(/Исходная команда принята/)
    expect(attempts[1]).toBe(attempts[0])
    expect(useUIStore.getState().selectedDate).toBe(start)
    act(() => useUIStore.getState().setSelectedDate(end))
  }
  await waitFor(() => expect(useUIStore.getState().selectedDate).toBe(end))
  expect(JSON.parse(attempts[0]).fact.effective_at).toBe(effective_at)
  expect(await screen.findByText(/Исполнено: 2013-07-31 23:30:00 \(Москва\)/)).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: /^Удалить операцию/ }))
  expect(screen.getByRole('dialog')).toHaveTextContent('31 июля 2013')
})

it.each(['current', 'newer calendar', 'another draft'])('retries a mid-period cancellation without losing context: %s', async scenario => {
  const start = '2026-11-14'
  const plan = {
    ...occurrenceFixture, operation_id: 'warcraft', kind: 'EXPENSE', comment: 'Warcraft',
    scheduled_date: start, date_to: '2026-11-16',
  }
  const attempts: string[] = []
  const newer = scenario === 'newer calendar'
  const draft = scenario === 'another draft'
  vi.stubGlobal('fetch', vi.fn(async (url: string, options: RequestInit) => {
    if (url.endsWith('/operations/cancel')) {
      attempts.push(options.body as string)
      if (attempts.length === 1) throw new TypeError('Lost receipt')
      return Response.json({ ...receipt, operation_id: plan.operation_id })
    }
    if (!url.includes('/calendar?')) return failure('ANCHOR_REQUIRED')
    const version = !attempts.length ? '17' : newer ? '19' : '18'
    const item = { ...plan, version, status: version === '18' ? 'CANCELLED' : 'PLANNED' }
    return Response.json({ version, summary: null, days: [
      { date: start, ...totals, day_cost: cost, events: [item] },
      { date: today(), ...totals, day_cost: cost, events: draft ? [{ ...occurrenceFixture, version }] : [] },
    ] })
  }))
  useUIStore.getState().setSelectedDate(today())
  render(<Dashboard />, { wrapper })
  const card = await screen.findByRole('article', { name: /Warcraft/ })
  if (draft) {
    const other = screen.getByRole('article', { name: /Зарплата/ })
    fireEvent.click(within(other).getByRole('button', { name: 'Подтвердить исполнение' }))
    fireEvent.change(screen.getByLabelText(/Фактические дата/), { target: { value: '2026-11-14T22:45' } })
  }
  fireEvent.click(within(card).getByRole('button', { name: 'Отменить план' }))
  const retry = await screen.findByRole('button', { name: 'Повторить действие' })
  retry.focus()
  fireEvent.click(retry)
  if (newer) {
    await screen.findByText(/Исходная команда принята/)
    expect(screen.queryByText(/План отменён/)).toBeNull()
    expect(screen.getByRole('button', { name: 'Отменить план' })).toBeEnabled()
  } else {
    const notice = await screen.findByText(/Восстановить его можно в записях за 14 ноября 2026/)
    expect(notice.closest('[role="status"]')).toHaveFocus()
    if (draft) expect(screen.getByLabelText(/Фактические дата/)).toHaveValue('2026-11-14T22:45')
    else expect(screen.getByRole('button', { name: 'Восстановить план' })).toBeEnabled()
  }
  expect(useUIStore.getState().selectedDate).toBe(newer || draft ? today() : start)
  expect(attempts).toHaveLength(2)
  expect(attempts[1]).toBe(attempts[0])
})
