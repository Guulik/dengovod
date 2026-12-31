import type { Occurrence } from '../api/schemas'
import { create } from 'zustand'

type UIState = {
  visibleMonth: string | null
  selectedDate: string | null
  editingOperation: Occurrence | null
  eventOpen: boolean
  settingsOpen: boolean
  horizonOpen: boolean
  balanceOpen: boolean
  notice: string | null
  setNotice: (notice: string | null) => void
  setSelectedDate: (date: string | null) => void
  setVisibleMonth: (month: string) => void
  openEvent: (operation?: Occurrence | null) => void
  closeEvent: () => void
  setSettingsOpen: (open: boolean) => void
  setHorizonOpen: (open: boolean) => void
  setBalanceOpen: (open: boolean) => void
  reset: () => void
}

const privateDefaults = { visibleMonth: null, selectedDate: null, editingOperation: null, eventOpen: false, settingsOpen: false, horizonOpen: false, balanceOpen: false, notice: null }

export const useUIStore = create<UIState>((set) => ({
  ...privateDefaults,
  reset: () => set(privateDefaults),
  setNotice: (notice) => set({ notice }),
  setSelectedDate: (selectedDate) => set({ selectedDate, notice: null }),
  setVisibleMonth: (visibleMonth) => set({ visibleMonth }),
  openEvent: (editingOperation = null) => set({ eventOpen: true, editingOperation, notice: null }),
  closeEvent: () => set({ eventOpen: false, editingOperation: null }),
  setSettingsOpen: (settingsOpen) => set({ settingsOpen }),
  setHorizonOpen: (horizonOpen) => set({ horizonOpen }),
  setBalanceOpen: (balanceOpen) => set({ balanceOpen }),
}))
