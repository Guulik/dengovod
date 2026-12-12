import type { QueryClient } from '@tanstack/react-query'
import { useAuthStore } from '../stores/authStore'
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
  let requestedReload = false
  let needsReload = false
  let disposed = false
  let previousController = container?.controller
  let started: Promise<void> | undefined
  const removers: Array<() => void> = []
  const observed = new WeakSet<ServiceWorker>()
  const listen = (target: EventTarget, name: string, handler: EventListener) => {
    target.addEventListener(name, handler)
    removers.push(() => target.removeEventListener(name, handler))
  }
  const changedController = () => {
    const next = container?.controller
    if (!next || next === previousController) return
    const replacing = !!previousController
    previousController = next
    usePwaState.setState({ shellReady: true })
    if (!replacing) return
    needsReload = true
    usePwaState.setState({ updateAvailable: true, updateDismissed: false })
    if (!requestedReload) return // An update accepted in another tab must not reload this one.
    requestedReload = false
    usePwaState.setState({ applying: false })
    if (isUpdateBlocked(client)) {
      clearNavigationCheckpoint()
      return
    }
    saveNavigationCheckpoint(useAuthStore.getState().user?.id ?? null)
    needsReload = false
    reload()
  }
  const inspectRegistration = () => {
    if (disposed || !registration) return
    if (registration.active?.state === 'activated') usePwaState.setState({ shellReady: true })
    if (registration.waiting) usePwaState.setState({ updateAvailable: true, updateDismissed: false })
    const worker = registration.installing ?? registration.waiting
    if (!worker || observed.has(worker)) return
    observed.add(worker)
    const stateChanged = () => {
      if (disposed) return
      if (worker.state === 'installed' || worker.state === 'activated') {
        usePwaState.setState({ shellReady: true })
        if (registration?.waiting) usePwaState.setState({ updateAvailable: true, updateDismissed: false })
      }
      if (worker.state === 'redundant') {
        requestedReload = false
        usePwaState.setState({ applying: false, message: 'Новая версия не загрузилась. Можно продолжить работу и попробовать позже.' })
      }
    }
    listen(worker, 'statechange', stateChanged)
    stateChanged()
  }
  const start = () => {
    if (started) return started
    started = (async () => {
      const online = () => usePwaState.setState({ offline: navigator.onLine === false })
      listen(window, 'online', online)
      listen(window, 'offline', online)
      online()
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
          if (navigator.onLine !== false) void result.update().catch(() => undefined)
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
    if (disposed || requestedReload || isUpdateBlocked(client)) return false
    if (registration?.waiting) {
      requestedReload = true
      usePwaState.setState({ applying: true, message: null })
      try {
        registration.waiting.postMessage({ type: 'SKIP_WAITING' })
        return true
      } catch {
        requestedReload = false
        usePwaState.setState({ applying: false, message: 'Не удалось применить обновление. Попробуйте позже.' })
        return false
      }
    }
    if (needsReload) {
      saveNavigationCheckpoint(useAuthStore.getState().user?.id ?? null)
      needsReload = false
      reload()
      return true
    }
    return false
  }
  return { start, applyUpdate, dispose: () => {
    disposed = true
    requestedReload = false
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
