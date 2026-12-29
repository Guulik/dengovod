import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { EventModal } from './EventModal'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { installSessionIsolation, currentSession } from '../../api/session'
import { queryKeys } from '../../api/hooks'
import { deferred, receipt, occurrenceFixture, userA, userB } from '../../test/fixtures'
import { today } from '../../lib/dates'
import { productionCalendarFixture } from '../../test/productionCalendarFixture'

let client: QueryClient
let stop: () => void
beforeEach(() => {
  useAuthStore.getState().setAuth('token-A', userA)
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } } })
  stop = installSessionIsolation(client)
  client.setQueryDefaults(queryKeys.savings(currentSession().sessionId), { staleTime: 'static' })
  client.setQueryDefaults(queryKeys.categories(currentSession().sessionId), { staleTime: 'static' })
  client.setQueryData(queryKeys.savings(currentSession().sessionId), { goals: [], in_goals: occurrenceFixture.amount })
  client.setQueryData(queryKeys.categories(currentSession().sessionId), { categories: [{ id: occurrenceFixture.event_id, name: 'Зарплата', kind: 'INCOME', is_default: true, system_code: 'SALARY' }] })
  client.setQueryData(queryKeys.productionCalendarYears(currentSession().sessionId), { available_years: [2024, 2025, 2026] })
  client.setQueryData(queryKeys.productionCalendar(currentSession().sessionId, 2026), productionCalendarFixture(2026))
  useUIStore.getState().setSelectedDate(today())
  useUIStore.getState().openEvent()
})
afterEach(() => { stop(); client.clear(); useAuthStore.getState().logout(); vi.unstubAllGlobals(); vi.restoreAllMocks(); vi.useRealTimers() })
const show = () => render(<QueryClientProvider client={client}><EventModal /></QueryClientProvider>)

