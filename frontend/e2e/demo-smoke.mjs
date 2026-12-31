// From repository root after npm ci and the production build:
// E2E_BROWSER_CHANNEL=chrome node frontend/e2e/demo-smoke.mjs
import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { createHash, X509Certificate } from 'node:crypto'
import { once } from 'node:events'
import { mkdtemp, readFile, realpath, rm } from 'node:fs/promises'
import { get } from 'node:https'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { fileURLToPath } from 'node:url'
import { chromium, expect } from '@playwright/test'
import { assertNoHorizontalOverflow, createExpenseUI, dayCell, dayDetail, loginUI, moscowToday, uniqueLogin } from './helpers.ts'

const root = fileURLToPath(new URL('../..', import.meta.url))
const script = join(root, 'scripts/demo.sh')
const login = uniqueLogin()
const date = moscowToday()
const interrupt = new AbortController()
for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.on(signal, () => interrupt.abort())
const sandbox = await mkdtemp(join(await realpath(tmpdir()), 'dengovod-demo-'))
const original = join(sandbox, 'original')
const restored = join(sandbox, 'restored')
const backup = join(sandbox, 'backup.db')

function options(directory) {
  const env = {
    ...process.env, DEMO_DIR: directory, DEMO_DIST: join(root, 'frontend/dist'),
    DEMO_HTTPS_ADDR: '127.0.0.1:0', GOPROXY: 'off',
  }
  for (const key of ['HTTP_ADDR', 'DATABASE_PATH', 'ASSISTANT_ADDR', 'ASSISTANT_CREDENTIALS_PATH', 'DENGOVOD_RULES_FILE']) delete env[key]
  return { cwd: root, env }
}

function run(directory, command, shouldFail = false) {
  interrupt.signal.throwIfAborted()
  const args = command === 'init' ? [command] : [command, backup]
  const result = spawnSync(script, args, { ...options(directory), stdio: 'ignore', timeout: 60_000 })
  if (result.error) throw result.error
  assert.ok(shouldFail ? result.status > 0 : result.status === 0, `Unexpected demo.sh ${command} status: ${result.status}`)
}

async function checkHTTPS(origin, ca) {
  // The client trusts only this demo's certificate. Keep the raw encoded path intact.
  for (const [path, status, headers] of [
    ['/healthz', 200],
    ['/theme-init.js', 200],
    ['/healthz', 403, { Host: '127.0.0.1' }],
    ['/healthz', 403, { Origin: 'https://127.0.0.1:1' }],
    ['/api/v1/balance', 401],
    ['/api/integration/v1/snapshot', 404],
    ['/api/v10/balance', 404],
    ['/api/v1/%2e%2e/integration/v1/snapshot', 404],
    ['/missing.js', 404],
  ]) {
    const response = await new Promise((resolve, reject) => {
      get(origin, { path, headers, ca, agent: false, rejectUnauthorized: true, signal: AbortSignal.timeout(5000) }, resolve)
        .on('error', reject)
    })
    response.resume()
    assert.equal(response.statusCode, status, path)
    assert.doesNotMatch(response.headers['content-type'] ?? '', /text\/html/i, path)
  }
}

