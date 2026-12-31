import { savePlan } from './operations'
import { expect, test } from '@playwright/test'
import { dayCell, dayDetail, loginUI, seedProfile, uniqueLogin } from './helpers'
import { openDv7Salary } from './dv7-helpers'

test('DV7: пустая SALARY названа «Зарплата», свой комментарий приоритетен, факт сохраняет название снимка', async ({ page, request }, testInfo) => {
  const profile = await seedProfile(request, 10000)
  await loginUI(page, profile.login)
  const blank = await openDv7Salary(page, '5000')
  const savedSalary = await savePlan(page, blank.modal, profile.headers) // Calculator stays collapsed.
  expect(savedSalary.comment).toBe('')
  const salaryRow = dayDetail(page).getByRole('article').filter({ hasText: /^Зарплата/ })
  await expect(salaryRow.getByText('Зарплата', { exact: true })).toBeVisible()
  await salaryRow.getByRole('button', { name: 'Подтвердить исполнение', exact: true }).click()
  await salaryRow.getByLabel('Фактические дата и время (Москва)').fill('')
  await salaryRow.getByRole('button', { name: 'Подтвердить факт', exact: true }).click()
  await expect(salaryRow).toContainText('Факт · Доход')
  await expect(salaryRow.getByRole('button', { name: /^Изменить операцию / })).toHaveCount(0)
  await expect(salaryRow.getByText('Зарплата', { exact: true })).toBeVisible()

  const custom = await openDv7Salary(page, '2000')
  const customComment = `Мой аванс ${uniqueLogin()}`
  await custom.modal.getByLabel('Комментарий', { exact: true }).fill(customComment)
  const savedCustom = await savePlan(page, custom.modal, profile.headers)
  expect(savedCustom.comment).toBe(customComment)
  await expect(dayDetail(page).getByText(customComment, { exact: true })).toBeVisible()

  if (testInfo.project.name === 'mobile-390') await page.setViewportSize({ width: 320, height: 844 })
  const uncategorized = await openDv7Salary(page, '1000')
  await uncategorized.modal.getByRole('combobox', { name: 'Категория', exact: true }).selectOption('')
  const savedUncategorized = await savePlan(page, uncategorized.modal, profile.headers)
  expect(savedUncategorized.category_id).toBeNull()
  expect(savedUncategorized.comment).toBe('')
  await page.reload()
  await dayCell(page, blank.payout).click()
  await expect(dayDetail(page).getByText('Зарплата', { exact: true })).toBeVisible()
  await expect(dayDetail(page).getByText(customComment, { exact: true })).toBeVisible()
  await expect(dayDetail(page).getByText('Без комментария', { exact: true })).toBeVisible()
  const calendar = await request.get(`/api/v1/calendar?from=${blank.payout}&to=${blank.payout}`, { headers: profile.headers })
  expect(calendar.ok()).toBeTruthy()
  const fact = (await calendar.json()).days[0].events.find((event: { operation_id: string }) => event.operation_id === savedSalary.operation_id)
  expect(fact).toMatchObject({ status: 'CONFIRMED', kind: 'INCOME', category_id: savedSalary.category_id, comment: '' })
})
