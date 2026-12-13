import { useUIStore } from '../stores/uiStore'
import { calendarDaysInMonth } from '../lib/salary'

const navigationKey = 'dengovod-pwa-navigation'
const validDate = (value: unknown): value is string => {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(value)) return false
  try { return Number(value.slice(8)) >= 1 && Number(value.slice(8)) <= calendarDaysInMonth(value.slice(0, 7)) } catch { return false }
}
export function clearNavigationCheckpoint() {
  try { sessionStorage.removeItem(navigationKey) } catch { /* Storage can be disabled. */ }
}
export function saveNavigationCheckpoint(userId: string | null) {
  clearNavigationCheckpoint()
  if (!userId) return
  const { visibleMonth, selectedDate } = useUIStore.getState()
  try { sessionStorage.setItem(navigationKey, JSON.stringify({ userId, visibleMonth, selectedDate })) } catch { /* Update can proceed without navigation persistence. */ }
}
export function restoreNavigationCheckpoint(userId: string | null) {
  let raw: string | null = null
  try { raw = sessionStorage.getItem(navigationKey) } catch { return }
  clearNavigationCheckpoint()
  if (!raw || !userId) return
  try {
    const saved = JSON.parse(raw)
    if (saved.userId !== userId) return
    if (saved.visibleMonth !== null && (!validDate(saved.visibleMonth) || !saved.visibleMonth.endsWith('-01'))) return
    if (saved.selectedDate !== null && !validDate(saved.selectedDate)) return
    useUIStore.setState({ visibleMonth: saved.visibleMonth, selectedDate: saved.selectedDate })
  } catch { /* Ignore malformed checkpoints. */ }
}
