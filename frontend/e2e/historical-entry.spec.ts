import { randomUUID } from 'node:crypto'
import { expect, test, type Locator, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, dayDetail, loginUI, monthOffset, moscowToday, seedProfile } from './helpers'
import { dayMetric, rublesPattern, selectDay, shiftDate } from './dv8-helpers'
import { operationsOn, seedOperation } from './operations'

const factTime = (scope: Locator) => scope.getByLabel('Фактические дата и время (Москва)')
const balance = (page: Page) => page.getByRole('button', { name: /Текущий баланс/ })
const row = (page: Page, comment: string) => dayDetail(page).getByRole('article').filter({ hasText: comment })
const report = (page: Page) => page.getByRole('region', { name: 'Аналитика', exact: true })

async function startFact(page: Page, date: string, comment: string, rubles: string, kind: 'Доход' | 'Расход') {
  await selectDay(page, date)
  await dayDetail(page).getByRole('button', { name: 'Добавить', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Новая операция' })
  if (kind === 'Доход') await dialog.getByText(kind, { exact: true }).click()
  await dialog.getByLabel('Сумма, ₽', { exact: true }).fill(rubles)
  await dialog.getByLabel('Комментарий', { exact: true }).fill(comment)
  await dialog.getByLabel('Состояние').selectOption('CONFIRMED')
  await expect(dialog.getByText('Дата плана · ' + date)).toBeVisible()
  await expect(dialog.getByText(new RegExp('^' + kind + ' · .*Свободные деньги'))).toContainText(rublesPattern(Number(rubles)))
  return dialog
}

async function saveFact(page: Page, dialog: Locator, comment: string, executed: string) {
  await assertNoHorizontalOverflow(page)
  await dialog.getByRole('button', { name: 'Сохранить', exact: true }).click()
  await expect(dialog).toBeHidden()
  await expect(row(page, comment)).toContainText('Факт ·')
  await expect(row(page, comment)).toContainText('Исполнено: ' + executed)
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
}

async function openReport(page: Page) {
  await page.getByRole('navigation', { name: 'Разделы' }).getByRole('link', { name: 'Аналитика' }).click()
  await expect(report(page).getByLabel('Месяц отчёта')).toHaveValue(moscowToday().slice(0, 7))
  await expect(report(page).getByRole('heading', { name: /· Москва$/ })).toBeVisible()
}

function totals(page: Page, name: 'Доходы' | 'Расходы') {
  const stats = report(page).locator('dl').filter({ hasText: 'Доля сбережений' })
  return stats.getByText(name, { exact: true }).locator('..').getByRole('definition')
}

test('история за прошлый месяц до первой сверки не меняет сегодняшние деньги и не создаёт прошлый остаток', async ({ page, request }) => {
  const owner = await seedProfile(request, 50000)
  const today = moscowToday()
  const first = monthOffset(today, -1)
  const last = shiftDate(monthOffset(today, 0), -1)
  await loginUI(page, owner.login)
  await openReport(page)
  await expect(report(page).getByText(/Пока нет подтверждённых расходов/)).toBeVisible()
  await report(page).getByLabel('Месяц отчёта').fill(first.slice(0, 7))
  const period = new Date(last).toLocaleDateString('ru-RU', {
    timeZone: 'Europe/Moscow', year: 'numeric', month: 'long', day: 'numeric',
  }).replace(/\s+г\.$/, '')
  await expect(report(page).getByRole('heading', { name: '1–' + period + ' · Москва' })).toBeVisible()
  await page.getByRole('navigation', { name: 'Разделы' }).getByRole('link', { name: 'Календарь' }).click()
  for (const [date, time, comment, rubles, kind] of [
    [first, '00:15', 'Покупка в начале месяца', '1200', 'Расход'],
    [last, '23:59', 'Покупка в конце месяца', '800', 'Расход'],
    [shiftDate(first, 14), '16:30', 'Выплата за проект', '30000', 'Доход'],
  ] as const) {
    const dialog = await startFact(page, date, comment, rubles, kind)
    const actual = factTime(dialog)
    await expect(actual).toHaveValue(date + 'T12:00')
    await actual.fill(date + 'T' + time)
    await expect(dialog.getByText(/^До сверки/)).toContainText(kind === 'Доход' ? 'Повторного зачисления не будет' : 'Повторного списания не будет')
    await saveFact(page, dialog, comment, date + ' ' + time)
    await expect(balance(page)).toContainText(rublesPattern(50000))
    const events = await operationsOn(request, owner.headers, date)
    expect(events).toHaveLength(1)
    expect(events[0]).toMatchObject({ comment, status: 'CONFIRMED', amount: { amount: Number(rubles) * 100 } })
  }
  await page.getByRole('navigation', { name: 'Разделы' }).getByRole('link', { name: 'Аналитика' }).click()
  await expect(report(page).getByLabel('Месяц отчёта')).toHaveValue(first.slice(0, 7))
  await expect(totals(page, 'Доходы')).toHaveText('30 000 ₽')
  await expect(totals(page, 'Расходы')).toHaveText('2 000 ₽')
  await expect(report(page).getByRole('listitem').filter({ hasText: 'Капитал' }).last()).toContainText('Нет сверки')
  await report(page).getByRole('button', { name: 'Текущий месяц' }).click()
  await expect(totals(page, 'Доходы')).toHaveText('0 ₽')
  await expect(totals(page, 'Расходы')).toHaveText('0 ₽')
  await page.reload()
  await expect(balance(page)).toContainText(rublesPattern(50000))
})

test('вчерашний план можно оплатить сейчас, меняется день факта и свободные деньги списываются один раз', async ({ page, request }) => {
  const owner = await seedProfile(request, 50000)
  const today = moscowToday()
  const yesterday = shiftDate(today, -1)
  const comment = 'Вчерашняя аренда'
  const id = await seedOperation(request, owner.headers, { kind: 'EXPENSE', amount: 200000, date: yesterday, comment })
  await loginUI(page, owner.login)
  await expect(balance(page)).toContainText(rublesPattern(50000))
  await selectDay(page, yesterday)
  const payment = row(page, comment)
  await payment.getByRole('button', { name: 'Подтвердить исполнение' }).click()
  await expect(payment.getByText('Дата плана · ' + yesterday)).toBeVisible()
  await expect(factTime(payment)).toHaveValue(yesterday + 'T12:00')
  await expect(payment.getByText(/^До сверки/)).toContainText('Повторного списания не будет')
  const now = payment.getByRole('button', { name: 'Сейчас', exact: true })
  await now.press('Enter')
  await expect(now).toHaveAttribute('aria-pressed', 'true')
  await expect(payment.getByText(/^После сверки/)).toContainText('Расход уменьшит свободные деньги')
  await payment.getByRole('button', { name: 'Указать дату и время' }).press('Enter')
  await expect(factTime(payment)).toBeFocused()
  await expect(factTime(payment)).toHaveValue(yesterday + 'T12:00')
  await now.click()
  await expect(payment.getByText(/^После сверки/)).toBeVisible()
  await payment.getByRole('button', { name: 'Подтвердить факт' }).click()
  await expect(payment).toContainText('Исполнено: ' + today)
  await expect(payment).toContainText('Дата плана: ' + yesterday)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(48000))
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await expect(balance(page)).toContainText(rublesPattern(48000))
  expect(await operationsOn(request, owner.headers, yesterday)).toHaveLength(0)
  const facts = await operationsOn(request, owner.headers, today)
  expect(facts).toHaveLength(1)
  expect(facts[0]).toMatchObject({ operation_id: id, scheduled_date: yesterday, status: 'CONFIRMED' })
  await openReport(page)
  await expect(totals(page, 'Расходы')).toHaveText('2 000 ₽')
  await expect(report(page).getByText(/Точность плана расходов/)).toContainText('0 % (0 из 1)')
  await assertNoHorizontalOverflow(page)
})

test('повседневный расход сегодня до сверки уменьшает остаток резерва дня без повторного списания', async ({ page, request }) => {
  const owner = await seedProfile(request, 10000)
  const today = moscowToday()
  const settings = await request.put('/api/v1/settings', { headers: owner.headers, data: {
    base_day_cost: { amount: 100000, currency: 'RUB' }, horizon_policy: 'END_OF_MONTH', horizon_custom_date: null,
  } })
  expect(settings.status()).toBe(200)
  await loginUI(page, owner.login)
  const comment = 'Завтрак до сверки'
  const dialog = await startFact(page, today, comment, '400', 'Расход')
  await expect(dialog.getByRole('button', { name: 'Сейчас', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await dialog.getByRole('button', { name: 'Указать дату и время' }).press('Enter')
  await expect(factTime(dialog)).toBeFocused()
  await factTime(dialog).fill(today + 'T00:00')
  await dialog.getByRole('checkbox', { name: /Повседневная трата/ }).check()
  await expect(dialog.getByText(/^До сверки/)).toContainText('Повторного списания не будет')
  await expect(dialog.getByText(/Пересчитаем остаток стоимости дня/)).toBeVisible()
  await saveFact(page, dialog, comment, today + ' 00:00')
  await expect(balance(page)).toContainText(rublesPattern(10000))
  await selectDay(page, today)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(9400))
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await openReport(page)
  await expect(totals(page, 'Расходы')).toHaveText('400 ₽')
  await expect(report(page).getByRole('listitem').filter({ hasText: 'Капитал' }).last()).toContainText(rublesPattern(10000))
})

test('оплата продолжающегося периода в прошлом месяце убирает резерв максимума из прогноза после сверки', async ({ page, request }) => {
  const { login, headers } = await seedProfile(request, 50000)
  const today = moscowToday()
  const last = shiftDate(monthOffset(today, 0), -1)
  const start = shiftDate(last, -3)
  const comment = 'Абонемент на период'
  const created = await request.post('/api/v1/operations/create', { headers, data: {
    command_id: randomUUID(), funding_aware: true,
    plan: {
      kind: 'EXPENSE', necessity: 'REQUIRED', goal_id: null, category_id: null, comment,
      date: start, date_to: shiftDate(today, 1),
      amount_min: { amount: 130000, currency: 'RUB' }, amount: { amount: 180000, currency: 'RUB' },
    },
  } })
  expect(created.status()).toBe(200)
  await loginUI(page, login)
  await selectDay(page, today)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(48200))
  const payment = row(page, comment)
  await payment.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await expect(payment.getByRole('button', { name: 'Сейчас', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await payment.getByRole('textbox', { name: /^Фактическая сумма/ }).fill('1500')
  await payment.getByRole('button', { name: 'Указать дату и время' }).click()
  await factTime(payment).fill(last + 'T20:00')
  await expect(payment.getByText(/^До сверки/)).toContainText('Повторного списания не будет')
  await payment.getByRole('button', { name: 'Подтвердить факт' }).click()
  await expect(payment).toContainText('Исполнено: ' + last + ' 20:00')
  await expect(payment).toContainText(rublesPattern(-1500))
  await selectDay(page, today)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(50000))
  await expect(payment).toHaveCount(0)
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await expect(balance(page)).toContainText(rublesPattern(50000))
  await openReport(page)
  await expect(totals(page, 'Расходы')).toHaveText('0 ₽')
  await report(page).getByLabel('Месяц отчёта').fill(last.slice(0, 7))
  await expect(totals(page, 'Расходы')).toHaveText('1 500 ₽')
  const costs = report(page).getByRole('row').filter({ has: page.getByRole('rowheader', { name: 'Расходы' }) })
  await expect(costs.getByRole('cell')).toHaveText(['1 800 ₽', '1 500 ₽'])
  await expect(report(page).getByText(/Точность плана расходов/)).toContainText('100 % (1 из 1)')
})
