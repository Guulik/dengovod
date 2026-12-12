import { expect, test } from '@playwright/test'
import { loginUI, seedProfile, uniqueLogin } from './helpers'
import { applySalary, expandDv7Salary, openDv7Salary, workedCount } from './dv7-helpers'

test('DV7: незавершённый нативный месяц не блокирует сохранение ручной суммы', async ({ page, request }, testInfo) => {
  const profile = await seedProfile(request, 10000)
  await loginUI(page, profile.login)
  const controls = await openDv7Salary(page, '1234')
  const comment = `DV7 native month ${uniqueLogin()}`
  await controls.modal.getByLabel('Комментарий', { exact: true }).fill(comment)
  await expandDv7Salary(controls)
  await controls.panel.getByLabel('Оклад за полный месяц, ₽').fill('100000')
  const month = controls.panel.getByLabel('Расчётный месяц')
  await month.fill('2026-01')
  await workedCount(controls.panel).fill('10')
  await expect(controls.panel).toContainText(/66\s*666,67/)

  // Delete a native month segment using real keyboard input. Never assign DOM
  // values/validity or forge a calendar response to manufacture badInput.
  let state = { value: '', badInput: false, valid: true, validationMessage: '' }
  for (const nextSegment of [false, true]) {
    await month.fill('2026-01')
    await month.click({ position: { x: 20, y: 20 } })
    if (nextSegment) await month.press('ArrowRight')
    await month.press('Backspace')
    await month.press('Tab')
    state = await month.evaluate((element: HTMLInputElement) => ({
      value: element.value,
      badInput: element.validity.badInput,
      valid: element.validity.valid,
      validationMessage: element.validationMessage,
    }))
    if (state.badInput) break
  }
  await testInfo.attach('native-month-validity', { body: JSON.stringify(state, null, 2), contentType: 'application/json' })
  test.skip(!state.badInput, 'В этом браузере клавиатурный незавершённый месяц не воспроизвёл badInput; это не проверка обхода native validation.')
  expect(state.value).toBe('')
  expect(state.valid).toBe(false)
  await expect(applySalary(controls.panel)).toBeDisabled()
  await expect(controls.modal.getByLabel('Сумма, ₽', { exact: true })).toHaveValue('1234')

  await controls.modal.getByRole('button', { name: 'Сохранить', exact: true }).click()
  await expect(controls.modal, 'Поля помощника с native badInput не должны блокировать сохранение положительной ручной суммы').toBeHidden()
  const events = await request.get('/api/v1/events', { headers: profile.headers })
  expect(events.ok()).toBeTruthy()
  expect((await events.json()).events).toContainEqual(expect.objectContaining({ comment, amount: { amount: 123400, currency: 'RUB' } }))
})
