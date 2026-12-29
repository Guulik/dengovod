import { operationsOn } from './operations'
import { assertNoHorizontalOverflow, dayCell, dayDetail, loginUI, moscowToday, seedProfile } from './helpers'
import { cacheAudit, expect, inspectMobileWidths, shellReady, startProfile, test } from './pwa-helpers'

test('manifest и реальные PNG-иконки: публичные метаданные, MIME, размеры и отсутствие внешнего CDN', async ({ page, request, deployment }, info) => {
  await deployment({ version: 'A' })
  const origins = new Set<string>()
  page.on('request', (req) => { if (/^https?:/.test(req.url())) origins.add(new URL(req.url()).origin) })
  await page.goto('/')
  await shellReady(page)
  await expect(page.getByText('Оболочка готова к открытию без сети', { exact: true })).toBeVisible()
  await page.evaluate(() => {
    window.dispatchEvent(new Event('focus'))
    window.dispatchEvent(new Event('focus'))
    window.dispatchEvent(new Event('online'))
  })
  expect(await page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).length)).toBe(1)
  await expect(page.locator('html')).toHaveAttribute('lang', 'ru')
  const manifestUrl = await page.locator('link[rel="manifest"]').getAttribute('href')
  expect(manifestUrl).toBeTruthy()
  const response = await request.get(manifestUrl!)
  expect(response.ok()).toBeTruthy()
  expect(response.headers()['content-type']).toMatch(/manifest\+json|application\/json/)
  const manifest = await response.json()
  expect(manifest).toMatchObject({ name: 'Деньговод', short_name: 'Деньговод', id: '/', scope: '/', start_url: '/', display: 'standalone', lang: 'ru' })
  expect(manifest.description).toEqual(expect.any(String))
  expect(manifest.theme_color).toMatch(/^#/)
  expect(manifest.background_color).toMatch(/^#/)
  for (const [size, purpose] of [[192, 'any'], [512, 'any'], [512, 'maskable']] as const) {
    const icon = manifest.icons.find((item: { sizes: string; purpose?: string }) => item.sizes === `${size}x${size}` && (item.purpose ?? 'any').split(' ').includes(purpose))
    expect(icon).toBeTruthy()
    expect(icon.type).toBe('image/png')
    const image = await request.get(icon.src)
    expect(image.headers()['content-type']).toContain('image/png')
    const png = await image.body()
    expect(png.subarray(0, 8).toString('hex')).toBe('89504e470d0a1a0a')
    expect([png.readUInt32BE(16), png.readUInt32BE(20)]).toEqual([size, size])
  }
  const apple = await page.locator('link[rel="apple-touch-icon"]').getAttribute('href')
  expect(apple).toBeTruthy()
  const png = await (await request.get(apple!)).body()
  expect([png.readUInt32BE(16), png.readUInt32BE(20)]).toEqual([180, 180])
  expect([...origins]).toEqual([new URL(page.url()).origin])
  await info.attach('public-cache-audit', { body: JSON.stringify(await cacheAudit(page, []), null, 2), contentType: 'application/json' })
  await assertNoHorizontalOverflow(page)
})

test('холодный offline reload загружает оболочку, не выдумывает баланс и не возвращает HTML вместо API', async ({ page, context, request, deployment }, info) => {
  await deployment({ version: 'A' })
  const profile = await seedProfile(request, 24381.79)
  await startProfile(page, profile.login)
  await expect(page.getByRole('button', { name: /Текущий баланс/ })).toContainText(/24\s*381,79/)
  await context.setOffline(true)
  await expect(page.getByText(/нет подключения|нет сети|без сети|не обновляются|соединени.*недоступ|офлайн/i).first()).toBeVisible()
  // A new document has no React Query financial state from the old page.
  await page.close()
  const cold = await context.newPage()
  await cold.goto('/')
  await expect(cold.getByRole('heading', { name: 'План на месяц' })).toBeVisible()
  await expect(cold.getByText(/нет подключения|нет сети|без сети|не удалось.*загруз|ошибка.*сет|соединени|офлайн/i).first()).toBeVisible()
  await expect(cold.getByRole('button', { name: /Текущий баланс/ })).toContainText(/24\s*381,79/)
  await expect(cold.getByText(/Последнее обновление по Москве/)).toBeVisible()
  await expect(cold.getByRole('dialog', { name: 'Настроим ваш прогноз' })).toHaveCount(0)
  await expect(cold.getByRole('button', { name: 'Указать текущий остаток' })).toHaveCount(0)
  const probes = await cold.evaluate(async () => {
    const values = []
    for (const path of ['/api', '/api/v1/balance', '/api/v1/not-found', '/__e2e__/not-found', '/missing-file.json']) {
      try {
        const result = await fetch(path)
        values.push({ path, html: /text\/html/.test(result.headers.get('content-type') ?? '') || /<!doctype html/i.test(await result.text()), failed: false })
      } catch { values.push({ path, html: false, failed: true }) }
    }
    return values
  })
  expect(probes.every((probe) => !probe.html)).toBe(true)
  expect(probes.filter((probe) => probe.path.startsWith('/api')).every((probe) => probe.failed)).toBe(true)
  await info.attach('offline-network-probes', { body: JSON.stringify(probes, null, 2), contentType: 'application/json' })
  await assertNoHorizontalOverflow(cold)
  await info.attach('cold-offline-shell', { body: await cold.screenshot(), contentType: 'image/png' })
  await inspectMobileWidths(cold, info, 'cold-offline-shell')
  await context.setOffline(false)
  await cold.reload()
  await expect(cold.getByRole('button', { name: /Текущий баланс/ })).toContainText(/24\s*381,79/)
})

test('реальные профили A/B и финансовые POST не оставляют URL, токены или суммы в Cache Storage', async ({ page, request, deployment }, info) => {
  await deployment({ version: 'A' })
  const profiles = [await seedProfile(request, 71829.44), await seedProfile(request, 94612.87)]
  const privateValues: string[] = []
  for (const [index, profile] of profiles.entries()) {
    const balanceRequest = page.waitForRequest((req) => new URL(req.url()).pathname === '/api/v1/balance' && req.method() === 'GET')
    if (index) { await page.getByRole('button', { name: 'Выйти' }).click(); await loginUI(page, profile.login) }
    else await startProfile(page, profile.login)
    const comment = `private-pwa-${profile.login}`
    const authorization = (await (await balanceRequest).allHeaders()).authorization
    expect(authorization).toMatch(/^Bearer \S+$/)
    const browserToken = authorization.slice('Bearer '.length)
    await expect(page.getByRole('button', { name: /Текущий баланс/ })).toContainText(index ? /94\s*612,87/ : /71\s*829,44/)
    privateValues.push(profile.login, profile.token, browserToken, comment, index ? '9461287' : '7182944')
    await dayCell(page, moscowToday()).click()
    await dayDetail(page).getByRole('button', { name: 'Добавить', exact: true }).click()
    const modal = page.getByRole('dialog', { name: 'Новая операция' })
    await modal.getByLabel('Сумма, ₽', { exact: true }).fill('137.29')
    await modal.getByLabel('Комментарий', { exact: true }).fill(comment)
    await modal.getByRole('button', { name: 'Сохранить', exact: true }).click()
    await expect(modal).toBeHidden()
    expect((await operationsOn(request, profile.headers)).filter(item => item.comment === comment)).toHaveLength(1)
    await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  }
  await info.attach('two-real-user-cache-audit', { body: JSON.stringify(await cacheAudit(page, privateValues), null, 2), contentType: 'application/json' })
})
