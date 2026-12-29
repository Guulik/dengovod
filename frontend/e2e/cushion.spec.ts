import { isDeepStrictEqual } from 'node:util'
import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, dayCell, loginUI, moscowToday, seedProfile, uniqueLogin } from './helpers'
import { operationsOn, seedOperation } from './operations'

const endpoint = '/api/v1/calculators/cushion'
const title = 'На сколько хватит подушки?'
const launch = (page: Page) => page.getByRole('button', { name: title, exact: true })

async function openManual(page: Page) {
  await launch(page).focus()
  await page.keyboard.press('Enter')
  const dialog = page.getByRole('dialog', { name: title, exact: true })
  await expect(dialog).toBeVisible()
  const reserve = dialog.getByRole('textbox', { name: /^Сумма подушки/ })
  const expenses = dialog.getByRole('textbox', { name: /^Расходы за 30 дней/ })
  await expect(expenses).toBeHidden()
  const modes = dialog.getByRole('group', { name: 'Способ расчёта' })
  const manual = modes.getByRole('button', { name: 'Свои расходы', exact: true })
  await expect(reserve).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(manual).toBeFocused()
  await page.keyboard.press('Space')
  await expect(manual).toHaveAttribute('aria-pressed', 'true')
  await expect(reserve).toBeFocused()
  await expect(reserve).toHaveValue('')
  await expect(expenses).toHaveValue('')
  const calculate = dialog.getByRole('button', { name: 'Рассчитать', exact: true })
  const result = dialog.getByRole('status')
  await expect(calculate).toBeDisabled()
  await expect(dialog.locator('form').getByRole('button')).toHaveCount(1)
  await expect(result).toBeEmpty()
  return { dialog, reserve, expenses, calculate, result }
}

async function finances(request: APIRequestContext, headers: Record<string, string>, today: string) {
  const balance = await request.get('/api/v1/balance', { headers })
  expect(balance.status()).toBe(200)
  const { anchor, computed_balance } = await balance.json()
  // The seeded operation carries the same revision as the whole calendar snapshot.
  const operations = await operationsOn(request, headers, today)
  return { anchor, computed_balance, operations }
}

// The offline category warmup runs after login. Its snapshot is part of the
// baseline, so wait for all initial reads before checking storage for changes.
async function initialBrowserState(page: Page) {
  await expect.poll(async () => {
    const data = await page.context().storageState({ indexedDB: true })
    const snapshots = JSON.stringify(data.origins)
    return ['/categories', '/settings', '/day-cost-overrides', '/calendar?'].every(path => snapshots.includes(path))
  }).toBe(true)
  return browserState(page)
}

async function browserState(page: Page) {
  const persisted = await page.context().storageState({ indexedDB: true })
  const tab = await page.evaluate(async () => ({
    url: location.href,
    session: { ...sessionStorage },
    caches: await caches.keys(),
  }))
  return { persisted, tab }
}

