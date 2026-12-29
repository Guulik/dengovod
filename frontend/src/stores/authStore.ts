import { create } from 'zustand'
import { createJSONStorage, persist } from 'zustand/middleware'
import type { User } from '../api/schemas'
import { useUIStore } from './uiStore'
import { usePwaState } from '../pwa/state'
import { clearNavigationCheckpoint } from '../pwa/navigation'

type AuthState = {
  token: string | null
  user: User | null
  sessionId: number
  dataset: string | null
  setAuth: (token: string, user: User) => void
  logout: () => void
}

// A storage event already contains the replacement login. Closing this tab's
// private session must not write its empty credentials back to the other tab.
let detaching = false
export function closeLocalSession() {
  detaching = true
  try { useAuthStore.getState().logout() } finally { detaching = false }
}

export const useAuthStore = create<AuthState>()(
  persist(
    (set, get) => ({
      token: null,
      user: null,
      sessionId: 0,
      dataset: null,
      setAuth: (token, user) => {
        usePwaState.setState({ signInAgain: false })
        clearNavigationCheckpoint()
        useUIStore.getState().reset()
        set({ token, user, dataset: null, sessionId: get().sessionId + 1 })
      },
      logout: () => {
        clearNavigationCheckpoint()
        useUIStore.getState().reset()
        set({ token: null, user: null, dataset: null, sessionId: get().sessionId + 1 })
      },
    }),
    {
      name: 'dengovod-auth',
      partialize: ({ token, user, dataset }) => ({ token, user, dataset }),
      storage: createJSONStorage(() => ({
        getItem: key => localStorage.getItem(key),
        removeItem: key => localStorage.removeItem(key),
        setItem: (key, value) => { if (!detaching) localStorage.setItem(key, value) },
      })),
    },
  ),
)
