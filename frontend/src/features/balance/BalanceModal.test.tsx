import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { OnboardingModal } from './OnboardingModal'
import { BalanceModal } from './BalanceModal'
import { useFinancialDateRefresh } from '../../api/useFinancialDateRefresh'
import { currentSession, installSessionIsolation } from '../../api/session'
import { queryKeys } from '../../api/hooks'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { deferred, userA, userB } from '../../test/fixtures'

const balanceData = (amount: number, asOf = new Date().toISOString()) => ({
  needs_balance_review: false,
  free: { amount, currency: 'RUB' }, total: { amount, currency: 'RUB' }, in_goals: { amount: 0, currency: 'RUB' },
  financial_date: '2026-11-30', horizon_date: '2026-11-30', version: String(amount), revision: '1',
  status: 'AVAILABLE', goals: [], plans: [],
  anchor: { id: userA.id, amount: { amount: 2000000, currency: 'RUB' }, anchored_at: '2026-11-30T08:00:00Z' },
  as_of: asOf,
})
let client: QueryClient
let stop: () => void
const tick = async (milliseconds = 1) => { await act(async () => { await vi.advanceTimersByTimeAsync(milliseconds) }) }
const input = () => screen.getByRole('textbox', { name: /Новый баланс/ })

function FinanceScreen() {
  useFinancialDateRefresh()
  return <BalanceModal />
}
function SessionScreen() {
  const sessionId = useAuthStore((state) => state.sessionId)
  return <FinanceScreen key={sessionId} />
}
const show = () => render(<QueryClientProvider client={client}><SessionScreen /></QueryClientProvider>)

