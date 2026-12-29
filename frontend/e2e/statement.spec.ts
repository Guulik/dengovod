import { expect, test } from '@playwright/test'
import { shiftDate } from './dv8-helpers'
import { assertNoHorizontalOverflow, loginUI, moscowToday, seedProfile } from './helpers'
import { operationsOn } from './operations'

test('select historical facts, lose the final response and safely retry that line only', async ({ page, request }) => {
  const { login, headers } = await seedProfile(request, 10000)
  const today = moscowToday()
  const date = shiftDate(today, -1)
  const csv = [
    'Дата;Сумма;Описание',
    date + ';-12,30;Пример расхода',
    date + ';-12,30;Пример расхода',
    date + ';17;Пример дохода',
    today + ';123;В день сверки',
    date + ';200;Не выбрана',
  ].join('\n')
  await loginUI(page, login)
  await page.getByRole('navigation', { name: 'Разделы' }).getByRole('link', { name: 'Аналитика' }).click()
  const writes: string[] = []
  const previews: string[] = []
  page.on('request', req => {
    if (req.url().endsWith('/import/preview')) previews.push(req.postData()!)
  })
  await page.route('**/api/v1/operations/create', async route => {
    writes.push(route.request().postData()!)
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    if (writes.length === 2) return route.abort('failed')
    await route.fulfill({ response })
  })
  await page.getByRole('button', { name: 'Импорт выписки CSV' }).click()
  const modal = page.getByRole('dialog', { name: 'Импорт выписки CSV' })
  await modal.getByLabel('Файл CSV').setInputFiles({ name: 'sample.csv', mimeType: 'text/csv', buffer: Buffer.from(csv) })
  const preview = modal.getByRole('button', { name: 'Проверить выписку' })
  await expect(preview).toBeDisabled()
  await modal.getByLabel(/Разрешаю отправить/).check()
  expect(previews).toHaveLength(0)
  let release!: () => void
  const gate = new Promise<void>(resolve => { release = resolve })
  await page.route('**/api/v1/import/preview', async route => {
    await gate
    await route.continue()
  })
  try {
    await preview.press('Enter')
    await expect(modal.locator('[aria-busy=true]')).toBeFocused()
    for (const key of ['Shift+Tab', 'Tab']) {
      await page.keyboard.press(key)
      await expect(modal.locator('[aria-busy=true]')).toBeFocused()
    }
  } finally { release() }
  await expect(modal.getByLabel('Выбрать строку 2')).toBeFocused()
  await expect(modal.getByText('Возможный повтор')).toHaveCount(2)
  expect(previews).toEqual([JSON.stringify({ csv })])
  await expect(modal.getByRole('checkbox', { checked: true })).toHaveCount(0)
  await expect(modal.getByRole('checkbox')).toHaveCount(4)
  await modal.getByLabel('Выбрать строку 2').check()
  await expect(modal.getByLabel('Выбрать строку 3')).toBeDisabled()
  await modal.getByLabel('Выбрать строку 4').check()
  await modal.getByRole('button', { name: 'Проверить выбор' }).click()
  await expect(modal).toContainText('Текущий остаток не изменится')
  await expect(modal).toContainText('Расход −12,3 ₽')
  await expect(modal).toContainText('Доход +17 ₽')
  await expect(modal).not.toContainText('Не выбрана')
  await assertNoHorizontalOverflow(page)
  expect(await modal.evaluate(el => el.scrollWidth <= el.clientWidth)).toBeTruthy()
  expect(writes).toHaveLength(0)
  expect(await operationsOn(request, headers, date)).toHaveLength(0)
  await modal.getByRole('button', { name: 'Подтвердить импорт' }).click()
  await expect(modal.getByRole('alert')).toContainText('Строка 4')
  await expect(modal.getByRole('status')).toContainText('Подтверждено 1 из 2')
  await modal.getByRole('button', { name: 'Повторить с этой строки' }).click()
  await expect(modal.getByRole('status')).toContainText('Импорт завершён')
  await modal.getByRole('button', { name: 'Готово' }).click()
  expect(writes).toHaveLength(3)
  expect(writes[2]).toBe(writes[1])
  expect(writes[1]).not.toBe(writes[0])
  const facts = await operationsOn(request, headers, date)
  expect(facts.map(e => [e.comment, e.status, e.amount.amount]).sort()).toEqual([
    ['Пример дохода', 'CONFIRMED', 1700], ['Пример расхода', 'CONFIRMED', 1230],
  ])
  expect((await (await request.get('/api/v1/balance', { headers })).json()).computed_balance.amount).toBe(1000000)
})
