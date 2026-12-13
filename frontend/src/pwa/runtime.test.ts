/// <reference types="node" />
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { describe, expect, it, vi } from 'vitest'

const source = readFileSync('public/pwa-runtime.js', 'utf8')
function worker() {
  let handler!: (event: unknown) => void
  const cached = new Response('old public JS')
  const match = vi.fn().mockResolvedValue(cached)
  const cache = { keys: vi.fn().mockResolvedValue(['unrelated-private-cache', 'dengovod-shell-A-precache-v2']), open: vi.fn().mockResolvedValue({ match }) }
  const fetch = vi.fn().mockResolvedValue(new Response('network'))
  runInNewContext(source, { URL, fetch, caches: cache, self: { location: { origin: 'https://app.test' }, addEventListener: (_name: string, value: typeof handler) => { handler = value } } })
  const workbox = vi.fn()
  const dispatch = (url: string, init?: RequestInit) => {
    let response: Promise<Response> | undefined
    let stopped = false
    handler({ request: new Request(`https://app.test${url}`, init), respondWith: (promise: Promise<Response>) => { if (response) throw new Error('InvalidStateError'); response = promise }, stopImmediatePropagation: () => { stopped = true } })
    // Workbox registers a second listener. It must not receive an event already
    // handled by the privacy guard, even when its URL also matches precache.
    if (!stopped) workbox()
    return response
  }
  return { dispatch, fetch, cache, match, cached, workbox }
}
describe('service worker private boundary and old public assets', () => {
  it.each(['/api', '/api/v1/balance', '/api/v1/calendar?from=2026-01-01'])('routes %s to no-store network without cache/fallback or Workbox', async (url) => {
    const h = worker()
    expect(await (await h.dispatch(url))!.text()).toBe('network')
    expect(h.fetch).toHaveBeenCalledWith(expect.any(Request), { cache: 'no-store' })
    expect(h.cache.keys).not.toHaveBeenCalled()
    expect(h.workbox).not.toHaveBeenCalled()
  })
  it.each(['POST', 'PUT', 'DELETE'])('never queues or caches a %s even outside /api', async (method) => {
    const h = worker()
    await h.dispatch('/assets/index-A.js', { method })
    expect(h.fetch).toHaveBeenCalledOnce()
    expect(h.cache.keys).not.toHaveBeenCalled()
    expect(h.workbox).not.toHaveBeenCalled()
  })
  it('bypasses precache for an authorized URL that also matches a public asset', async () => {
    const h = worker()
    await h.dispatch('/assets/index-A.js', { headers: { Authorization: 'Bearer private' } })
    expect(h.fetch).toHaveBeenCalledOnce()
    expect(h.cache.keys).not.toHaveBeenCalled()
    expect(h.workbox).not.toHaveBeenCalled()
  })
  it('serves an old hashed public asset from an older app generation without runtime writes', async () => {
    const h = worker()
    expect(await h.dispatch('/assets/index-A.js')).toBe(h.cached)
    expect(h.cache.open).toHaveBeenCalledExactlyOnceWith('dengovod-shell-A-precache-v2')
    expect(h.fetch).not.toHaveBeenCalled()
    expect(h.workbox).not.toHaveBeenCalled()
  })
  it('fails an offline API request rather than returning a cached HTML page', async () => {
    const h = worker()
    h.fetch.mockRejectedValueOnce(new TypeError('offline'))
    await expect(h.dispatch('/api/v1/balance')).rejects.toThrow('offline')
    expect(h.cache.keys).not.toHaveBeenCalled()
  })
  it('leaves navigation and service paths to the restricted Workbox navigation route', () => {
    const h = worker()
    expect(h.dispatch('/__e2e__/health')).toBeUndefined()
    expect(h.dispatch('/')).toBeUndefined()
    expect(h.workbox).toHaveBeenCalledTimes(2)
    expect(h.cache.keys).not.toHaveBeenCalled()
  })
})
