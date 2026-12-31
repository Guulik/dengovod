import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, loginUI, moscowToday, seedProfile } from './helpers'
import { rublesPattern, shiftDate } from './dv8-helpers'
import { seedOperation } from './operations'

const title = 'На сколько хватит подушки?'
const endpoint = '/api/v1/calculators/cushion/calendar'

function dateLabel(date: string) {
  return new Date(`${date}T12:00:00Z`).toLocaleDateString('ru-RU', {
    day: 'numeric', month: 'long', year: 'numeric', timeZone: 'Europe/Moscow',
  }).replace(/\s*г\.$/, '')
}

async function dailyBudget(request: APIRequestContext) {
  // Distinct from the simulated reserve. Neither the account balance nor incoming pay is spendable here.
  const { login, headers } = await seedProfile(request, 25000)
  const today = moscowToday()
  const end = shiftDate(today, 13)
  const settings = await request.put('/api/v1/settings', { headers, data: {
    base_day_cost: { amount: 100000, currency: 'RUB' }, horizon_policy: 'CUSTOM_DATE', horizon_custom_date: end,
  } })
  expect(settings.ok()).toBe(true)
  async function snapshot() {
    const calendar = await request.get(`/api/v1/calendar?from=${today}&to=${end}`, { headers })
    expect(calendar.status()).toBe(200)
    const data = await calendar.json()
    expect(data.version).toMatch(/^\d+$/)
    expect(data.days[0].day_cost.amount).toBe(100000)
    expect(data.summary.current_balance.amount).toBe(2500000)
    return data
  }
  return { today, login, headers, snapshot }
}

async function openCalendar(page: Page, login: string) {
  await loginUI(page, login)
  const launch = page.getByRole('button', { name: title, exact: true })
  await launch.click()
  const dialog = page.getByRole('dialog', { name: title, exact: true })
  await expect(dialog.getByRole('button', { name: 'По календарю', pressed: true })).toBeVisible()
  await expect(dialog.getByText(/Доходы и текущий баланс не прибавляем/)).toBeVisible()
  await expect(dialog.getByText(/сервер.*календарём.*не сохраняются/)).toBeVisible()
  await expect(dialog.getByRole('textbox', { name: /^Расходы за 30 дней/ })).toHaveCount(0)
  const reserve = dialog.getByRole('textbox', { name: /^Сумма подушки/ })
  await expect(reserve).toHaveValue('')
  await reserve.fill('10000')
  return { dialog, reserve, calculate: dialog.getByRole('button', { name: 'Рассчитать', exact: true }) }
}

test('по календарю аренда на пятый день не покрыта, доход не продлевает срок и основной прогноз не меняется', async ({ page, request }) => {
  const { login, today, headers, snapshot } = await dailyBudget(request)
  const fifth = shiftDate(today, 4)
  await seedOperation(request, headers, { kind: 'INCOME', date: shiftDate(today, 2), comment: 'Аванс', amount: 4000000 })
  const rent = await seedOperation(request, headers, { kind: 'EXPENSE', date: fifth, comment: 'Аренда', amount: 600000 })
  const before = await snapshot()
  expect(before.days[4].events).toEqual([expect.objectContaining({ operation_id: rent, status: 'PLANNED', necessity: 'REQUIRED' })])
  const calls: string[] = []
  page.on('request', req => {
    if (new URL(req.url()).pathname.startsWith('/api/v1/calculators/')) calls.push(req.method())
  })
  const { dialog, reserve, calculate } = await openCalendar(page, login)
  await dialog.getByRole('textbox', { name: 'Срок, дней', exact: true }).fill('7')
  expect(calls).toEqual([])
  const pending = page.waitForResponse(endpoint)
  await calculate.click()
  const response = await pending
  expect(response.status()).toBe(200)
  expect(await response.headerValue('cache-control')).toMatch(/\bno-store\b/i)
  expect(response.request().postDataJSON()).toEqual({ reserve_kopecks: 1000000, target_days: 7 })
  expect(await response.json()).toMatchObject({
    today, through: shiftDate(today, 365), target_days: 7, scenario: null,
    base: {
      full_days: 4, shortfall_date: fifth, deficit_kopecks: '100000',
      daily_kopecks: '500000', required_kopecks: '600000', payments: [{ name: 'Аренда', amount_kopecks: '600000' }],
      next_milestone: 7, remaining_kopecks: '300000', target_kopecks: '1300000', target_remaining_kopecks: '300000',
    },
  })
  const result = dialog.getByRole('status')
  await expect(result).toContainText(/4\s+полных дня/)
  await expect(result.getByText('Первая нехватка — ' + dateLabel(fifth), { exact: true })).toBeVisible()
  await expect(result.getByText(/^Не хватает 1\s*000\s*₽$/)).toBeVisible()
  const costs = result.getByRole('listitem')
  await expect(costs.filter({ hasText: 'Аренда' })).toContainText(rublesPattern(6000))
  await expect(costs.filter({ hasText: 'Повседневные' })).toContainText(rublesPattern(5000))
  await expect(costs.filter({ hasText: 'Обязательные' })).toContainText(rublesPattern(6000))
  await expect(result.getByText(/Следующий рубеж.*7 дней/)).toContainText(rublesPattern(3000))
  await expect(result.getByText(/На 7 дней нужно/)).toContainText(rublesPattern(13000))
  await expect(result.getByText(/Осталось накопить/)).toContainText(rublesPattern(3000))
  await assertNoHorizontalOverflow(page)

  // Try exactly the suggested shortfall to seven days, then restore the original estimate.
  await dialog.getByRole('button', { name: 'Что если', exact: true }).click()
  await dialog.getByRole('textbox', { name: /^Другая сумма подушки/ }).fill('13000')
  await expect(result).toBeEmpty()
  expect(calls).toEqual(['POST'])
  await calculate.click()
  await expect(result.getByText('Что если · на 3 дня больше')).toBeVisible()
  await expect(result.getByText('На выбранный срок хватает')).toBeVisible()
  await expect(result.getByText('Первая нехватка — ' + dateLabel(shiftDate(today, 7)), { exact: true })).toBeVisible()
  await dialog.getByRole('button', { name: 'Сбросить сценарий', exact: true }).click()
  await expect(reserve).toHaveValue('10000')
  await expect(result.getByText('Первая нехватка — ' + dateLabel(fifth), { exact: true })).toBeVisible()
  await expect(result.getByText(/Осталось накопить/)).toContainText(rublesPattern(3000))
  await reserve.clear()
  await expect(result).toBeEmpty()
  await expect(calculate).toBeDisabled()
  expect(calls).toEqual(['POST', 'POST'])
  expect(await snapshot()).toEqual(before)
})

