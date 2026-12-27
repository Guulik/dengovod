import { expect, test, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, calendar, dayCell, dayDetail, loginAPI, loginUI, monthOffset, moscowToday, seedProfile } from './helpers'
import { dayMetric, rublesPattern, shiftDate } from './dv8-helpers'
import { operationsOn, seedOperation } from './operations'

const rowFor = (page: Page, title: string) => dayDetail(page).getByRole('article').filter({ hasText: title })
const editor = (page: Page) => page.getByRole('dialog', { name: 'Изменить операцию', exact: true })

async function checkUnavailableTotals(page: Page, date: string, reason: RegExp) {
  await expect(dayDetail(page)).toContainText(reason)
  await expect(dayCell(page, date)).toContainText('—')
  for (const label of ['Баланс вечером', 'Доходы']) {
    await expect(dayMetric(page, label)).toHaveText(new RegExp('^' + label + '\\s*—$'))
  }
  await expect(dayMetric(page, 'Стоимость дня')).toContainText(rublesPattern(0))
  await assertNoHorizontalOverflow(page)
}

async function deletePlan(page: Page, title: string, amount: number) {
  const row = rowFor(page, title)
  await row.getByRole('button', { name: /^Удалить операцию / }).click()
  const dialog = page.getByRole('dialog', { name: 'Удалить операцию?', exact: true })
  await expect(dialog).toContainText(title)
  await expect(dialog).toContainText(rublesPattern(amount))
  await dialog.getByRole('button', { name: 'Удалить', exact: true }).click()
  await expect(dialog).toBeHidden()
  await expect(row).toHaveCount(0)
}

test('за пределами 3660 дней можно снова открыть месяц, исправить и удалить только перенесённый платёж', async ({ page, request }) => {
  const today = moscowToday()
  const far = shiftDate(monthOffset(today, 132), 14)
  const { login, headers } = await seedProfile(request, 10000)
  const id = await seedOperation(request, headers, { kind: 'EXPENSE', amount: 60000, comment: 'Проезд' })
  const other = await seedOperation(request, headers, { kind: 'EXPENSE', amount: 30000, comment: 'Багаж', date: far })
  await loginUI(page, login)
  await dayCell(page, today).click()
  const row = rowFor(page, 'Проезд')
  const modal = editor(page)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(9400))
  await row.getByRole('button', { name: /^Изменить операцию / }).click()
  await modal.getByLabel('Дата операции').fill(far)
  await modal.getByRole('button', { name: 'Сохранить', exact: true }).click()
  await expect(modal).toBeHidden()
  await expect(row).toContainText(rublesPattern(-600))
  await expect(rowFor(page, 'Багаж')).toContainText(rublesPattern(-300))
  expect(await operationsOn(request, headers, today)).toEqual([])
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await calendar(page).locator('.fc-next-button').click()
  await expect(dayCell(page, far)).toHaveCount(0)
  await calendar(page).locator('.fc-prev-button').click()
  await dayCell(page, far).click()
  await expect(row).toContainText(rublesPattern(-600))
  await checkUnavailableTotals(page, far, /Итоги месяца недоступны.*3660/)
  const readFar = () => operationsOn(request, headers, far, 'operations')
  const before = await readFar()
  const target = before.find(item => item.operation_id === id)
  expect(target).toMatchObject({ scheduled_date: far, occurrence_date: today, status: 'PLANNED' })
  await row.getByRole('button', { name: /^Изменить операцию / }).click()
  await expect(modal.getByLabel('Дата операции')).toHaveValue(far)
  await modal.getByLabel('Сумма, ₽', { exact: true }).fill('725')
  const saved = page.waitForResponse('**/api/v1/operations/edit')
  await modal.getByRole('button', { name: 'Сохранить', exact: true }).click()
  const result = await saved
  expect(result.status()).toBe(200)
  expect(result.request().postDataJSON()).toMatchObject({ operation_id: id, expected_version: target!.version })
  await expect(modal).toBeHidden()
  await expect(row).toContainText(rublesPattern(-725))
  expect(await readFar()).toContainEqual(expect.objectContaining({ operation_id: id, amount: { amount: 72500, currency: 'RUB' } }))
  await deletePlan(page, 'Проезд', 725)
  await expect(rowFor(page, 'Багаж')).toContainText(rublesPattern(-300))
  expect(await readFar()).toEqual([expect.objectContaining({ operation_id: other, status: 'PLANNED' })])
  await page.reload()
  await dayCell(page, today).click()
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(10000))
  await expect(row).toHaveCount(0)
  expect(await operationsOn(request, headers, today)).toEqual([])
})

test('при старом переполнении после перезагрузки доступен план, после удаления возвращаются реальные итоги', async ({ page, request }, info) => {
  const login = `legacy-overflow-${info.project.name}`
  const { headers } = await loginAPI(request, login)
  const today = moscowToday()
  const forecast = await request.get('/api/v1/forecast', { headers })
  expect(forecast.status()).toBe(409)
  expect(await forecast.json()).toMatchObject({ error: { code: 'CALCULATION_OVERFLOW' } })
  expect(await operationsOn(request, headers, today, 'operations')).toEqual([
    expect.objectContaining({ status: 'PLANNED', comment: 'Старый доход', amount: { amount: 200, currency: 'RUB' } }),
  ])
  await loginUI(page, login)
  await expect(page.getByText(/Расчёт сводки недоступен/)).toBeVisible()
  await page.reload()
  await dayCell(page, today).click()
  await expect(rowFor(page, 'Старый доход')).toContainText(rublesPattern(2))
  await checkUnavailableTotals(page, today, /Итоги месяца недоступны.*диапазон/)
  const life = page.getByRole('article').filter({ hasText: 'Деньги на жизнь' })
  await expect(life).toHaveCount(0)
  await deletePlan(page, 'Старый доход', 2)
  const original = /90\s*071\s*992\s*547\s*408,91\s*₽/
  await expect(life).toContainText(original)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(original)
  await expect(dayMetric(page, 'Доходы')).toContainText(rublesPattern(0))
  await expect(page.getByText(/Итоги месяца недоступны|Расчёт сводки недоступен/)).toHaveCount(0)
  expect(await operationsOn(request, headers, today)).toEqual([])
  expect((await request.get('/api/v1/forecast', { headers })).status()).toBe(200)
})
