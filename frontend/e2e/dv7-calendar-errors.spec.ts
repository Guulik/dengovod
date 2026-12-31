import { savePlan } from './operations'
import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, loginUI, seedProfile } from './helpers'
import { applySalary, expandDv7Salary, openDv7Salary, workedCount } from './dv7-helpers'

test('DV7: настоящий 404 неизвестного года блокирует только помощник и позволяет сохранить ручную сумму', async ({ page, request }, testInfo) => {
  const profile = await seedProfile(request, 10000)
  const unavailable = await request.get('/api/v1/production-calendar/9999', { headers: profile.headers })
  expect(unavailable.status()).toBe(404)
  expect((await unavailable.json()).error.code).toBe('PRODUCTION_CALENDAR_YEAR_UNAVAILABLE')
  await loginUI(page, profile.login)
  const controls = await openDv7Salary(page, '76543,21')
  await expandDv7Salary(controls)
  await controls.panel.getByLabel('Оклад за полный месяц, ₽').fill('100000')
  await controls.panel.getByLabel('Расчётный месяц').fill('2026-01')
  await workedCount(controls.panel).fill('10')
  await expect(controls.panel).toContainText(/66\s*666,67/)
  const missingYear = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/v1/production-calendar/9999')
  await controls.panel.getByLabel('Расчётный месяц').fill('9999-01')
  expect((await missingYear).status()).toBe(404)
  await expect(applySalary(controls.panel)).toBeDisabled()
  await expect(controls.panel).not.toContainText(/66\s*666,67/)
  await expect(controls.panel).toContainText(/недоступ|не опубликован|не найден|нет проверенн/i)
  await expect(controls.modal.getByLabel('Сумма, ₽', { exact: true })).toHaveValue('76543,21')
  await expect(controls.modal.getByLabel('Дата операции', { exact: true })).toHaveValue(controls.payout)
  if (testInfo.project.name === 'mobile-390') await page.setViewportSize({ width: 320, height: 844 })
  await assertNoHorizontalOverflow(page)
  const saved = await savePlan(page, controls.modal, profile.headers)
  expect(saved.amount.amount).toBe(7654321)
  expect(saved.scheduled_date).toBe(controls.payout)
})

test('DV7: загрузка другого года блокирует расчёт, а поздний реальный ответ не переписывает новый выбор', async ({ page, request }) => {
  const profile = await seedProfile(request, 10000)
  await loginUI(page, profile.login)
  const controls = await openDv7Salary(page, '555')
  await expandDv7Salary(controls)
  await controls.panel.getByLabel('Оклад за полный месяц, ₽').fill('100000')
  await controls.panel.getByLabel('Расчётный месяц').fill('2026-01')
  await workedCount(controls.panel).fill('10')
  await expect(controls.panel).toContainText(/66\s*666,67/)
  let release!: () => void
  let arrived!: () => void
  let completed!: () => void
  const gate = new Promise<void>((done) => { release = done })
  const received = new Promise<void>((done) => { arrived = done })
  const finished = new Promise<void>((done) => { completed = done })
  await page.route('**/api/v1/production-calendar/2025', async (route) => {
    const response = await route.fetch()
    expect(response.ok()).toBeTruthy()
    expect((await response.json()).year).toBe(2025)
    arrived()
    await gate
    await route.fulfill({ response }).catch(() => {}) // Safe cancellation of the old year is allowed.
    completed()
  })
  try {
    await controls.panel.getByLabel('Расчётный месяц').fill('2025-11')
    await received
    await expect(applySalary(controls.panel)).toBeDisabled()
    await expect(controls.panel).not.toContainText(/66\s*666,67/)
    await controls.panel.getByLabel('Расчётный месяц').fill('2026-01')
    await workedCount(controls.panel).fill('10')
    await expect(controls.panel).toContainText('10 из 15')
    await expect(applySalary(controls.panel)).toBeEnabled()
    release()
    await finished
    await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))))
    await expect(controls.panel.getByLabel('Расчётный месяц')).toHaveValue('2026-01')
    await expect(controls.panel).toContainText('10 из 15')
    await expect(controls.panel).toContainText(/66\s*666,67/)
    await expect(controls.modal.getByLabel('Сумма, ₽', { exact: true })).toHaveValue('555')
    await expect(controls.modal.getByLabel('Дата операции', { exact: true })).toHaveValue(controls.payout)
  } finally { release() }
})
