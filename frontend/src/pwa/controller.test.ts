import { QueryClient } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPwaController, installPwa } from './controller'
import { initialPwaState, usePwaState, type InstallEvent } from './state'
import { isUpdateBlocked, useUpdateBlockers } from './updateGuard'
import { useUIStore } from '../stores/uiStore'
import { useAuthStore } from '../stores/authStore'
import { deferred } from '../test/fixtures'

class Worker extends EventTarget {
  state: ServiceWorkerState = 'installing'
  postMessage = vi.fn()
  transition(state: ServiceWorkerState) { this.state = state; this.dispatchEvent(new Event('statechange')) }
}
class Registration extends EventTarget {
  active: Worker | null = null
  installing: Worker | null = null
  waiting: Worker | null = null
  update = vi.fn().mockResolvedValue(undefined)
}
class Container extends EventTarget {
  controller: Worker | null = null
  registration = new Registration()
  register = vi.fn().mockResolvedValue(this.registration)
  replace(worker: Worker) { this.controller = worker; this.dispatchEvent(new Event('controllerchange')) }
}
let client: QueryClient
const controllers: ReturnType<typeof createPwaController>[] = []
function harness(production = true, secure = true) {
  const container = new Container()
  const reload = vi.fn()
  const controller = createPwaController({ client, production, secure, container: container as unknown as ServiceWorkerContainer, reload })
  controllers.push(controller)
  return { container, reload, ...controller }
}
function waiting() {
  const result = harness()
  const active = new Worker()
  active.state = 'activated'
  result.container.controller = active
  result.container.registration.active = active
  const next = new Worker()
  next.state = 'installed'
  result.container.registration.waiting = next
  return { ...result, next }
}
beforeEach(() => {
  client = new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  useUIStore.getState().reset()
  usePwaState.setState({ ...initialPwaState, offline: false })
  useUpdateBlockers.setState({ ids: new Set() })
})
afterEach(() => {
  controllers.splice(0).forEach((controller) => controller.dispose())
  client.clear()
  useAuthStore.getState().logout()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('manual production PWA lifecycle', () => {
  it.each([[false, true], [true, false]])('never registers outside production secure context (%s/%s)', async (production, secure) => {
    const h = harness(production, secure)
    await h.start()
    expect(h.container.register).not.toHaveBeenCalled()
    expect(usePwaState.getState().shellReady).toBe(false)
  })
  it('starts once and reports readiness only after successful installation', async () => {
    const h = harness()
    const worker = new Worker()
    h.container.registration.installing = worker
    await Promise.all([h.start(), h.start()])
    expect(h.container.register).toHaveBeenCalledExactlyOnceWith('/sw.js', { scope: '/', updateViaCache: 'none' })
    expect(usePwaState.getState().shellReady).toBe(false)
    worker.transition('installed')
    expect(usePwaState.getState().shellReady).toBe(true)
    expect(h.reload).not.toHaveBeenCalled()
    expect(worker.postMessage).not.toHaveBeenCalled()
  })
  it('keeps the normal app usable after a failed registration or disposed late registration', async () => {
    const h = harness()
    h.container.register.mockRejectedValueOnce(new Error('unavailable'))
    await h.start()
    expect(usePwaState.getState()).toMatchObject({ shellReady: false, message: expect.stringContaining('обычный сайт') })
    const late = harness()
    const response = deferred<Registration>()
    late.container.register.mockReturnValueOnce(response.promise)
    const started = late.start()
    late.dispose()
    late.container.registration.active = Object.assign(new Worker(), { state: 'activated' })
    response.resolve(late.container.registration)
    await started
    expect(usePwaState.getState().shellReady).toBe(false)
  })
  it('requires explicit consent and reloads only once on its own controller replacement', async () => {
    const h = waiting()
    await h.start()
    expect(usePwaState.getState().updateAvailable).toBe(true)
    expect(h.next.postMessage).not.toHaveBeenCalled()
    expect(h.applyUpdate()).toBe(true)
    expect(h.applyUpdate()).toBe(false)
    expect(h.next.postMessage).toHaveBeenCalledExactlyOnceWith({ type: 'SKIP_WAITING' })
    expect(h.reload).not.toHaveBeenCalled()
    h.container.replace(h.next)
    h.container.replace(h.next)
    expect(h.reload).toHaveBeenCalledTimes(1)
  })
  it('does not reload an unrelated tab; later explicit consent can reload it', async () => {
    const h = waiting()
    await h.start()
    h.container.registration.waiting = null
    h.container.replace(h.next)
    expect(h.reload).not.toHaveBeenCalled()
    expect(h.applyUpdate()).toBe(true)
    expect(h.reload).toHaveBeenCalledTimes(1)
  })
  it.each([false, true])('applies a selected worker on an uncontrolled first page, late blocker=%s', async (lateBlocker) => {
    const h = waiting()
    h.container.controller = null
    await h.start()
    expect(h.applyUpdate()).toBe(true)
    expect(h.next.postMessage).toHaveBeenCalledExactlyOnceWith({ type: 'SKIP_WAITING' })
    new Worker().transition('activated')
    expect(h.reload).not.toHaveBeenCalled()
    useUIStore.getState().setBalanceOpen(lateBlocker)
    h.container.registration.waiting = null
    h.next.transition('activated')
    expect(usePwaState.getState().applying).toBe(false)
    expect(h.reload).toHaveBeenCalledTimes(lateBlocker ? 0 : 1)
    if (lateBlocker) {
      expect(useUIStore.getState().balanceOpen).toBe(true)
      useUIStore.getState().setBalanceOpen(false)
      expect(h.applyUpdate()).toBe(true)
    }
    h.container.replace(h.next)
    expect(h.reload).toHaveBeenCalledTimes(1)
  })
  it.each(['installing', 'activating', 'activated'] as const)('applies an automatically %s update with no waiting worker at the click', async (state) => {
    const h = harness()
    const initial = new Worker()
    const registration = h.container.registration
    registration.installing = initial
    await h.start()
    registration.installing = null
    registration.active = initial
    initial.transition('activated')
    const next = new Worker()
    registration.installing = next
    registration.dispatchEvent(new Event('updatefound'))
    expect(usePwaState.getState().updateAvailable).toBe(true)
    if (state === 'installing') {
      expect(h.applyUpdate()).toBe(true)
      expect(usePwaState.getState().applying).toBe(true)
    }
    registration.installing = null
    if (state !== 'installing') registration.waiting = next
    next.transition('installed')
    expect(usePwaState.getState().updateAvailable).toBe(true)
    registration.waiting = null
    registration.active = next
    initial.transition('redundant')
    expect(usePwaState.getState().message).toBeNull()
    next.transition(state === 'installing' ? 'activating' : state)
    expect(h.reload).not.toHaveBeenCalled()
    if (state !== 'installing') expect(h.applyUpdate()).toBe(true)
    expect(next.postMessage).not.toHaveBeenCalled()
    if (state !== 'activated') {
      expect(h.reload).not.toHaveBeenCalled()
      next.transition('activated')
    }
    expect(h.reload).toHaveBeenCalledTimes(1)
  })
  it.each(['eventOpen', 'settingsOpen', 'horizonOpen', 'balanceOpen', 'selectedDate'] as const)('blocks an open %s before skipWaiting', async (field) => {
    const h = waiting()
    await h.start()
    useUIStore.setState({ [field]: field === 'selectedDate' ? '2026-03-01' : true })
    expect(h.applyUpdate()).toBe(false)
    expect(h.next.postMessage).not.toHaveBeenCalled()
    expect(h.reload).not.toHaveBeenCalled()
  })
  it('rechecks editor state if a draft opens while activation is pending', async () => {
    const h = waiting()
    await h.start()
    h.applyUpdate()
    useUIStore.getState().setBalanceOpen(true)
    h.container.registration.waiting = null
    h.container.replace(h.next)
    expect(h.reload).not.toHaveBeenCalled()
    expect(useUIStore.getState().balanceOpen).toBe(true)
    useUIStore.getState().setBalanceOpen(false)
    expect(h.applyUpdate()).toBe(true)
    expect(h.reload).toHaveBeenCalledTimes(1)
  })
  it('blocks pending financial mutations until the entire mutation completes', async () => {
    const h = waiting()
    await h.start()
    const pending = deferred<void>()
    const mutation = client.getMutationCache().build(client, { networkMode: 'always', mutationFn: () => pending.promise })
    const complete = mutation.execute(undefined)
    expect(isUpdateBlocked(client)).toBe(true)
    expect(h.applyUpdate()).toBe(false)
    pending.resolve()
    await complete
    expect(h.applyUpdate()).toBe(true)
  })
  it('disarms reload after a failed install or failed skipWaiting message', async () => {
    const h = waiting()
    await h.start()
    h.next.postMessage.mockImplementationOnce(() => { throw new Error('gone') })
    expect(h.applyUpdate()).toBe(false)
    expect(usePwaState.getState().applying).toBe(false)
    expect(h.applyUpdate()).toBe(true)
    h.next.transition('redundant')
    expect(usePwaState.getState().applying).toBe(false)
    h.container.replace(new Worker())
    expect(h.reload).not.toHaveBeenCalled()
  })
  it('tracks offline/focus events and removes listeners on disposal', async () => {
    const h = waiting()
    await h.start()
    vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    const fetch = vi.fn()
      .mockRejectedValueOnce(new TypeError('Network request failed'))
      .mockResolvedValueOnce(new Response(null, { status: 401 }))
    vi.stubGlobal('fetch', fetch)
    window.dispatchEvent(new Event('offline'))
    await vi.waitFor(() => expect(usePwaState.getState().offline).toBe(true))
    expect(usePwaState.getState().offline).toBe(true)
    expect(h.container.registration.update).not.toHaveBeenCalled()
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(usePwaState.getState().offline).toBe(false))
    expect(fetch).toHaveBeenLastCalledWith('/api/v1/settings', expect.objectContaining({ cache: 'no-store' }))
    expect(h.container.registration.update).toHaveBeenCalledTimes(1)
    h.dispose()
    window.dispatchEvent(new Event('focus'))
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(h.container.registration.update).toHaveBeenCalledTimes(1)
  })
  it('prompts installation only on user action and consumes a declined prompt', async () => {
    const h = harness()
    await h.start()
    const event = Object.assign(new Event('beforeinstallprompt', { cancelable: true }), { prompt: vi.fn().mockResolvedValue(undefined), userChoice: Promise.resolve({ outcome: 'dismissed' as const }) }) as InstallEvent
    window.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
    expect(event.prompt).not.toHaveBeenCalled()
    await installPwa()
    await installPwa()
    expect(event.prompt).toHaveBeenCalledTimes(1)
    expect(usePwaState.getState().installEvent).toBeNull()
    window.dispatchEvent(new Event('appinstalled'))
    expect(usePwaState.getState().standalone).toBe(true)
  })
})
