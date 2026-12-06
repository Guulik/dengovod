import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SalaryCalculator } from './SalaryCalculator'
import { useAuthStore } from '../../stores/authStore'
import { currentSession, installSessionIsolation } from '../../api/session'
import { productionCalendarFixture } from '../../test/productionCalendarFixture'
import { deferred, userA, userB } from '../../test/fixtures'

let client: QueryClient
let stop: () => void
beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-01-15T09:00:00Z'))
  useAuthStore.getState().setAuth('A', userA)
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  stop = installSessionIsolation(client)
  vi.stubGlobal('fetch', vi.fn((url: string) => Promise.resolve(Response.json(url.endsWith('/production-calendar') ? { available_years: [2024, 2025, 2026] } : productionCalendarFixture(Number(url.slice(-4)))))))
})
afterEach(() => { cleanup(); stop(); client.clear(); useAuthStore.getState().logout(); vi.unstubAllGlobals(); vi.restoreAllMocks(); vi.useRealTimers() })
const applyButton = () => screen.getByRole('button', { name: 'Применить к сумме' })
const expand = async () => {
  fireEvent.click(screen.getByRole('button', { name: 'Калькулятор зарплаты' }))
  await waitFor(() => expect(screen.getByText(/Норма месяца: \d+ рабочих/)).toBeInTheDocument())
}
const show = (apply = vi.fn()) => {
  const view = render(<QueryClientProvider client={client}><SalaryCalculator onApply={apply} /></QueryClientProvider>)
  return { view, apply }
}

