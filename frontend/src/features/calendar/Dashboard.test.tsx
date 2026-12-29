import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { StrictMode, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Dashboard } from './Dashboard'
import { useUIStore } from '../../stores/uiStore'
import { useCalendar } from '../../api/hooks'
import { ApiError } from '../../api/client'
import type { CalendarDay, Forecast, Occurrence } from '../../api/schemas'
import { useAuthStore } from '../../stores/authStore'
import { deferred, occurrenceFixture, receipt, userA } from '../../test/fixtures'

const state = vi.hoisted(() => ({
  forecast: { data: undefined as Forecast | undefined, error: null as Error | null, isLoading: true },
  balance: { data: undefined as { computed_balance: { amount: number; currency: 'RUB' }; needs_balance_review: boolean } | undefined, error: null as Error | null, isLoading: true },
  calendar: { data: undefined as { days: CalendarDay[]; ongoing_ranges?: Occurrence[]; summary: Forecast | null } | undefined, error: null as Error | null, isLoading: true },
}))
vi.mock('../../api/hooks', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../api/hooks')>(),
  useForecast: () => state.forecast,
  useBalance: () => state.balance,
  useCalendar: vi.fn(() => state.calendar),
}))
vi.mock('../planning/usePlanning', () => ({
  usePlanning: () => ({ loading: true }),
}))
vi.mock('../play/PlayPanel', () => ({ PlayPanel: () => null }))
vi.mock('../../api/savings', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../api/savings')>(),
  useSavings: () => ({ data: undefined, isLoading: true }),
}))
vi.mock('../events/EventModal', () => ({ EventModal: () => null }))
vi.mock('../balance/OnboardingModal', () => ({ OnboardingModal: () => null }))
vi.mock('../balance/BalanceModal', () => ({ BalanceModal: () => null }))
vi.mock('../settings/HorizonModal', () => ({ HorizonModal: () => null }))
vi.mock('../settings/SettingsModal', () => ({ SettingsModal: () => null }))

let client: QueryClient
beforeEach(() => {
  useAuthStore.getState().setAuth('A', userA)
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
})
const showDashboard = () => render(<Dashboard />, { wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider> })

afterEach(() => {
  client.clear()
  useAuthStore.getState().logout()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  useUIStore.getState().reset()
  state.forecast = { data: undefined, error: null, isLoading: true }
  state.balance = { data: undefined, error: null, isLoading: true }
  state.calendar = { data: undefined, error: null, isLoading: true }
  vi.clearAllMocks()
})

const dayPanel = () => within(screen.getByRole('complementary'))

