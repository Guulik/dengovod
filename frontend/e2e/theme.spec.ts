import { randomUUID } from 'node:crypto'
import { expect, test, type Locator, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, calendar, loginUI, moscowToday, seedProfile } from './helpers'

const root = (page: Page) => page.locator('html')
const settings = (page: Page) => page.getByRole('button', { name: 'Настройки', exact: true })
const radio = (page: Page, name: string) => page.getByRole('radio', { name, exact: true })

async function capture(page: Page, name: string) {
  await assertNoHorizontalOverflow(page)
  await page.screenshot({ path: test.info().outputPath(name + '.png'), animations: 'disabled' })
}

// Resolve rendered CSS colours (including OKLCH) to sRGB. Composite translucent
// backgrounds over ancestors; this checks solid fills, not images or overlaps.
async function contrast(scope: Locator) {
  const report = await scope.evaluate(container => {
    const ctx = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!
    const cache = new Map<string, number[]>()
    function rgba(color: string) {
      if (!cache.has(color)) {
        ctx.clearRect(0, 0, 1, 1)
        ctx.fillStyle = color
        ctx.fillRect(0, 0, 1, 1)
        cache.set(color, Array.from(ctx.getImageData(0, 0, 1, 1).data))
      }
      return cache.get(color)!
    }
    function over(fg: number[], bg: number[]) {
      return fg.slice(0, 3).map((v, i) => bg[i] + (v - bg[i]) * fg[3] / 255)
    }
    function background(el: Element | null): number[] {
      if (!el) return [255, 255, 255]
      const color = rgba(getComputedStyle(el).backgroundColor)
      return color[3] === 255 ? color : over(color, background(el.parentElement))
    }
    function luminance(rgb: number[]) {
      const [r, g, b] = rgb.map(c => c / 255).map(c => c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
      return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }
    let minimum = 21
    const issues = new Set<string>()
    for (const el of Array.from(container.querySelectorAll<HTMLElement>('*'))) {
      if (!el.offsetWidth || !el.offsetHeight || el.closest('.sr-only,:disabled') || getComputedStyle(el).visibility !== 'visible') continue
      const css = getComputedStyle(el)
      const bar = el.matches('.h-full.bg-teal-700, i.rounded-full')
      const field = el.matches('select, textarea, input:not([type=radio],[type=checkbox])')
      if (!bar && !field && !Array.from(el.childNodes).some(n => n.nodeType === Node.TEXT_NODE && n.textContent?.trim())) continue
      const bg = background(bar ? el.parentElement : el)
      function check(color: string, limit: number) {
        const a = luminance(bg), b = luminance(over(rgba(color), bg))
        const ratio = (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)
        if (limit === 4.5) minimum = Math.min(minimum, ratio)
        if (ratio < limit) issues.add(ratio.toFixed(2) + ' < ' + limit + ' ' + el.tagName + '.' + el.className)
      }
      check(bar ? css.backgroundColor : css.color, bar ? 3 : 4.5)
      if (field && css.borderWidth !== '0px') check(css.borderColor, 3)
      if (field && el.hasAttribute('placeholder')) check(getComputedStyle(el, '::placeholder').color, 4.5)
    }
    return { minimum, issues: Array.from(issues) }
  })
  expect.soft(report.issues, String(scope)).toEqual([])
  expect(report.minimum).toBeLessThan(21)
  return report.minimum
}

test('preferences', async ({ page, request }) => {
  const { login } = await seedProfile(request, 12500)
  await page.emulateMedia({ colorScheme: 'light' })
  await loginUI(page, login)
  await expect(root(page)).toHaveCSS('color-scheme', 'light')
  await settings(page).click()
  await expect(radio(page, 'Системная')).toBeChecked()
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(root(page)).toHaveCSS('color-scheme', 'dark')
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Базовая стоимость дня, ₽').fill('125')
  await radio(page, 'Системная').press('ArrowRight')
  await expect(radio(page, 'Светлая')).toBeChecked()
  await expect(root(page)).toHaveCSS('color-scheme', 'light')
  await expect(dialog.getByLabel('Базовая стоимость дня, ₽')).toHaveValue('125')
  await capture(page, 'light-settings')
  await contrast(dialog)
  await radio(page, 'Светлая').press('ArrowRight')
  await expect(radio(page, 'Тёмная')).toBeChecked()
  await expect(radio(page, 'Тёмная').locator('..')).toHaveCSS('outline-style', 'solid')
  await page.emulateMedia({ colorScheme: 'light' })
  await expect(root(page)).toHaveCSS('color-scheme', 'dark')
  await capture(page, 'dark-settings')
  await contrast(dialog)
  // The early script restores the override before the main bundle executes.
  await page.route('**/assets/*.js', route => route.abort())
  await page.reload()
  await expect(root(page)).toHaveAttribute('data-theme', 'dark')
  await page.unroute('**/assets/*.js')
  // The app must still restore it if the early script cannot be loaded.
  await page.route('**/theme-init.js', route => route.abort())
  await page.reload()
  await expect(calendar(page)).toBeVisible()
  await expect(root(page)).toHaveCSS('color-scheme', 'dark')
  await page.unroute('**/theme-init.js')
  await page.getByRole('button', { name: 'Выйти' }).click()
  await expect(page.getByRole('textbox', { name: 'Имя пользователя' })).toBeVisible()
  await loginUI(page, login)
  await expect(root(page)).toHaveCSS('color-scheme', 'dark')
  await settings(page).click()
  await expect(radio(page, 'Тёмная')).toBeChecked()
  await dialog.getByText('Системная', { exact: true }).click()
  await expect(root(page)).toHaveCSS('color-scheme', 'light')
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(root(page)).toHaveCSS('color-scheme', 'dark')
})

test('storage failure', async ({ page, request }) => {
  await page.addInitScript(() => {
    const get = Storage.prototype.getItem
    Storage.prototype.getItem = function (key) {
      if (key === 'dengovod.theme') throw new DOMException('Storage blocked')
      return get.call(this, key)
    }
    const set = Storage.prototype.setItem
    Storage.prototype.setItem = function (key, value) {
      if (key === 'dengovod.theme') throw new DOMException('Storage blocked')
      set.call(this, key, value)
    }
  })
  await page.emulateMedia({ colorScheme: 'light' })
  await loginUI(page, (await seedProfile(request, 12500)).login)
  await settings(page).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByText('Тёмная', { exact: true }).click()
  await expect(dialog.getByRole('status')).toContainText('Не удалось сохранить тему')
  await expect(root(page)).toHaveCSS('color-scheme', 'dark')
  await page.keyboard.press('Escape')
  await settings(page).click()
  await expect(radio(page, 'Тёмная')).toBeChecked()
})

test('screens', async ({ page, request }) => {
  const { login, headers } = await seedProfile(request, 27500)
  async function post(path: string, data: object) {
    const response = await request.post('/api/v1/' + path, { headers, data: { command_id: randomUUID(), ...data } })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  async function version() {
    return (await (await request.get('/api/v1/savings/state', { headers })).json()).version
  }
  const { created_goal_id: goal_id } = await post('savings/create', { expected_version: await version(), name: 'Путешествие' })
  await post('savings/progress', { goal_id, expected_sequence: '0', target_kopecks: 1000000 })
  await post('savings/allocate', { expected_version: await version(), lines: [{ goal_id, amount: 600000 }] })
  await post('operations/create', {
    funding_aware: true,
    plan: { kind: 'EXPENSE', comment: 'Кафе', amount: { amount: 35000, currency: 'RUB' }, date: moscowToday(), necessity: 'REQUIRED', category_id: null, goal_id: null },
    fact: { effective_at: new Date().toISOString(), counts_toward_day_budget: false, goal_id: null },
  })
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.goto('/login')
  await expect(page.getByRole('textbox', { name: 'Имя пользователя' })).toBeVisible()
  await capture(page, 'login')
  await contrast(page.locator('main'))
  await loginUI(page, login)
  await expect(calendar(page).locator('.fc-day-today')).toBeVisible()
  await expect(page.getByText(/Горизонт:/)).toBeVisible()
  await capture(page, 'calendar')
  await calendar(page).scrollIntoViewIfNeeded()
  await capture(page, 'month')
  await page.getByRole('button', { name: 'Добавить операцию', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Новая операция' })
  await expect(dialog).toBeVisible()
  await capture(page, 'operation')
  await contrast(dialog)
  await page.emulateMedia({ colorScheme: 'light' })
  await expect(root(page)).toHaveCSS('color-scheme', 'light')
  await capture(page, 'light-operation')
  await contrast(dialog)
  await page.emulateMedia({ colorScheme: 'dark' })
  await dialog.getByRole('button', { name: 'Закрыть', exact: true }).click()
  await page.getByRole('button', { name: 'На сколько хватит подушки?', exact: true }).click()
  const cushion = page.getByRole('dialog', { name: 'На сколько хватит подушки?' })
  await cushion.getByRole('button', { name: 'Свои расходы' }).click()
  await cushion.getByRole('textbox', { name: /^Сумма подушки/ }).fill('65000')
  await cushion.getByRole('textbox', { name: /^Расходы за 30 дней/ }).fill('30000')
  await cushion.getByRole('button', { name: 'Рассчитать', exact: true }).click()
  await expect(cushion.getByRole('list', { name: 'Рубежи в днях' })).toBeVisible()
  await capture(page, 'cushion')
  await contrast(cushion)
  await cushion.getByRole('button', { name: 'Закрыть', exact: true }).click()
  const nav = page.getByRole('navigation', { name: 'Разделы' })
  await nav.getByRole('link', { name: 'Цели' }).click()
  const game = page.getByRole('region', { name: 'Игровой режим' })
  await game.getByRole('button', { name: 'Игровой режим' }).click()
  await game.getByRole('button', { name: 'Включить игру' }).click()
  await game.getByRole('combobox', { name: 'Цель для босса' }).selectOption(goal_id)
  await game.getByRole('button', { name: 'Выбрать босса' }).click()
  await expect(game.getByRole('button', { name: 'Отключить босса' })).toBeEnabled()
  await capture(page, 'goals')
  await nav.getByRole('link', { name: 'Прогноз' }).click()
  await expect(page.getByRole('region', { name: 'Планирование' })).toBeVisible()
  await capture(page, 'planning')
  await nav.getByRole('link', { name: 'Аналитика' }).click()
  await expect(page.getByRole('heading', { name: 'Расходы по категориям' })).toBeVisible()
  for (const scheme of ['dark', 'light'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await expect(root(page)).toHaveCSS('color-scheme', scheme)
    await capture(page, scheme + '-report')
    console.log(scheme, 'min text contrast', (await contrast(page.locator('body'))).toFixed(2))
  }
})
