// QA-only A/B deployment host. Production has no test endpoints or build switches.
import { spawn } from 'node:child_process'
import { createServer, request as httpRequest } from 'node:http'
import { mkdtemp, readFile, rm, stat } from 'node:fs/promises'
import { createServer as createNetServer } from 'node:net'
import { tmpdir } from 'node:os'
import { extname, join, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build, createServer as createViteServer } from 'vite'

const frontend = fileURLToPath(new URL('..', import.meta.url))
const port = readPort('E2E_PWA_PORT', 4180)
const apiPort = readPort('E2E_PWA_API_PORT', 18090)
const devPort = readPort('E2E_PWA_DEV_PORT', 4181)
if (new Set([port, apiPort, devPort]).size !== 3) throw new Error('PWA ports must differ')
if (!process.env.E2E_RUN_TOKEN) throw new Error('Missing isolated host control token')
await checkPort(port)
await checkPort(apiPort)
await checkPort(devPort)
const scratch = await mkdtemp(join(tmpdir(), 'dengovod-pwa-e2e-'))
const executable = join(scratch, process.platform === 'win32' ? 'backend.exe' : 'backend')
const outputs = { A: join(scratch, 'web-A'), B: join(scratch, 'web-B') }
let active = 'A'
let swUnavailable = false
let rule
let backend
let server
let dev
let stopping = false
const held = new Set()
const counts = { held: 0, disconnected: 0, proxied: 0 }
const mime = { '.html': 'text/html; charset=utf-8', '.js': 'application/javascript', '.css': 'text/css', '.json': 'application/json', '.webmanifest': 'application/manifest+json', '.png': 'image/png', '.svg': 'image/svg+xml', '.ico': 'image/x-icon', '.woff2': 'font/woff2' }

