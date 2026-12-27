import { test as base, expect, type APIRequestContext, type Page, type TestInfo } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { assertNoHorizontalOverflow, loginUI } from './helpers'

type HostState = { version: 'A' | 'B'; held: number; counts: { held: number; disconnected: number; proxied: number } }
type HostCommand = {
  version?: 'A' | 'B'
  reset?: boolean
  release?: boolean
  swUnavailable?: boolean
  rule?: { method: string; pathIncludes: string; mode: 'hold' | 'disconnect' | 'hold-drop-response'; remaining: number } | null
}
export type Deployment = (command: HostCommand) => Promise<HostState>

export async function control(request: APIRequestContext, info: TestInfo, command: HostCommand): Promise<HostState> {
  const response = await request.post('/__e2e__/control', {
    headers: { 'x-e2e-run-token': String(info.config.metadata.e2eRunToken) },
    data: command,
  })
  expect(response.ok()).toBeTruthy()
  return response.json()
}

export const test = base.extend<{ deployment: Deployment; runtimeAudit: void }>({
  runtimeAudit: [async ({ context }, provide, info) => {
    const errors: string[] = []
    const consoleErrors: string[] = []
    context.on('weberror', (event) => errors.push(`page: ${event.error().stack ?? event.error().message}`))
    context.on('console', (message) => { if (message.type() === 'error') consoleErrors.push(`page-console: ${message.text()}`) })
    context.on('serviceworker', (worker) => {
      worker.on('console', (message) => {
        if (message.type() === 'error') {
          consoleErrors.push(`worker-console: ${message.text()}`)
          if (/qa-worker-runtime|InvalidStateError|respondWith/.test(message.text())) errors.push(`worker: ${message.text()}`)
        }
      })
      void worker.evaluate(() => {
        // Observe actual worker exceptions; never intercept a fetch or alter its response.
        globalThis.addEventListener('error', (event) => console.error('[qa-worker-runtime]', event.message))
        globalThis.addEventListener('unhandledrejection', (event) => console.error('[qa-worker-runtime]', String(event.reason)))
      }).catch(() => { /* An already stopped worker cannot be instrumented. */ })
    })
    await provide()
    await info.attach('page-and-serviceworker-errors', { body: JSON.stringify({ errors, consoleErrors }, null, 2), contentType: 'application/json' })
    // Transport failures are deliberately exercised offline and during failed updates.
    expect(errors.filter((error) => !/TypeError: Failed to fetch|TypeError: NetworkError/.test(error))).toEqual([])
    expect(consoleErrors.filter((error) => /InvalidStateError|respondWith.*already|already.*respondWith/.test(error))).toEqual([])
  }, { auto: true }],
  deployment: async ({ request }, provide, info) => {
    const deployment: Deployment = (command) => control(request, info, command)
    await deployment({ version: 'A', reset: true })
    try { await provide(deployment) } finally { await deployment({ version: 'A', reset: true }) }
  },
})
export { expect }

export const updateButton = (page: Page) => page.getByRole('button', { name: 'Обновить', exact: true })
export const buildMarker = (page: Page) => page.locator('meta[name="e2e-build"]')

export async function inspectMobileWidths(page: Page, info: TestInfo, label: string) {
  await assertNoHorizontalOverflow(page)
  if (info.project.name !== 'pwa-mobile-390') return
  const original = page.viewportSize()!
  try {
    for (const width of [390, 320]) {
      await page.setViewportSize({ width, height: width === 320 ? 780 : 844 })
      await assertNoHorizontalOverflow(page)
      await info.attach(`${label}-${width}`, { body: await page.screenshot(), contentType: 'image/png' })
    }
  } finally { await page.setViewportSize(original) }
}

export async function shellReady(page: Page) {
  await page.evaluate(async () => { await navigator.serviceWorker.ready })
  // The initial document can be uncontrolled: the implementation must not clientsClaim.
  if (!await page.evaluate(() => Boolean(navigator.serviceWorker.controller))) await page.reload()
  await expect.poll(() => page.evaluate(() => Boolean(navigator.serviceWorker.controller))).toBe(true)
  await expect.poll(() => page.evaluate(async () => (await caches.keys()).length)).toBeGreaterThan(0)
}

export async function startProfile(page: Page, login: string) {
  await loginUI(page, login)
  await shellReady(page)
  await expect(page.getByRole('heading', { name: 'План на месяц' })).toBeVisible()
  await expect(buildMarker(page)).toHaveAttribute('content', 'A')
}

export async function offerBuildB(page: Page, deployment: Deployment) {
  await deployment({ version: 'B' })
  await page.evaluate(async () => {
    const registration = await navigator.serviceWorker.getRegistration()
    if (!registration) throw new Error('Production registration is missing')
    await registration.update()
  })
  await expect.poll(() => page.evaluate(async () => Boolean((await navigator.serviceWorker.getRegistration())?.waiting))).toBe(true)
  await expect(page.getByText(/^Доступно обновление\./)).toBeVisible()
}

export async function applyBuildB(page: Page) {
  await expect(updateButton(page)).toBeEnabled()
  await updateButton(page).click()
  await expect(buildMarker(page)).toHaveAttribute('content', 'B')
  await expect(page.getByRole('heading', { name: 'План на месяц' })).toBeVisible()
}

export async function documentSentinel(page: Page) {
  const sentinel = randomUUID()
  await page.evaluate((value) => { Object.assign(window, { __qaDocumentSentinel: value }) }, sentinel)
  return async () => {
    expect(await page.evaluate(() => Reflect.get(window, '__qaDocumentSentinel'))).toBe(sentinel)
    await expect(buildMarker(page)).toHaveAttribute('content', 'A')
  }
}

export async function cacheAudit(page: Page, forbidden: string[]) {
  const audit = await page.evaluate(async (secrets) => {
    const entries: { cache: string; url: string; type: string; violations: string[] }[] = []
    for (const name of await caches.keys()) {
      const cache = await caches.open(name)
      for (const request of await cache.keys()) {
        const response = await cache.match(request)
        const type = response?.headers.get('content-type') ?? ''
        const body = await response?.clone().text() ?? ''
        const violations: string[] = []
        const url = new URL(request.url)
        if (url.pathname === '/api' || url.pathname.startsWith('/api/')) violations.push('API URL')
        if (url.pathname.startsWith('/__e2e__/')) violations.push('fixture URL')
        if (request.method !== 'GET') violations.push('mutation')
        if (request.headers.has('authorization')) violations.push('authorization header')
        if (/\.map$|\.json$/.test(url.pathname)) violations.push('unapproved JSON/sourcemap')
        if (!/\.(?:html|js|css|png|svg|ico|webmanifest|woff2?)$/.test(url.pathname) && url.pathname !== '/') violations.push('outside public allowlist')
        if (secrets.some((secret) => secret && `${name}\n${request.url}\n${body}`.includes(secret))) violations.push('private profile data')
        entries.push({ cache: name, url: request.url, type, violations })
      }
    }
    return entries
  }, forbidden)
  expect(audit.length).toBeGreaterThan(0)
  expect(audit.filter((entry) => entry.violations.length)).toEqual([])
  return audit
}

export async function expectBlocked(page: Page, intact: () => Promise<void>) {
  const button = updateButton(page)
  // Contract permits hiding the action or presenting it disabled during a financial edit.
  if (await button.isVisible()) await expect(button).toBeDisabled()
  await intact()
}
