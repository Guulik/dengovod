// This listener precedes Workbox routes. Private requests and writes cannot
// enter precache, runtime caching, navigation fallback or a background queue.
self.addEventListener('fetch', (event) => {
  const { request } = event
  const url = new URL(request.url)
  const privateRequest = /^\/api(?:\/|$)/.test(url.pathname) || request.headers.has('authorization')
  if (privateRequest || request.method !== 'GET') {
    event.respondWith(fetch(request, { cache: 'no-store' }))
    event.stopImmediatePropagation()
    return
  }
  // Content-hashed asset URLs remain valid for older open clients. Only our
  // public generations are searched; nothing from arbitrary Cache Storage.
  if (url.origin === self.location.origin && /^\/assets\/[^/]+\.(?:js|css|png|svg|jpe?g|webp|woff2?)$/.test(url.pathname)) {
    event.respondWith((async () => {
      for (const name of await caches.keys()) {
        if (!name.startsWith('dengovod-shell-')) continue
        const cached = await (await caches.open(name)).match(request, { ignoreSearch: true })
        if (cached) return cached
      }
      return fetch(request, { cache: 'no-store' })
    })())
    event.stopImmediatePropagation()
  }
})