test('свои расходы отправляются только по команде, не меняют бюджет и не остаются в браузере', async ({ page, request }) => {
  const today = moscowToday()
  const { login, headers } = await seedProfile(request, 12345)
  const id = await seedOperation(request, headers, { kind: 'EXPENSE', amount: 45200, comment: 'Абонемент', date: today })
  const before = await finances(request, headers, today)
  expect(before.computed_balance.amount).toBe(1234500)
  expect(before.operations).toEqual([expect.objectContaining({ operation_id: id, status: 'PLANNED' })])
  await loginUI(page, login)
  await expect(page.getByRole('button', { name: /Текущий баланс/ })).toBeVisible()
  await expect(dayCell(page, today)).toContainText('₽')
  const original = await initialBrowserState(page)
  expect(original.tab.caches).toEqual([])
  const url = new URL(endpoint, page.url()).href
  const calls: string[] = []
  let logged = false
  page.on('console', message => {
    if (/600000|150000|300000|reserve_kopecks|expenses_30d_kopecks|full_days/.test(message.text().replace(/\s/g, ''))) logged = true
  })
  page.on('request', req => {
    if (req.url() === url && req.method() === 'POST') calls.push('calculate')
    else calls.push('unexpected request')
  })

  const { dialog, expenses, calculate, result } = await openManual(page)
  await expect(dialog.getByText(/все обычные расходы.*обязательн/i)).toBeVisible()
  await expect(dialog).toContainText(/равномерн/i)
  await expect(dialog).toContainText(/без доходов/i)
  await expect(dialog.getByText(/по нажатию.*Рассчитать.*сервер.*без сохранения/i)).toBeVisible()
  await page.keyboard.type('600000')
  await page.keyboard.press('Tab')
  await expect(expenses).toBeFocused()
  await page.keyboard.type('150000')
  await page.keyboard.press('Tab')
  await expect(calculate).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(expenses).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(calculate).toBeFocused()
  await expect(result).toBeEmpty()
  await assertNoHorizontalOverflow(page)
  expect(calls).toEqual([])

  const pending = page.waitForResponse(url)
  await page.keyboard.press('Enter')
  const response = await pending
  expect(response.status()).toBe(200)
  expect(await response.headerValue('cache-control')).toMatch(/\bno-store\b/i)
  expect(response.request().postDataJSON()).toEqual({ reserve_kopecks: 60000000, expenses_30d_kopecks: 15000000 })
  expect(await response.json()).toEqual({ full_days: '120', current_milestone: 90, next_milestone: 180, remaining_kopecks: '30000000' })
  await expect(result).toContainText(/120\s+полных дней/)
  await expect(result.getByText('120', { exact: true })).toBeVisible()
  await expect(result.getByText(/Текущий рубеж.*90 дней/)).toBeVisible()
  await expect(result.getByText(/Следующий рубеж.*180 дней/)).toContainText(/300\s*000\s*₽/)
  const marks = result.getByRole('list', { name: 'Рубежи в днях' })
  await expect(marks.getByRole('listitem')).toHaveText([
    '7 дней, пройден', '30 дней, пройден', '90 дней, текущий', '180 дней, следующий',
  ])
  await assertNoHorizontalOverflow(page)
  // Compare privately so a failure cannot print the authentication state.
  expect(isDeepStrictEqual(await browserState(page), original)).toBe(true)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(launch(page)).toBeFocused()
  await openManual(page)
  expect(isDeepStrictEqual(await browserState(page), original)).toBe(true)
  expect(calls).toEqual(['calculate'])
  expect(logged).toBe(false)
  expect(await finances(request, headers, today)).toEqual(before)
})

test('без сверки одна копейка меняет рубеж в обе стороны, правка сразу скрывает оценку', async ({ page }) => {
  await loginUI(page, uniqueLogin())
  await expect(page.getByText(/Баланс пока неизвестен/)).toBeVisible()
  const { reserve, expenses, calculate, result } = await openManual(page)
  await expenses.fill('150 000')
  for (const value of ['149 999,99', '150000', '149 999,99']) {
    await reserve.fill(value)
    await expect(result).toBeEmpty()
    await calculate.click()
    const reached = value === '150000'
    await expect(result.getByText(reached ? '30' : '29', { exact: true })).toBeVisible()
    await expect(result.getByRole('listitem')).toHaveText(reached
      ? ['7 дней, пройден', '30 дней, текущий', '90 дней, следующий', '180 дней, впереди']
      : ['7 дней, текущий', '30 дней, следующий', '90 дней, впереди', '180 дней, впереди'])
    await expect(result.getByText(reached ? /Следующий рубеж.*90 дней/ : /Следующий рубеж.*30 дней/))
      .toContainText(reached ? /300\s*000\s*₽/ : /0,01\s*₽/)
  }
})

