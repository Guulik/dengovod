import { assertNoHorizontalOverflow } from './helpers'
import { expect, inspectMobileWidths, shellReady, test } from './pwa-helpers'

test('install fallback объясняет ручную установку; отказ от browser prompt не запускает повторный prompt', async ({ page, deployment }, info) => {
  await deployment({ version: 'A' })
  await page.goto('/')
  await shellReady(page)
  // No automation claims a physical install. This event exercises only the browser-facing UI.
  await page.evaluate(() => {
    const event = new Event('beforeinstallprompt', { cancelable: true })
    Object.assign(window, { __qaPromptCalls: 0 })
    Object.assign(event, {
      prompt: async () => { Reflect.set(window, '__qaPromptCalls', Number(Reflect.get(window, '__qaPromptCalls')) + 1) },
      userChoice: Promise.resolve({ outcome: 'dismissed' }),
    })
    window.dispatchEvent(event)
  })
  const install = page.getByRole('button', { name: 'Установить', exact: true })
  await expect(install).toBeVisible()
  expect(await page.evaluate(() => Reflect.get(window, '__qaPromptCalls'))).toBe(0)
  await install.click()
  await expect(install).toHaveCount(0)
  expect(await page.evaluate(() => Reflect.get(window, '__qaPromptCalls'))).toBe(1)
  const help = page.getByRole('button', { name: 'Как установить', exact: true })
  await help.click()
  await expect(page.getByText(/меню браузера.*установ|установ.*меню браузера/i)).toBeVisible()
  await assertNoHorizontalOverflow(page)
  await info.attach('install-fallback', { body: await page.screenshot(), contentType: 'image/png' })
  await inspectMobileWidths(page, info, 'install-fallback')
  await page.getByRole('textbox', { name: 'Имя пользователя' }).fill('draft-after-install-decline')
  await expect(page.getByRole('textbox', { name: 'Имя пользователя' })).toHaveValue('draft-after-install-decline')
  expect(await page.evaluate(() => Reflect.get(window, '__qaPromptCalls'))).toBe(1)
})

test('iOS инструкция и standalone display mode: эмуляция браузерного окружения без заявления об установке', async ({ browser, baseURL, deployment }) => {
  await deployment({ version: 'A' })
  const ios = await browser.newContext({ baseURL, userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1', viewport: { width: 390, height: 844 }, serviceWorkers: 'allow' })
  try {
    const page = await ios.newPage()
    await page.goto('/')
    await page.getByRole('button', { name: 'Как установить' }).click()
    await expect(page.getByText(/Поделиться.*На экран Домой/)).toBeVisible()
    await assertNoHorizontalOverflow(page)
  } finally { await ios.close() }
  const installed = await browser.newContext({ baseURL, serviceWorkers: 'allow', viewport: { width: 390, height: 844 } })
  try {
    await installed.addInitScript(() => {
      const original = window.matchMedia.bind(window)
      window.matchMedia = (query) => {
        const result = original(query)
        if (query === '(display-mode: standalone)') Object.defineProperty(result, 'matches', { value: true })
        return result
      }
    })
    const page = await installed.newPage()
    await page.goto('/')
    await shellReady(page)
    await expect(page.getByRole('button', { name: /^(Установить|Как установить)$/ })).toHaveCount(0)
    const { loginUI, seedProfile } = await import('./helpers')
    const { login } = await seedProfile(installed.request, 50000)
    await loginUI(page, login)
    const navigation = page.getByRole('navigation', { name: 'Разделы' })
    await navigation.getByRole('link', { name: 'Аналитика' }).click()
    const month = page.getByLabel('Месяц отчёта')
    await month.focus()
    // A shortened visual area models the space occupied by a mobile keyboard.
    await page.setViewportSize({ width: 390, height: 410 })
    await expect(month).toBeFocused()
    await expect(navigation).toBeInViewport()
    await assertNoHorizontalOverflow(page)
    await navigation.getByRole('link', { name: 'Календарь' }).click()
    await expect(page.getByRole('heading', { name: 'План на месяц' })).toBeVisible()
  } finally { await installed.close() }
})

test('dev не регистрирует service worker и не пишет Cache Storage', async ({ page, deployment }, info) => {
  await deployment({ version: 'A' })
  const port = Number(info.config.metadata.e2eDevPort)
  await page.goto(`http://127.0.0.1:${port}/`)
  await expect(page.getByRole('textbox', { name: 'Имя пользователя' })).toBeVisible()
  expect(await page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).length)).toBe(0)
  expect(await page.evaluate(async () => await caches.keys())).toEqual([])
})

test('ошибка первоначальной регистрации SW не ломает обычный финансовый сайт и не обещает готовность offline', async ({ page, request, deployment }) => {
  await deployment({ version: 'A', swUnavailable: true })
  const { seedProfile, loginUI } = await import('./helpers')
  const profile = await seedProfile(request, 21987.65)
  await loginUI(page, profile.login)
  await expect(page.getByRole('button', { name: /Текущий баланс/ })).toContainText(/21\s*987,65/)
  await expect(page.getByText(/оболочка пока недоступна/i)).toBeVisible()
  await expect(page.getByText('Оболочка готова к открытию без сети', { exact: true })).toHaveCount(0)
  expect(await page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).length)).toBe(0)
  expect(await page.evaluate(async () => await caches.keys())).toEqual([])
})
