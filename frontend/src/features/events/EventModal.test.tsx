import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { EventModal } from './EventModal'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { installSessionIsolation, currentSession } from '../../api/session'
import { queryKeys } from '../../api/hooks'
import { deferred, eventFixture, occurrenceFixture, userA } from '../../test/fixtures'
import { today } from '../../lib/dates'
import { productionCalendarFixture } from '../../test/productionCalendarFixture'

let client: QueryClient
let stop: () => void
beforeEach(() => {
  useAuthStore.getState().setAuth('token-A', userA)
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } } })
  stop = installSessionIsolation(client)
  client.setQueryData(queryKeys.events(currentSession().sessionId), { events: [] })
  client.setQueryData(queryKeys.categories(currentSession().sessionId), { categories: [{ id: eventFixture.id, name: 'Зарплата', kind: 'INCOME', is_default: true, system_code: 'SALARY' }] })
  client.setQueryData(queryKeys.productionCalendarYears(currentSession().sessionId), { available_years: [2024, 2025, 2026] })
  client.setQueryData(queryKeys.productionCalendar(currentSession().sessionId, 2026), productionCalendarFixture(2026))
  useUIStore.getState().setSelectedDate(today())
  useUIStore.getState().openEvent()
})
afterEach(() => { stop(); client.clear(); useAuthStore.getState().logout(); vi.unstubAllGlobals(); vi.restoreAllMocks(); vi.useRealTimers() })
const show = () => render(<QueryClientProvider client={client}><EventModal /></QueryClientProvider>)

