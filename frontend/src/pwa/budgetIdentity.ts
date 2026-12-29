import { z } from 'zod'
import { create } from 'zustand'
import { ApiError, apiRequest } from '../api/client'
import { assertCurrentSession, type Session } from '../api/session'
import { useAuthStore } from '../stores/authStore'
import { useUIStore } from '../stores/uiStore'
import { purgeSnapshots } from './budgetDB'

const identity = z.object({ user_id: z.uuid(), dataset_id: z.uuid() })
export type Scope = { owner: string; dataset: string }
export const useBudgetStatus = create<{ storageError: boolean; identityError: boolean }>(() => ({
  storageError: false, identityError: false,
}))
export function storageFailure() { useBudgetStatus.setState({ storageError: true }) }

export function storedScope(session: Session): Scope | null {
  assertCurrentSession(session)
  const { user, dataset } = useAuthStore.getState()
  return user && z.uuid().safeParse(dataset).success && dataset ? { owner: user.id, dataset } : null
}

let verification: Promise<Scope | null> | undefined
export function resetVerification() { verification = undefined }

useAuthStore.subscribe((state, previous) => {
  if (state.token === previous.token && state.sessionId === previous.sessionId) return
  resetVerification()
  useBudgetStatus.setState({ storageError: false, identityError: false })
  if (previous.user && typeof indexedDB !== 'undefined') void purgeSnapshots(previous.user.id).catch(storageFailure)
})

async function verify(session: Session, retry = true): Promise<Scope | null> {
  const owner = useAuthStore.getState().user?.id
  if (!owner) return null
  try {
    const response = await apiRequest('/sync/identity', identity, { session, signal: AbortSignal.timeout(12000) })
    assertCurrentSession(session)
    if (response.user_id !== owner) {
      useAuthStore.getState().logout()
      throw new DOMException('Профиль изменился', 'AbortError')
    }
    const dataset = response.dataset_id
    const previous = storedScope(session)
    if (previous && previous.dataset !== dataset) {
      // Remount the private UI so stale amounts and in-flight commands cannot cross datasets.
      useUIStore.getState().reset()
      useAuthStore.setState({ dataset, sessionId: session.sessionId + 1 })
      assertCurrentSession(session)
    }
    if (!previous) useAuthStore.setState({ dataset })
    useBudgetStatus.setState({ identityError: false })
    return { owner, dataset }
  } catch (error) {
    assertCurrentSession(session)
    // The browser may announce connectivity before the network can serve even a GET.
    if (retry && navigator.onLine && error instanceof ApiError && error.code === 'NETWORK_ERROR') {
      await new Promise(resolve => setTimeout(resolve, 500))
      assertCurrentSession(session)
      if (navigator.onLine) return verify(session, false)
    }
    useBudgetStatus.setState({ identityError: true })
    if (error instanceof ApiError && error.code === 'NETWORK_ERROR') return storedScope(session)
    return null
  }
}

export function budgetScope(session: Session) {
  assertCurrentSession(session)
  if (typeof indexedDB === 'undefined') return null
  if (!navigator.onLine) return storedScope(session)
  return verification ??= verify(session)
}

export function assertScope(session: Session, scope: Scope) {
  const current = storedScope(session)
  if (current?.owner !== scope.owner || current.dataset !== scope.dataset) {
    throw new DOMException('Профиль изменился', 'AbortError')
  }
}
