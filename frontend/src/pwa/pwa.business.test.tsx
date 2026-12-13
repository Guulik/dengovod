import { QueryClient, QueryClientProvider, onlineManager } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { PwaControls } from './PwaControls'
import * as pwaController from './controller'
import { initialPwaState, usePwaState } from './state'
import { useUpdateBlockers } from './updateGuard'
import { useUIStore } from '../stores/uiStore'
import { useAuthStore } from '../stores/authStore'
import { BalanceModal } from '../features/balance/BalanceModal'
import { LoginPage } from '../features/auth/LoginPage'
import { deferred, userA } from '../test/fixtures'

// Only browser capabilities are substituted. The real controller, state,
// mutation lifecycle, PWA controls and financial dialog handle every action.
class BrowserWorker extends EventTarget {
  state = 'activated'
  postMessage = vi.fn()
}
class BrowserRegistration extends EventTarget {
  active = new BrowserWorker()
  waiting: BrowserWorker | null = null
  installing: BrowserWorker | null = null
  update = vi.fn(async () => undefined)
}
class BrowserContainer extends EventTarget {
  registration = new BrowserRegistration()
  controller = this.registration.active
  register = vi.fn(async () => this.registration)
  offer() {
    this.registration.waiting = new BrowserWorker()
    this.registration.waiting.state = 'installed'
    this.dispatchUpdateFound()
  }
  dispatchUpdateFound() { this.registration.dispatchEvent(new Event('updatefound')) }
  activateFromAnyTab() {
    if (!this.registration.waiting) throw new Error('No offered browser worker')
    this.controller = this.registration.waiting
    this.registration.active = this.controller
    this.registration.waiting = null
    this.dispatchEvent(new Event('controllerchange'))
  }
}

let client: QueryClient
let browser: BrowserContainer
let reload = vi.fn<() => void>()
let controller: ReturnType<typeof pwaController.createPwaController>

beforeEach(() => {
  useAuthStore.getState().logout()
  usePwaState.setState({ ...initialPwaState, offline: false })
  useUpdateBlockers.setState({ ids: new Set() })
  client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  browser = new BrowserContainer()
  reload = vi.fn<() => void>()
  const media = Object.assign(new EventTarget(), { matches: false, media: '(display-mode: standalone)' })
  vi.stubGlobal('matchMedia', vi.fn(() => media))
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(true)
  controller = pwaController.createPwaController({ client, production: true, secure: true, container: browser as unknown as ServiceWorkerContainer, reload })
  // Bridge the component's public action to this isolated browser/controller,
  // avoiding the application's process-global bootstrap singleton in jsdom.
  vi.spyOn(pwaController, 'applyPwaUpdate').mockImplementation(() => controller.applyUpdate())
})
afterEach(() => {
  cleanup()
  controller.dispose()
  client.clear()
  onlineManager.setOnline(true)
  useAuthStore.getState().logout()
  usePwaState.setState({ ...initialPwaState, offline: false })
  useUpdateBlockers.setState({ ids: new Set() })
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})
async function openControls(withBalance = false) {
  render(<QueryClientProvider client={client}><PwaControls enabled />{withBalance && <BalanceModal />}</QueryClientProvider>)
  await act(async () => { await controller.start() })
}

