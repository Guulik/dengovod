import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { queryKeys } from '../../api/hooks'
import { installSessionIsolation } from '../../api/session'
import { usePwaState } from '../../pwa/state'
import { useAuthStore } from '../../stores/authStore'
import { deferred, userA, userB } from '../../test/fixtures'
import { AnalyticsPanel } from './AnalyticsPanel'
import type { Report } from './report'

const report: Report = {
  month: '2026-02', today: '2026-02-02', through: '2026-02-02', days: 2,
  income_kopecks: 10_000, expenses_kopecks: 1501, daily_kopecks: 751,
  savings_percent: '85.0', surplus_kopecks: 8499,
  plan: { income_kopecks: 10_000, expenses_kopecks: 3000, matched: 1, compared: 2, without_plan: 0, accuracy_percent: '50.0' },
  categories: [{ name: 'Транспорт', amount_kopecks: 1501, percent: '100.0' }],
  largest: [
    { category: 'Транспорт', amount_kopecks: 1000, comment: 'Такси', date: '2026-02-02' },
    { category: 'Транспорт', amount_kopecks: 501, comment: 'Метро', date: '2026-02-01' },
  ],
  trend: [
    { month: '2026-01', expenses_kopecks: 0, capital_kopecks: null, in_goals_kopecks: 0 },
    { month: '2026-02', expenses_kopecks: 1501, capital_kopecks: 8499, in_goals_kopecks: 2000 },
  ],
}
const empty: Report = {
  ...report, through: '2026-01-31', month: '2026-01', days: 31,
  income_kopecks: 0, expenses_kopecks: 0, daily_kopecks: null, surplus_kopecks: 0, savings_percent: null,
  plan: { income_kopecks: 0, expenses_kopecks: 0, matched: 0, compared: 0, without_plan: 0, accuracy_percent: null },
  categories: [], largest: [], trend: [report.trend[0]],
}

let client: QueryClient
let stop: () => void
let reads: string[]
let requests: RequestInit[]
let respond: () => Promise<Response>
beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useAuthStore.getState().setAuth('first', userA)
  stop = installSessionIsolation(client)
  reads = []
  requests = []
  respond = async () => Response.json(report)
  vi.stubGlobal('fetch', vi.fn((path: string, request: RequestInit) => {
    reads.push(path)
    requests.push(request)
    return respond()
  }))
})