describe('calendar remains available during financial loading', () => {
  it.each([
    ['2026-11-14T20:59:00Z', '2026-11-15', /ноябрь 2026/i],
    ['2026-11-30T20:59:00Z', '2026-12-01', /декабрь 2026/i],
    ['2026-12-31T20:59:00Z', '2027-01-01', /январь 2027/i],
  ])('Today reads the current Moscow date after midnight from %s', async (before, expectedDate, expectedTitle) => {
    vi.useFakeTimers().setSystemTime(new Date(before))
    const view = showDashboard()
    fireEvent.click(view.container.querySelector('.fc-prev-button')!)
    await act(async () => { await vi.advanceTimersByTimeAsync(120_000) })
    fireEvent.click(view.container.querySelector('.fc-today-button')!)
    expect(view.container.querySelector('.fc-toolbar-title')).toHaveTextContent(expectedTitle)
    const todayCell = view.container.querySelector<HTMLElement>('.fc-day-today')!
    expect(todayCell.dataset.date).toBe(expectedDate)
    fireEvent.click(todayCell.querySelector('button')!)
    expect(useUIStore.getState().selectedDate).toBe(expectedDate)
  })

  it('keeps mobile Tab inside day details, closes the inner dialog first and returns focus to the chosen date', () => {
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })))
    vi.useFakeTimers().setSystemTime(new Date('2026-11-15T10:00:00Z'))
    const money = occurrenceFixture.amount
    state.calendar.data = { summary: null, days: [{ date: '2026-11-15', expected_balance: money, money_for_life: money, day_cost: money, income_total: money, required_total: money, optional_total: money, events: [occurrenceFixture] }] }
    const view = render(<StrictMode><QueryClientProvider client={client}><Dashboard /></QueryClientProvider></StrictMode>)
    const selected = () => view.container.querySelector<HTMLButtonElement>('td[data-date="2026-11-15"] button')!
    selected().focus()
    fireEvent.click(selected())
    const panel = screen.getByRole('complementary')
    const close = within(panel).getByRole('button', { name: 'Закрыть' })
    const remove = within(panel).getByRole('button', { name: /^Удалить операцию/ })
    expect(close).toHaveFocus()
    fireEvent.keyDown(close, { key: 'Tab', shiftKey: true })
    expect(remove).toHaveFocus()
    fireEvent.keyDown(remove, { key: 'Tab' })
    expect(close).toHaveFocus()
    remove.focus()
    fireEvent.click(remove)
    const cancel = screen.getByRole('button', { name: 'Отмена' })
    expect(cancel).toHaveFocus()
    fireEvent.keyDown(cancel, { key: 'Escape' })
    expect(remove).toHaveFocus()
    expect(panel).toBeInTheDocument()
    fireEvent.keyDown(remove, { key: 'Escape' })
    expect(panel).not.toBeInTheDocument()
    expect(selected()).toHaveFocus()
    fireEvent.click(selected())
    fireEvent.click(dayPanel().getByRole('button', { name: 'Закрыть' }))
    expect(selected()).toHaveFocus()
  })

  it('keeps changed day input on rejected close, date switch and logout, without intercepting session expiry', () => {
    vi.useFakeTimers().setSystemTime(new Date('2026-11-15T10:00:00Z'))
    const date = '2026-11-15'
    const money = occurrenceFixture.amount
    const day = { date, expected_balance: money, money_for_life: money, day_cost: money, income_total: money, required_total: money, optional_total: money, events: [occurrenceFixture] }
    state.calendar.data = { summary: null, days: [day] }
    const logout = vi.fn()
    const confirm = vi.fn(() => false)
    vi.stubGlobal('confirm', confirm)
    render(<button aria-label="Выйти" onClick={logout} />)
    const view = showDashboard()
    fireEvent.click(view.container.querySelector('td[data-date="2026-11-15"] button')!)
    fireEvent.click(dayPanel().getByRole('button', { name: 'Подтвердить исполнение' }))
    const time = screen.getByLabelText(/Фактические дата/)
    fireEvent.change(time, { target: { value: '2026-11-15T09:15' } })
    fireEvent.click(dayPanel().getByRole('button', { name: 'Закрыть' }))
    fireEvent.click(view.container.querySelector('td[data-date="2026-11-16"] button')!)
    fireEvent.click(screen.getByRole('button', { name: 'Выйти' }))
    expect(time).toBeVisible()
    expect(time).toHaveValue('2026-11-15T09:15')
    expect(logout).not.toHaveBeenCalled()
    expect(confirm).toHaveBeenCalledTimes(3)
    act(() => useAuthStore.getState().logout())
    expect(confirm).toHaveBeenCalledTimes(3)
  })

  it('keeps the exact retry across attempted navigation with no edits and with disabled fields', async () => {
    vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-11-15T10:00:00Z'))
    const date = '2026-11-15'
    state.calendar.data = { summary: null, days: [{ date, day_cost: occurrenceFixture.amount, events: [occurrenceFixture] }] }
    const response = deferred<Response>()
    const request = vi.fn().mockReturnValueOnce(response.promise).mockResolvedValueOnce(Response.json(receipt))
    const discard = vi.fn(() => false)
    vi.stubGlobal('confirm', discard)
    vi.stubGlobal('fetch', request)
    const view = showDashboard()
    const navigate = (day: string) => fireEvent.click(view.container.querySelector(`td[data-date="${day}"] button`)!)
    navigate(date)
    fireEvent.click(dayPanel().getByRole('button', { name: 'Подтвердить исполнение' }))
    fireEvent.click(dayPanel().getByRole('button', { name: 'Подтвердить факт' }))
    await waitFor(() => expect(screen.getByLabelText(/Фактические дата/)).toBeDisabled())
    navigate('2026-11-16')
    expect(discard).toHaveBeenCalledOnce()
    expect(useUIStore.getState().selectedDate).toBe(date)
    await act(async () => response.reject(new TypeError('Lost receipt')))
    const repeat = await dayPanel().findByRole('button', { name: 'Повторить подтверждение' })
    fireEvent.click(dayPanel().getByRole('button', { name: 'Закрыть' }))
    navigate('2026-11-16')
    expect(discard).toHaveBeenCalledTimes(3)
    expect(useUIStore.getState().selectedDate).toBe(date)
    fireEvent.click(repeat)
    await waitFor(() => expect(screen.queryByLabelText(/Фактические дата/)).toBeNull())
    expect(request).toHaveBeenCalledTimes(2)
    expect(request.mock.calls[1][1].body).toBe(request.mock.calls[0][1].body)
    navigate('2026-11-16')
    expect(discard).toHaveBeenCalledTimes(3)
    expect(useUIStore.getState().selectedDate).toBe('2026-11-16')
  })

  it('preserves confirmation inputs when a refresh removes the scheduled operation from the day', () => {
    vi.useFakeTimers().setSystemTime(new Date('2026-11-15T10:00:00Z'))
    const money = occurrenceFixture.amount
    const day = { date: '2026-11-15', expected_balance: money, money_for_life: money, day_cost: money, income_total: money, required_total: money, optional_total: money, events: [occurrenceFixture] }
    state.calendar.data = { summary: null, days: [day] }
    const view = showDashboard()
    fireEvent.click(view.container.querySelector('td[data-date="2026-11-15"] button')!)
    fireEvent.click(dayPanel().getByRole('button', { name: 'Подтвердить исполнение' }))
    fireEvent.change(screen.getByLabelText(/Фактические дата/), { target: { value: '2026-11-15T09:25' } })
    state.calendar.data = { summary: null, days: [{ ...day, events: [] }] }
    view.rerender(<Dashboard />)
    expect(screen.getByLabelText(/Фактические дата/)).toHaveValue('2026-11-15T09:25')
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    expect(screen.getByText('На этот день операций нет')).toBeInTheDocument()
  })

  it.each(['confirm', 'unconfirm', 'retry unconfirm', 'return to same day'] as const)('keeps the newer time draft and focus after a late %s', async scenario => {
    vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-11-15T10:00:00Z'))
    const response = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValue(response.promise)
    if (scenario === 'retry unconfirm') fetchMock.mockRejectedValueOnce(new TypeError('Response lost'))
    vi.stubGlobal('fetch', fetchMock)
    vi.stubGlobal('confirm', () => true) // explicitly abandon the in-flight command before navigating
    const first = '2026-11-10'
    const second = '2026-11-11'
    const unconfirm = scenario.includes('unconfirm')
    const money = occurrenceFixture.amount
    state.calendar.data = { summary: null, days: [first, second].map(date => ({
      date, expected_balance: money, money_for_life: money, day_cost: money, income_total: money, required_total: money, optional_total: money,
      events: [{ ...occurrenceFixture, operation_id: occurrenceFixture.event_id + ':' + date, scheduled_date: date,
        ...(unconfirm && date === first ? { status: 'CONFIRMED', effective_at: first + 'T10:00:00Z' } as const : {}) }],
    })) }
    const view = showDashboard()
    const openDay = (date: string) => fireEvent.click(view.container.querySelector(`td[data-date="${date}"] button`)!)
    const openTime = () => fireEvent.click(dayPanel().getByRole('button', { name: 'Подтвердить исполнение' }))
    openDay(first)
    if (unconfirm) {
      fireEvent.click(dayPanel().getByRole('button', { name: 'Снять подтверждение' }))
      if (scenario === 'retry unconfirm') fireEvent.click(await dayPanel().findByRole('button', { name: 'Повторить действие' }))
    } else {
      openTime()
      if (scenario === 'return to same day') fireEvent.change(screen.getByLabelText(/Фактические дата/), { target: { value: '2026-11-09T12:00' } })
      fireEvent.click(dayPanel().getByRole('button', { name: 'Подтвердить факт' }))
    }
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(scenario === 'retry unconfirm' ? 2 : 1))
    if (scenario === 'retry unconfirm') expect(fetchMock.mock.calls[1][1].body).toEqual(fetchMock.mock.calls[0][1].body)
    openDay(second)
    if (scenario === 'return to same day') openDay(first)
    const activeDate = scenario === 'return to same day' ? first : second
    openTime()
    const time = screen.getByLabelText(/Фактические дата/)
    fireEvent.change(time, { target: { value: activeDate + 'T10:15' } })
    await act(async () => { response.resolve(Response.json({ ...receipt, plan_restored: unconfirm })) })
    expect(useUIStore.getState().selectedDate).toBe(activeDate)
    expect(useUIStore.getState().notice).toBeNull()
    expect(time).toHaveFocus()
    expect(time).toHaveValue(activeDate + 'T10:15')
  })

  it('keeps a second time draft on the same day even after blur while the first confirmation is in flight', async () => {
    vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-11-15T10:00:00Z'))
    const response = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValue(response.promise)
    vi.stubGlobal('fetch', fetchMock)
    const date = '2026-11-10'
    const money = occurrenceFixture.amount
    state.calendar.data = { summary: null, days: [{ date, expected_balance: money, money_for_life: money,
      day_cost: money, income_total: money, required_total: money, optional_total: money, events: [
        { ...occurrenceFixture, scheduled_date: date, comment: 'Первый' },
        { ...occurrenceFixture, scheduled_date: date, comment: 'Второй', operation_id: occurrenceFixture.event_id + ':2026-11-16' },
      ] }] }
    const view = showDashboard()
    fireEvent.click(view.container.querySelector('td[data-date="2026-11-10"] button')!)
    const first = within(screen.getByRole('article', { name: /Первый/ }))
    const second = within(screen.getByRole('article', { name: /Второй/ }))
    fireEvent.click(first.getByRole('button', { name: 'Подтвердить исполнение' }))
    fireEvent.change(first.getByLabelText(/Фактические дата/), { target: { value: '2026-11-09T10:35' } })
    fireEvent.click(first.getByRole('button', { name: 'Подтвердить факт' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce())
    fireEvent.click(second.getByRole('button', { name: 'Подтвердить исполнение' }))
    const time = second.getByLabelText(/Фактические дата/)
    fireEvent.change(time, { target: { value: '2026-11-10T11:40' } })
    time.blur()
    expect(document.body).toHaveFocus()
    await act(async () => { response.resolve(Response.json(receipt)) })
    expect(useUIStore.getState().selectedDate).toBe(date)
    expect(useUIStore.getState().notice).toBeNull()
    expect(time).toBeInTheDocument()
    expect(time).toHaveValue('2026-11-10T11:40')
    expect(document.body).toHaveFocus()
  })

  it('limits the final month to 9999-12-31 without navigation or operation buttons in year 10000', () => {
    const view = showDashboard()
    act(() => useUIStore.getState().setSelectedDate('9999-12-31'))
    expect(view.container.querySelector('.fc-toolbar-title')).toHaveTextContent(/декабрь 9999/i)
    expect(view.container.querySelector('.fc-next-button')).toBeDisabled()
    expect(view.container.querySelector('td[data-date="9999-12-31"] button')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Открыть .*10000/ })).not.toBeInTheDocument()
    expect(vi.mocked(useCalendar).mock.calls.at(-1)?.[1]).toBe('9999-12-31')
  })

  it('preserves the selected month through loading, errors, and query refresh', () => {
    const view = showDashboard()
    const title = () => view.container.querySelector('.fc-toolbar-title')!.textContent
    const initial = title()
    fireEvent.click(view.container.querySelector('.fc-next-button')!)
    const selected = title()
    expect(selected).not.toBe(initial)
    state.calendar = { data: undefined, error: new Error('Network'), isLoading: false }
    view.rerender(<Dashboard />)
    expect(title()).toBe(selected)
    state.calendar = { data: { days: [], summary: null }, error: null, isLoading: false }
    view.rerender(<Dashboard />)
    expect(title()).toBe(selected)
    fireEvent.click(view.container.querySelector('.fc-prev-button')!)
    expect(title()).toBe(initial)
    expect(vi.mocked(useCalendar).mock.calls.length).toBeGreaterThan(2)
  })

  it('allows navigating to a past date and adding an operation before summary or anchor exists', () => {
    state.forecast = { data: undefined, error: new ApiError(409, 'ANCHOR_REQUIRED', 'Нужен остаток'), isLoading: false }
    state.balance = { data: undefined, error: new ApiError(409, 'ANCHOR_REQUIRED', 'Нужен остаток'), isLoading: false }
    const view = showDashboard()
    fireEvent.click(view.container.querySelector('.fc-prev-button')!)
    const cell = view.container.querySelector<HTMLElement>('td[data-date]')!
    const selected = cell.dataset.date!
    fireEvent.click(cell.querySelector('button')!)
    expect(useUIStore.getState().selectedDate).toBe(selected)
    expect(screen.getByText('Баланс пока неизвестен — операции и прошлые даты доступны.')).toBeInTheDocument()
    fireEvent.click(dayPanel().getByRole('button', { name: 'Добавить' }))
    expect(useUIStore.getState()).toMatchObject({ eventOpen: true, selectedDate: selected, editingOperation: null })
  })

  it('renders unknown daily amounts as a dash and keeps known zero totals', () => {
    const view = showDashboard()
    const cell = view.container.querySelector<HTMLElement>('td[data-date]')!
    const selected = cell.dataset.date!
    const money = { amount: 0, currency: 'RUB' as const }
    state.calendar.data = { summary: null, days: [{ date: selected, expected_balance: null, money_for_life: null, day_cost: money, income_total: money, required_total: money, optional_total: money, events: [] }] }
    view.rerender(<Dashboard />)
    fireEvent.click(cell.querySelector('button')!)
    const balanceLabel = screen.getByText('Баланс вечером')
    expect(balanceLabel.parentElement).toHaveTextContent('—')
    expect(balanceLabel.parentElement).not.toHaveTextContent('0 ₽')
    expect(dayPanel().getByRole('button', { name: 'Добавить' })).toBeEnabled()
  })
  it('refreshes across midnight and background resume without replacing the selected month or day', async () => {
    vi.useFakeTimers().setSystemTime(new Date('2026-11-30T20:59:59Z'))
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    const view = showDashboard()
    const title = () => view.container.querySelector('.fc-toolbar-title')!.textContent
    fireEvent.click(view.container.querySelector('.fc-prev-button')!)
    fireEvent.click(view.container.querySelector('td[data-date="2026-10-10"] button')!)
    const selectedMonth = title()
    await act(async () => { await vi.advanceTimersByTimeAsync(1000) })
    expect(invalidate).toHaveBeenCalledTimes(1)
    expect(title()).toBe(selectedMonth)
    expect(useUIStore.getState().selectedDate).toBe('2026-10-10')
    vi.setSystemTime(new Date('2026-12-07T07:00:00Z'))
    await act(async () => {
      window.dispatchEvent(new Event('pageshow'))
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(title()).toBe(selectedMonth)
    expect(useUIStore.getState().selectedDate).toBe('2026-10-10')
    fireEvent.click(view.container.querySelector('.fc-today-button')!)
    expect(title()).toMatch(/декабрь 2026/i)
    expect(view.container.querySelector<HTMLElement>('.fc-day-today')?.dataset.date).toBe('2026-12-07')
    expect(useUIStore.getState().selectedDate).toBe('2026-10-10')
  })
})

