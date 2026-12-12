import { expect, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { mkdir } from 'node:fs/promises'
import { resolve } from 'node:path'
import { calendar, dayCell, dayDetail, moscowToday } from './helpers'

export type ProductionDay = { date: string; type: 'WORKING' | 'SHORTENED' | 'DAY_OFF' | 'HOLIDAY' }
export type ProductionYear = {
  year: number
  status: string
  months: Array<{ month: number; working_days: number; shortened_days: number }>
  days: ProductionDay[]
}

export async function readProductionYear(request: APIRequestContext, headers: Record<string, string>, year: number) {
  const response = await request.get(`/api/v1/production-calendar/${year}`, { headers })
  expect(response.ok()).toBeTruthy()
  const data: ProductionYear = await response.json()
  expect(data.year).toBe(year)
  expect(data.status).toBe('VERIFIED')
  return data
}

export async function openDv7Salary(page: Page, manualAmount = '1234') {
  if (await dayDetail(page).isVisible()) await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await expect(calendar(page)).toBeVisible()
  await dayCell(page, moscowToday()).click()
  await dayDetail(page).getByRole('button', { name: 'Добавить', exact: true }).click()
  const modal = page.getByRole('dialog', { name: 'Новое событие' })
  await modal.getByText('Доход', { exact: true }).click()
  await modal.getByRole('combobox', { name: 'Категория', exact: true }).selectOption({ label: 'Зарплата' })
  await modal.getByLabel('Сумма, ₽', { exact: true }).fill(manualAmount)
  const toggle = modal.getByRole('button', { name: 'Калькулятор зарплаты', exact: true })
  await expect(toggle).toBeVisible()
  await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  const controlledId = await toggle.getAttribute('aria-controls')
  expect(controlledId).toBeTruthy()
  const panel = modal.locator(`[id="${controlledId}"]`)
  await expect(panel).toBeHidden()
  return { modal, toggle, panel, payout: moscowToday() }
}

export async function expandDv7Salary(controls: Awaited<ReturnType<typeof openDv7Salary>>) {
  await controls.toggle.click()
  await expect(controls.toggle).toHaveAttribute('aria-expanded', 'true')
  await expect(controls.panel).toBeVisible()
}

export const workedCount = (panel: Locator) => panel.getByLabel('Отработано рабочих дней')
export const applySalary = (panel: Locator) => panel.getByRole('button', { name: 'Применить к сумме', exact: true })
export const dateChoice = (panel: Locator, date: string) => panel.getByRole('checkbox', { name: new RegExp(date) })

export async function captureDv7Salary(page: Page, panel: Locator, width: number) {
  const directory = resolve('e2e/.artifacts/visual')
  await mkdir(directory, { recursive: true })
  // Capture actual viewport states: an element crop inside the scrolling modal
  // can include its sticky header and omit clipped inputs.
  await panel.getByLabel('Оклад за полный месяц, ₽').scrollIntoViewIfNeeded()
  await page.screenshot({ path: resolve(directory, `dv7-calculator-inputs-${width}.png`), fullPage: false })
  await applySalary(panel).scrollIntoViewIfNeeded()
  await page.screenshot({ path: resolve(directory, `dv7-calculator-viewport-${width}.png`), fullPage: false })
}

export async function chooseWorkedDate(panel: Locator, date: string) {
  const checkbox = dateChoice(panel, date)
  await expect(checkbox).toBeEnabled()
  // Click the visible label, preserving the real pointer path of a custom checkbox.
  await checkbox.locator('xpath=ancestor::label[1]').click()
}

export async function saveDv7Event(page: Page, modal: Locator) {
  const saved = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/v1/events' && response.request().method() === 'POST')
  await modal.getByRole('button', { name: 'Сохранить', exact: true }).click()
  const response = await saved
  expect(response.ok()).toBeTruthy()
  const event = await response.json()
  await expect(modal).toBeHidden()
  return event
}
