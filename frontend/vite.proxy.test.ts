// @vitest-environment node
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer, get, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createServer as createViteServer, mergeConfig } from 'vite'
import { expect, it } from 'vitest'
import config from './vite.config.ts'

const host = '127.0.0.1'

async function listen(server: Server, address = host) {
  server.listen(0, address)
  await once(server, 'listening')
  return server.address() as AddressInfo
}

it.for([undefined, 'localhost'])('dev and preview keep the UI-only proxy with host override %s', async (override, { onTestFinished }) => {
  const root = await mkdtemp(join(tmpdir(), 'vite-ui-proxy-'))
  onTestFinished(() => rm(root, { recursive: true, force: true }))
  const received: string[] = []
  const stub = createServer((req, res) => {
    received.push(req.url!)
    res.writeHead(204).end()
  })
  const target = `http://${host}:${(await listen(stub)).port}`
  onTestFinished(() => stub[Symbol.asyncDispose]())

  // E2E overrides the target while retaining the UI path guard.
  const { server, preview } = config({ command: 'serve', mode: 'development' })
  expect(Object.keys(server?.proxy ?? {})).toEqual(['/api/v1/'])
  expect(server?.proxy?.['/api/v1/']).toMatchObject({ target: 'http://127.0.0.1:8080' })
  const vite = await createViteServer(mergeConfig({ server, preview }, {
    root, configFile: false,
    envDir: false, appType: 'custom', optimizeDeps: { noDiscovery: true },
    server: { host: override, middlewareMode: true, hmr: false, watch: null, proxy: { '/api/v1/': { target } } },
  }))
  onTestFinished(() => vite.close())
  const expectedHost = override ?? host
  expect(vite.config.server.host).toBe(expectedHost)
  expect(vite.config.preview.host).toBe(expectedHost)
  expect(vite.config.server.proxy?.['/api/v1/']).toMatchObject({ target })
  expect(vite.config.preview.proxy).toEqual(vite.config.server.proxy)
  const ui = createServer(vite.middlewares)
  const { address, port } = await listen(ui, expectedHost)
  onTestFinished(() => ui[Symbol.asyncDispose]())

  const allowed = ['/api/v1/calendar?from=2026-07-01&to=2026-07-31', '/api/v1/production-calendar/2026',
    '/api/v1/events/aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee/occurrences/2026-07-10', '/api/v1/auth/login']
  const blocked = ['/api', '/api/integration/v1/snapshot', '/api/v1', '/api/v10/balance',
    '/api/v1/../integration/v1/snapshot', '/api/v1/%2e%2e/integration/v1/snapshot',
    '/api/v1/..%2fintegration/v1/snapshot', '/api/v1/..\\integration/v1/snapshot']
  for (const path of [...allowed, ...blocked]) {
    // Pass the raw path so the client cannot normalize it before Vite sees it.
    const [res] = await once(get({ host: address, port, path, agent: false }), 'response')
    res.resume()
    expect(res.statusCode, path).toBe(allowed.includes(path) ? 204 : 404)
  }
  expect(received).toEqual(allowed)
})
