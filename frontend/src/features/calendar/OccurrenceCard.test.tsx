import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { OccurrenceCard } from './OccurrenceCard'
import { occurrenceFixture, receipt, deferred, userA } from '../../test/fixtures'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { today } from '../../lib/dates'
import { queryKeys } from '../../api/hooks'
import { currentSession } from '../../api/session'

let client: QueryClient

function observeCalendar(version: string) {
  renderHook(() => useQuery({
    queryKey: queryKeys.calendar(currentSession().sessionId, '2026-11-01', '2026-11-30'),
    initialData: { version: occurrenceFixture.version },
    staleTime: Infinity,
    queryFn: async () => ({ version }),
  }), { wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider> })
}

beforeEach(() => { useAuthStore.getState().setAuth('A', userA); client = new QueryClient({ defaultOptions: { mutations: { retry: false } } }) })
afterEach(() => { client.clear(); useAuthStore.getState().logout(); vi.unstubAllGlobals(); vi.useRealTimers() })
describe('actions target a single occurrence', () => {
  it('names a preserved salary fact from its own category snapshot without loading its series', () => {
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    client.setQueryData(queryKeys.categories(currentSession().sessionId), { categories: [{ id: occurrenceFixture.event_id, name: 'Другое имя', kind: 'INCOME', is_default: true, system_code: 'SALARY' }] })
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={{ ...occurrenceFixture, category_id: occurrenceFixture.event_id, comment: '', status: 'CONFIRMED', series_deleted: true, plan_available: false }} /></QueryClientProvider>)
    expect(screen.getByText('Зарплата', { exact: true })).toBeInTheDocument()
    expect(screen.getByText(/Исходного плана нет/)).toBeInTheDocument()
    expect(fetchMock.mock.calls.every(([url]) => !(url as string).includes('/events'))).toBe(true)
  })
  it('captures now at confirmation after midnight and retries the same instant for an existing occurrence', async () => {
    vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-11-30T20:59:00.000Z'))
    const occurrence = { ...occurrenceFixture, scheduled_date: '2026-11-30' }
    let posts = 0
    const fetchMock = vi.fn((_url: string, _init: RequestInit) => {
      posts++
      if (posts === 1) return Promise.reject(new TypeError('Response lost'))
      return Promise.resolve(Response.json(receipt))
    })
    vi.stubGlobal('fetch', fetchMock)
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={occurrence} /></QueryClientProvider>)
    fireEvent.click(screen.getByRole('button', { name: 'Подтвердить исполнение' }))
    expect(screen.getByLabelText('Фактические дата и время (Москва)', { exact: false })).toHaveValue('')
    expect(screen.getByText(/Без времени — исполнить сейчас, в момент нажатия/)).toBeInTheDocument()
    vi.setSystemTime(new Date('2026-11-30T21:01:00.000Z'))
    fireEvent.click(screen.getByRole('button', { name: 'Подтвердить факт' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Повторить подтверждение' })).toBeEnabled())
    expect(JSON.parse(fetchMock.mock.calls[0][1].body as string)).toEqual({ operation_id: occurrence.operation_id, expected_version: '17', funding_aware: true, command_id: expect.any(String), fact: { goal_id: null, counts_toward_day_budget: false, effective_at: '2026-11-30T21:01:00.000Z' } })
    vi.setSystemTime(new Date('2026-11-30T22:01:00.000Z'))
    fireEvent.click(screen.getByRole('button', { name: 'Повторить подтверждение' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    expect(fetchMock.mock.calls[1][0]).toBe('/api/v1/operations/confirm')
    expect(fetchMock.mock.calls[1][1].body).toBe(fetchMock.mock.calls[0][1].body)
  })

  it.each(['confirm', 'unconfirm'])('does not navigate or promise a stale status when replaying %s after another edit', async action => {
    const unconfirm = action === 'unconfirm'
    const selected = unconfirm ? '2026-11-11' : '2026-11-10'
    useUIStore.getState().setSelectedDate(selected)
    const original = { ...occurrenceFixture, scheduled_date: '2026-11-10',
      ...(unconfirm ? { status: 'CONFIRMED' as const, effective_at: '2026-11-11T10:00:00Z' } : {}) }
    const fetchMock = vi.fn().mockRejectedValueOnce(new TypeError('Response lost'))
      .mockResolvedValueOnce(Response.json({ ...receipt, plan_restored: unconfirm }))
    vi.stubGlobal('fetch', fetchMock)
    const view = render(<QueryClientProvider client={client}><OccurrenceCard occurrence={original} /></QueryClientProvider>)
    if (unconfirm) fireEvent.click(screen.getByRole('button', { name: 'Снять подтверждение' }))
    else {
      fireEvent.click(screen.getByRole('button', { name: 'Подтвердить исполнение' }))
      fireEvent.change(screen.getByLabelText(/Фактические дата/), { target: { value: '2026-11-09T12:00' } })
      fireEvent.click(screen.getByRole('button', { name: 'Подтвердить факт' }))
    }
    const repeat = await screen.findByRole('button', { name: unconfirm ? 'Повторить действие' : 'Повторить подтверждение' })
    view.rerender(<QueryClientProvider client={client}><OccurrenceCard occurrence={{ ...original, version: '19', comment: 'Новые данные' }} /></QueryClientProvider>)
    fireEvent.click(repeat)
    await waitFor(() => expect(useUIStore.getState().notice).toContain('Исходная команда принята'))
    expect(useUIStore.getState().notice).not.toContain('План восстановлен')
    expect(useUIStore.getState().selectedDate).toBe(selected)
    expect(screen.getByText('Новые данные')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][1].body).toBe(fetchMock.mock.calls[1][1].body)
  })

  it('sends the original occurrence key, blocks repeated confirmation, and invalidates financial queries', async () => {
    const response = deferred<Response>()
    const fetchMock = vi.fn((_url: string, _init: RequestInit) => response.promise)
    vi.stubGlobal('fetch', fetchMock)
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    client.setQueryDefaults(queryKeys.savings(currentSession().sessionId), { staleTime: 'static' })
    client.setQueryData(queryKeys.savings(currentSession().sessionId), { goals: [], in_goals: occurrenceFixture.amount })
    const occurrence = { ...occurrenceFixture, scheduled_date: today(), kind: 'EXPENSE' as const }
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={occurrence} /></QueryClientProvider>)
    fireEvent.click(screen.getByRole('button', { name: 'Подтвердить исполнение' }))
    fireEvent.click(screen.getByLabelText('Повседневная трата — из стоимости дня'))
    fireEvent.click(screen.getByRole('button', { name: 'Подтвердить факт' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Подтверждаем…' })).toBeDisabled())
    fireEvent.click(screen.getByRole('button', { name: 'Подтверждаем…' }))
    expect(fetchMock).toHaveBeenCalledTimes(1)
    response.resolve(Response.json({ ...occurrence, status: 'CONFIRMED', effective_at: new Date().toISOString(), plan_restored: false }))
    await waitFor(() => expect(invalidate).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(screen.getByRole('article')).toHaveFocus())
    expect(fetchMock.mock.calls[0]).toMatchObject(['/api/v1/operations/confirm', { method: 'POST' }])
    expect(JSON.parse(fetchMock.mock.calls[0][1].body as string)).toEqual({ operation_id: occurrence.operation_id, expected_version: '17', funding_aware: true, command_id: expect.any(String), fact: { goal_id: null, counts_toward_day_budget: true, effective_at: expect.any(String) } })
  })
  it('explains when removing confirmation cannot restore a plan after recurrence changes', async () => {
    observeCalendar(receipt.version)
    const occurrence = { ...occurrenceFixture, status: 'CONFIRMED' as const, effective_at: '2026-11-15T09:00:00Z' }
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(Response.json(receipt))))
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={occurrence} /></QueryClientProvider>)
    fireEvent.click(screen.getByRole('button', { name: 'Снять подтверждение' }))
    await waitFor(() => expect(useUIStore.getState().notice).toBe('Подтверждение снято. Исходного плана больше нет.'))
  })
  it('allows unconfirming a preserved fact without editing it or recreating a plan', async () => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    observeCalendar(receipt.version)
    const operation = { ...occurrenceFixture, status: 'CONFIRMED' as const, series_deleted: true, plan_available: false, comment: 'Сохранённая сумма' }
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={operation} /></QueryClientProvider>)
    expect(screen.getByText('Сохранённая сумма')).toBeInTheDocument()
    expect(screen.getByText(/Исходного плана нет/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Изменить операцию/ })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Снять подтверждение' }))
    await waitFor(() => expect(useUIStore.getState().notice).toContain('Исходного плана больше нет'))
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/operations/unconfirm')
    expect(fetchMock).toHaveBeenCalledOnce()
  })

  it.each([
    ['PLANNED', 'Отменить план', 'cancel'],
    ['CANCELLED', 'Восстановить план', 'restore'],
    ['CONFIRMED', 'Снять подтверждение', 'unconfirm'],
  ] as const)('changes just the selected %s operation', async (status, label, action) => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ ...receipt, plan_restored: action !== 'cancel' }))
    vi.stubGlobal('fetch', fetchMock)
    observeCalendar(receipt.version)
    const operation = { ...occurrenceFixture, status, scheduled_date: '2026-07-10' }
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={operation} /></QueryClientProvider>)
    if (status !== 'PLANNED') expect(screen.queryByRole('button', { name: /^Изменить операцию/ })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: label }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce())
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/operations/' + action)
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ funding_aware: true, command_id: expect.any(String), operation_id: operation.operation_id, expected_version: '17' })
    if (action === 'unconfirm') {
      await waitFor(() => expect(useUIStore.getState().selectedDate).toBe('2026-07-10'))
      expect(useUIStore.getState().notice).toContain('План восстановлен')
    }
  })

  it.each(['CANCELLED', 'CONFIRMED'] as const)('does not promise to restore a missing plan for %s even if its original rule survives', status => {
    const operation = { ...occurrenceFixture, status, plan_available: false }
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={operation} /></QueryClientProvider>)
    expect(screen.getByText(/Исходного плана нет/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Восстановить план' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^Удалить операцию/ })).toBeEnabled()
    if (status === 'CONFIRMED') expect(screen.getByRole('button', { name: 'Снять подтверждение' })).toBeEnabled()
  })

  it('identifies edit and delete controls for plans with the same title by their full amounts', () => {
    const tickets = { ...occurrenceFixture, kind: 'EXPENSE' as const, comment: 'Билеты' }
    render(<QueryClientProvider client={client}>
      <OccurrenceCard occurrence={{ ...tickets, amount: { amount: 60000, currency: 'RUB' } }} />
      <OccurrenceCard occurrence={{ ...tickets, operation_id: tickets.event_id + ':2026-11-16', amount: { amount: 65001, currency: 'RUB' } }} />
    </QueryClientProvider>)
    for (const action of ['Изменить операцию', 'Удалить операцию']) {
      expect(screen.getByRole('button', { name: action + ' Билеты, 600\u00a0₽' })).toBeEnabled()
      expect(screen.getByRole('button', { name: action + ' Билеты, 650,01\u00a0₽' })).toBeEnabled()
    }
  })

  it('shows a future moved plan without confirmation and opens its independent editor', () => {
    const operation = { ...occurrenceFixture, scheduled_date: '9999-12-31' }
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={operation} /></QueryClientProvider>)
    expect(screen.queryByRole('button', { name: 'Подтвердить исполнение' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^Изменить операцию/ }))
    expect(useUIStore.getState().editingOperation).toEqual(operation)
  })

  it('does not confirm changed values or silently replace a partial execution time with now', async () => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ error: { code: 'STALE_VERSION', message: 'Conflict' } }, { status: 409 }))
    vi.stubGlobal('fetch', fetchMock)
    const operation = { ...occurrenceFixture, scheduled_date: '2026-01-10' }
    const view = render(<QueryClientProvider client={client}><OccurrenceCard occurrence={operation} /></QueryClientProvider>)
    fireEvent.click(screen.getByRole('button', { name: 'Подтвердить исполнение' }))
    const time = screen.getByLabelText(/Фактические дата и время/) as HTMLInputElement
    expect(time).toHaveFocus()
    const badInput = vi.spyOn(time.validity, 'badInput', 'get').mockReturnValue(true)
    fireEvent.click(screen.getByRole('button', { name: 'Подтвердить факт' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Завершите ввод')
    expect(fetchMock).not.toHaveBeenCalled()
    badInput.mockRestore()
    view.rerender(<QueryClientProvider client={client}><OccurrenceCard occurrence={{ ...operation, version: '22', comment: 'Изменённый план' }} /></QueryClientProvider>)
    fireEvent.click(screen.getByRole('button', { name: 'Подтвердить факт' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Данные изменились'))
    expect(JSON.parse(fetchMock.mock.calls[0][1].body).expected_version).toBe('17')
    expect(time).toHaveValue('2026-01-10T12:00')
    expect(screen.getByRole('button', { name: 'Подтвердить факт' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    expect(screen.getByText('Изменённый план')).toBeInTheDocument()
  })
})

describe('deleting one operation', () => {
  const operation = { ...occurrenceFixture, status: 'CONFIRMED' as const, kind: 'EXPENSE' as const, counts_toward_day_budget: true,
    effective_at: '2026-11-15T21:15:00Z', comment: 'Обед', amount: { amount: 20000, currency: 'RUB' as const } }
  const cost = { amount: 140000, currency: 'RUB' as const }
  const day = { date: '2026-11-16', expected_balance: null, money_for_life: null, day_cost: cost, events: [operation], income_total: cost, required_total: cost, optional_total: cost }
  function openDialog() {
    render(<QueryClientProvider client={client}><OccurrenceCard occurrence={operation} day={day} anchor="2026-11-16T08:00:00Z" /></QueryClientProvider>)
    const opener = screen.getByRole('button', { name: /^Удалить операцию/ })
    opener.focus()
    fireEvent.click(opener)
    return { opener, dialog: screen.getByRole('dialog', { name: 'Удалить операцию?' }) }
  }

  it('explains the execution day, amount, daily estimate and anchor, traps Tab and returns focus on Escape', () => {
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    const { opener, dialog } = openDialog()
    expect(dialog).toHaveTextContent('Обед · Расход 200 ₽ · 16 ноября 2026')
    expect(dialog).toHaveTextContent('без возврата плана')
    expect(dialog).toHaveTextContent('до последней сверки')
    expect(dialog).toHaveTextContent('1 200 ₽ → 1 400 ₽')
    expect(within(dialog).getByRole('button', { name: 'Отмена' })).toHaveFocus()
    const remove = within(dialog).getByRole('button', { name: 'Удалить' })
    remove.focus()
    fireEvent.keyDown(remove, { key: 'Tab' })
    expect(within(dialog).getByRole('button', { name: 'Закрыть' })).toHaveFocus()
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(opener).toHaveFocus()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('retries one deletion without unconfirming or restoring the plan and explains the result', async () => {
    const response = deferred<Response>()
    const fetchMock = vi.fn().mockReturnValueOnce(response.promise).mockResolvedValueOnce(Response.json(receipt))
    vi.stubGlobal('fetch', fetchMock)
    const { dialog } = openDialog()
    const remove = within(dialog).getByRole('button', { name: 'Удалить' })
    fireEvent.click(remove)
    fireEvent.click(remove)
    await waitFor(() => expect(remove).toBeDisabled())
    expect(fetchMock).toHaveBeenCalledOnce()
    response.reject(new TypeError('Response lost'))
    fireEvent.click(await screen.findByRole('button', { name: 'Повторить удаление' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual(['/api/v1/operations/delete', '/api/v1/operations/delete'])
    expect(fetchMock.mock.calls[0][1].body).toBe(fetchMock.mock.calls[1][1].body)
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ operation_id: operation.operation_id, expected_version: '17', funding_aware: true, command_id: expect.any(String) })
    expect(useUIStore.getState().notice).toContain('Исходная команда принята')
  })

  it('keeps the fact visible on overflow and lets the user close the confirmation', async () => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ error: { code: 'CALCULATION_OVERFLOW', message: 'Слишком большая сумма' } }, { status: 409 }))
    vi.stubGlobal('fetch', fetchMock)
    openDialog()
    fireEvent.click(screen.getByRole('button', { name: 'Удалить' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Слишком большая сумма')
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    expect(screen.getByText('Обед')).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledOnce()
  })
})