describe('production salary input helper', () => {
  it('starts collapsed, applies explicitly and preserves all input through collapse', async () => {
    const { apply } = show()
    const toggle = screen.getByRole('button', { name: 'Калькулятор зарплаты' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(document.getElementById(toggle.getAttribute('aria-controls')!)).toHaveAttribute('hidden')
    expect(fetch).not.toHaveBeenCalled()
    await expand()
    fireEvent.change(screen.getByLabelText('Оклад за полный месяц, ₽'), { target: { value: '100000' } })
    fireEvent.change(screen.getByLabelText('Отработано рабочих дней'), { target: { value: '10' } })
    expect(screen.getByText(/Итого: 66\s*666,67/)).toBeInTheDocument()
    expect(apply).not.toHaveBeenCalled()
    fireEvent.click(applyButton())
    expect(apply).toHaveBeenLastCalledWith(6666667)
    fireEvent.change(screen.getByLabelText('Как указать отработанные дни'), { target: { value: 'dates' } })
    expect(screen.getAllByRole('checkbox')).toHaveLength(31)
    expect(screen.getByRole('checkbox', { name: '2026-01-09: Выходной' })).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: '2026-01-12: Рабочий' }))
    fireEvent.click(screen.getByRole('checkbox', { name: '2026-01-13: Рабочий' }))
    fireEvent.click(toggle)
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    fireEvent.click(toggle)
    expect(screen.getByLabelText('Оклад за полный месяц, ₽')).toHaveValue('100000')
    expect(screen.getByLabelText('Как указать отработанные дни')).toHaveValue('dates')
    expect(screen.getByRole('checkbox', { name: '2026-01-12: Рабочий' })).toBeChecked()
    fireEvent.click(applyButton())
    expect(apply).toHaveBeenLastCalledWith(1333333)
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2024-02' } })
    await waitFor(() => expect(screen.getByText(/Норма месяца: 20 рабочих/)).toBeInTheDocument())
    expect(screen.getAllByRole('checkbox')).toHaveLength(29)
    expect(screen.queryAllByRole('checkbox', { checked: true })).toHaveLength(0)
    fireEvent.change(screen.getByLabelText('Как указать отработанные дни'), { target: { value: 'count' } })
    expect(screen.getByLabelText('Отработано рабочих дней')).toHaveValue('0')
    fireEvent.click(applyButton())
    expect(apply).toHaveBeenLastCalledWith(0)
  })

  it('uses shortened working Saturdays and rejects a nonworking transferred day', async () => {
    show()
    await expand()
    fireEvent.change(screen.getByLabelText('Оклад за полный месяц, ₽'), { target: { value: '100000' } })
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2025-11' } })
    fireEvent.change(screen.getByLabelText('Как указать отработанные дни'), { target: { value: 'dates' } })
    await waitFor(() => expect(screen.getByRole('checkbox', { name: '2025-11-01: Сокращённый' })).toBeEnabled())
    expect(screen.getByRole('checkbox', { name: '2025-11-03: Выходной' })).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: '2025-11-01: Сокращённый' }))
    expect(screen.getByText(/1 из 20 дн/)).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2024-04' } })
    await waitFor(() => expect(screen.getByRole('checkbox', { name: '2024-04-27: Рабочий' })).toBeEnabled())
  })

  it('never lets invalid helper input or an unavailable year block native validation of manual money', async () => {
    const submit = vi.fn((event) => event.preventDefault())
    render(<QueryClientProvider client={client}><form aria-label="Операция" onSubmit={submit}><input aria-label="Ручная сумма" required defaultValue="123" /><SalaryCalculator onApply={vi.fn()} /><button type="submit">Сохранить операцию</button></form></QueryClientProvider>)
    await expand()
    fireEvent.change(screen.getByLabelText('Оклад за полный месяц, ₽'), { target: { value: '100000' } })
    for (const value of ['-1', '1.5', '16', '1e3']) {
      fireEvent.change(screen.getByLabelText('Отработано рабочих дней'), { target: { value } })
      expect(applyButton()).toBeDisabled()
      expect((screen.getByRole('form') as HTMLFormElement).checkValidity()).toBe(true)
    }
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(Response.json({ error: { code: 'PRODUCTION_CALENDAR_YEAR_UNAVAILABLE', message: 'Год не опубликован' } }, { status: 404 }))))
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2100-02' } })
    await waitFor(() => expect(screen.getByText(/Проверенный календарь на 2100 год недоступен/)).toBeInTheDocument())
    expect(applyButton()).toBeDisabled()
    expect((screen.getByRole('form') as HTMLFormElement).checkValidity()).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить операцию' }))
    expect(submit).toHaveBeenCalledTimes(1)
  })

  it.each(['missing', 'wrong-year', 'unverified'])('blocks %s responses without a weekday fallback', async (problem) => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const calendar = productionCalendarFixture(problem === 'wrong-year' ? 2025 : 2026)
    if (problem === 'missing') calendar.days.pop()
    if (problem === 'unverified') (calendar as { status: string }).status = 'CANDIDATE'
    vi.stubGlobal('fetch', vi.fn((url: string) => Promise.resolve(Response.json(url.endsWith('/production-calendar') ? { available_years: [2026] } : calendar))))
    show()
    fireEvent.click(screen.getByRole('button', { name: 'Калькулятор зарплаты' }))
    fireEvent.change(screen.getByLabelText('Оклад за полный месяц, ₽'), { target: { value: '100000' } })
    fireEvent.change(screen.getByLabelText('Отработано рабочих дней'), { target: { value: '10' } })
    await waitFor(() => expect(screen.getByText('Производственный календарь недоступен. Введите сумму вручную.')).toBeInTheDocument())
    expect(applyButton()).toBeDisabled()
  })

  it('ignores a delayed previous-year response after selecting a different year', async () => {
    const old = deferred<Response>()
    let oldSignal: AbortSignal | null | undefined
    vi.stubGlobal('fetch', vi.fn((url: string, init: RequestInit) => {
      if (url.endsWith('/2025')) { oldSignal = init.signal; return old.promise }
      return Promise.resolve(Response.json(url.endsWith('/production-calendar') ? { available_years: [2024, 2025, 2026] } : productionCalendarFixture(Number(url.slice(-4)))))
    }))
    show()
    await expand()
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2025-02' } })
    await waitFor(() => expect(oldSignal).toBeDefined())
    expect(applyButton()).toBeDisabled()
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2024-02' } })
    await waitFor(() => expect(screen.getByText(/Норма месяца: 20 рабочих/)).toBeInTheDocument())
    expect(oldSignal?.aborted).toBe(true)
    await act(async () => { old.resolve(Response.json(productionCalendarFixture(2025))); await old.promise })
    expect(screen.getByLabelText('Расчётный месяц')).toHaveValue('2024-02')
    expect(screen.getByText(/2024 год · Норма месяца: 20/)).toBeInTheDocument()
  })

  it('cancels the old session calendar and keeps the next session query private', async () => {
    const old = deferred<Response>()
    let signal: AbortSignal | null | undefined
    vi.stubGlobal('fetch', vi.fn((url: string, init: RequestInit) => {
      if (url.endsWith('/production-calendar')) return Promise.resolve(Response.json({ available_years: [2026] }))
      if ((init.headers as Record<string, string>).Authorization === 'Bearer A') { signal = init.signal; return old.promise }
      return Promise.resolve(Response.json(productionCalendarFixture(2026)))
    }))
    const { view } = show()
    fireEvent.click(screen.getByRole('button', { name: 'Калькулятор зарплаты' }))
    await waitFor(() => expect(signal).toBeDefined())
    act(() => useAuthStore.getState().setAuth('B', userB))
    await waitFor(() => expect(screen.getByText(/Норма месяца: 15 рабочих/)).toBeInTheDocument())
    expect(signal?.aborted).toBe(true)
    await act(async () => { old.resolve(Response.json(productionCalendarFixture(2026))); await old.promise })
    expect(client.getQueryCache().findAll().every((query) => query.queryKey[1] === currentSession().sessionId)).toBe(true)
    view.unmount()
  })

  it('uses a valid year even if the year catalogue fails, and blocks a valid zero monthly norm', async () => {
    const calendar = productionCalendarFixture(2026)
    calendar.days.filter((day) => day.date.startsWith('2026-01')).forEach((day) => { day.type = 'DAY_OFF'; day.holiday_title = null })
    calendar.months[0] = { month: 1, working_days: 0, shortened_days: 0 }
    vi.stubGlobal('fetch', vi.fn((url: string) => Promise.resolve(url.endsWith('/production-calendar')
      ? Response.json({ error: { code: 'PRODUCTION_CALENDAR_UNAVAILABLE', message: 'Список недоступен' } }, { status: 503 })
      : Response.json(calendar))))
    show()
    await expand()
    fireEvent.change(screen.getByLabelText('Оклад за полный месяц, ₽'), { target: { value: '100000' } })
    expect(screen.getByText(/Норма месяца: 0 рабочих/)).toBeInTheDocument()
    expect(screen.getByText('Нет положительной нормы рабочих дней')).toBeInTheDocument()
    expect(applyButton()).toBeDisabled()
    fireEvent.change(screen.getByLabelText('Расчётный месяц'), { target: { value: '2026-02' } })
    fireEvent.change(screen.getByLabelText('Отработано рабочих дней'), { target: { value: '19' } })
    expect(applyButton()).toBeEnabled()
    expect(screen.getByText(/Итого: 100\s*000/)).toBeInTheDocument()
  })
})