describe('event entry and first occurrence confirmation', () => {
  it('submits valid manual money while the expanded helper month has native badInput validity', async () => {
    const fetchMock = vi.fn((url: string, init: RequestInit) => {
      if (init.method === 'POST') return Promise.resolve(Response.json({ ...eventFixture, ...JSON.parse(init.body as string) }))
      if (url.endsWith('/production-calendar')) return Promise.resolve(Response.json({ available_years: [2026] }))
      if (url.endsWith('/production-calendar/2026')) return Promise.resolve(Response.json(productionCalendarFixture(2026)))
      return Promise.resolve(Response.json(url.includes('/categories') ? { categories: [] } : { events: [] }))
    })
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.click(screen.getByLabelText('Доход'))
    fireEvent.change(screen.getByLabelText('Категория'), { target: { value: eventFixture.id } })
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '12345,67' } })
    fireEvent.click(screen.getByRole('button', { name: 'Калькулятор зарплаты' }))
    const month = screen.getByLabelText('Расчётный месяц') as HTMLInputElement
    fireEvent.change(month, { target: { value: '2026-01' } })
    // jsdom has no segmented month editor. Model Chrome's incomplete edit and
    // make the native form genuinely invalid; the independent e2e uses real keys.
    month.setCustomValidity('Не завершён ввод месяца помощника')
    vi.spyOn(month.validity, 'badInput', 'get').mockReturnValue(true)
    const form = screen.getByRole('button', { name: 'Сохранить' }).closest('form')!
    expect(month.validity.badInput).toBe(true)
    expect(form.checkValidity()).toBe(false)
    expect(form.noValidate).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const posts = fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')
    expect(posts).toHaveLength(1)
    expect(JSON.parse(posts[0][1].body as string)).toMatchObject({ kind: 'INCOME', amount: { amount: 1234567, currency: 'RUB' } })
  })

  it.each([
    { label: 'Сумма, ₽', value: '0', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Сумма, ₽', value: '-1', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Сумма, ₽', value: '1,001', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Сумма, ₽', value: '90071992547409,92', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Дата начала', value: '', error: 'Выберите корректную дату' },
    { label: 'Дата начала', value: '99999-01-01', error: 'Выберите корректную дату' },
    { label: 'День месяца', value: '0', recurrence: 'MONTHLY_ON_DAY', error: 'Укажите целый день от 1 до 31' },
    { label: 'День месяца', value: '32', recurrence: 'MONTHLY_ON_DAY', error: 'Укажите целый день от 1 до 31' },
    { label: 'День месяца', value: '1.5', recurrence: 'MONTHLY_ON_DAY', error: 'Укажите целый день от 1 до 31' },
    { label: 'Интервал, дней', value: '0', recurrence: 'EVERY_N_DAYS', error: 'Укажите целое безопасное число дней от 1' },
    { label: 'Интервал, дней', value: '1.5', recurrence: 'EVERY_N_DAYS', error: 'Укажите целое безопасное число дней от 1' },
    { label: 'Интервал, дней', value: '9007199254740992', recurrence: 'EVERY_N_DAYS', error: 'Укажите целое безопасное число дней от 1' },
    { label: 'Повторять до (необязательно)', value: '2026-01-14', recurrence: 'EVERY_N_DAYS', error: 'Выберите корректную дату не раньше начала серии' },
    { label: 'Повторять до (необязательно)', value: '99999-01-01', recurrence: 'EVERY_N_DAYS', error: 'Выберите корректную дату не раньше начала серии' },
  ])('does not call the API for invalid main field $label=$value despite noValidate', async ({ label, value, recurrence, error }) => {
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    useUIStore.getState().setSelectedDate('2026-01-15')
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1000' } })
    if (recurrence) fireEvent.change(screen.getByLabelText('Повторение'), { target: { value: recurrence } })
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
    const form = screen.getByRole('button', { name: 'Сохранить' }).closest('form')!
    expect(form.noValidate).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.getByText(error)).toBeInTheDocument())
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it.each(['start date', 'execution time'])('rejects a native partial main %s instead of reusing a stale RHF value or now', async (field) => {
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1000' } })
    if (field === 'execution time') fireEvent.change(screen.getByLabelText('Состояние первого вхождения'), { target: { value: 'CONFIRMED' } })
    const control = screen.getByLabelText(field === 'start date' ? 'Дата начала' : /Фактические дата и время/) as HTMLInputElement
    vi.spyOn(control.validity, 'badInput', 'get').mockReturnValue(true)
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.getByText('Завершите ввод даты или числа операции')).toBeInTheDocument())
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it.each([
    { type: 'MONTHLY_ON_DAY', label: 'День месяца', value: '1', field: 'day_of_month', expected: 1 },
    { type: 'MONTHLY_ON_DAY', label: 'День месяца', value: '31', field: 'day_of_month', expected: 31 },
    { type: 'EVERY_N_DAYS', label: 'Интервал, дней', value: '1', field: 'interval_days', expected: 1 },
  ])('sends valid recurrence boundary $type=$value', async ({ type, label, value, field, expected }) => {
    const fetchMock = vi.fn((url: string, init: RequestInit) => Promise.resolve(Response.json(init.method === 'POST'
      ? { ...eventFixture, ...JSON.parse(init.body as string), category_id: null }
      : url.includes('/categories') ? { categories: [] } : { events: [] })))
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1000' } })
    fireEvent.change(screen.getByLabelText('Повторение'), { target: { value: type } })
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const posts = fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')
    expect(posts).toHaveLength(1)
    expect(JSON.parse(posts[0][1].body as string).recurrence).toMatchObject({ type, [field]: expected })
  })

  it('does not submit a stale hidden end date after switching back to a single operation', async () => {
    const fetchMock = vi.fn((url: string, init: RequestInit) => Promise.resolve(Response.json(init.method === 'POST'
      ? { ...eventFixture, ...JSON.parse(init.body as string), category_id: null }
      : url.includes('/categories') ? { categories: [] } : { events: [] })))
    vi.stubGlobal('fetch', fetchMock)
    useUIStore.getState().setSelectedDate('2026-01-15')
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1000' } })
    fireEvent.change(screen.getByLabelText('Повторение'), { target: { value: 'EVERY_N_DAYS' } })
    fireEvent.change(screen.getByLabelText('Повторять до (необязательно)'), { target: { value: '2026-01-16' } })
    fireEvent.change(screen.getByLabelText('Повторение'), { target: { value: 'NONE' } })
    fireEvent.change(screen.getByLabelText('Дата начала'), { target: { value: '2026-02-01' } })
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const posts = fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')
    expect(posts).toHaveLength(1)
    expect(JSON.parse(posts[0][1].body as string).recurrence).toEqual({ type: 'NONE', start_date: '2026-02-01', day_of_month: null, interval_days: null, until_date: null })
  })

  it('saves manual salary money with an unavailable calendar and leaves its comment empty', async () => {
    const fetchMock = vi.fn((url: string, init: RequestInit) => {
      if (url.includes('/production-calendar')) return Promise.resolve(Response.json({ error: { code: 'PRODUCTION_CALENDAR_YEAR_UNAVAILABLE', message: 'Нет календаря' } }, { status: 404 }))
      if (init.method === 'POST') {
        const body = JSON.parse(init.body as string)
        return Promise.resolve(Response.json({ ...eventFixture, ...body }))
      }
      return Promise.resolve(Response.json(url.includes('/categories') ? { categories: [] } : { events: [] }))
    })
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.click(screen.getByLabelText('Доход'))
    fireEvent.change(screen.getByLabelText('Категория'), { target: { value: eventFixture.id } })
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '12345,67' } })
    fireEvent.click(screen.getByRole('button', { name: 'Калькулятор зарплаты' }))
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2100-01' } })
    await waitFor(() => expect(screen.getByText(/Проверенный календарь на 2100 год недоступен/)).toBeInTheDocument())
    expect(screen.getByRole('button', { name: 'Применить к сумме' })).toBeDisabled()
    const form = screen.getByRole('button', { name: 'Сохранить' }).closest('form')!
    expect(form.checkValidity()).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const posts = fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')
    expect(posts).toHaveLength(1)
    expect(posts[0][0]).toBe('/api/v1/events')
    expect(JSON.parse(posts[0][1].body as string)).toMatchObject({ amount: { amount: 1234567, currency: 'RUB' }, comment: '', kind: 'INCOME' })
  })
  it.each(['save after midnight', 'POST crosses midnight'])('materializes now before POST and preserves the same instant on retry: %s', async (scenario) => {
    const before = '2026-11-30T20:59:00.000Z'
    const after = '2026-11-30T21:01:00.000Z'
    vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date(before))
    useUIStore.getState().setSelectedDate('2026-11-30')
    const post = deferred<Response>()
    const created = { ...eventFixture, kind: 'EXPENSE', recurrence: { ...eventFixture.recurrence, start_date: '2026-11-30' } }
    let puts = 0
    const fetchMock = vi.fn((url: string, init: RequestInit) => {
      if (init.method === 'POST') return post.promise
      if (init.method === 'PUT') {
        puts++
        if (puts === 1) return Promise.reject(new TypeError('Confirmation response lost'))
        return Promise.resolve(Response.json({ ...occurrenceFixture, kind: 'EXPENSE', occurrence_date: '2026-11-30', status: 'CONFIRMED', effective_at: JSON.parse(init.body as string).effective_at, plan_restored: false }))
      }
      return Promise.resolve(Response.json(url.includes('/categories') ? { categories: [] } : { events: [created] }))
    })
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1500' } })
    fireEvent.change(screen.getByLabelText('Состояние первого вхождения'), { target: { value: 'CONFIRMED' } })
    expect(screen.getByLabelText('Фактические дата и время (Москва)', { exact: false })).toHaveValue('')
    expect(screen.getByText(/Без времени — исполнить сейчас, в момент нажатия/)).toBeInTheDocument()
    if (scenario === 'save after midnight') vi.setSystemTime(new Date(after))
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')).toHaveLength(1))
    // The original occurrence has become yesterday before POST and invalidation complete.
    vi.setSystemTime(new Date(after))
    await act(async () => { post.resolve(Response.json(created)); await post.promise })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Повторить подтверждение' })).toBeEnabled())
    const first = fetchMock.mock.calls.find(([, init]) => init.method === 'PUT')!
    const expectedInstant = scenario === 'save after midnight' ? after : before
    expect(JSON.parse(first[1].body as string)).toMatchObject({ status: 'CONFIRMED', effective_at: expectedInstant })
    expect(first[0]).toBe(`/api/v1/events/${created.id}/occurrences/2026-11-30`)
    vi.setSystemTime(new Date('2026-11-30T22:01:00.000Z'))
    fireEvent.click(screen.getByRole('button', { name: 'Повторить подтверждение' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const confirmations = fetchMock.mock.calls.filter(([, init]) => init.method === 'PUT')
    expect(confirmations).toHaveLength(2)
    expect(confirmations[1][1].body).toBe(first[1].body)
    expect(fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')).toHaveLength(1)
  })

  it('keeps the payment date and manual edits independent from the salary calculation', async () => {
    show()
    fireEvent.click(screen.getByLabelText('Доход'))
    fireEvent.change(screen.getByLabelText('Категория'), { target: { value: eventFixture.id } })
    fireEvent.click(screen.getByRole('button', { name: 'Калькулятор зарплаты' }))
    const date = screen.getByLabelText('Дата начала')
    const paymentDate = '2026-11-10'
    fireEvent.change(date, { target: { value: paymentDate } })
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '123' } })
    fireEvent.change(screen.getByLabelText('Оклад за полный месяц, ₽'), { target: { value: '100000' } })
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2026-01' } })
    fireEvent.change(screen.getByLabelText('Отработано рабочих дней'), { target: { value: '10' } })
    expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('123')
    fireEvent.click(screen.getByRole('button', { name: 'Применить к сумме' }))
    expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('66666,67')
    expect(date).toHaveValue(paymentDate)
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '48000,55' } })
    expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('48000,55')
    fireEvent.change(screen.getByLabelText('Отработано рабочих дней'), { target: { value: '0' } })
    fireEvent.click(screen.getByRole('button', { name: 'Применить к сумме' }))
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.getByText('Введите положительную сумму в допустимом диапазоне')).toBeInTheDocument())
  })

  it('retries only the same PUT after successful create and failed confirmation', async () => {
    let puts = 0
    const created = { ...eventFixture, kind: 'EXPENSE', recurrence: { ...eventFixture.recurrence, start_date: today() } }
    const fetchMock = vi.fn((url: string, init: RequestInit) => {
      if (init.method === 'POST') return Promise.resolve(Response.json(created))
      if (init.method === 'PUT') {
        puts++
        if (puts === 1) return Promise.reject(new TypeError('Failed to fetch'))
        return Promise.resolve(Response.json({ ...occurrenceFixture, kind: 'EXPENSE', occurrence_date: today(), status: 'CONFIRMED', effective_at: new Date().toISOString(), plan_restored: false }))
      }
      if (url.includes('/categories')) return Promise.resolve(Response.json({ categories: [] }))
      return Promise.resolve(Response.json({ events: [created] }))
    })
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '8700' } })
    fireEvent.change(screen.getByLabelText('Состояние первого вхождения'), { target: { value: 'CONFIRMED' } })
    fireEvent.click(screen.getByLabelText('Повседневная трата — из стоимости дня'))
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Повторить подтверждение' })).toBeEnabled())
    expect(screen.getByText(/Операция создана как план; подтверждение не завершено/)).toBeInTheDocument()
    expect(screen.queryByLabelText('Сумма, ₽')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Повторить подтверждение' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const posts = fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')
    const confirmations = fetchMock.mock.calls.filter(([, init]) => init.method === 'PUT')
    expect(posts).toHaveLength(1)
    expect(confirmations).toHaveLength(2)
    expect(confirmations[0][0]).toEqual(confirmations[1][0])
    expect(confirmations[0][1].body).toEqual(confirmations[1][1].body)
    expect(confirmations[0][0]).toBe(`/api/v1/events/${created.id}/occurrences/${today()}`)
    expect(JSON.parse(confirmations[0][1].body as string)).toEqual({ status: 'CONFIRMED', counts_toward_day_budget: true, effective_at: expect.any(String) })
  })

  it('permits only a plan for future operations', () => {
    show()
    fireEvent.change(screen.getByLabelText('Дата начала'), { target: { value: '9999-12-31' } })
    expect(screen.queryByRole('option', { name: 'Факт — уже исполнено' })).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Фактические дата и время (Москва)')).not.toBeInTheDocument()
  })
})