describe('DV15 independent observable PWA business scenarios (browser facade, not real SW)', () => {
  it('only prompts after a user click; declined install leaves working manual instructions', async () => {
    await openControls()
    const prompt = vi.fn(async () => undefined)
    const event = Object.assign(new Event('beforeinstallprompt', { cancelable: true }), { prompt, userChoice: Promise.resolve({ outcome: 'dismissed' as const }) })
    act(() => { window.dispatchEvent(event) })
    expect(event.defaultPrevented).toBe(true)
    expect(prompt).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Установить' }))
    await waitFor(() => expect(prompt).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('button', { name: 'Установить' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Как установить' }))
    expect(screen.getByText(/меню браузера.*установ/)).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Как установить' }))
    expect(prompt).toHaveBeenCalledTimes(1)
  })

  it('gives the Safari Share → Home Screen fallback without promising an automatic install', async () => {
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone) Safari/604.1')
    await openControls()
    fireEvent.click(screen.getByRole('button', { name: 'Как установить' }))
    expect(screen.getByText(/Safari.*Поделиться.*На экран Домой/)).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Установить' })).not.toBeInTheDocument()
  })

  it('shows an honest offline status and returns to online without pretending financial persistence', async () => {
    const transport = vi.fn<typeof fetch>().mockRejectedValueOnce(new TypeError('Failed to fetch'))
      .mockResolvedValueOnce(new Response(null, { status: 401 }))
    vi.stubGlobal('fetch', transport)
    await openControls()
    act(() => { window.dispatchEvent(new Event('offline')) })
    expect(await screen.findByRole('status')).toHaveTextContent('Финансовые данные не обновляются')
    expect(screen.getByRole('status')).toHaveTextContent('сохранение требует подключения')
    act(() => { window.dispatchEvent(new Event('online')) })
    await waitFor(() => expect(screen.queryByText(/Нет сети/)).not.toBeInTheDocument())
    expect(transport).toHaveBeenCalledTimes(2)
    expect(reload).not.toHaveBeenCalled()
  })

  it('signs in through a reachable API when the browser reports offline', async () => {
    vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    onlineManager.setOnline(false)
    const transport = vi.fn<typeof fetch>(async (url) => {
      if (url === '/api/v1/settings') return new Response(null, { status: 401 })
      if (url === '/api/v1/auth/login') return Response.json({ token: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', user: userA })
      throw new Error(`Unexpected request: ${String(url)}`)
    })
    vi.stubGlobal('fetch', transport)
    render(<QueryClientProvider client={client}>
      <PwaControls enabled />
      <MemoryRouter initialEntries={['/login']}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="/" element={<h1>План на месяц</h1>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>)
    await act(async () => { await controller.start() })
    fireEvent.change(screen.getByRole('textbox', { name: 'Имя пользователя' }), { target: { value: 'profile-a' } })
    fireEvent.click(screen.getByRole('button', { name: 'Продолжить' }))
    expect(await screen.findByRole('heading', { name: 'План на месяц' })).toBeVisible()
    expect(transport).toHaveBeenCalledWith('/api/v1/auth/login', expect.objectContaining({ method: 'POST' }))
    expect(screen.queryByText(/Нет сети/)).not.toBeInTheDocument()
    expect(navigator.onLine).toBe(false)
  })

  it('Later postpones a waiting update; returning to the prompt still requires an explicit acceptance', async () => {
    await openControls()
    act(() => browser.offer())
    const worker = browser.registration.waiting!
    fireEvent.click(screen.getByRole('button', { name: 'Позже' }))
    expect(screen.queryByRole('button', { name: 'Обновить' })).not.toBeInTheDocument()
    expect(worker.postMessage).not.toHaveBeenCalled()
    expect(reload).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Доступно обновление' }))
    fireEvent.click(screen.getByRole('button', { name: 'Обновить' }))
    expect(worker.postMessage).toHaveBeenCalledTimes(1)
    expect(reload).not.toHaveBeenCalled()
    act(() => browser.activateFromAnyTab())
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('a real balance dialog disables update and keeps its input until the user closes it', async () => {
    await openControls(true)
    act(() => { useUIStore.getState().setBalanceOpen(true) })
    fireEvent.change(screen.getByLabelText(/^Новый баланс, ₽/), { target: { value: '7234.56' } })
    act(() => browser.offer())
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeDisabled()
    expect(screen.getByLabelText(/^Новый баланс, ₽/)).toHaveValue('7234.56')
    expect(reload).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Закрыть' }))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeEnabled()
  })

  it('a real unresolved mutation blocks update even with no open editor, then releases the action', async () => {
    await openControls()
    const operation = deferred<void>()
    const mutation = client.getMutationCache().build(client, { mutationFn: () => operation.promise })
    let completed!: Promise<void>
    await act(async () => { completed = mutation.execute(undefined); await Promise.resolve() })
    act(() => browser.offer())
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Обновить' }))
    expect(browser.registration.waiting!.postMessage).not.toHaveBeenCalled()
    await act(async () => { operation.resolve(); await completed })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Обновить' })).toBeEnabled())
  })

  it('another tab activating B does not reload this tab or clear a real balance draft', async () => {
    await openControls(true)
    act(() => useUIStore.getState().setBalanceOpen(true))
    fireEvent.change(screen.getByLabelText(/^Новый баланс, ₽/), { target: { value: '9923.17' } })
    act(() => { browser.offer(); browser.activateFromAnyTab() })
    expect(reload).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', { name: 'Текущий баланс' })).toBeVisible()
    expect(screen.getByLabelText(/^Новый баланс, ₽/)).toHaveValue('9923.17')
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Закрыть' }))
    fireEvent.click(screen.getByRole('button', { name: 'Обновить' }))
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('a failed browser registration leaves controls usable and does not announce offline readiness', async () => {
    browser.register.mockRejectedValueOnce(new Error('browser registration unavailable'))
    await openControls()
    expect(screen.getByText(/оболочка пока недоступна/)).toBeVisible()
    expect(screen.queryByText('Оболочка готова к открытию без сети')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Как установить' }))
    expect(screen.getByText(/меню браузера/)).toBeVisible()
    expect(reload).not.toHaveBeenCalled()
  })
})