afterEach(() => {
  stop()
  client.clear()
  act(() => useAuthStore.getState().logout())
  act(() => usePwaState.setState({ offline: false }))
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const button = (name: string) => screen.getByRole('button', { name })
const select = (value: string) => fireEvent.change(screen.getByLabelText('Месяц отчёта'), { target: { value } })

function openReport() {
  render(<QueryClientProvider client={client}><AnalyticsPanel /></QueryClientProvider>)
  expect(button('Аналитика')).toHaveAttribute('aria-expanded', 'false')
  expect(reads).toEqual([])
  fireEvent.click(button('Аналитика'))
}

it('shows recorded data, rounding, missing values and plan independently without writing', async () => {
  openReport()
  expect(await screen.findByText('Такси')).toBeVisible()
  expect(screen.getByText('7,51 ₽')).toBeVisible()
  expect(screen.getByText('85 %')).toBeVisible()
  expect(screen.getByText('Транспорт · 100 %')).toBeVisible()
  expect(screen.getByText(/50 % \(1 из 2\)/)).toBeVisible()
  expect(screen.getByText('Нет сверки')).toBeVisible()
  expect(screen.getByLabelText('Месяц отчёта')).toHaveValue('2026-02')
  const waiting = deferred<Response>()
  respond = () => waiting.promise
  select('2026-01')
  expect(screen.queryByText('Такси')).toBeNull()
  expect(screen.getByText('Собираем отчёт…')).toBeVisible()
  await act(async () => waiting.resolve(Response.json(empty)))
  expect(await screen.findByText(/Пока нет подтверждённых расходов/)).toBeVisible()
  expect(screen.getByText('Нет доходов')).toBeVisible()
  expect(screen.queryByText('85 %')).toBeNull()
  select('')
  expect(screen.getByRole('alert')).toHaveTextContent('Укажите месяц и год')
  expect(screen.queryByText('Нет доходов')).toBeNull()
  respond = async () => Response.json(report)
  fireEvent.click(button('Текущий месяц'))
  expect(await screen.findByText('Такси')).toBeVisible()
  expect(reads).toEqual(['/api/v1/analytics', '/api/v1/analytics?month=2026-01', '/api/v1/analytics'])
  for (const req of requests) {
    expect(req.method ?? 'GET').toBe('GET')
    expect(req.body).toBeUndefined()
    expect(req.cache).toBe('no-store')
    expect(req.headers).toMatchObject({ Authorization: 'Bearer first' })
  }
})

it('hides a failed refresh, supports retry and never displays the wrong month or unsafe money', async () => {
  openReport()
  await screen.findByText('Такси')
  respond = async () => Response.json({ error: { code: 'CALCULATION_OVERFLOW', message: 'overflow', details: [] } }, { status: 409 })
  await act(async () => client.invalidateQueries({ queryKey: queryKeys.session(useAuthStore.getState().sessionId) }))
  expect(await screen.findByRole('alert')).toHaveTextContent('выходят за пределы')
  expect(screen.queryByText('Метро')).toBeNull()
  vi.spyOn(console, 'error').mockImplementation(() => {})
  respond = async () => Response.json(empty)
  fireEvent.click(button('Обновить отчёт'))
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось')
  respond = async () => Response.json({ ...report, income_kopecks: Number.MAX_SAFE_INTEGER + 1 })
  fireEvent.click(button('Обновить отчёт'))
  await waitFor(() => expect(reads).toHaveLength(4))
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось')
  expect(screen.queryByText('Метро')).toBeNull()
  respond = async () => Response.json(report)
  fireEvent.click(button('Обновить отчёт'))
  expect(await screen.findByText('Метро')).toBeVisible()
})

it('cancels the old session and ignores a late report after profile switch', async () => {
  const waiting = deferred<Response>()
  respond = () => waiting.promise
  openReport()
  await waitFor(() => expect(reads).toHaveLength(1))
  act(() => useAuthStore.getState().setAuth('second', userB))
  expect(requests[0].signal?.aborted).toBe(true)
  expect(button('Аналитика')).toHaveAttribute('aria-expanded', 'false')
  respond = async () => Response.json({ ...empty, today: '2026-01-31' })
  fireEvent.click(button('Аналитика'))
  await screen.findByText('Нет доходов')
  await act(async () => waiting.resolve(Response.json(report)))
  expect(requests[1].headers).toMatchObject({ Authorization: 'Bearer second' })
  expect(screen.queryByText('Такси')).toBeNull()
  expect(screen.getByText('Нет доходов')).toBeVisible()
  act(() => useAuthStore.getState().logout())
  expect(screen.queryByText('Аналитика')).toBeNull()
})

it('preserves the last kopeck at the money limit and negative percentages', async () => {
  respond = async () => Response.json({
    ...report, income_kopecks: 1, expenses_kopecks: Number.MAX_SAFE_INTEGER, savings_percent: '-900719925474099000.0',
  })
  openReport()
  expect(await screen.findByText('-900719925474099000 %')).toBeVisible()
  expect(screen.getAllByText('90 071 992 547 409,91 ₽')).toHaveLength(2)
})

it('opens directly in the analytics tab and preserves keyboard focus on retry', async () => {
  respond = async () => { throw new TypeError('network unavailable') }
  render(<QueryClientProvider client={client}><AnalyticsPanel standalone /></QueryClientProvider>)
  expect(screen.getByRole('heading', { name: 'Аналитика' })).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Аналитика' })).toBeNull()
  expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось получить отчёт')
  const retry = button('Обновить отчёт')
  retry.focus()
  respond = async () => Response.json(report)
  fireEvent.click(retry)
  expect(await screen.findByText('Такси')).toBeVisible()
  expect(retry).toHaveFocus()
})

it('does not show an older online report as fresh offline data', async () => {
  openReport()
  await screen.findByText('Такси')
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
  fireEvent.click(button('Обновить отчёт'))
  expect(await screen.findByRole('alert')).toHaveTextContent('нужно подключение к сети')
  expect(screen.queryByText('Такси')).toBeNull()
  expect(reads).toHaveLength(1)
})

it('hides the previous result on network loss and refreshes the selected month on reconnect', async () => {
  openReport()
  await screen.findByText('Такси')
  respond = async () => Response.json(empty)
  select('2026-01')
  await screen.findByText('Нет доходов')
  act(() => usePwaState.setState({ offline: true }))
  expect(screen.queryByText('Нет доходов')).toBeNull()
  expect(screen.getByRole('status')).toHaveTextContent('нужно подключение к сети')
  expect(button('Обновить отчёт')).toBeDisabled()
  expect(reads).toHaveLength(2)
  act(() => usePwaState.setState({ offline: false }))
  expect(await screen.findByText('Нет доходов')).toBeVisible()
  expect(reads.at(-1)).toBe('/api/v1/analytics?month=2026-01')
  expect(reads).toHaveLength(3)
})
