import { z } from 'zod'
import { create } from 'zustand'
import { ApiError, apiRequest } from '../api/client'
import { assertCurrentSession, type Session } from '../api/session'
import { useAuthStore } from '../stores/authStore'
import { useUIStore } from '../stores/uiStore'
import { purgeSnapshots } from './budgetDB'

const identity = z.object({ user_id: z.uuid(), dataset_id: z.uuid() })
export type Scope = { owner: string; dataset: string }
export const useBudgetStatus = create<{ storageError: boolean; identityError: boolean; datasetChanged: boolean }>(() => ({
  storageError: false, identityError: false, datasetChanged: false,
}))
export function storageFailure() { useBudgetStatus.setState({ storageError: true }) }

export function storedScope(session: Session): Scope | null {
  assertCurrentSession(session)
  const { user, dataset } = useAuthStore.getState()
  return user && z.uuid().safeParse(dataset).success && dataset ? { owner: user.id, dataset } : null
}

let verification: Promise<Scope | null> | undefined
export function resetVerification() { verification = undefined }

export function replaceDataset(session: Session, dataset: string | null) {
  assertCurrentSession(session)
  // Changing the session ID clears React Query, unmounts drafts, aborts pending
  // reads and purges snapshots. The old outbox remains bound to its own UUID.
  useUIStore.getState().reset()
  useAuthStore.setState({ dataset, sessionId: session.sessionId + 1 })
  useBudgetStatus.setState({ datasetChanged: true })
}

useAuthStore.subscribe((state, previous) => {
  if (state.token === previous.token && state.sessionId === previous.sessionId) return
  resetVerification()
  useBudgetStatus.setState({ storageError: false, identityError: false, datasetChanged: false })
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
      replaceDataset(session, dataset)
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
  // Share one identity GET only across simultaneous requests. A later refresh
  // can discover a restore even if connectivity and credentials never changed.
  if (verification) return verification
  const pending = verify(session).finally(() => {
    if (verification === pending) resetVerification()
  })
  verification = pending
  return pending
}

export function assertScope(session: Session, scope: Scope) {
  const current = storedScope(session)
  if (current?.owner !== scope.owner || current.dataset !== scope.dataset) {
    throw new DOMException('Профиль изменился', 'AbortError')
  }
}