test('покупка на второй день сокращает запас с десяти до семи дней, сброс не оставляет операции', async ({ page, request }) => {
  const { login, today, snapshot } = await dailyBudget(request)
  const before = await snapshot()
  const { dialog, calculate } = await openCalendar(page, login)
  await calculate.click()
  const result = dialog.getByRole('status')
  await expect(result).toContainText(/10\s+полных дней/)
  await expect(result).toContainText(dateLabel(shiftDate(today, 10)))
  await dialog.getByRole('button', { name: /что если/i }).click()
  const tomorrow = shiftDate(today, 1)
  await dialog.getByLabel(/сумма покупки/i).fill('3000')
  await dialog.getByLabel(/дата покупки/i).fill(tomorrow)
  const pending = page.waitForResponse(endpoint)
  await expect(result).toBeEmpty()
  await calculate.click()
  const response = await pending
  expect(response.status()).toBe(200)
  expect(response.request().postDataJSON()).toMatchObject({
    reserve_kopecks: 1000000, scenario: { purchase: { date: tomorrow, amount_kopecks: 300000 } },
  })
  expect(await response.json()).toMatchObject({
    base: { full_days: 10, shortfall_date: shiftDate(today, 10) },
    scenario: { full_days: 7, shortfall_date: shiftDate(today, 7), purchase_kopecks: '300000' },
  })
  await expect(result).toContainText(/7\s+полных дней/)
  await expect(result.getByText('Что если · на 3 дня меньше')).toBeVisible()
  await expect(result.getByText('Исходно — 10 дней')).toBeVisible()
  await expect(result.getByText('На 3 дня раньше')).toBeVisible()
  await expect(result.getByText('Первая нехватка — ' + dateLabel(shiftDate(today, 10)) + ' → ' + dateLabel(shiftDate(today, 7)))).toBeVisible()
  await expect(result.getByRole('listitem').filter({ hasText: 'Покупка' })).toContainText(rublesPattern(3000))
  await assertNoHorizontalOverflow(page)
  expect(await snapshot()).toEqual(before)
  await dialog.getByRole('button', { name: 'Сбросить сценарий', exact: true }).click()
  await expect(dialog.getByRole('button', { name: 'Что если', exact: true })).toBeFocused()
  await expect(dialog.getByLabel(/сумма покупки/i)).toBeHidden()
  await expect(result.getByText(/Исходно/)).toBeHidden()
  await expect(result).toContainText(/10\s+полных дней/)
  await expect(result).toContainText(dateLabel(shiftDate(today, 10)))
  await expect(result).not.toContainText(/7\s+полных дней/)
  await expect(result).not.toContainText(dateLabel(shiftDate(today, 7)))
  expect(await snapshot()).toEqual(before)
})

test('если расходов нет, показана нижняя граница в 366 дней, переход между режимами очищает оценку', async ({ page, request }) => {
  const { login } = await seedProfile(request, 20000)
  const { dialog, reserve, calculate } = await openCalendar(page, login)
  await calculate.click()
  const result = dialog.getByRole('status')
  await expect(result.getByText('Не менее 366 дней', { exact: true })).toBeVisible()
  await expect(result.getByText(/За 366 дней расходов нет.*срок неизвестен/)).toBeVisible()
  await expect(result).not.toContainText(/Первая нехватка|Не хватает/)
  await dialog.getByRole('button', { name: 'Свои расходы', exact: true }).click()
  await expect(reserve).toHaveValue('')
  await expect(result).toBeEmpty()
  await dialog.getByRole('button', { name: 'По календарю', exact: true }).click()
  await expect(reserve).toHaveValue('')
  await expect(result).toBeEmpty()
})

test('фокус после расчёта остаётся в диалоге и возвращается по Escape', async ({ page, request }) => {
  const { login } = await dailyBudget(request)
  const { dialog, reserve } = await openCalendar(page, login)
  await reserve.press('Enter')
  await expect(dialog.getByRole('region', { name: 'Результат расчёта' })).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(dialog.getByRole('button', { name: 'Закрыть' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('button', { name: title })).toBeFocused()
})
