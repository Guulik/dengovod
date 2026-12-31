import { expect, test, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, loginUI, seedProfile } from './helpers'
import { rublesPattern } from './dv8-helpers'

const isBalanceResponse = (response: { url: () => string; status: () => number; request: () => { method: () => string } }) =>
  new URL(response.url()).pathname === '/api/v1/balance' && response.status() === 200 && response.request().method() === 'GET'

async function afterBrowserPaint(page: Page) {
  // A response header can arrive before the fetch consumer commits its render.
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))))
}

for (const trigger of ['focus', 'pageshow', 'midnight'] as const) {
  test(`DV8: черновик сверки переживает настоящий balance refetch (${trigger})`, async ({ page, request }, testInfo) => {
    const profile = await seedProfile(request, 20000) // Node/backend time stays real.
    if (trigger === 'midnight') await page.clock.install({ time: '2026-11-30T20:59:00Z' })
    else await page.clock.setFixedTime('2026-11-30T20:50:00Z')

    const initialResponse = page.waitForResponse(isBalanceResponse)
    await loginUI(page, profile.login)
    const initial = await (await initialResponse).json()
    expect(initial.computed_balance.amount).toBe(2000000)
    await page.getByRole('button', { name: /Текущий баланс/ }).click()
    const dialog = page.getByRole('dialog', { name: 'Текущий баланс', exact: true })
    const input = dialog.getByLabel('Новый баланс, ₽')
    await expect(input).toHaveValue('20000')
    const draft = '13456,78'
    await input.fill(draft)
    if (trigger === 'midnight' && testInfo.project.name === 'mobile-390') {
      await page.setViewportSize({ width: 320, height: 844 })
    }

    const freshResponse = page.waitForResponse(isBalanceResponse)
    if (trigger === 'midnight') await page.clock.fastForward(61_000)
    else await page.evaluate((name) => window.dispatchEvent(new Event(name)), trigger)
    const response = await freshResponse
    const fresh = await response.json()
    await response.finished()
    expect(fresh.computed_balance).toEqual(initial.computed_balance)
    expect(fresh.as_of).not.toBe(initial.as_of)
    await afterBrowserPaint(page)
    await expect(input).toHaveValue(draft)

    // A real, separate API client updates this test profile's manual checkpoint.
    // This proves reopening uses the latest balance, rather than the initial 20000.
    // It is not a simulated financial midnight transition.
    const updated = await request.post('/api/v1/balance/anchor', {
      headers: profile.headers,
      data: { amount: { amount: 2100000, currency: 'RUB' }, anchored_at: new Date().toISOString() },
    })
    expect(updated.ok()).toBeTruthy()
    const updatedResponse = page.waitForResponse(isBalanceResponse)
    await page.evaluate(() => window.dispatchEvent(new Event('pageshow')))
    expect((await (await updatedResponse).json()).computed_balance.amount).toBe(2100000)
    await expect(dialog.getByText('Сейчас в расчёте:', { exact: false })).toContainText(rublesPattern(21000))
    await expect(input).toHaveValue(draft)
    await assertNoHorizontalOverflow(page)

    page.once('dialog', question => question.dismiss())
    await input.press('Escape')
    await expect(input).toHaveValue(draft)
    page.once('dialog', question => question.accept())
    await dialog.getByRole('button', { name: 'Отмена', exact: true }).click()
    await expect(dialog).toBeHidden()
    await page.getByRole('button', { name: /Текущий баланс/ }).click()
    await expect(input).toHaveValue('21000')
    await assertNoHorizontalOverflow(page)
  })
}