it('shows both overlapping plans once through the last day, keeping a changed price until the user leaves', () => {
  vi.useFakeTimers().setSystemTime(new Date('2026-08-02T10:00:00Z'))
  const confirm = vi.fn().mockReturnValueOnce(false).mockReturnValueOnce(true)
  vi.stubGlobal('confirm', confirm)
  const july = {
    ...occurrenceFixture, kind: 'EXPENSE' as const, comment: 'Warcraft', scheduled_date: '2026-07-30',
    date_to: '2026-08-02', amount_min: { amount: 130000, currency: 'RUB' as const },
    amount: { amount: 180000, currency: 'RUB' as const },
  }
  const august = { ...july, operation_id: 'august', comment: 'Книги', scheduled_date: '2026-08-01', date_to: '2026-08-03' }
  const days = ['01', '02', '03'].map(day => ({
    date: '2026-08-' + day, day_cost: occurrenceFixture.amount, events: day === '01' ? [august] : [],
  }))
  state.calendar.data = { summary: null, days, ongoing_ranges: [july, july] }
  const view = showDashboard()
  const dateButton = (day: string) => view.container.querySelector(`td[data-date="2026-08-${day}"] button`)!
  expect(dateButton('02')).toHaveAccessibleDescription('Продолжается период расхода')
  fireEvent.click(dateButton('02'))
  expect(screen.getAllByRole('article')).toHaveLength(2)
  expect(days[1].events).toEqual([])
  const game = within(screen.getByRole('article', { name: /Warcraft/ }))
  expect(game.getByText(/Срок/)).toHaveTextContent('30 июля 2026 – 2 августа 2026')
  expect(game.queryByText('Просрочено')).toBeNull()
  fireEvent.click(game.getByRole('button', { name: /Подтвердить исполнение/ }))
  const price = game.getByRole('textbox', { name: /Фактическая сумма/ })
  expect(price).toHaveFocus()
  fireEvent.change(price, { target: { value: '1350,99' } })
  fireEvent.click(dateButton('03'))
  expect(price).toHaveValue('1350,99')
  expect(useUIStore.getState().selectedDate).toBe('2026-08-02')
  fireEvent.click(dateButton('03'))
  expect(confirm).toHaveBeenCalledTimes(2)
  expect(screen.getAllByRole('article')).toHaveLength(1)
  expect(screen.getByRole('article', { name: /Книги/ })).toBeVisible()
})

