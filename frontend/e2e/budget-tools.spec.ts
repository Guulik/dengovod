import { randomUUID } from 'node:crypto'
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, calendar, dayCell, loginUI, monthOffset, moscowToday, seedProfile } from './helpers'
import { rublesPattern, shiftDate } from './dv8-helpers'

const forecast = (page: Page) => page.getByRole('region', { name: 'Планирование' })
const analytics = (page: Page) => page.getByRole('region', { name: 'Аналитика' })
const allocation = (page: Page) => page.getByRole('dialog', { name: 'Распределить деньги' })
const dateLabel = (date: string) => new Intl.DateTimeFormat('ru-RU', {
  timeZone: 'Europe/Moscow', day: 'numeric', month: 'long', year: 'numeric',
}).format(new Date(date)).replace(/\s+г\.$/, '')

function metric(scope: Locator, label: string) {
  return scope.getByText(label, { exact: true }).locator('..').getByRole('definition')
}

async function profile(request: APIRequestContext, rubles: number) {
  const { headers, login } = await seedProfile(request, rubles)
  const today = moscowToday()
  const day = (offset: number) => shiftDate(today, offset)
  async function read(path: string) {
    const response = await request.get('/api/v1/' + path, { headers })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  async function post(path: string, data: Record<string, unknown>) {
    const response = await request.post('/api/v1/' + path, { headers, data: { command_id: randomUUID(), ...data } })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  async function change(action: string, data: Record<string, unknown>) {
    return post('savings/' + action, { expected_version: (await read('savings/state')).version, ...data })
  }
  async function goal(name: string, monthly_kopecks: number | null = null, target_kopecks?: number): Promise<string> {
    const { created_goal_id: goal_id } = await change('create', { name })
    if (target_kopecks) await post('savings/progress', { goal_id, expected_sequence: '0', target_kopecks })
    if (monthly_kopecks || target_kopecks) {
      // The last day of next month includes exactly one monthly contribution, even on January 31.
      const deadline = target_kopecks ? shiftDate(monthOffset(today, 2), -1) : null
      await post('savings/plan', { goal_id, expected_sequence: '0', monthly_kopecks, deadline })
    }
    return goal_id
  }
  async function operation(kind: 'INCOME' | 'EXPENSE', amount: number, comment: string, date: string,
    paid = false, goal_id: string | null = null) {
    await post('operations/create', {
      funding_aware: true,
      plan: { kind, amount: { amount, currency: 'RUB' }, comment, date, goal_id, category_id: null, necessity: 'REQUIRED' },
      ...(paid ? { fact: { effective_at: new Date().toISOString(), counts_toward_day_budget: false, goal_id } } : {}),
    })
  }
  async function snapshot() {
    const { version, revision, free, in_goals, total, goals, plans } = await read('savings/state')
    const entries = await read('calendar?from=' + today + '&to=' + day(4))
    expect(entries.version).toBe(revision)
    return { version, revision, free, in_goals, total, goals, plans, entries }
  }
  return { login, headers, today, day, read, operation, change, goal, snapshot }
}

async function navigate(page: Page, name: 'Календарь' | 'Цели' | 'Прогноз' | 'Аналитика') {
  const nav = page.getByRole('navigation', { name: 'Разделы' })
  const link = nav.getByRole('link', { name, exact: true })
  await link.click()
  // The scroll handler can replace the link's initial selection after scrollIntoView.
  await page.evaluate(() => new Promise<void>(done => requestAnimationFrame(() => requestAnimationFrame(() => done()))))
  await expect(link).toHaveAttribute('aria-current', 'location')
  await expect(nav.locator('[aria-current="location"]')).toHaveCount(1)
  await assertNoHorizontalOverflow(page)
}

test('первый разрыв, минимум и восстановление видны даже при положительном итоге', async ({ page, request }) => {
  const owner = await profile(request, 5000)
  await owner.operation('EXPENSE', 600000, 'Аренда', owner.day(1))
  await owner.operation('EXPENSE', 50000, 'Связь', owner.day(2))
  await owner.operation('INCOME', 800000, 'Зарплата', owner.day(3))
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  await navigate(page, 'Прогноз')
  const panel = forecast(page)
  await expect(panel.getByText('Первый кассовый разрыв · ' + dateLabel(owner.day(1)))).toContainText(/Не хватает 1\s*000\s*₽/)
  await expect(panel.getByRole('listitem').filter({ hasText: 'Аренда' })).toContainText(rublesPattern(-6000))
  await expect(panel.getByRole('listitem').filter({ hasText: 'Связь' })).toContainText(rublesPattern(-500))
  await expect(metric(panel, 'Минимум · ' + dateLabel(owner.day(2)))).toContainText(rublesPattern(-1500))
  await expect(panel.getByText('Восстановление · ' + dateLabel(owner.day(3)))).toContainText(rublesPattern(6500))
  await panel.getByText('Свободно к вечеру по дням').click()
  await panel.getByRole('combobox', { name: 'Месяц прогноза' }).selectOption(owner.day(2).slice(0, 7))
  await expect(metric(panel, dateLabel(owner.day(2)))).toContainText(rublesPattern(-1500))
  await assertNoHorizontalOverflow(page)
  expect(await owner.snapshot()).toEqual(before)
})

test('вместе два посильных взноса дают нехватку до зарплаты', async ({ page, request }) => {
  const owner = await profile(request, 8000)
  await owner.goal('Поездка', null, 600000)
  await owner.goal('Курсы', null, 400000)
  const first = monthOffset(owner.today, 1)
  const last = shiftDate(monthOffset(owner.today, 2), -1)
  const due = first.slice(0, 8) + (owner.today.slice(8) < last.slice(8) ? owner.today.slice(8) : last.slice(8))
  await owner.operation('INCOME', 500000, 'Зарплата', shiftDate(due, 1))
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  await navigate(page, 'Прогноз')
  const panel = forecast(page)
  await expect(panel.getByText(/разрывов нет/)).toBeVisible()
  await panel.getByText('Цели вместе', { exact: true }).click()
  await expect(panel.getByText(/По известным срокам в месяц/)).toContainText(rublesPattern(10000))
  for (const [name, amount] of [['Поездка', 6000], ['Курсы', 4000]] as const) {
    const row = panel.getByRole('listitem').filter({ has: page.getByRole('heading', { name: new RegExp(name) }) })
    await expect(row.getByText(/в месяц/)).toContainText(rublesPattern(amount))
  }
  await expect(panel.getByText('Первый кассовый разрыв · ' + dateLabel(due))).toContainText(/Не хватает 2\s*000\s*₽/)
  await expect(panel.getByText(/уменьшить сумму цели или продлить срок/)).toBeVisible()
  await assertNoHorizontalOverflow(page)
  expect(await owner.snapshot()).toEqual(before)
})

async function openPurchases(page: Page) {
  await navigate(page, 'Прогноз')
  const panel = forecast(page)
  await panel.getByText('Могу ли я себе это позволить?', { exact: true }).click()
  return panel.locator('form').filter({ has: page.getByRole('button', { name: 'Сравнить' }) })
}

test('две покупки в обратном порядке, повтор после потери ответа, перенос и сброс', async ({ page, request }) => {
  const owner = await profile(request, 5000)
  await owner.operation('INCOME', 400000, 'Поступление', owner.day(2))
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  const form = await openPurchases(page)
  const first = form.getByRole('group', { name: 'Покупка №1' })
  const second = form.getByRole('group', { name: 'Покупка №2' })
  const compare = form.getByRole('button', { name: 'Сравнить' })
  await first.getByLabel('Дата покупки').fill(owner.day(1))
  await first.getByRole('textbox', { name: /Сумма/ }).fill('3000')
  await form.getByRole('button', { name: 'Добавить покупку' }).click()
  const amount = second.getByRole('textbox', { name: /Сумма/ })
  await expect(amount).toBeFocused()
  await amount.fill('3000')
  const requests: unknown[] = []
  await page.route('/api/v1/planning', async route => {
    if (route.request().method() !== 'POST') return route.continue()
    requests.push(route.request().postDataJSON())
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    expect(response.headers()['cache-control']).toContain('no-store')
    if (requests.length === 1) return route.abort('failed')
    return route.fulfill({ response })
  })
  await compare.click()
  await expect(form.getByRole('alert')).toContainText('Не удалось получить расчёт')
  await expect(amount).toHaveValue('3000')
  await expect(first.getByLabel('Дата покупки')).toHaveValue(owner.day(1))
  await compare.click()
  const result = form.getByRole('heading', { name: 'Без покупок → с покупками' })
  await expect(result).toBeVisible()
  expect(requests).toHaveLength(2)
  expect(requests[1]).toEqual(requests[0])
  await expect(metric(form, 'К вечеру · ' + dateLabel(owner.today))).toHaveText(/^5\s*000\s*₽ → 2\s*000\s*₽$/)
  await expect(metric(form, 'К вечеру · ' + dateLabel(owner.day(1)))).toHaveText(/^5\s*000\s*₽ → [−-]1\s*000\s*₽$/)
  await expect(metric(form, 'Дополнительно в день')).toHaveText(/^24,59\s*₽ → 0\s*₽$/)
  await expect(form.getByText('Первый кассовый разрыв · ' + dateLabel(owner.day(1)))).toContainText(/Не хватает 1\s*000\s*₽/)
  await expect(form.getByText('Перенесите покупку №1 на ' + dateLabel(owner.day(2)))).toBeVisible()
  await assertNoHorizontalOverflow(page)
  await first.getByLabel('Дата покупки').fill(owner.day(2))
  await expect(result).toBeHidden()
  await compare.click()
  await expect(form.getByText(/С покупками свободных денег хватает/)).toBeVisible()
  await expect(metric(form, 'Дополнительно в день')).toHaveText(/^24,59\s*₽ → 8,19\s*₽$/)
  await expect(form.getByText(/Перенесите покупку/)).toHaveCount(0)
  await form.getByRole('button', { name: 'Сбросить' }).click()
  await expect(result).toBeHidden()
  await expect(second).toHaveCount(0)
  await expect(first.getByRole('textbox', { name: /Сумма/ })).toHaveValue('')
  await expect(first.getByLabel('Дата покупки')).toHaveValue(owner.today)
  await expect(metric(forecast(page), 'Дополнительно в день')).toHaveText(/^24,59\s*₽$/)
  expect(requests).toHaveLength(3)
  expect(await owner.snapshot()).toEqual(before)
})

test('модель покупки из цели сокращает подушку с десяти до семи дней и меняет только расчёт', async ({ page, request }) => {
  const owner = await profile(request, 500000)
  const settings = await request.put('/api/v1/settings', { headers: owner.headers, data: {
    base_day_cost: { amount: 100000, currency: 'RUB' }, horizon_policy: 'END_OF_MONTH', horizon_custom_date: null,
  } })
  expect(settings.status()).toBe(200)
  const id = await owner.goal('Запас', null, 1000000)
  await owner.change('allocate', { lines: [{ goal_id: id, amount: 1000000 }] })
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  const form = await openPurchases(page)
  await form.getByRole('textbox', { name: /Сумма/ }).fill('3000')
  await form.getByRole('combobox', { name: 'Источник оплаты' }).selectOption({ label: 'Запас' })
  await form.getByRole('button', { name: 'Сравнить' }).click()
  await expect(form.getByText('Запас · 10 дней → 7 дней')).toBeVisible()
  await expect(form.getByText(/Станет ·/)).toHaveText(/^Станет · 3\s*000\s*₽ в месяц$/)
  await expect(metric(form, 'К вечеру · ' + dateLabel(owner.today))).toHaveText(/^489\s*000\s*₽ → 489\s*000\s*₽$/)
  await assertNoHorizontalOverflow(page)
  expect(await owner.snapshot()).toEqual(before)
})

test('аналитика учитывает покупку из цели, исключает перевод и неоплаченный план, различает месяцы и потерю сети', async ({ page, request }) => {
  const owner = await profile(request, 100)
  const id = await owner.goal('Отпуск')
  await owner.change('allocate', { lines: [{ goal_id: id, amount: 4000 }] })
  await owner.operation('INCOME', 10000, 'Доход', owner.today, true)
  await owner.operation('EXPENSE', 1000, 'Музей', owner.today, true, id)
  await owner.operation('EXPENSE', 500, 'Билет', owner.today, true)
  await owner.operation('EXPENSE', 7000, 'Гостиница', owner.today)
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  await navigate(page, 'Аналитика')
  const report = analytics(page)
  const month = report.getByLabel('Месяц отчёта')
  await expect(month).toHaveValue(owner.today.slice(0, 7))
  await expect(month).toBeInViewport()
  const stats = report.locator('dl').filter({ hasText: 'Доля сбережений' })
  await expect(metric(stats, 'Расходы')).toHaveText('15 ₽')
  await expect(metric(stats, 'Доходы')).toHaveText('100 ₽')
  await expect(metric(stats, 'Доля сбережений')).toHaveText('85 %')
  const costs = report.getByRole('row').filter({ has: page.getByRole('rowheader', { name: 'Расходы' }) })
  await expect(costs.getByRole('cell')).toHaveText(['85 ₽', '15 ₽'])
  await expect(report.getByText(/Точность плана расходов/)).toContainText('100 % (2 из 2)')
  const top = report.getByRole('heading', { name: 'Самые дорогие покупки' }).locator('..')
  await expect(top.getByRole('listitem')).toHaveText([/Музей.*10\s*₽/, /Билет.*5\s*₽/])
  const trend = report.getByRole('listitem').filter({ hasText: 'Капитал' })
  await expect(trend).toHaveCount(6)
  await expect(metric(trend.last(), 'Капитал')).toHaveText('185 ₽')
  await expect(metric(trend.last(), 'В целях')).toHaveText('30 ₽')
  await assertNoHorizontalOverflow(page)
  await month.fill(monthOffset(owner.today, -1).slice(0, 7))
  await expect(report.getByText(/Пока нет подтверждённых расходов/)).toBeVisible()
  await expect(metric(stats, 'Доля сбережений')).toHaveText('Нет доходов')
  await expect(metric(trend.last(), 'Капитал')).toHaveText('Нет сверки')
  await expect(report.getByText('Музей')).toHaveCount(0)
  await report.getByRole('button', { name: 'Текущий месяц' }).click()
  await expect(metric(stats, 'Расходы')).toHaveText('15 ₽')
  try {
    await page.context().setOffline(true)
    await expect(report.getByRole('status')).toContainText('нужно подключение к сети')
    await expect(stats).toBeHidden()
  } finally {
    await page.context().setOffline(false)
  }
  await expect(metric(stats, 'Расходы')).toHaveText('15 ₽')
  expect(await owner.snapshot()).toEqual(before)
})

test('шаблон зарплаты, исправление нехватки, проверка и разовая правка только при подтверждении', async ({ page, request }) => {
  const owner = await profile(request, 100000)
  const trip = await owner.goal('Отпуск', 1500000)
  const home = await owner.goal('Дом', 2000000)
  await owner.goal('Без взноса')
  const old = await owner.goal('Старая', 10000)
  await owner.change('archive', { goal_id: old })
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  await navigate(page, 'Цели')
  const open = page.getByRole('button', { name: 'Распределить деньги', exact: true })
  const form = allocation(page)
  const vacation = form.getByRole('textbox', { name: /Сумма.*Отпуск/ })
  const house = form.getByRole('textbox', { name: /Сумма.*Дом/ })
  async function apply() {
    await open.click()
    await form.getByRole('button', { name: 'По шаблону зарплаты' }).click()
    await expect(vacation).toHaveValue('15000')
    await expect(house).toHaveValue('20000')
    await expect(form.getByRole('combobox')).toHaveCount(2)
  }
  await apply()
  await house.fill('85000,01')
  await expect(form.getByRole('alert')).toContainText(/Не хватает 0,01\s*₽/)
  const review = form.getByRole('button', { name: 'Проверить' })
  await expect(review).toBeDisabled()
  await house.fill('10000')
  await review.click()
  await expect(metric(form, 'Отпуск')).toHaveText(/^0\s*₽ → 15\s*000\s*₽$/)
  await expect(metric(form, 'Дом')).toHaveText(/^0\s*₽ → 10\s*000\s*₽$/)
  await expect(metric(form, 'Свободно сейчас')).toHaveText(/^100\s*000\s*₽ → 75\s*000\s*₽$/)
  await expect(metric(form, 'Всего денег')).toHaveText(/^100\s*000\s*₽ → 100\s*000\s*₽$/)
  await assertNoHorizontalOverflow(page)
  expect(await owner.snapshot()).toEqual(before)
  await form.getByRole('button', { name: /^Распределить 25\s*000/ }).click()
  await expect(form).toBeHidden()
  const after = await owner.snapshot()
  expect(after).toMatchObject({
    free: { amount: 7500000 }, in_goals: { amount: 2500000 }, total: before.total,
    goals: expect.arrayContaining([
      expect.objectContaining({ id: trip, balance: { amount: 1500000, currency: 'RUB' } }),
      expect.objectContaining({ id: home, balance: { amount: 1000000, currency: 'RUB' } }),
    ]),
  })
  await apply()
  expect(await owner.snapshot()).toEqual(after)
})

test('клавиатура и четыре раздела сохраняют месяц, фокус в настройках и доступ к целям при отказе прогноза', async ({ page, request }) => {
  const owner = await profile(request, 9000)
  await owner.goal('Обучение', 34500)
  const before = await owner.snapshot()
  await page.route('/api/v1/planning', route => route.abort('failed'))
  await loginUI(page, owner.login)
  const nav = page.getByRole('navigation', { name: 'Разделы' })
  await expect(nav.getByRole('link')).toHaveText(['Календарь', 'Цели', 'Прогноз', 'Аналитика'])
  await expect(nav.getByRole('link', { name: 'Календарь' })).toHaveAttribute('aria-current', 'location')
  await calendar(page).locator('.fc-next-button').click()
  const middle = dayCell(page, shiftDate(monthOffset(owner.today, 1), 14))
  await expect(middle).toBeVisible()
  await expect(forecast(page).getByRole('alert')).toContainText('Не удалось получить расчёт')
  await navigate(page, 'Цели')
  const goal = page.getByRole('article', { name: 'Обучение', exact: true })
  await expect(goal.getByRole('button', { name: /^План накоплений/ })).toBeVisible()
  const link = nav.getByRole('link', { name: 'Прогноз' })
  await link.press('Enter')
  await expect(forecast(page).getByRole('alert')).toContainText('Не удалось получить расчёт')
  await expect(page.getByRole('group', { name: 'Прогноз', exact: true })).toBeFocused()
  await expect(link).toHaveAttribute('aria-current', 'location')
  await expect(forecast(page).getByText('Свободные деньги')).toHaveCount(0)
  const settings = page.getByRole('button', { name: 'Настройки', exact: true })
  await settings.press('Enter')
  const dialog = page.getByRole('dialog', { name: 'Настройки прогноза' })
  await expect(dialog.getByLabel('Базовая стоимость дня, ₽')).toBeVisible()
  const close = dialog.getByRole('button', { name: 'Закрыть', exact: true })
  await close.focus()
  await page.keyboard.press('Shift+Tab')
  await expect(dialog.locator(':focus')).toHaveCount(1)
  await page.keyboard.press('Tab')
  await expect(close).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(settings).toBeFocused()
  await navigate(page, 'Аналитика')
  await expect(analytics(page).getByText(/Пока нет подтверждённых расходов/)).toBeVisible()
  await navigate(page, 'Календарь')
  await expect(middle).toBeVisible()
  await navigate(page, 'Цели')
  await expect(goal).toBeVisible()
  await page.unroute('/api/v1/planning')
  await navigate(page, 'Прогноз')
  await forecast(page).getByRole('button', { name: 'Обновить прогноз' }).click()
  await expect(forecast(page).getByText(/разрывов нет/)).toBeVisible()
  expect((await owner.read('play')).enabled).toBe(false)
  expect(await owner.snapshot()).toEqual(before)
})

async function delayFirstResponse(page: Page, path: string) {
  let release!: () => void
  const gate = new Promise<void>(resolve => { release = resolve })
  let delivered!: () => void
  const done = new Promise<void>(resolve => { delivered = resolve })
  let captured!: (body: unknown) => void
  const ready = new Promise<unknown>(resolve => { captured = resolve })
  await page.route(path, async route => {
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    captured(await response.json())
    await gate
    // A change of owner or a manual edit may already have cancelled this request.
    await route.fulfill({ response })
    delivered()
  }, { times: 1 })
  return { ready, release, done }
}

test('при смене профиля поздний отчёт и черновик покупки не попадают к следующему владельцу', async ({ page, request }) => {
  const a = await profile(request, 12000)
  const b = await profile(request, 4000)
  await a.operation('EXPENSE', 56300, 'Пароход', a.today, true)
  await b.operation('EXPENSE', 1700, 'Самокат', b.today, true)
  await loginUI(page, a.login)
  const form = await openPurchases(page)
  await form.getByRole('textbox', { name: /Сумма/ }).fill('7890')
  const { ready, release, done } = await delayFirstResponse(page, '**/api/v1/analytics*')
  try {
    await navigate(page, 'Аналитика')
    expect(await ready).toMatchObject({ expenses_kopecks: 56300 })
    await expect(analytics(page).getByText(/Собираем отчёт/)).toBeVisible()
    await navigate(page, 'Прогноз')
    await expect(form.getByRole('textbox', { name: /Сумма/ })).toHaveValue('7890')
    const exit = page.getByRole('button', { name: 'Выйти', exact: true })
    page.once('dialog', async prompt => {
      expect(prompt.message()).toContain('Выйти и отказаться от ввода?')
      await prompt.dismiss()
    })
    await exit.click()
    await expect(form.getByRole('textbox', { name: /Сумма/ })).toHaveValue('7890')
    page.once('dialog', prompt => prompt.accept())
    await exit.click()
    await expect(page.getByRole('navigation', { name: 'Разделы' })).toBeHidden()
    await page.getByRole('textbox', { name: 'Имя пользователя' }).fill(b.login)
    await page.getByRole('button', { name: 'Продолжить', exact: true }).click()
    await navigate(page, 'Аналитика')
    await expect(analytics(page).getByText('Самокат', { exact: true })).toBeVisible()
    release()
    await done
    await expect(analytics(page).getByText('Пароход')).toHaveCount(0)
    await expect(analytics(page).getByText('Самокат', { exact: true })).toBeVisible()
    const fresh = await openPurchases(page)
    await expect(fresh.getByRole('textbox', { name: /Сумма/ })).toHaveValue('')
  } finally {
    release()
  }
})

test('пустой шаблон сохраняет управление с клавиатуры, план последней цели доступен над навигацией', async ({ page, request }) => {
  const owner = await profile(request, 10000)
  for (let i = 1; i <= 8; i++) await owner.goal('Цель ' + i)
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  await navigate(page, 'Цели')
  const open = page.getByRole('button', { name: 'Распределить деньги', exact: true })
  await open.press('Enter')
  const form = allocation(page)
  await form.getByRole('button', { name: 'По шаблону зарплаты' }).press('Enter')
  await expect(form.getByRole('status')).toContainText('Сначала задайте ежемесячный взнос')
  await expect(form.getByRole('button', { name: 'Проверить' })).toBeDisabled()
  await expect(form.and(page.locator(':focus-within'))).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(form).toBeHidden()
  await expect(open).toBeFocused()

  const cards = page.getByRole('region', { name: 'Деньги и цели' }).getByRole('article')
  await expect(cards).toHaveCount(8)
  const plan = cards.last().getByRole('button', { name: /^План накоплений/ })
  await plan.click()
  const dialog = page.getByRole('dialog', { name: /^План накоплений/ })
  await expect(dialog.getByRole('textbox', { name: /Взнос в месяц/ })).toBeEditable()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(plan).toBeFocused()
  await expect(plan).toBeInViewport()
  await plan.click({ trial: true })
  await assertNoHorizontalOverflow(page)
  expect(await owner.snapshot()).toEqual(before)
})

test('запоздалый шаблон не замещает введённую вручную сумму', async ({ page, request }) => {
  const owner = await profile(request, 10000)
  const fixed = await owner.goal('Поездка', 300000)
  const manual = await owner.goal('Подарки')
  const before = await owner.snapshot()
  await loginUI(page, owner.login)
  await navigate(page, 'Цели')
  await page.getByRole('button', { name: 'Распределить деньги', exact: true }).click()
  const form = allocation(page)
  const { ready, release, done } = await delayFirstResponse(page, '/api/v1/savings/salary-template')
  try {
    await form.getByRole('button', { name: 'По шаблону зарплаты' }).click()
    expect(await ready).toMatchObject({ lines: [{ goal_id: fixed, amount: 300000 }] })
    await form.getByRole('combobox', { name: 'Цель 1' }).selectOption(manual)
    const amount = form.getByRole('textbox', { name: /Сумма.*Подарки/ })
    await amount.fill('222,01')
    release()
    await done
    await expect(amount).toHaveValue('222,01')
    await form.getByRole('button', { name: 'Проверить' }).click()
    await expect(metric(form, 'Подарки')).toHaveText('0 ₽ → 222,01 ₽')
    await expect(form.getByText('Поездка', { exact: true })).toHaveCount(0)
    expect(await owner.snapshot()).toEqual(before)
  } finally {
    release()
  }
})
