import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { installSessionIsolation } from '../api/session'
import { userA, userB } from '../test/fixtures'
import { useAuthStore } from '../stores/authStore'
import { useUIStore } from '../stores/uiStore'
import { PwaControls } from './PwaControls'
import { initialPwaState, usePwaState } from './state'
import { restoreNavigationCheckpoint, saveNavigationCheckpoint } from './navigation'

let client: QueryClient
let stop: () => void
beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  stop = installSessionIsolation(client)
  useAuthStore.getState().setAuth('A', userA)
  usePwaState.setState(initialPwaState)
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
})
afterEach(() => { stop(); client.clear(); useAuthStore.getState().logout(); vi.restoreAllMocks(); vi.unstubAllGlobals() })
function show() { return render(<QueryClientProvider client={client}><PwaControls enabled /><MemoryRouter><App /></MemoryRouter></QueryClientProvider>) }
describe('cold offline shell with real financial hooks and calendar', () => {
  it('explains unavailable finance without zero balances, onboarding or hidden requests', async () => {
    const fetch = vi.fn().mockRejectedValue(new TypeError('Network request failed'))
    vi.stubGlobal('fetch', fetch)
    show()
    expect(await screen.findByText(/Не удалось подключиться к серверу/)).toBeVisible()
    expect(screen.getByText(/Финансовые данные не обновляются/)).toBeVisible()
    expect(screen.getByRole('heading', { name: 'План на месяц' })).toBeVisible()
    expect(screen.queryByText('Текущий баланс')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Указать текущий остаток' })).not.toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(fetch.mock.calls.length).toBeGreaterThan(0)
    expect(fetch.mock.calls.every(([, request]) => !request.method || request.method === 'GET')).toBe(true)
  })
  it('restores a user-bound calendar month/date after reload and removes them on account switch', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Network request failed')))
    useUIStore.setState({ visibleMonth: '2027-02-01', selectedDate: '2027-02-18' })
    saveNavigationCheckpoint(userA.id)
    useUIStore.getState().reset()
    restoreNavigationCheckpoint(userA.id)
    const view = show()
    expect(view.container.querySelector('.fc-toolbar-title')).toHaveTextContent(/февраль 2027/i)
    expect(useUIStore.getState().selectedDate).toBe('2027-02-18')
    await waitFor(() => expect(client.isFetching()).toBe(0))
    act(() => useAuthStore.getState().setAuth('B', userB))
    expect(useUIStore.getState().selectedDate).toBeNull()
    expect(view.container.querySelector('.fc-toolbar-title')).not.toHaveTextContent(/февраль 2027/i)
    expect(screen.queryByText('Детали дня')).not.toBeInTheDocument()
  })
})
