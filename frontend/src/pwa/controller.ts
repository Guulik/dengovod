import type { QueryClient } from '@tanstack/react-query'
import { useAuthStore } from '../stores/authStore'
import { checkApiConnection } from '../api/client'
import { isUpdateBlocked } from './updateGuard'
import { clearNavigationCheckpoint, saveNavigationCheckpoint } from './navigation'
import { usePwaState, type InstallEvent } from './state'

type ControllerOptions = {
  client: QueryClient
  production: boolean
  secure: boolean
  container?: ServiceWorkerContainer
  reload?: () => void
}
export function createPwaController({ client, production, secure, container, reload = () => window.location.reload() }: ControllerOptions) {
  let registration: ServiceWorkerRegistration | undefined
  let requestedWorker: ServiceWorker | undefined
  let reloading = false
  let needsReload = false
  let disposed = false
  let probe: AbortController | undefined
  let previousController = container?.controller
  let lastActive: ServiceWorker | undefined
  let started: Promise<void> | undefined
  const removers: Array<() => void> = []
  const observed = new WeakSet<ServiceWorker>()
  const activated = new WeakSet<ServiceWorker>()
  const listen = (target: EventTarget, name: string, handler: EventListener) => {
    target.addEventListener(name, handler)
    removers.push(() => target.removeEventListener(name, handler))
  }
  const finishUpdate = () => {
    requestedWorker = undefined
    needsReload = true
    usePwaState.setState({ applying: false, updateAvailable: true, updateDismissed: false })
    if (isUpdateBlocked(client)) {
      clearNavigationCheckpoint()
      return
    }
    saveNavigationCheckpoint(useAuthStore.getState().user?.id ?? null)
    needsReload = false
    reloading = true
    reload()
  }
  const changedController = () => {
    const next = container?.controller
    if (!next || next === previousController) return
    const replacing = !!previousController
    previousController = next
    usePwaState.setState({ shellReady: true })
    if (reloading) return
    if (next === requestedWorker) {
      finishUpdate()
      return
    }
    if (!replacing) return
    needsReload = true
    usePwaState.setState({ updateAvailable: true, updateDismissed: false })
  }
  const inspectRegistration = () => {
    if (disposed || !registration) return
    const syncOffer = () => {
      const active = registration?.active
      if (active?.state === 'activated') {
        if (lastActive && lastActive !== active && !reloading) needsReload = true
        lastActive = active
        activated.add(active)
        usePwaState.setState({ shellReady: true })
      }
      const uncontrolledUpdate = !container?.controller && lastActive &&
        (registration?.installing || active?.state === 'activating')
      const updateAvailable = !!registration?.waiting || !!uncontrolledUpdate || !!requestedWorker || needsReload
      usePwaState.setState((state) => ({
        updateAvailable,
        updateDismissed: updateAvailable && state.updateAvailable && state.updateDismissed,
      }))
    }
    syncOffer()
    const worker = registration.installing ?? registration.waiting
    if (!worker || observed.has(worker)) return
    observed.add(worker)
    const stateChanged = () => {
      if (disposed) return
      if (worker.state === 'installed' || worker.state === 'activated') usePwaState.setState({ shellReady: true })
      syncOffer()
      if (worker.state === 'redundant') {
        if (activated.has(worker)) return
        if (worker === requestedWorker) requestedWorker = undefined
        usePwaState.setState({ applying: !!requestedWorker, message: 'Новая версия не загрузилась. Можно продолжить работу и попробовать позже.' })
      }
    }
    listen(worker, 'statechange', stateChanged)
    stateChanged()
  }
  const start = () => {
    if (started) return started
    started = (async () => {
      const checkConnection = () => {
        probe?.abort()
        probe = new AbortController()
        void checkApiConnection(probe.signal)
      }
      listen(window, 'online', checkConnection)
      listen(window, 'offline', checkConnection)
      listen(window, 'focus', checkConnection)
      if (navigator.onLine === false) checkConnection()
      if (!production || !secure) return
      const media = window.matchMedia?.('(display-mode: standalone)')
      const standalone = () => usePwaState.setState({ standalone: !!media?.matches || !!(navigator as Navigator & { standalone?: boolean }).standalone })
      standalone()
      if (media) listen(media, 'change', standalone)
      listen(window, 'beforeinstallprompt', (event) => {
        event.preventDefault()
        usePwaState.setState({ installEvent: event as InstallEvent })
      })
      listen(window, 'appinstalled', () => usePwaState.setState({ standalone: true, installEvent: null }))
      if (!container) return
      previousController = container.controller
      listen(container, 'controllerchange', changedController)
      try {
        const result = await container.register('/sw.js', { scope: '/', updateViaCache: 'none' })
        if (disposed) return
        registration = result
        listen(result, 'updatefound', inspectRegistration)
        inspectRegistration()
        const checkUpdate = () => {
          void result.update().catch(() => undefined)
        }
        listen(window, 'online', checkUpdate)
        listen(window, 'focus', checkUpdate)
      } catch {
        if (!disposed) usePwaState.setState({ message: 'Автономная оболочка пока недоступна. При подключении приложение работает как обычный сайт.' })
      }
    })()
    return started
  }
  const applyUpdate = () => {
    if (disposed || reloading || requestedWorker || isUpdateBlocked(client)) return false
    const uncontrolled = !container?.controller
    const active = registration?.active
    const worker = registration?.waiting ?? (uncontrolled && lastActive
      ? registration?.installing ?? (active?.state === 'activating' ? active : undefined)
      : undefined)
    if (worker) {
      requestedWorker = worker
      // Without clientsClaim the first page can remain uncontrolled after activation.
      const fail = () => {
        worker.removeEventListener('statechange', onActivation)
        requestedWorker = undefined
        usePwaState.setState({ applying: false, message: 'Не удалось применить обновление. Попробуйте позже.' })
      }
      const skipWaiting = () => worker.postMessage({ type: 'SKIP_WAITING' })
      const onActivation = () => {
        if (disposed || requestedWorker !== worker) return
        if (worker.state === 'installed' && registration?.waiting === worker) {
          try { skipWaiting() } catch { fail() }
          return
        }
        if (worker.state !== 'activated' && worker.state !== 'redundant') return
        worker.removeEventListener('statechange', onActivation)
        if (worker.state === 'activated' && uncontrolled) finishUpdate()
        if (worker.state === 'redundant') fail()
      }
      listen(worker, 'statechange', onActivation)
      usePwaState.setState({ applying: true, message: null })
      try {
        if (registration?.waiting === worker) skipWaiting()
        return true
      } catch {
        fail()
        return false
      }
    }
    // An uncontrolled page does not keep the old SW active. Its successor can
    // leave waiting before the click, including the brief activating state.
    if (uncontrolled && active?.state === 'activated' && lastActive && active !== lastActive) needsReload = true
    if (needsReload) {
      saveNavigationCheckpoint(useAuthStore.getState().user?.id ?? null)
      needsReload = false
      reloading = true
      reload()
      return true
    }
    return false
  }
  return { start, applyUpdate, dispose: () => {
    disposed = true
    probe?.abort()
    requestedWorker = undefined
    removers.splice(0).forEach((remove) => remove())
  } }
}

let liveController: ReturnType<typeof createPwaController> | undefined
export function initializePwa(client: QueryClient) {
  if (liveController) return
  liveController = createPwaController({ client, production: import.meta.env.PROD, secure: window.isSecureContext, container: navigator.serviceWorker })
  void liveController.start()
}
export function applyPwaUpdate() { return liveController?.applyUpdate() ?? false }
export async function installPwa() {
  const event = usePwaState.getState().installEvent
  if (!event) return
  usePwaState.setState({ installEvent: null })
  try { await event.prompt(); await event.userChoice } catch { usePwaState.setState({ message: 'Используйте пункт установки в меню браузера.' }) }
}