describe('single operation editor', () => {
  it('preserves a long original CSV description when correcting a date', async () => {
    const comment = 'Б'.repeat(241)
    useUIStore.getState().openEvent({ ...occurrenceFixture, comment })
    const fetchMock = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Дата операции'), { target: { value: '2026-11-14' } })
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/v1/operations/edit', expect.anything()))
    expect(JSON.parse(fetchMock.mock.calls[0][1].body).plan).toMatchObject({ date: '2026-11-14', comment })
  })

  it('submits valid manual money while the expanded helper month has native badInput validity', async () => {
    const fetchMock = vi.fn((url: string, init: RequestInit) => {
      if (init.method === 'POST') return Promise.resolve(Response.json(receipt))
      if (url.endsWith('/production-calendar')) return Promise.resolve(Response.json({ available_years: [2026] }))
      if (url.endsWith('/production-calendar/2026')) return Promise.resolve(Response.json(productionCalendarFixture(2026)))
      return Promise.resolve(Response.json(url.includes('/categories') ? { categories: [] } : { events: [] }))
    })
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.click(screen.getByLabelText('Доход'))
    fireEvent.change(screen.getByLabelText('Категория'), { target: { value: occurrenceFixture.event_id } })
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
    expect(JSON.parse(posts[0][1].body as string).plan).toMatchObject({ kind: 'INCOME', amount: { amount: 1234567, currency: 'RUB' } })
  })

  it.each([
    { label: 'Сумма, ₽', value: '0', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Сумма, ₽', value: '-1', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Сумма, ₽', value: '1,001', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Сумма, ₽', value: '90071992547409,92', error: 'Введите положительную сумму в допустимом диапазоне' },
    { label: 'Дата операции', value: '', error: 'Выберите корректную дату' },
    { label: 'Дата операции', value: '99999-01-01', error: 'Выберите корректную дату' },
    { label: 'Дата операции', value: '0000-01-01', error: 'Выберите корректную дату' },
    { label: 'Дата операции', value: '0099-12-31', error: 'Проверьте год. Календарь поддерживает даты с 0100 года.' },
    { label: 'Дата операции', value: '2026-02-29', error: 'Выберите корректную дату' },
    { label: 'Комментарий', value: 'x'.repeat(241), error: 'Не больше 240 символов' },
    { label: 'Сумма, ₽', value: '', error: 'Введите положительную сумму в допустимом диапазоне' },
  ])('does not call the API for invalid main field $label=$value despite noValidate', async ({ label, value, error }) => {
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    useUIStore.getState().setSelectedDate('2026-01-15')
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1000' } })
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
    if (field === 'execution time') fireEvent.change(screen.getByLabelText('Состояние'), { target: { value: 'CONFIRMED' } })
    const control = screen.getByLabelText(field === 'start date' ? 'Дата операции' : /Фактические дата и время/) as HTMLInputElement
    vi.spyOn(control.validity, 'badInput', 'get').mockReturnValue(true)
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.getByText('Завершите ввод даты или числа операции')).toBeInTheDocument())
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it.each(['2026-01-31', '2028-02-29', '9999-12-31'])('sends only the selected date %s and a positive integer amount', async date => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    show()
    expect(screen.queryByLabelText('Повторение')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '0,01' } })
    fireEvent.change(screen.getByLabelText('Важность'), { target: { value: 'OPTIONAL' } })
    fireEvent.change(screen.getByLabelText('Дата операции'), { target: { value: date } })
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(useUIStore.getState().selectedDate).toBe(date)
    const posts = fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')
    expect(posts).toHaveLength(1)
    expect(JSON.parse(posts[0][1].body)).toEqual({
      funding_aware: true, command_id: expect.stringMatching(/^[a-f0-9-]{36}$/),
      plan: { goal_id: null, date, kind: 'EXPENSE', necessity: 'OPTIONAL', category_id: null, amount: { amount: 1, currency: 'RUB' }, comment: '' },
    })
  })

  it('saves manual salary money with an unavailable calendar and leaves its comment empty', async () => {
    const fetchMock = vi.fn((url: string, init: RequestInit) => {
      if (url.includes('/production-calendar')) return Promise.resolve(Response.json({ error: { code: 'PRODUCTION_CALENDAR_YEAR_UNAVAILABLE', message: 'Нет календаря' } }, { status: 404 }))
      if (init.method === 'POST') {
        return Promise.resolve(Response.json(receipt))
      }
      return Promise.resolve(Response.json(url.includes('/categories') ? { categories: [] } : { events: [] }))
    })
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.click(screen.getByLabelText('Доход'))
    fireEvent.change(screen.getByLabelText('Категория'), { target: { value: occurrenceFixture.event_id } })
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
    expect(posts[0][0]).toBe('/api/v1/operations/create')
    expect(JSON.parse(posts[0][1].body as string).plan).toMatchObject({ amount: { amount: 1234567, currency: 'RUB' }, comment: '', kind: 'INCOME' })
  })
  it.each([408, 429])('сохраняет UUID и исходное время факта при повторе после HTTP %i', async status => {
    const post = vi.fn().mockResolvedValueOnce(new Response('', { status })).mockResolvedValueOnce(Response.json(receipt))
    vi.stubGlobal('fetch', post)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '123,45' } })
    fireEvent.change(screen.getByLabelText('Состояние'), { target: { value: 'CONFIRMED' } })
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    const retry = await screen.findByRole('button', { name: 'Повторить сохранение' })
    expect(screen.getByLabelText('Сумма, ₽')).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Сохранить' })).not.toBeInTheDocument()
    fireEvent.click(retry)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(post).toHaveBeenCalledTimes(2)
    expect(JSON.parse(post.mock.calls[0][1].body)).toMatchObject({
      command_id: expect.any(String), fact: { effective_at: expect.any(String) },
    })
    expect(post.mock.calls[1][1].body).toBe(post.mock.calls[0][1].body)
  })

  it.each(['save after midnight', 'POST crosses midnight'])('materializes now before POST and preserves the same instant on retry: %s', async (scenario) => {
    const before = '2026-11-30T20:59:00.000Z'
    const after = '2026-11-30T21:01:00.000Z'
    vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date(before))
    useUIStore.getState().setSelectedDate('2026-11-30')
    const post = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValueOnce(post.promise).mockResolvedValueOnce(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1500' } })
    fireEvent.change(screen.getByLabelText('Состояние'), { target: { value: 'CONFIRMED' } })
    expect(screen.getByLabelText('Фактические дата и время (Москва)', { exact: false })).toHaveValue('')
    expect(screen.getByText(/Без времени — исполнить сейчас, в момент нажатия/)).toBeInTheDocument()
    if (scenario === 'save after midnight') vi.setSystemTime(new Date(after))
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')).toHaveLength(1))
    vi.setSystemTime(new Date(after))
    await act(async () => { post.reject(new TypeError('Response lost')) })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Повторить сохранение' })).toBeEnabled())
    const first = fetchMock.mock.calls[0]
    const expectedInstant = scenario === 'save after midnight' ? after : before
    expect(JSON.parse(first[1].body)).toMatchObject({ plan: { date: '2026-11-30' }, fact: { effective_at: expectedInstant } })
    expect(first[0]).toBe('/api/v1/operations/create')
    vi.setSystemTime(new Date('2026-11-30T22:01:00.000Z'))
    fireEvent.click(screen.getByRole('button', { name: 'Повторить сохранение' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(fetchMock.mock.calls[1][1].body).toBe(first[1].body)
    expect(useUIStore.getState().selectedDate).toBe('2026-11-30')
    expect(useUIStore.getState().notice).toContain('Исходная команда принята')
  })

  it('keeps the payment date and manual edits independent from the salary calculation', async () => {
    show()
    fireEvent.click(screen.getByLabelText('Доход'))
    fireEvent.change(screen.getByLabelText('Категория'), { target: { value: occurrenceFixture.event_id } })
    fireEvent.click(screen.getByRole('button', { name: 'Калькулятор зарплаты' }))
    const date = screen.getByLabelText('Дата операции')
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

  it('creates a marked fact atomically, blocks double submit and retries the identical body after losing the response', async () => {
    const post = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValueOnce(post.promise).mockResolvedValueOnce(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '8700' } })
    fireEvent.change(screen.getByLabelText('Состояние'), { target: { value: 'CONFIRMED' } })
    fireEvent.click(screen.getByLabelText('Повседневная трата — из стоимости дня'))
    const save = screen.getByRole('button', { name: 'Сохранить' })
    fireEvent.click(save)
    fireEvent.click(save)
    await waitFor(() => expect(save).toBeDisabled())
    expect(fetchMock).toHaveBeenCalledTimes(1)
    fireEvent.keyDown(save, { key: 'Escape' })
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    await act(async () => { post.reject(new TypeError('Response lost')) })
    const repeat = await screen.findByRole('button', { name: 'Повторить сохранение' })
    expect(screen.getByLabelText('Сумма, ₽')).toBeDisabled()
    expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('8700')
    fireEvent.click(repeat)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual(['/api/v1/operations/create', '/api/v1/operations/create'])
    expect(fetchMock.mock.calls[0][1].body).toBe(fetchMock.mock.calls[1][1].body)
    expect(JSON.parse(fetchMock.mock.calls[0][1].body).fact).toEqual({ goal_id: null, counts_toward_day_budget: true, effective_at: expect.any(String) })
  })

  it('keeps the selected transport category as late options replace the placeholder and on save', async () => {
    const transport = { id: userA.id, name: 'Транспорт', kind: 'EXPENSE', is_default: true }
    client.removeQueries({ queryKey: queryKeys.categories(currentSession().sessionId) })
    const categories = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValueOnce(categories.promise).mockResolvedValueOnce(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    useUIStore.getState().openEvent({ ...occurrenceFixture, kind: 'EXPENSE', category_id: transport.id })
    show()
    const select = screen.getByLabelText('Категория')
    expect(select).toHaveValue(transport.id)
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '620' } })
    await act(async () => categories.resolve(Response.json({ categories: [
      { ...transport, id: userB.id, name: 'Другое' }, transport,
    ] })))
    await screen.findByRole('option', { name: 'Транспорт' })
    expect(select).toHaveDisplayValue('Транспорт')
    expect(select).toHaveValue(transport.id)
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(JSON.parse(fetchMock.mock.calls[1][1].body).plan).toMatchObject({ category_id: transport.id, amount: { amount: 62000 } })
  })

  it('sends the original category when saving before the category list arrives', async () => {
    client.removeQueries({ queryKey: queryKeys.categories(currentSession().sessionId) })
    const categories = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValueOnce(categories.promise).mockResolvedValueOnce(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    useUIStore.getState().openEvent({ ...occurrenceFixture, category_id: userA.id })
    show()
    expect(screen.getByLabelText('Категория')).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(fetchMock.mock.calls[1][0]).toBe('/api/v1/operations/edit')
    expect(JSON.parse(fetchMock.mock.calls[1][1].body).plan.category_id).toBe(userA.id)
    categories.resolve(Response.json({ categories: [] }))
  })

  it.each(['missing', 'other kind'])('requires an explicit choice for a legacy category that is %s', async scenario => {
    const originalId = scenario === 'missing' ? userB.id : occurrenceFixture.event_id
    useUIStore.getState().openEvent({ ...occurrenceFixture, kind: 'EXPENSE', category_id: originalId })
    const fetchMock = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    show()
    const select = screen.getByLabelText('Категория')
    expect(select).toHaveValue(originalId)
    expect(select).toHaveDisplayValue('Категория недоступна')
    expect(screen.getByRole('alert')).toHaveTextContent('Выберите другую категорию')
    const save = screen.getByRole('button', { name: 'Сохранить' })
    expect(save).toBeDisabled()
    await act(async () => { fireEvent.submit(save.closest('form')!) })
    expect(fetchMock).not.toHaveBeenCalled()
    fireEvent.change(select, { target: { value: '' } })
    expect(save).toBeEnabled()
    fireEvent.click(save)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(JSON.parse(fetchMock.mock.calls[0][1].body).plan.category_id).toBeNull()
  })

  it('keeps the original category when switching the operation kind and back', () => {
    useUIStore.getState().openEvent({ ...occurrenceFixture, category_id: occurrenceFixture.event_id })
    show()
    expect(screen.getByLabelText('Категория')).toHaveDisplayValue('Зарплата')
    fireEvent.click(screen.getByLabelText('Расход'))
    expect(screen.getByLabelText('Категория')).toHaveDisplayValue('Категория недоступна')
    expect(screen.getByRole('button', { name: 'Сохранить' })).toBeDisabled()
    fireEvent.click(screen.getByLabelText('Доход'))
    expect(screen.getByLabelText('Категория')).toHaveDisplayValue('Зарплата')
    expect(screen.getByRole('button', { name: 'Сохранить' })).toBeEnabled()
  })

  it('edits the scheduled date from the calendar with the original identity and version even after a refresh', async () => {
    const selected = { ...occurrenceFixture, scheduled_date: '2026-11-18' }
    useUIStore.getState().openEvent(selected)
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ error: { code: 'CONFLICT', message: 'Conflict' } }, { status: 409 }))
    vi.stubGlobal('fetch', fetchMock)
    show()
    expect(screen.getByLabelText('Дата операции')).toHaveValue('2026-11-18')
    expect(screen.queryByLabelText('Состояние')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '1600,01' } })
    fireEvent.change(screen.getByLabelText('Дата операции'), { target: { value: '2026-11-19' } })
    act(() => {
      useUIStore.getState().setSelectedDate('2026-11-20')
      client.setQueryData(queryKeys.calendar(currentSession().sessionId, '2026-11-01', '2026-11-30'), { version: '20' })
    })
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Данные изменились')
    expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('1600,01')
    expect(screen.getByLabelText('Дата операции')).toHaveValue('2026-11-19')
    expect(screen.getByRole('button', { name: 'Сохранить' })).toBeDisabled()
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/operations/edit')
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({
      funding_aware: true, range_aware: true, command_id: expect.any(String), operation_id: selected.operation_id, expected_version: '17',
      plan: { goal_id: null, amount: { amount: 160001, currency: 'RUB' }, date: '2026-11-19', comment: 'Зарплата', category_id: null, kind: 'INCOME', necessity: 'REQUIRED' },
    })
  })

  it('does not close the new profile editor on a late successful save', async () => {
    const deferredPost = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValue(deferredPost.promise)
    vi.stubGlobal('fetch', fetchMock)
    show()
    fireEvent.change(screen.getByLabelText('Сумма, ₽'), { target: { value: '8700' } })
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce())
    act(() => useAuthStore.getState().setAuth('B', userB))
    act(() => useUIStore.getState().openEvent())
    await act(async () => { deferredPost.resolve(Response.json(receipt)) })
    expect(screen.getByLabelText('Сумма, ₽')).toHaveValue('')
    expect(useUIStore.getState().selectedDate).toBeNull()
  })

  it('permits only a plan for future operations', () => {
    show()
    fireEvent.change(screen.getByLabelText('Дата операции'), { target: { value: '9999-12-31' } })
    expect(screen.queryByRole('option', { name: 'Факт — уже исполнено' })).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Фактические дата и время (Москва)')).not.toBeInTheDocument()
  })
})

