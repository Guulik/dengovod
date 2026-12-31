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

async function listen(server: Server) {
  server.listen(0, host)
  await once(server, 'listening')
  return (server.address() as AddressInfo).port
}

it('dev and preview share a UI-only proxy that rejects noncanonical paths before forwarding', async ({ onTestFinished }) => {
  const root = await mkdtemp(join(tmpdir(), 'vite-ui-proxy-'))
  onTestFinished(() => rm(root, { recursive: true, force: true }))
  const received: string[] = []
  const stub = createServer((req, res) => {
    received.push(req.url!)
    res.writeHead(204).end()
  })
  const target = `http://${host}:${await listen(stub)}`
  onTestFinished(() => stub[Symbol.asyncDispose]())

  // Override only the target, exactly as in the isolated E2E servers.
  const { server, preview } = config({ command: 'serve', mode: 'development' })
  expect(Object.keys(server?.proxy ?? {})).toEqual(['/api/v1/'])
  const vite = await createViteServer(mergeConfig({ server, preview }, {
    root, configFile: false,
    envDir: false, appType: 'custom', optimizeDeps: { noDiscovery: true },
    server: { host, middlewareMode: true, hmr: false, watch: null, proxy: { '/api/v1/': { target } } },
  }))
  onTestFinished(() => vite.close())
  expect(vite.config.server.proxy?.['/api/v1/']).toMatchObject({ target })
  expect(vite.config.preview.proxy).toEqual(vite.config.server.proxy)
  const ui = createServer(vite.middlewares)
  const port = await listen(ui)
  onTestFinished(() => ui[Symbol.asyncDispose]())

  const allowed = ['/api/v1/calendar?from=2026-07-01&to=2026-07-31', '/api/v1/production-calendar/2026',
    '/api/v1/events/aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee/occurrences/2026-07-10', '/api/v1/auth/login']
  const blocked = ['/api', '/api/integration/v1/snapshot', '/api/v1', '/api/v10/balance',
    '/api/v1/../integration/v1/snapshot', '/api/v1/%2e%2e/integration/v1/snapshot',
    '/api/v1/..%2fintegration/v1/snapshot', '/api/v1/..\\integration/v1/snapshot']
  for (const path of [...allowed, ...blocked]) {
    // Pass the raw path so the client cannot normalize it before Vite sees it.
    const [res] = await once(get({ host, port, path, agent: false }), 'response')
    res.resume()
    expect(res.statusCode, path).toBe(allowed.includes(path) ? 204 : 404)
  }
  expect(received).toEqual(allowed)
})