test('длинные результаты остаются точными, после рубежа 180 нет следующей суммы', async ({ page }) => {
  await loginUI(page, uniqueLogin())
  const { dialog, reserve, expenses, calculate, result } = await openManual(page)
  const maximum = '90071992547409,91'
  await reserve.fill(maximum)
  await expenses.fill(maximum)
  await calculate.click()
  await expect(result.getByText('30', { exact: true })).toBeVisible()
  await expect(result.getByText(/Следующий рубеж.*90 дней/)).toContainText(/180\s*143\s*985\s*094\s*819,82\s*₽/)
  await expect.poll(() => dialog.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
  await expenses.fill('0,01')
  await expect(result).toBeEmpty()
  await calculate.click()
  await expect(result.getByText(/^270\s*215\s*977\s*642\s*229\s*730$/)).toBeVisible()
  await expect(result.getByRole('listitem')).toHaveText([
    '7 дней, пройден', '30 дней, пройден', '90 дней, пройден', '180 дней, текущий',
  ])
  await expect(result.getByText(/Все четыре рубежа пройдены/)).toBeVisible()
  await expect(result).not.toContainText(/₽|не хватает|следующий/)
  await expect.poll(() => dialog.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
  await assertNoHorizontalOverflow(page)
})

test('пустые и нулевые расходы не отправляются, после обрыва связи повтор возможен только вручную', async ({ page }) => {
  await loginUI(page, uniqueLogin())
  const original = await initialBrowserState(page)
  let calls = 0
  await page.route(endpoint, async route => {
    calls++
    if (calls === 2) return route.abort('failed')
    await route.continue()
  })
  const { dialog, reserve, expenses, calculate, result } = await openManual(page)
  await reserve.fill('600000')
  await expenses.fill('150000')
  await calculate.click()
  await expect(result.getByText('120', { exact: true })).toBeVisible()
  await expenses.clear()
  await expect(result).toBeEmpty()
  await expect(calculate).toBeDisabled()
  await expenses.fill('0')
  await expect(expenses).toHaveAttribute('aria-invalid', 'true')
  await expect(calculate).toBeDisabled()
  await expenses.press('Enter')
  await expect(result).toBeEmpty()
  await expenses.fill('150000')
  await expect(calculate).toBeEnabled()
  expect(calls).toBe(1)
  await calculate.click()
  await expect(dialog.getByRole('alert')).toContainText(/не удалось/i)
  await expect(result).toBeEmpty()
  await expect(reserve).toHaveValue('600000')
  await expect(expenses).toHaveValue('150000')
  expect(calls).toBe(2)
  expect(isDeepStrictEqual(await browserState(page), original)).toBe(true)
  await calculate.click()
  await expect(result.getByText('120', { exact: true })).toBeVisible()
  await expect(dialog.getByRole('alert')).toHaveCount(0)
  expect(calls).toBe(3)
})

async function holdFirstCalculation(page: Page) {
  let release!: () => void
  let ready!: () => void
  let delivered!: () => void
  const gate = new Promise<void>(resolve => { release = resolve })
  const received = new Promise<void>(resolve => { ready = resolve })
  const finished = new Promise<void>(resolve => { delivered = resolve })
  // Hold a real server response. The browser may cancel the original fetch on edit.
  await page.route(endpoint, async route => {
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    expect((await response.json()).full_days).toBe('120')
    ready()
    await gate
    await route.fulfill({ response })
    delivered()
  }, { times: 1 })
  return { received, release, finished }
}

test('запоздалый ответ для прежней суммы не заменяет новый расчёт', async ({ page }) => {
  await loginUI(page, uniqueLogin())
  const { reserve, expenses, calculate, result } = await openManual(page)
  const { received, release, finished } = await holdFirstCalculation(page)
  try {
    await reserve.fill('600000')
    await expenses.fill('150000')
    await calculate.click()
    await received
    await expect(result).toContainText(/Рассчитываем/)
    await reserve.fill('150000')
    await expect(result).toBeEmpty()
    await calculate.click()
    await expect(result.getByText('30', { exact: true })).toBeVisible()
  } finally { release() }
  await finished
  await expect(result.getByText(/Текущий рубеж.*30 дней/)).toBeVisible()
  await expect(result.getByText('30', { exact: true })).toBeVisible()
  await expect(result).not.toContainText('120')
})

test('поздний ответ после выхода не показывает ввод и результат другому пользователю', async ({ page }) => {
  await loginUI(page, uniqueLogin())
  const first = await openManual(page)
  const { received, release, finished } = await holdFirstCalculation(page)
  try {
    await first.reserve.fill('600000')
    await first.expenses.fill('150000')
    await first.calculate.click()
    await received
    await page.keyboard.press('Escape')
    await expect(launch(page)).toBeFocused()
    await page.getByRole('button', { name: 'Выйти', exact: true }).click()
    // Preserve the same document so navigation cannot hide a session isolation bug.
    await page.getByRole('textbox', { name: 'Имя пользователя' }).fill(uniqueLogin())
    await page.getByRole('button', { name: 'Продолжить', exact: true }).click()
    const second = await openManual(page)
    release()
    await finished
    await expect(second.reserve).toHaveValue('')
    await expect(second.expenses).toHaveValue('')
    await expect(second.result).toBeEmpty()
    await expect(second.dialog.getByRole('alert')).toHaveCount(0)
  } finally { release() }
})
