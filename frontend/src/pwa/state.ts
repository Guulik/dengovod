import { create } from 'zustand'

export type InstallEvent = Event & { prompt: () => Promise<unknown>; userChoice: Promise<{ outcome: 'accepted' | 'dismissed' }> }
export type PwaState = {
  offline: boolean
  signInAgain: boolean
  shellReady: boolean
  updateAvailable: boolean
  updateDismissed: boolean
  applying: boolean
  standalone: boolean
  installEvent: InstallEvent | null
  message: string | null
}
export const initialPwaState: PwaState = {
  signInAgain: false,
  offline: typeof navigator !== 'undefined' && navigator.onLine === false,
  shellReady: false, updateAvailable: false, updateDismissed: false, applying: false,
  standalone: false, installEvent: null, message: null,
}
export const usePwaState = create<PwaState>(() => ({ ...initialPwaState }))
