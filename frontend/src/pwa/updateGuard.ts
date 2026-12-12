import { useEffect, useId } from 'react'
import { create } from 'zustand'
import type { QueryClient } from '@tanstack/react-query'
import { useUIStore } from '../stores/uiStore'

export const useUpdateBlockers = create<{ ids: Set<string> }>(() => ({ ids: new Set() }))
export function useUpdateBlocker(active: boolean) {
  const id = useId()
  useEffect(() => {
    if (!active) return
    useUpdateBlockers.setState(({ ids }) => ({ ids: new Set([...ids, id]) }))
    return () => useUpdateBlockers.setState(({ ids }) => ({ ids: new Set([...ids].filter((value) => value !== id)) }))
  }, [active, id])
}
export function isUpdateBlocked(client: QueryClient): boolean {
  const ui = useUIStore.getState()
  return client.isMutating() > 0 || useUpdateBlockers.getState().ids.size > 0 ||
    ui.eventOpen || ui.settingsOpen || ui.horizonOpen || ui.balanceOpen || ui.selectedDate !== null
}