describe('expense estimates', () => {
  const amount = { amount: 180000, currency: 'RUB' as const }
  const amountMin = { amount: 130000, currency: 'RUB' as const }
  const ranged = {
    ...occurrenceFixture, kind: 'EXPENSE' as const, comment: 'Warcraft',
    amount, amount_min: amountMin, scheduled_date: '2026-07-28', date_to: '2026-07-31',
  }
  const change = (field: string, value: string) => fireEvent.change(screen.getByLabelText(field), { target: { value } })
  const toggle = (field: string) => fireEvent.click(screen.getByLabelText(field))
  const save = () => fireEvent.click(screen.getByRole('button', { name: 'Сохранить' }))
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-07-27T10:00:00Z'))
    useUIStore.getState().setSelectedDate(ranged.scheduled_date)
  })

  it.each([
    { price: true, period: false },
    { price: false, period: true },
    { price: true, period: true },
  ])('saves one expense with price range $price and period $period', async ({ price, period }) => {
    const post = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', post)
    show()
    change('Сумма, ₽', '1 800')
    change('Комментарий', 'Warcraft')
    if (price) {
      toggle('Диапазон суммы')
      expect(screen.getByLabelText('Сумма до, ₽')).toHaveValue('1 800')
      change('Сумма от, ₽', '1300')
    }
    if (period) {
      toggle('Период')
      expect(screen.getByLabelText('Начало периода')).toHaveValue(ranged.scheduled_date)
      change('Конец периода', ranged.date_to)
    }
    expect(screen.getByText(/^В прогнозе с/).closest('[role="status"]')).toHaveTextContent('В прогнозе с 28 июля 2026 один раз учтём 1 800 ₽. Фактический остаток не изменится.')
    save()
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(post).toHaveBeenCalledTimes(1)
    expect(post.mock.calls[0][0]).toBe('/api/v1/operations/create')
    expect(JSON.parse(post.mock.calls[0][1].body)).toEqual({
      command_id: expect.any(String), funding_aware: true,
      plan: {
        date: ranged.scheduled_date, amount, kind: 'EXPENSE', necessity: 'REQUIRED',
        ...(price && { amount_min: amountMin }), ...(period && { date_to: ranged.date_to }),
        category_id: null, comment: 'Warcraft', goal_id: null,
      },
    })
  })

  it.each([
    ['Сумма от, ₽', '', /Введите положительную/],
    ['Сумма от, ₽', '0', /Введите положительную/],
    ['Сумма от, ₽', '0.001', /Введите положительную/],
    ['Сумма от, ₽', '90071992547409,92', /Введите положительную/],
    ['Сумма от, ₽', '1800', /Минимум должен/],
    ['Сумма от, ₽', '1800,01', /Минимум должен/],
    ['Конец периода', '', /Выберите дату окончания/],
    ['Конец периода', '2026-02-29', /Выберите дату окончания/],
    ['Конец периода', '2026-07-28', /Конец периода должен/],
    ['Конец периода', '2026-07-27', /Конец периода должен/],
  ] as const)('rejects invalid %s = %s, hides estimate and focuses the error', async (field, value, error) => {
    const post = vi.fn()
    vi.stubGlobal('fetch', post)
    useUIStore.getState().openEvent(ranged)
    show()
    const input = screen.getByLabelText(field)
    change(field, value)
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    save()
    expect(await screen.findByText(error)).toBeVisible()
    await waitFor(() => expect(input).toHaveFocus())
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(post).not.toHaveBeenCalled()
  })

  it('keeps unsupported years visible in both fields until corrected and accepts the first supported day', async () => {
    const post = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', post)
    show()
    toggle('Период')
    change('Комментарий', 'Warcraft')
    change('Сумма, ₽', '1800')
    change('Начало периода', '0001-12-30')
    change('Конец периода', '0099-12-31')
    const start = screen.getByLabelText('Начало периода')
    const end = screen.getByLabelText('Конец периода')
    expect(start).toHaveAttribute('min', '0100-01-01')
    expect(end).toHaveAttribute('min', '0100-01-01')
    save()
    expect(await screen.findAllByText(/Проверьте год/)).toHaveLength(2)
    expect(start).toHaveValue('0001-12-30')
    expect(end).toHaveValue('0099-12-31')
    expect(screen.getByLabelText('Комментарий')).toHaveValue('Warcraft')
    expect(post).not.toHaveBeenCalled()
    fireEvent.change(start, { target: { value: '0100-01-01' } })
    fireEvent.change(end, { target: { value: '0100-01-02' } })
    await waitFor(() => expect(screen.queryByText(/Проверьте год/)).not.toBeInTheDocument())
    save()
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    expect(JSON.parse(post.mock.calls[0][1].body).plan).toMatchObject({ date: '0100-01-01', date_to: '0100-01-02', comment: 'Warcraft' })
  })

  it('rejects a partially typed native end date even when the previous date is still valid', async () => {
    const post = vi.fn()
    vi.stubGlobal('fetch', post)
    useUIStore.getState().openEvent(ranged)
    show()
    const end = screen.getByLabelText('Конец периода') as HTMLInputElement
    vi.spyOn(end.validity, 'badInput', 'get').mockReturnValue(true)
    save()
    expect(await screen.findByRole('alert')).toHaveTextContent('Завершите ввод даты или числа операции')
    expect(post).not.toHaveBeenCalled()
  })

  it('uses the end date for overdue free-money plans and does not promise a future deduction', () => {
    useUIStore.getState().openEvent({ ...ranged, scheduled_date: '2026-07-24', date_to: today() })
    show()
    expect(screen.getByRole('status')).toHaveTextContent('один раз учтём 1 800 ₽')
    change('Конец периода', '2026-07-26')
    expect(screen.getByRole('status')).toHaveTextContent('Прогноз свободных денег не учитывает этот расход')
  })

  it('revalidates both comparisons after changing the start and maximum, retries the same edit down to a kopeck', async () => {
    const post = vi.fn().mockRejectedValueOnce(new TypeError('lost')).mockResolvedValueOnce(Response.json(receipt))
    vi.stubGlobal('fetch', post)
    useUIStore.getState().openEvent(ranged)
    show()
    change('Сумма от, ₽', '90071992547409,90')
    change('Конец периода', '2026-07-27')
    save()
    expect(await screen.findByText(/Минимум должен/)).toBeVisible()
    expect(screen.getByText(/Конец периода должен/)).toBeVisible()
    change('Сумма до, ₽', '90071992547409.91')
    change('Начало периода', '2026-07-26')
    await waitFor(() => expect(screen.queryByText(/Минимум должен|Конец периода должен/)).not.toBeInTheDocument())
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
    fireEvent.click(screen.getByRole('button', { name: 'Продолжить ввод' }))
    save()
    const retry = await screen.findByRole('button', { name: 'Повторить сохранение' })
    expect(screen.getByLabelText('Сумма от, ₽')).toBeDisabled()
    expect(screen.getByLabelText('Конец периода')).toBeDisabled()
    expect(post.mock.calls[0][0]).toBe('/api/v1/operations/edit')
    expect(JSON.parse(post.mock.calls[0][1].body)).toMatchObject({
      range_aware: true, expected_version: ranged.version, operation_id: ranged.operation_id,
      plan: { date: '2026-07-26', date_to: '2026-07-27', amount: { amount: Number.MAX_SAFE_INTEGER }, amount_min: { amount: Number.MAX_SAFE_INTEGER - 1 } },
    })
    fireEvent.click(retry)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(post.mock.calls[1][1].body).toBe(post.mock.calls[0][1].body)
  })

  it('can remove both bounds on edit, retaining the start and maximum', async () => {
    const post = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', post)
    useUIStore.getState().openEvent(ranged)
    show()
    expect(screen.getByLabelText('Сумма от, ₽')).toHaveValue('1300')
    expect(screen.getByLabelText('Конец периода')).toHaveValue('2026-07-31')
    toggle('Период')
    toggle('Диапазон суммы')
    save()
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    const body = JSON.parse(post.mock.calls[0][1].body)
    expect(body.range_aware).toBe(true)
    expect(body.plan).toEqual({ date: ranged.scheduled_date, amount, comment: 'Warcraft', kind: 'EXPENSE', necessity: 'REQUIRED', goal_id: null, category_id: null })
  })

  it.each(['INCOME', 'CONFIRMED'])('retains draft bounds across switches and omits them for %s', async mode => {
    const post = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', post)
    useUIStore.getState().setSelectedDate(today())
    show()
    toggle('Диапазон суммы')
    toggle('Период')
    change('Сумма от, ₽', '1300,01')
    change('Сумма до, ₽', '1800')
    change('Конец периода', ranged.date_to)
    const switchMode = () => mode === 'INCOME' ? toggle('Доход') : change('Состояние', 'CONFIRMED')
    switchMode()
    expect(screen.queryByLabelText('Период')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Диапазон суммы')).not.toBeInTheDocument()
    if (mode === 'INCOME') toggle('Расход')
    else change('Состояние', 'PLANNED')
    expect(screen.getByLabelText('Сумма от, ₽')).toHaveValue('1300,01')
    expect(screen.getByLabelText('Конец периода')).toHaveValue(ranged.date_to)
    change('Сумма от, ₽', '0')
    switchMode()
    save()
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    const body = JSON.parse(post.mock.calls[0][1].body)
    expect(body.plan).toMatchObject({ amount, kind: mode === 'INCOME' ? 'INCOME' : 'EXPENSE' })
    expect(body.plan).not.toHaveProperty('amount_min')
    expect(body.plan).not.toHaveProperty('date_to')
    expect(Boolean(body.fact)).toBe(mode === 'CONFIRMED')
  })

  it('previews a goal using only the start and maximum, then saves both bounds with the same source', async () => {
    const fetchMock = vi.fn(async (url: string, _init: RequestInit) => url.endsWith('/savings/preview')
      ? Response.json({ forecast: { ...amount, amount: 120000 }, plans: [] })
      : Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    client.setQueryData(queryKeys.savings(currentSession().sessionId), {
      version: 'state:17', financial_date: today(),
      goals: [{ id: userA.id, name: 'Игры', balance: { ...amount, amount: 300000 }, archived_at: null }],
    })
    useUIStore.getState().openEvent({ ...ranged, planned_goal_id: userA.id })
    show()
    expect(await screen.findByText(/Прогноз на 28 июля/)).toHaveTextContent('1 200 ₽')
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/savings/preview')
    expect(JSON.parse(fetchMock.mock.calls[0][1].body as string)).toEqual({
      goal_id: userA.id, expected_version: 'state:17', operation_id: ranged.operation_id,
      scheduled_date: ranged.scheduled_date, amount: amount.amount, necessity: 'REQUIRED',
    })
    change('Сумма от, ₽', '1300,05')
    change('Конец периода', '2026-08-01')
    expect(screen.getByText(/План ·/)).toHaveTextContent(/1 августа 2026.*1 300,05/)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    save()
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const edits = fetchMock.mock.calls.filter(([url]) => url.endsWith('/operations/edit'))
    expect(edits).toHaveLength(1)
    expect(JSON.parse(edits[0][1].body as string).plan).toMatchObject({
      goal_id: userA.id, amount, amount_min: { amount: 130005 }, date: ranged.scheduled_date, date_to: '2026-08-01',
    })
  })
})