beforeEach(() => {
  vi.stubGlobal('confirm', vi.fn(() => true))
  vi.useFakeTimers().setSystemTime(new Date('2026-11-30T20:59:59.000Z'))
  useAuthStore.getState().setAuth('A', userA)
  useUIStore.getState().setBalanceOpen(true)
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } } })
  stop = installSessionIsolation(client)
})
afterEach(() => {
  cleanup()
  stop()
  client.clear()
  useAuthStore.getState().logout()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('balance reconciliation draft', () => {
  it.each([true, false])('asks before discarding a changed field on Escape, close or cancel (initial setup: %s)', async initial => {
    const close = vi.fn()
    client.setQueryData(queryKeys.savings(currentSession().sessionId), balanceData(10000))
    if (initial) render(<QueryClientProvider client={client}><OnboardingModal open onClose={close} /></QueryClientProvider>)
    else show()
    const field = initial ? screen.getByRole('textbox', { name: /Базовая стоимость/ }) : input()
    fireEvent.change(field, { target: { value: '456,78' } })
    await tick()
    const confirm = vi.mocked(window.confirm).mockReturnValueOnce(false).mockReturnValueOnce(false)
    fireEvent.keyDown(field, { key: 'Escape' })
    expect(field).toHaveValue('456,78')
    fireEvent.click(screen.getByRole('button', { name: 'Закрыть' }))
    expect(screen.getByRole('dialog')).toBeVisible()
    expect(field).toHaveValue('456,78')
    expect(close).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: initial ? /Позже/ : 'Отмена' }))
    expect(confirm).toHaveBeenCalledTimes(3)
    expect(confirm).toHaveBeenCalledWith(expect.stringContaining('несохранённые изменения'))
    if (initial) expect(close).toHaveBeenCalledOnce()
    else expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('closes without asking if the original balance was restored', () => {
    client.setQueryData(queryKeys.savings(currentSession().sessionId), balanceData(10000))
    show()
    fireEvent.change(input(), { target: { value: '50' } })
    fireEvent.change(input(), { target: { value: '100' } })
    fireEvent.keyDown(input(), { key: 'Escape' })
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(window.confirm).not.toHaveBeenCalled()
  })


  it.each(['focus', 'midnight'])('preserves entered money during a real %s refetch and initializes a reopened modal from the latest balance', async (trigger) => {
    let reads = 0
    const latestAmount = trigger === 'focus' ? 2000000 : 1860000
    vi.stubGlobal('fetch', vi.fn(() => {
      reads++
      return Promise.resolve(Response.json(balanceData(reads === 1 ? 2000000 : latestAmount)))
    }))
    show()
    await tick()
    expect(input()).toHaveValue('20000')
    const key = queryKeys.savings(currentSession().sessionId)
    const originalAsOf = client.getQueryData<{ as_of: string }>(key)?.as_of
    fireEvent.change(input(), { target: { value: '12345,67' } })
    if (trigger === 'focus') act(() => window.dispatchEvent(new Event('focus')))
    await tick(trigger === 'focus' ? 10 : 1000)
    await tick()
    expect(reads).toBe(2)
    expect(client.getQueryData<{ as_of: string }>(key)?.as_of).not.toBe(originalAsOf)
    expect(client.getQueryData<{ free: { amount: number } }>(key)?.free.amount).toBe(latestAmount)
    expect(input()).toHaveValue('12345,67')
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    act(() => useUIStore.getState().setBalanceOpen(true))
    expect(input()).toHaveValue(trigger === 'focus' ? '20000' : '18600')
  })

  it('initializes an untouched field when the first balance arrives after opening', async () => {
    const response = deferred<Response>()
    vi.stubGlobal('fetch', vi.fn(() => response.promise))
    show()
    expect(input()).toHaveValue('')
    await act(async () => { response.resolve(Response.json(balanceData(2000000))); await response.promise })
    await tick()
    expect(input()).toHaveValue('20000')
  })

  it('keeps input started before the first response, including clearing the field, until the modal closes', async () => {
    const response = deferred<Response>()
    vi.stubGlobal('fetch', vi.fn(() => response.promise))
    show()
    fireEvent.change(input(), { target: { value: '7890' } })
    fireEvent.change(input(), { target: { value: '' } })
    await act(async () => { response.resolve(Response.json(balanceData(2000000))); await response.promise })
    await tick()
    expect(input()).toHaveValue('')
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    act(() => useUIStore.getState().setBalanceOpen(true))
    expect(input()).toHaveValue('20000')
  })

  it('discards a closed draft before a late initial response arrives', async () => {
    const response = deferred<Response>()
    vi.stubGlobal('fetch', vi.fn(() => response.promise))
    show()
    fireEvent.change(input(), { target: { value: '7890' } })
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    await act(async () => { response.resolve(Response.json(balanceData(2000000))); await response.promise })
    await tick()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    act(() => useUIStore.getState().setBalanceOpen(true))
    expect(input()).toHaveValue('20000')
  })

  it('resets the draft across profiles and ignores a late first response from the old session', async () => {
    const oldResponse = deferred<Response>()
    let oldSignal: AbortSignal | null | undefined
    vi.stubGlobal('fetch', vi.fn((_url: string, options: RequestInit) => {
      if ((options.headers as Record<string, string>).Authorization === 'Bearer A') {
        oldSignal = options.signal
        return oldResponse.promise
      }
      return Promise.resolve(Response.json(balanceData(700000)))
    }))
    show()
    fireEvent.change(input(), { target: { value: '12345' } })
    act(() => useAuthStore.getState().setAuth('B', userB))
    expect(oldSignal?.aborted).toBe(true)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    act(() => useUIStore.getState().setBalanceOpen(true))
    await tick()
    expect(input()).toHaveValue('7000')
    fireEvent.change(input(), { target: { value: '8888' } })
    await act(async () => { oldResponse.resolve(Response.json(balanceData(2000000))); await oldResponse.promise })
    await tick()
    expect(input()).toHaveValue('8888')
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    act(() => useUIStore.getState().setBalanceOpen(true))
    expect(input()).toHaveValue('7000')
  })
})


describe('free-only reconciliation', () => {
  it.each([
    { initial: true, abandon: false }, { initial: false, abandon: false },
    { initial: true, abandon: true }, { initial: false, abandon: true },
  ])('sends only free money and asks once after a lost response (initial setup: $initial, discard: $abandon)', async ({ initial, abandon }) => {
    vi.useRealTimers()
    const state = {
      ...balanceData(5000000), version: 'v1', in_goals: { amount: 3000000, currency: 'RUB' },
      ...(initial ? { free: null, total: null, status: 'ANCHOR_REQUIRED' } : { total: { amount: 8000000, currency: 'RUB' } }),
    }
    const key = queryKeys.savings(currentSession().sessionId)
    client.setQueryData(key, state)
    const close = vi.fn()
    const writes: string[] = []
    const fetcher = vi.fn(async (url: string, options: RequestInit) => {
      if (url === '/api/v1/savings/state') return Response.json(state)
      const body = JSON.parse(String(options.body))
      if (url === '/api/v1/settings') {
        state.version = 'v2'
        return Response.json({ ...body, currency: 'RUB', updated_at: state.as_of })
      }
      if (url !== '/api/v1/savings/reconcile') throw new Error('Unexpected path: ' + url)
      writes.push(String(options.body))
      if (writes.length === 1) throw new TypeError('lost response')
      return Response.json({ command_id: body.command_id, created_goal_id: null, executed_at: state.as_of, version: 'v3' })
    })
    vi.stubGlobal('fetch', fetcher)
    if (initial) {
      render(<QueryClientProvider client={client}><OnboardingModal open onClose={close} /></QueryClientProvider>)
      fireEvent.change(screen.getByRole('textbox', { name: /Базовая стоимость/ }), { target: { value: '1500' } })
    } else {
      show()
      expect(input()).toHaveValue('50000')
    }
    const field = screen.getByRole('textbox', { name: /Свободные деньги без целей/ })
    fireEvent.change(field, { target: { value: '70000' } })
    expect(screen.getByText(/В целях/)).toHaveTextContent('30 000 ₽')
    expect(screen.getByText(/Всего денег после сверки/)).toHaveTextContent('100 000 ₽')
    fireEvent.click(screen.getByRole('button', { name: initial ? 'Начать планировать' : 'Сохранить' }))
    const retry = await screen.findByRole('button', { name: 'Повторить действие' })
    expect(JSON.parse(writes[0])).toEqual({ amount: 7000000, expected_version: initial ? 'v2' : 'v1', command_id: expect.any(String) })
    const confirm = vi.mocked(window.confirm).mockReturnValueOnce(abandon)
    fireEvent.keyDown(retry, { key: 'Escape' })
    expect(confirm).toHaveBeenCalledExactlyOnceWith('Результат неизвестен. Закрыть без повтора и сверить остатки?')
    if (!abandon) {
      expect(close).not.toHaveBeenCalled()
      expect(retry).toBeVisible()
      expect(field).toHaveValue('70000')
      fireEvent.click(retry)
    }
    await waitFor(() => initial ? expect(close).toHaveBeenCalledOnce() : expect(screen.queryByRole('dialog')).toBeNull())
    expect(confirm).toHaveBeenCalledOnce()
    expect(writes).toEqual(abandon ? [writes[0]] : [writes[0], writes[0]])
    expect(fetcher.mock.calls.filter(([url]) => url.endsWith('/settings'))).toHaveLength(initial ? 1 : 0)
  })

  it('keeps an outdated draft blocked even after typing until the new snapshot has been reviewed', async () => {
    const key = queryKeys.savings(currentSession().sessionId)
    client.setQueryData(key, balanceData(100))
    show()
    fireEvent.change(input(), { target: { value: '600' } })
    act(() => { client.setQueryData(key, balanceData(200)) })
    await tick()
    fireEvent.change(input(), { target: { value: '601' } })
    expect(screen.getByRole('button', { name: 'Сохранить' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Суммы проверены' }))
    expect(input()).toHaveValue('601')
    expect(screen.getByRole('button', { name: 'Сохранить' })).toBeEnabled()
  })
})
