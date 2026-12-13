import { QueryClient, QueryClientProvider, onlineManager } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiNoContent, apiRequest } from './client'
import { categoriesSchema } from './schemas'
import { useSaveSettings } from './hooks'
import { useAuthStore } from '../stores/authStore'
import { userA } from '../test/fixtures'
import { usePwaState } from '../pwa/state'

afterEach(() => { useAuthStore.getState().logout(); onlineManager.setOnline(true); vi.restoreAllMocks(); vi.unstubAllGlobals() })
describe('private client and explicit offline writes', () => {
  it('accepts a reachable API and clears the warning even when the browser reports offline', async () => {
    vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    usePwaState.setState({ offline: true })
    const fetch = vi.fn().mockResolvedValue(Response.json({ categories: [] }))
    vi.stubGlobal('fetch', fetch)
    await expect(apiRequest('/categories', categoriesSchema)).resolves.toEqual({ categories: [] })
    expect(fetch).toHaveBeenCalledOnce()
    expect(usePwaState.getState().offline).toBe(false)
  })
  it.each(['GET', 'POST', 'PUT', 'DELETE'])('always applies no-store to %s even if a caller requests a cache', async (method) => {
    useAuthStore.getState().setAuth('A', userA)
    const fetch = vi.fn().mockResolvedValue(method === 'DELETE' ? new Response(null, { status: 204 }) : Response.json({ categories: [] }))
    vi.stubGlobal('fetch', fetch)
    const options = { method, cache: 'force-cache' as const }
    if (method === 'DELETE') await apiNoContent('/events/id', options)
    else await apiRequest('/categories', categoriesSchema, options)
    expect(fetch).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ method, cache: 'no-store', headers: expect.objectContaining({ Authorization: 'Bearer A' }) }))
  })
  it('rejects offline saves immediately and never sends them after reconnection', async () => {
    useAuthStore.getState().setAuth('A', userA)
    vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    onlineManager.setOnline(false)
    const fetch = vi.fn().mockRejectedValue(new TypeError('Network request failed'))
    vi.stubGlobal('fetch', fetch)
    const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } })
    const h = renderHook(() => useSaveSettings(), { wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider> })
    await act(async () => {
      await expect(h.result.current.mutateAsync({ base_day_cost: { amount: 0, currency: 'RUB' }, horizon_policy: 'END_OF_MONTH', horizon_custom_date: null })).rejects.toMatchObject({ code: 'NETWORK_ERROR' })
    })
    await waitFor(() => expect(h.result.current.isError).toBe(true))
    expect(h.result.current.isPaused).toBe(false)
    expect(usePwaState.getState().offline).toBe(true)
    vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(true)
    act(() => { onlineManager.setOnline(true); window.dispatchEvent(new Event('online')) })
    expect(fetch).toHaveBeenCalledOnce()
    h.unmount()
    client.clear()
  })
})