function readPort(name, fallback) {
  const value = Number(process.env[name] ?? fallback)
  if (!Number.isInteger(value) || value < 1024 || value > 65535) throw new Error(`Invalid ${name}`)
  return value
}
async function checkPort(value) {
  await new Promise((done, fail) => {
    const probe = createNetServer()
    probe.once('error', fail)
    probe.listen(value, '127.0.0.1', () => probe.close(done))
  })
}
async function stop(code = 0) {
  if (stopping) return
  stopping = true
  await dev?.close()
  for (const release of held) release()
  server?.closeAllConnections()
  if (server) await new Promise((done) => server.close(done))
  if (backend && backend.exitCode === null) await new Promise((done) => { backend.once('exit', done); backend.kill() })
  if (resolve(scratch).startsWith(resolve(tmpdir()) + sep) && scratch.includes('dengovod-pwa-e2e-')) {
    await rm(scratch, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
  }
  process.exit(code)
}
process.on('SIGINT', () => void stop())
process.on('SIGTERM', () => void stop())

async function control(req, res, pathname) {
  res.setHeader('Cache-Control', 'no-store')
  if (pathname === '/__e2e__/ready') { res.end('isolated-pwa-ready'); return }
  if (req.method !== 'POST' || req.headers['x-e2e-run-token'] !== process.env.E2E_RUN_TOKEN) { res.writeHead(403).end(); return }
  if (pathname === '/__e2e__/shutdown') { res.end('stopping'); setTimeout(() => void stop(), 50); return }
  if (pathname !== '/__e2e__/control') { res.writeHead(404).end(); return }
  let raw = ''
  for await (const chunk of req) { raw += chunk; if (raw.length > 4096) throw new Error('Oversized control request') }
  const data = JSON.parse(raw || '{}')
  if (data.version !== undefined) {
    if (!['A', 'B'].includes(data.version)) { res.writeHead(400).end(); return }
    active = data.version
  }
  if (data.swUnavailable !== undefined) swUnavailable = Boolean(data.swUnavailable)
  if (data.rule !== undefined) rule = data.rule
  if (data.release) for (const release of held) release()
  if (data.reset) { rule = undefined; swUnavailable = false; for (const release of held) release(); counts.held = 0; counts.disconnected = 0; counts.proxied = 0 }
  res.setHeader('Content-Type', 'application/json')
  res.end(JSON.stringify({ version: active, counts, held: held.size }))
}
async function proxy(req, res, pathname) {
  let dropResponse = false
  if (rule && rule.remaining > 0 && req.method === rule.method && pathname.includes(rule.pathIncludes)) {
    rule.remaining--
    if (rule.mode === 'disconnect') { counts.disconnected++; req.socket.destroy(); return }
    dropResponse = rule.mode === 'hold-drop-response'
    if (rule.mode === 'hold' || dropResponse) {
      counts.held++
      await new Promise((done) => { const release = () => { held.delete(release); res.off('close', release); done() }; held.add(release); res.once('close', release) })
      if (res.destroyed) return
    }
  }
  counts.proxied++
  const upstream = httpRequest({ hostname: '127.0.0.1', port: apiPort, method: req.method, path: req.url, headers: { ...req.headers, host: `127.0.0.1:${apiPort}` } }, (response) => {
    if (dropResponse && response.statusCode === 200) {
      response.once('end', () => { counts.disconnected++; res.destroy() })
      response.resume()
      return
    }
    res.writeHead(response.statusCode ?? 502, { ...response.headers, 'cache-control': 'no-store' })
    response.pipe(res)
  })
  upstream.on('error', () => { if (!res.headersSent) res.writeHead(502); res.end() })
  req.pipe(upstream)
}
async function staticFile(req, res, pathname) {
  if (swUnavailable && pathname === '/sw.js') { res.writeHead(503, { 'Cache-Control': 'no-store' }).end('deployment unavailable'); return }
  let relative = decodeURIComponent(pathname).replace(/^\/+/, '')
  if (!relative) relative = 'index.html'
  const roots = [outputs[active], outputs[active === 'A' ? 'B' : 'A']]
  let file
  for (const root of roots) {
    const candidate = resolve(root, relative)
    if (!candidate.startsWith(resolve(root) + sep)) { res.writeHead(403).end(); return }
    try { if ((await stat(candidate)).isFile()) { file = candidate; break } } catch { /* missing asset */ }
    // Retain old hashed assets for existing tabs; never fall back to another index/SW.
    if (!relative.startsWith('assets/')) break
  }
  if (!file && /^login\/?$/.test(relative) && req.headers.accept?.includes('text/html')) file = join(outputs[active], 'index.html')
  if (!file) { res.writeHead(404, { 'Cache-Control': 'no-store' }).end(); return }
  res.writeHead(200, { 'Content-Type': mime[extname(file)] ?? 'application/octet-stream', 'Cache-Control': 'no-store' })
  res.end(await readFile(file))
}

try {
  console.log(`[pwa-e2e] temporary SQLite: ${join(scratch, 'test.sqlite')}; API: 127.0.0.1:${apiPort}`)
  await new Promise((done, fail) => {
    const child = spawn('go', ['build', '-o', executable, './cmd/server'], { cwd: resolve(frontend, '..', 'backend'), stdio: 'inherit', windowsHide: true })
    child.once('error', fail)
    child.once('exit', (code) => code === 0 ? done() : fail(new Error(`Go build exited ${code}`)))
  })
  backend = spawn(executable, [], { cwd: scratch, env: { ...process.env, ASSISTANT_ADDR: '', ASSISTANT_CREDENTIALS_PATH: '', DATABASE_PATH: join(scratch, 'test.sqlite'), HTTP_ADDR: `127.0.0.1:${apiPort}` }, stdio: 'inherit', windowsHide: true })
  backend.once('error', (error) => { console.error(error); void stop(1) })
  backend.once('exit', (code) => { if (!stopping) { console.error(`[pwa-e2e] backend exited ${code}`); void stop(1) } })
  let ready = false
  for (let attempt = 0; attempt < 100; attempt++) {
    try { if ((await fetch(`http://127.0.0.1:${apiPort}/api/v1/settings`, { signal: AbortSignal.timeout(1000) })).status === 401) { ready = true; break } } catch { /* startup */ }
    await new Promise((done) => setTimeout(done, 100))
  }
  if (!ready) throw new Error('Isolated PWA backend did not become ready')
  for (const version of ['A', 'B']) {
    const previousBuildId = process.env.PWA_BUILD_ID
    process.env.PWA_BUILD_ID = version
    try {
      await build({ root: frontend, build: { outDir: outputs[version], emptyOutDir: true }, plugins: [{ name: 'qa-public-build-marker', transformIndexHtml: () => [{ tag: 'meta', attrs: { name: 'e2e-build', content: version }, injectTo: 'head' }] }] })
    } finally {
      if (previousBuildId === undefined) delete process.env.PWA_BUILD_ID
      else process.env.PWA_BUILD_ID = previousBuildId
    }
    // Fail explicitly until the implementation produces an actual generated worker.
    await stat(join(outputs[version], 'sw.js'))
  }
  if ((await readFile(join(outputs.A, 'sw.js'), 'utf8')) === (await readFile(join(outputs.B, 'sw.js'), 'utf8'))) throw new Error('A/B produced identical service workers')
  // Vite build initializes NODE_ENV in-process. The dev fixture needs a fresh
  // development environment to inject React Refresh's HTML preamble.
  process.env.NODE_ENV = 'development'
  dev = await createViteServer({ root: frontend, server: { host: '127.0.0.1', port: devPort, strictPort: true, watch: { ignored: ['**/e2e/.artifacts/**'] }, proxy: { '/api/v1/': { target: `http://127.0.0.1:${apiPort}` } } } })
  await dev.listen()
  server = createServer((req, res) => {
    const pathname = new URL(req.url ?? '/', `http://127.0.0.1:${port}`).pathname
    const action = pathname.startsWith('/__e2e__/') ? control(req, res, pathname) : pathname === '/api' || pathname.startsWith('/api/') ? proxy(req, res, pathname) : staticFile(req, res, pathname)
    void action.catch((error) => { console.error('[pwa-e2e]', error); if (!res.headersSent) res.writeHead(500); res.end() })
  })
  await new Promise((done, fail) => { server.once('error', fail); server.listen(port, '127.0.0.1', done) })
  console.log(`[pwa-e2e] builds A/B ready at http://127.0.0.1:${port}`)
} catch (error) { console.error(error); await stop(1) }