async function withDemo(directory, scenario) {
  interrupt.signal.throwIfAborted()
  const ca = await readFile(join(directory, 'localhost.pem'))
  const key = new X509Certificate(ca).publicKey.export({ type: 'spki', format: 'der' })
  const pin = createHash('sha256').update(key).digest('base64')
  const server = spawn(script, ['serve'], { ...options(directory), stdio: ['ignore', 'pipe', 'ignore'] })
  const lines = createInterface({ input: server.stdout })
  const stopped = new Promise(resolve => server.once('close', resolve))
  let browser
  const cancel = () => void browser.close()
  let lineCount = 0
  let started = false
  lines.on('line', () => { lineCount++ })
  try {
    const ready = once(lines, 'line', { signal: AbortSignal.timeout(90_000) })
    const [origin] = await Promise.race([ready, once(server, 'exit').then(([code, signal]) => {
      throw new Error(`Demo stopped before reporting its HTTPS URL (${signal ?? code})`)
    })])
    assert.ok(/^https:\/\/127\.0\.0\.1:[1-9]\d{0,4}$/.test(origin), 'Expected the demo loopback URL')
    started = true
    interrupt.signal.throwIfAborted()
    await checkHTTPS(origin, ca)
    // Limit the exception to this key and this ephemeral Chrome process, including its service worker.
    browser = await chromium.launch({
      channel: process.env.E2E_BROWSER_CHANNEL,
      handleSIGINT: false, handleSIGTERM: false, handleSIGHUP: false,
      args: [`--ignore-certificate-errors-spki-list=${pin}`, '--no-proxy-server', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'],
    })
    interrupt.signal.throwIfAborted()
    interrupt.signal.addEventListener('abort', cancel)
    const context = await browser.newContext({ baseURL: origin, timezoneId: 'Europe/Moscow' })
    context.setDefaultTimeout(10_000)
    await context.route(url => url.origin !== origin, route => route.abort())
    const page = await context.newPage()
    await loginUI(page, login)
    await expect(page.getByRole('banner').getByText(login, { exact: true })).toBeVisible()
    await scenario(page)
  } finally {
    interrupt.signal.removeEventListener('abort', cancel)
    try {
      await browser?.close()
    } finally {
      server.kill('SIGTERM')
      const kill = setTimeout(() => server.kill('SIGKILL'), 15_000)
      const code = await stopped
      clearTimeout(kill)
      lines.close()
      if (started) {
        assert.equal(code, 0, 'Demo server should shut down cleanly')
        assert.equal(lineCount, 1, 'Server stdout must contain only the loopback URL')
      }
    }
  }
}

const balance = page => page.getByRole('button', { name: /Текущий баланс/ })
const rows = page => dayDetail(page).getByRole('article')
const first = 'Тетрадь'
const second = 'Карандаш'

async function expectRubles(container, amount) {
  await expect(container.getByText(`${amount} ₽`, { exact: true })).toBeVisible()
}

async function expectEvening(page, amount) {
  const cell = dayCell(page, date)
  // The narrow calendar omits the currency symbol but exposes the exact amount.
  await expect(cell).toHaveAccessibleDescription(`Баланс на конец дня ${amount} ₽`)
  await expect(cell.getByText(new RegExp(`^${amount}(?:\\s*₽)?$`))).toBeVisible()
}

async function reconcile(page) {
  await page.getByRole('button', { name: 'Указать текущий остаток' }).click()
  const setup = page.getByRole('dialog', { name: 'Настроим ваш прогноз' })
  await setup.getByLabel('Текущий баланс, ₽').fill('900')
  await setup.getByLabel('Базовая стоимость дня, ₽').fill('0')
  await setup.getByLabel('Горизонт планирования').selectOption('END_OF_MONTH')
  await setup.getByRole('button', { name: 'Начать планировать' }).click()
  await expectRubles(balance(page), 900)
  await balance(page).click()
  const modal = page.getByRole('dialog', { name: 'Текущий баланс' })
  await modal.getByLabel('Новый баланс, ₽').fill('800')
  await modal.getByRole('button', { name: 'Сохранить' }).click()
  await expect(modal).toBeHidden()
  await expectRubles(balance(page), 800)
  await expectEvening(page, 800)
  await dayCell(page, date).click()
}

async function spend(page, comment, amount, before, after) {
  await createExpenseUI(page, comment, amount)
  const row = rows(page).filter({ hasText: comment })
  await expect(row).toContainText('План · Обязательный расход')
  await expectRubles(balance(page), before)
  await expectEvening(page, after)
  await row.getByRole('button', { name: 'Подтвердить исполнение' }).click()
  await row.getByRole('button', { name: 'Сейчас', exact: true }).click()
  await row.getByRole('button', { name: 'Подтвердить факт' }).click()
  await expect(row).toContainText('Факт · Обязательный расход')
  await expectRubles(balance(page), after)
  await expectEvening(page, after)
}

async function checkLedger(page, both = false) {
  const total = both ? 650 : 700
  await expectRubles(balance(page), total)
  await expectEvening(page, total)
  await dayCell(page, date).click()
  await expect(rows(page)).toHaveCount(both ? 2 : 1)
  await expect(rows(page).filter({ hasText: first })).toContainText(/Факт · Обязательный расход\s*−100\s*₽/)
  if (both) await expect(rows(page).filter({ hasText: second })).toContainText(/Факт · Обязательный расход\s*−50\s*₽/)
  await assertNoHorizontalOverflow(page)
}

async function checkOfflineShell(page) {
  await expect(page.getByText('Оболочка готова к открытию без сети')).toBeVisible()
  await page.waitForFunction(async () => (await navigator.serviceWorker.getRegistration())?.active?.state === 'activated')
  // The first document may be uncontrolled. Observe the authenticated request from a new document.
  const [response] = await Promise.all([
    page.waitForResponse(res => res.fromServiceWorker() && res.request().method() === 'GET' && new URL(res.url()).pathname === '/api/v1/balance'),
    page.reload(),
  ])
  assert.equal(response.status(), 200)
  assert.ok(/^Bearer \S+$/.test(await response.request().headerValue('authorization')), 'Expected an authenticated balance request')
  assert.deepEqual((await response.json()).computed_balance, { amount: 70_000, currency: 'RUB' })
  await expectRubles(balance(page), 700)
  await expectEvening(page, 700)
  const context = page.context()
  await page.close()
  await context.setOffline(true)
  const cold = await context.newPage()
  const document = await cold.goto('/')
  assert.ok(document?.fromServiceWorker())
  await expect(cold.getByRole('heading', { name: 'План на месяц' })).toBeVisible()
  await expect(cold.getByRole('status').filter({ hasText: 'Нет сети. Финансовые данные не обновляются' })).toBeVisible()
  const saved = cold.getByRole('complementary', { name: 'Данные на устройстве' })
  await expect(saved).toContainText('Сохранённые данные могут устареть.')
  await expect(saved).toContainText('Последнее обновление по Москве')
  await expect(saved).toContainText(/Остаток · [0-9.]+ [0-9:]+/)
  await expect(saved).toContainText(/Календарь · [0-9.]+ [0-9:]+/)
  await checkLedger(cold)
  assert.ok(await cold.evaluate(() => fetch('/api/v1/balance').then(() => false, () => true)), 'Balance API must be unavailable offline')
  assert.ok(await cold.evaluate(async () => {
    for (const name of await caches.keys()) {
      for (const request of await (await caches.open(name)).keys()) {
        if (new URL(request.url).pathname.startsWith('/api/') || request.headers.has('authorization')) return false
      }
    }
    return true
  }), 'Public shell cache must exclude API requests')
}

try {
  run(original, 'init')
  await withDemo(original, async page => {
    await reconcile(page)
    await spend(page, first, '100', 800, 700)
    await checkOfflineShell(page)
  })
  console.log('PASS: verified HTTPS, calendar, confirmed expense, offline snapshot, API excluded from Cache Storage')
  await withDemo(original, async page => {
    await checkLedger(page)
    run(original, 'backup')
    await spend(page, second, '50', 700, 650)
    await page.reload()
    await checkLedger(page, true)
  })
  const db = join(original, 'demo.db')
  const [before, copy] = await Promise.all([readFile(db), readFile(backup)])
  async function checkSources() {
    assert.ok(before.equals(await readFile(db)), 'Original database must be preserved')
    assert.ok(copy.equals(await readFile(backup)), 'Backup must be preserved')
  }
  run(original, 'backup', true)
  run(original, 'restore', true)
  await checkSources()
  run(restored, 'restore')
  await withDemo(restored, async page => {
    await page.setViewportSize({ width: 390, height: 844 })
    const nav = page.getByRole('navigation', { name: 'Разделы' })
    await expect(nav.getByRole('link')).toHaveText(['Календарь', 'Цели', 'Прогноз', 'Аналитика'])
    for (const name of ['Цели', 'Календарь']) {
      const link = nav.getByRole('link', { name, exact: true })
      await link.click()
      await expect(page.getByRole('group', { name, exact: true })).toBeFocused()
      // Check after the section's scroll handler has run.
      await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
      await expect(nav.locator('[aria-current="location"]')).toHaveText(name)
    }
    await checkLedger(page)
  })
  await checkSources()
  console.log('PASS: restart, live backup, overwrite refusal, restored calendar at 390px')
} finally {
  await rm(sandbox, { recursive: true, force: true, maxRetries: 3 })
}
