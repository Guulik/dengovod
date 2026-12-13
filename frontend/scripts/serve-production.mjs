import { createReadStream } from 'node:fs'
import { realpath, stat } from 'node:fs/promises'
import { createServer, request } from 'node:http'
import { isAbsolute, relative, resolve, sep } from 'node:path'
import { pipeline } from 'node:stream'
import { fileURLToPath } from 'node:url'

const host = '127.0.0.1'
const port = readPort('DENGOVOD_SERVE_PORT', 4173)
const apiPort = readPort('DENGOVOD_API_PORT', 8080)
const dist = process.env.DENGOVOD_DIST_DIR ?? fileURLToPath(new URL('../dist/', import.meta.url))
const root = await realpath(dist).catch(() => null)
const index = root && await stat(resolve(root, 'index.html')).catch(() => null)
if (!index?.isFile()) {
  console.error(`В ${dist} нет production-сборки. Выполните npm run build.`)
  process.exit(1)
}

const mimeTypes = {
  html: 'text/html; charset=utf-8',
  js: 'text/javascript; charset=utf-8',
  css: 'text/css; charset=utf-8',
  webmanifest: 'application/manifest+json',
  svg: 'image/svg+xml',
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  webp: 'image/webp',
  woff: 'font/woff',
  woff2: 'font/woff2',
}
const hopHeaders = ['connection', 'keep-alive', 'proxy-authenticate', 'proxy-authorization', 'te', 'trailer', 'transfer-encoding', 'upgrade']

function readPort(name, fallback) {
  const value = Number(process.env[name] ?? fallback)
  if (!Number.isInteger(value) || value < 1 || value > 65535) throw new Error(`Недопустимый порт: ${name}`)
  return value
}

function reply(response, status, body, type = 'text/plain; charset=utf-8') {
  response.writeHead(status, { 'Content-Type': type, 'Cache-Control': 'no-store' })
  response.end(body)
}

function forwardedHeaders(source) {
  const headers = { ...source }
  const nominated = String(headers.connection ?? '').split(',').map((name) => name.trim().toLowerCase())
  for (const name of [...hopHeaders, ...nominated]) delete headers[name]
  return headers
}

function proxy(incoming, response) {
  const upstream = request({
    hostname: host,
    port: apiPort,
    method: incoming.method,
    path: incoming.url,
    headers: { ...forwardedHeaders(incoming.headers), host: `${host}:${apiPort}` },
  }, (backend) => {
    response.writeHead(backend.statusCode ?? 502, { ...forwardedHeaders(backend.headers), 'cache-control': 'no-store' })
    pipeline(backend, response, () => undefined)
  })
  upstream.setTimeout(30_000, () => upstream.destroy(new Error('API timeout')))
  upstream.on('error', (error) => {
    if (response.destroyed) return
    console.error(`API proxy: ${error.code ?? error.message}`)
    if (response.headersSent) response.destroy()
    else reply(response, 502, '{"error":{"code":"API_UNAVAILABLE","message":"Не удалось подключиться к API"}}', 'application/json')
  })
  response.on('close', () => { if (!response.writableFinished) upstream.destroy() })
  incoming.on('error', () => upstream.destroy())
  incoming.pipe(upstream)
}

async function serve(incoming, response) {
  let pathname
  try {
    pathname = decodeURIComponent((incoming.url ?? '').split('?', 1)[0])
  } catch {
    return reply(response, 400, 'Bad request')
  }
  if (!pathname.startsWith('/') || pathname.startsWith('//') ||
      /[\\:]/.test(pathname) ||
      Array.from(pathname).some((char) => char.charCodeAt(0) < 32 || char.charCodeAt(0) === 127) ||
      pathname.split('/').some((part) => part === '.' || part === '..' || /[. ]$/.test(part))) {
    return reply(response, 400, 'Bad request')
  }
  if (/^\/api(?:\/|$)/.test(pathname)) return proxy(incoming, response)
  if (incoming.method !== 'GET' && incoming.method !== 'HEAD') {
    response.setHeader('Allow', 'GET, HEAD')
    return reply(response, 405, 'Method not allowed')
  }
  if (pathname === '/__health') return reply(response, 200, '{"status":"ok"}', 'application/json')

  const publicPath = /^\/(?:login\/?)?$/.test(pathname) ? '/index.html' : pathname
  let file
  let info
  try {
    file = await realpath(resolve(root, `.${publicPath}`))
    const location = relative(root, file)
    if (location === '..' || location.startsWith(`..${sep}`) || isAbsolute(location)) return reply(response, 404, 'Not found')
    info = await stat(file)
  } catch (error) {
    if (error.code === 'ENOENT' || error.code === 'ENOTDIR') return reply(response, 404, 'Not found')
    throw error
  }
  if (!info.isFile()) return reply(response, 404, 'Not found')
  const extension = publicPath.split('.').at(-1)
  const immutable = /^\/assets\/[^/]+-[\w-]{8,}\.[a-z0-9]+$/i.test(publicPath)
  response.writeHead(200, {
    'Content-Type': Object.hasOwn(mimeTypes, extension) ? mimeTypes[extension] : 'application/octet-stream',
    'Content-Length': info.size,
    'Cache-Control': immutable ? 'public, max-age=31536000, immutable' : 'no-store',
    'X-Content-Type-Options': 'nosniff',
  })
  if (incoming.method === 'HEAD') return response.end()
  pipeline(createReadStream(file), response, (error) => {
    if (error && error.code !== 'ERR_STREAM_PREMATURE_CLOSE') console.error(`Static response: ${error.code ?? error.message}`)
  })
}

const server = createServer((incoming, response) => {
  void serve(incoming, response).catch((error) => {
    console.error(`Local server: ${error.code ?? error.message}`)
    if (response.headersSent) response.destroy()
    else reply(response, 500, 'Internal server error')
  })
})
server.on('error', (error) => {
  console.error(`Local server: ${error.message}`)
  process.exitCode = 1
})
server.listen(port, host, () => console.log(`Деньговод: http://${host}:${port} (API: ${host}:${apiPort})`))