describe('section navigation', () => {
  it('opens analytics on demand and preserves calendar selection and unsaved day input', async () => {
    const read = vi.fn(async () => new Response('', { status: 503 }))
    vi.stubGlobal('fetch', read)
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })))
    const view = showDashboard()
    const nav = within(screen.getByRole('navigation', { name: 'Разделы' }))
    const links = nav.getAllByRole('link')
    expect(links.map(link => link.textContent)).toEqual(['Календарь', 'Цели', 'Прогноз', 'Аналитика'])
    expect(nav.getByRole('link', { current: 'location' })).toHaveTextContent('Календарь')
    fireEvent.click(view.container.querySelector('.fc-prev-button')!)
    const title = view.container.querySelector('.fc-toolbar-title')!.textContent
    const cell = view.container.querySelector<HTMLButtonElement>('td.fc-day:not(.fc-day-other) button')!
    const date = cell.closest('td')!.dataset.date!
    const money = occurrenceFixture.amount
    const day = { date, expected_balance: money, money_for_life: money, day_cost: money, income_total: money, required_total: money, optional_total: money, events: [{ ...occurrenceFixture, scheduled_date: date }] }
    state.calendar.data = { summary: null, days: [day] }
    fireEvent.click(cell)
    fireEvent.click(dayPanel().getByRole('button', { name: 'Подтвердить исполнение' }))
    const field = screen.getByLabelText(/Фактические дата/)
    fireEvent.change(field, { target: { value: '2026-11-15T09:15' } })
    for (const link of [links[1], links[2], links[3], links[0]]) {
      if (link === links[3]) expect(read).not.toHaveBeenCalled()
      link.focus()
      fireEvent.click(link)
      expect(nav.getByRole('link', { current: 'location' })).toBe(link)
      expect(view.container.querySelector(link.getAttribute('href')!)).toHaveFocus()
    }
    await waitFor(() => expect(read).toHaveBeenCalledOnce())
    expect(read).toHaveBeenCalledWith('/api/v1/analytics', expect.objectContaining({ body: undefined }))
    expect(view.container.querySelector('.fc-toolbar-title')).toHaveTextContent(title!)
    expect(useUIStore.getState().selectedDate).toBe(date)
    expect(field).toHaveValue('2026-11-15T09:15')
  })
})
