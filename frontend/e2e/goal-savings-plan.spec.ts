import { randomUUID } from 'node:crypto'
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, dayCell, dayDetail, loginUI, monthOffset, moscowToday, seedProfile } from './helpers'
import { rublesPattern, shiftDate } from './dv8-helpers'

const endpoint = '/api/v1/savings/plan'
const panel = (page: Page) => page.getByRole('region', { name: 'Деньги и цели' })
const goal = (page: Page, name = 'Отпуск') => panel(page).getByRole('article', { name, exact: true })
const launch = (page: Page, name = 'Отпуск') => goal(page, name).getByRole('button', { name: /^План накоплений/ })
const dialog = (page: Page) => page.getByRole('dialog', { name: /^План накоплений/ })
const monthly = (page: Page) => dialog(page).getByRole('textbox', { name: /^Взнос в месяц, ₽/ })
const date = (page: Page) => dialog(page).getByLabel(/^Дата цели/)
const save = (page: Page) => dialog(page).getByRole('button', { name: /^Сохранить/ })

async function profile(request: APIRequestContext) {
  const { login, headers } = await seedProfile(request, 100000)
  const today = moscowToday()
  // End of the third following month always includes three dates, even from January 31.
  const deadline = shiftDate(monthOffset(today, 4), -1)
  async function get(path: string) {
    const response = await request.get('/api/v1/' + path, { headers })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  async function post(path: string, fields: Record<string, unknown>) {
    const response = await request.post('/api/v1/' + path, { headers, data: { command_id: randomUUID(), ...fields } })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  async function change(action: string, fields: Record<string, unknown>) {
    return post('savings/' + action, { ...fields, expected_version: (await get('savings/state')).version })
  }
  async function create(name: string): Promise<string> {
    return (await change('create', { name })).created_goal_id
  }
  async function target(goal_id: string, target_kopecks: number) {
    return post('savings/progress', { goal_id, target_kopecks, expected_sequence: '0' })
  }
  async function plan(goal_id: string) {
    const response = await request.get(endpoint, { headers, params: { goal_id } })
    expect(response.status()).toBe(200)
    expect(response.headers()['cache-control']).toMatch(/\bno-store\b/i)
    const data = await response.json()
    expect(data).toMatchObject({ goal_id, today, version: (await get('savings/state')).version })
    return data
  }
  async function checkArchive(goal_id: string, expected_sequence: string) {
    const read = await request.get(endpoint, { headers, params: { goal_id } })
    const write = await request.post(endpoint, { headers, data: {
      goal_id, command_id: randomUUID(), expected_sequence, monthly_kopecks: null, deadline: null,
    } })
    for (const response of [read, write]) {
      expect(response.status()).toBe(409)
      expect(await response.json()).toMatchObject({ error: { code: 'GOAL_ARCHIVED' } })
    }
  }
  async function snapshot() {
    const { revision, version, goals, free, in_goals, total, plans } = await get('savings/state')
    const calendar = await get('calendar?from=' + today + '&to=' + shiftDate(today, 30))
    expect(calendar.version).toBe(revision)
    const progress = await get('savings/progress')
    const play = await get('play')
    return { revision, version, goals, free, in_goals, total, plans, calendar, progress, play }
  }
  return { login, today, deadline, create, target, change, post, plan, checkArchive, snapshot }
}

async function enterPlan(page: Page, name: string) {
  await expect(launch(page, name)).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(dialog(page)).toBeVisible()
  await expect(monthly(page)).toBeEditable()
}

async function open(page: Page, name = 'Отпуск') {
  await launch(page, name).focus()
  await enterPlan(page, name)
}

async function openAfterTargetChange(page: Page, button: Locator) {
  // The target editor restores keyboard focus after the button becomes visible.
  await expect(button).toBeFocused()
  await page.keyboard.press('Tab')
  await enterPlan(page, 'Отпуск')
}

async function close(page: Page, name = 'Отпуск') {
  await dialog(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await expect(dialog(page)).toBeHidden()
  await expect(launch(page, name)).toBeFocused()
}

async function submit(page: Page, id: string, sequence: string, amount: number | null, deadline: string | null) {
  const sent = page.waitForResponse(response => new URL(response.url()).pathname === endpoint && response.request().method() === 'POST')
  await save(page).click()
  const response = await sent
  expect(response.status()).toBe(200)
  expect(await response.headerValue('cache-control')).toMatch(/\bno-store\b/i)
  const body = response.request().postDataJSON()
  expect(body).toEqual({
    command_id: expect.any(String), goal_id: id, expected_sequence: sequence, monthly_kopecks: amount, deadline,
  })
  const receipt = await response.json()
  expect(receipt.command_id).toEqual(body.command_id)
  expect(receipt.sequence).not.toBe(sequence)
  return receipt.sequence as string
}

async function fits(page: Page) {
  await assertNoHorizontalOverflow(page)
  expect(await dialog(page).evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true)
}

function projection(page: Page, months: number): Locator {
  const label = dialog(page).getByRole('term').filter({ hasText: 'Через ' + months + ' мес' })
  return label.locator('..').getByRole('definition')
}

function guideline(page: Page, origin: 'С даты создания' | 'С сегодняшнего дня') {
  return dialog(page).getByRole('heading', { name: new RegExp('^' + origin + ' · ') }).locator('..')
}

async function projections(page: Page, amounts: [number, number, number]) {
  for (const [index, months] of [6, 12, 24].entries()) {
    await expect(projection(page, months)).toContainText(rublesPattern(amounts[index]))
  }
}

async function allocation(page: Page, id: string) {
  const name = 'Распределить деньги'
  await panel(page).getByRole('button', { name, exact: true }).click()
  const form = page.getByRole('dialog', { name, exact: true })
  await form.getByRole('combobox', { name: 'Цель 1' }).selectOption(id)
  await form.getByRole('textbox', { name: /Сумма.*Отпуск/ }).fill('10000')
  await form.getByRole('button', { name: 'Проверить' }).click()
  await form.getByRole('button', { name: /^Распределить 10\s*000/ }).click()
  await expect(form).toBeHidden()
}

test('отпуск — взнос и оба ориентира сохраняются без изменения бюджета, пересчёт после пополнения и покупки', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  const { today, deadline } = user
  await user.target(id, 25000000)
  await user.change('allocate', { lines: [{ goal_id: id, amount: 2000000 }] })
  await user.post('operations/create', {
    funding_aware: true, plan: {
      kind: 'EXPENSE', necessity: 'REQUIRED', date: today, goal_id: id, comment: 'Билеты',
      amount: { amount: 1000000, currency: 'RUB' }, category_id: null,
    },
  })
  const before = await user.snapshot()
  expect(before).toMatchObject({
    free: { amount: 8000000 }, in_goals: { amount: 2000000 }, total: { amount: 10000000 },
    goals: [{ id, forecast: { amount: 1000000 } }], play: { enabled: false },
  })
  await loginUI(page, user.login)
  await open(page)
  await expect(monthly(page)).toHaveValue('')
  await expect(date(page)).toHaveValue('')
  await monthly(page).focus()
  await page.keyboard.press('Tab')
  await expect(date(page)).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(monthly(page)).toBeFocused()
  await monthly(page).fill('50000')
  await date(page).fill(deadline)
  const sequence = await submit(page, id, '0', 5000000, deadline)
  await projections(page, [320000, 620000, 1220000])
  await expect(guideline(page, 'С даты создания')).toContainText(/83\s*333,34\s*₽/)
  await expect(guideline(page, 'С сегодняшнего дня')).toContainText(/76\s*666,67\s*₽/)
  const label = new Date(today + 'T12:00:00Z').toLocaleDateString('ru-RU', {
    day: 'numeric', month: 'long', year: 'numeric', timeZone: 'Europe/Moscow',
  }).replace(/\s*г\.$/, '')
  for (const origin of ['С сегодняшнего дня', 'С даты создания'] as const) {
    const section = guideline(page, origin)
    await expect(section.getByRole('heading')).toContainText(label)
    await expect(section).toContainText('Можно сделать 3 взноса')
    await expect(section.getByText(/^На старте/)).toContainText(rublesPattern(origin === 'С сегодняшнего дня' ? 20000 : 0))
  }
  await expect(dialog(page)).toContainText(/последний взнос.*меньше/i)
  await fits(page)
  await close(page)
  const original = await user.plan(id)
  expect(original).toMatchObject({
    sequence, created_date: today, deadline, monthly_kopecks: '5000000', target_kopecks: '25000000', balance_kopecks: '2000000',
    projections: [
      { months: 6, amount_kopecks: '32000000' }, { months: 12, amount_kopecks: '62000000' }, { months: 24, amount_kopecks: '122000000' },
    ],
    from_creation: { start_date: today, contributions: 3, remaining_kopecks: '25000000', monthly_kopecks: '8333334', status: 'monthly' },
    from_today: { start_date: today, contributions: 3, remaining_kopecks: '23000000', monthly_kopecks: '7666667', status: 'monthly' },
  })
  await page.reload()
  await open(page)
  await expect(monthly(page)).toHaveValue('50000')
  await expect(date(page)).toHaveValue(deadline)
  await projections(page, [320000, 620000, 1220000])
  await close(page)
  expect(await user.snapshot()).toEqual(before)

  await allocation(page, id)
  await open(page)
  await projections(page, [330000, 630000, 1230000])
  await expect(guideline(page, 'С сегодняшнего дня')).toContainText(/73\s*333,34\s*₽/)
  await expect(guideline(page, 'С даты создания')).toContainText(/83\s*333,34\s*₽/)
  expect(await user.plan(id)).toMatchObject({ sequence, from_creation: original.from_creation, from_today: { monthly_kopecks: '7333334' } })
  await close(page)

  await dayCell(page, today).click()
  const payment = dayDetail(page).getByRole('article').filter({ hasText: 'Билеты' })
  await payment.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await expect(payment.getByRole('combobox', { name: 'Откуда оплатить' })).toHaveValue(id)
  await payment.getByRole('button', { name: 'Подтвердить факт' }).click()
  await expect(payment).toContainText('Факт · Обязательный расход')
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await open(page)
  await projections(page, [320000, 620000, 1220000])
  expect(await user.plan(id)).toMatchObject({ sequence, from_today: original.from_today, from_creation: original.from_creation })
})

test('независимые поля и цели — смена порога, снятие ориентира и явная очистка настроек', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  const other = await user.create('Ремонт')
  await user.post('savings/plan', { goal_id: other, expected_sequence: '0', monthly_kopecks: 800000, deadline: null })
  await loginUI(page, user.login)
  await open(page)
  await monthly(page).fill('50000')
  const first = await submit(page, id, '0', 5000000, null)
  await projections(page, [300000, 600000, 1200000])
  await expect(dialog(page)).toContainText('Для расчёта укажите сумму цели и срок')
  await close(page)
  await open(page, 'Ремонт')
  await expect(monthly(page)).toHaveValue('8000')
  await projections(page, [48000, 96000, 192000])
  await close(page, 'Ремонт')

  await open(page)
  await expect(monthly(page)).toHaveValue('50000')
  await monthly(page).clear()
  await date(page).fill(user.deadline)
  const second = await submit(page, id, first, null, user.deadline)
  await expect(dialog(page)).toContainText('Для расчёта укажите сумму цели.')
  await expect(projection(page, 6)).toHaveCount(0)
  await dialog(page).getByRole('button', { name: 'Задать сумму цели' }).click()
  await expect(dialog(page)).toBeHidden()
  const input = goal(page).getByRole('textbox', { name: /^Сумма цели/ })
  await expect(input).toBeFocused()
  await input.fill('90000')
  await input.press('Enter')
  const modify = goal(page).getByRole('button', { name: 'Изменить сумму цели' })
  await openAfterTargetChange(page, modify)
  await expect(guideline(page, 'С сегодняшнего дня')).toContainText(/30\s*000\s*₽ в месяц/)
  await expect(projection(page, 6)).toHaveCount(0)
  await close(page)
  const previous = await user.plan(id)
  expect(previous).toMatchObject({ sequence: second, target_kopecks: '9000000', monthly_kopecks: null, projections: [] })
  await modify.click()
  await input.fill('100')
  await input.press('Enter')
  await expect(goal(page).getByText(/^Осталось накопить/)).toContainText(rublesPattern(100))
  await openAfterTargetChange(page, modify)
  await expect(guideline(page, 'С сегодняшнего дня')).toContainText(/33,34\s*₽ в месяц/)
  await expect(guideline(page, 'С даты создания')).toContainText(/33,34\s*₽ в месяц/)
  const changed = await user.plan(id)
  expect(changed).toMatchObject({ version: previous.version, sequence: second, target_kopecks: '10000' })
  expect(changed.target_sequence).not.toEqual(previous.target_sequence)
  await close(page)

  await modify.click()
  await goal(page).getByRole('button', { name: 'Убрать ориентир' }).click()
  await openAfterTargetChange(page, goal(page).getByRole('button', { name: 'Задать сумму цели', exact: true }))
  await expect(date(page)).toHaveValue(user.deadline)
  await expect(guideline(page, 'С сегодняшнего дня')).toHaveCount(0)
  await expect(guideline(page, 'С даты создания')).toHaveCount(0)
  await date(page).clear()
  const cleared = await submit(page, id, second, null, null)
  await expect(dialog(page)).toContainText('Для расчёта укажите сумму цели и срок')
  await page.reload()
  await open(page)
  await expect(date(page)).toHaveValue('')
  await expect(monthly(page)).toHaveValue('')
  expect(await user.plan(id)).toMatchObject({
    sequence: cleared, monthly_kopecks: null, deadline: null, from_today: null, from_creation: null, projections: [],
  })
  expect(await user.plan(other)).toMatchObject({ sequence: '1', monthly_kopecks: '800000', deadline: null })
})

test('архив скрывает план, после восстановления доступны прежние настройки и исходная дата', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  await user.target(id, 9000000)
  await loginUI(page, user.login)
  await open(page)
  await monthly(page).fill('50000')
  await date(page).fill(user.deadline)
  const sequence = await submit(page, id, '0', 5000000, user.deadline)
  await projections(page, [300000, 600000, 1200000])
  await close(page)
  const original = await user.plan(id)
  await goal(page).getByRole('button', { name: 'Архивировать' }).click()
  const archive = page.getByRole('dialog', { name: 'Архивировать цель' })
  await archive.getByRole('button', { name: 'Архивировать', exact: true }).click()
  await expect(goal(page)).toHaveCount(0)
  await user.checkArchive(id, sequence)
  await panel(page).getByRole('button', { name: /Архив целей/ }).click()
  await expect(panel(page).getByRole('button', { name: /^План накоплений/ })).toHaveCount(0)
  await panel(page).getByRole('button', { name: 'Восстановить цель' }).click()
  const restore = page.getByRole('dialog', { name: 'Восстановить цель' })
  await restore.getByRole('button', { name: 'Восстановить цель', exact: true }).click()
  await open(page)
  await expect(monthly(page)).toHaveValue('50000')
  await expect(date(page)).toHaveValue(user.deadline)
  await expect(guideline(page, 'С даты создания')).toContainText(/30\s*000\s*₽ в месяц/)
  expect(await user.plan(id)).toMatchObject({
    sequence, created_date: original.created_date, from_creation: original.from_creation, from_today: original.from_today,
  })
})

test('потеря ответа — повтор первой команды не перезаписывает более свежую правку другого устройства', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  const before = await user.snapshot()
  await loginUI(page, user.login)
  await open(page)
  const commands: unknown[] = []
  const receipts: unknown[] = []
  await page.route(endpoint, async route => {
    if (route.request().method() !== 'POST') return route.continue()
    commands.push(route.request().postDataJSON())
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    receipts.push(await response.json())
    if (commands.length === 1) return route.abort('failed')
    await route.fulfill({ response })
  })
  await monthly(page).fill('50000')
  await date(page).fill(user.deadline)
  await save(page).click()
  await expect(dialog(page).getByRole('alert')).toContainText('Результат неизвестен')
  await expect(monthly(page)).toBeDisabled()
  await expect(monthly(page)).toHaveValue('50000')
  const saved = await user.plan(id)
  expect(saved).toMatchObject({ sequence: '1', monthly_kopecks: '5000000', deadline: user.deadline })
  await user.post('savings/plan', { goal_id: id, expected_sequence: saved.sequence, monthly_kopecks: 6000000, deadline: null })
  await dialog(page).getByRole('button', { name: 'Повторить команду', exact: true }).click()
  await expect(dialog(page)).toContainText('Показана более новая версия плана')
  await expect(monthly(page)).toHaveValue('60000')
  await expect(date(page)).toHaveValue('')
  await projections(page, [360000, 720000, 1440000])
  expect(commands).toHaveLength(2)
  expect(commands[0]).toMatchObject({ goal_id: id, expected_sequence: '0', monthly_kopecks: 5000000, deadline: user.deadline })
  expect(commands[1]).toEqual(commands[0])
  expect(receipts[1]).toEqual(receipts[0])
  expect(await user.plan(id)).toMatchObject({ sequence: '2', monthly_kopecks: '6000000', deadline: null })
  expect(await user.snapshot()).toEqual(before)
})

test('клавиатура — после сохранения фокус внутри плана, Escape возвращает к выбранной цели', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  await loginUI(page, user.login)
  await open(page)
  await monthly(page).fill('50000')
  await date(page).fill(user.deadline)
  await submit(page, id, '0', 5000000, user.deadline)
  await projections(page, [300000, 600000, 1200000])
  const focusInside = () => dialog(page).evaluate(node => node.contains(document.activeElement))
  await expect.poll(focusInside, { message: 'После сохранения фокус остаётся в диалоге' }).toBe(true)
  await page.keyboard.press('Escape')
  await expect(dialog(page)).toBeHidden()
  await expect(launch(page)).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(monthly(page)).toHaveValue('50000')
  await dialog(page).getByRole('button', { name: 'Закрыть', exact: true }).focus()
  await page.keyboard.press('Shift+Tab')
  expect(await focusInside()).toBe(true)
  await page.keyboard.press('Tab')
  await expect(dialog(page).getByRole('button', { name: 'Закрыть', exact: true })).toBeFocused()
})

test('минус, разовый взнос, срок сегодня и достижение учитывают фактический остаток', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  const to = await user.create('Ремонт')
  await user.target(id, 1000000)
  await user.change('move', { from_goal_id: id, to_goal_id: to, amount: 7000000 })
  await loginUI(page, user.login)
  await open(page)
  const tomorrow = shiftDate(user.today, 1)
  await monthly(page).fill('10000')
  await date(page).fill(tomorrow)
  const sequence = await submit(page, id, '0', 1000000, tomorrow)
  await projections(page, [-10000, 50000, 170000])
  const current = guideline(page, 'С сегодняшнего дня')
  await expect(current).toContainText(/На старте [-−]70\s*000\s*₽/)
  await expect(current).toContainText(/Одной суммой к сроку · 80\s*000\s*₽/)
  await expect(current).not.toContainText('в месяц')
  expect((await user.plan(id)).from_today).toMatchObject({
    status: 'lump_sum', contributions: 0, remaining_kopecks: '8000000', monthly_kopecks: null,
  })
  await date(page).fill(user.today)
  const updated = await submit(page, id, sequence, 1000000, user.today)
  await expect(current).toContainText(/Нужно сегодня · 80\s*000\s*₽/)
  await expect(guideline(page, 'С даты создания')).toContainText(/В день создания · 10\s*000\s*₽/)
  expect((await user.plan(id)).from_today).toMatchObject({ status: 'due_today', contributions: 0, monthly_kopecks: null })
  await close(page)
  await user.change('allocate', { lines: [{ goal_id: id, amount: 8000000 }] })
  await page.reload()
  await open(page)
  await projections(page, [70000, 130000, 250000])
  await expect(current).toContainText(/Цель достигнута · осталось 0\s*₽/)
  expect(await user.plan(id)).toMatchObject({
    sequence: updated, from_today: { status: 'reached', remaining_kopecks: '0', monthly_kopecks: '0' },
    from_creation: { status: 'due_today', remaining_kopecks: '1000000' },
  })
})

test('недопустимый ввод не сохраняется, длинная оценка видна целиком до копейки', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  await loginUI(page, user.login)
  await open(page)
  for (const invalid of ['0', '0,001', '90071992547409,92']) {
    await monthly(page).fill(invalid)
    await expect(monthly(page)).toHaveAttribute('aria-invalid', 'true')
    await expect(save(page)).toBeDisabled()
  }
  await monthly(page).fill('90071992547409,91')
  await date(page).fill(shiftDate(user.today, -1))
  await expect(date(page)).toHaveAttribute('aria-invalid', 'true')
  await expect(save(page)).toBeDisabled()
  expect(await user.plan(id)).toMatchObject({ sequence: '0', monthly_kopecks: null, deadline: null })
  await date(page).clear()
  await submit(page, id, '0', Number.MAX_SAFE_INTEGER, null)
  const last = projection(page, 24)
  await expect(last).toHaveText(/^2\s*161\s*727\s*821\s*137\s*837,84\s*₽$/)
  expect(await last.evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true)
  await fits(page)
  expect((await user.plan(id)).projections[2]).toEqual({ months: 24, amount_kopecks: '216172782113783784' })
})

for (const lost of [false, true]) {
  test('Tab после ' + (lost ? 'повтора команды' : 'сохранения через Enter') + ' не активирует игровой режим под планом', async ({ page, request }) => {
    const user = await profile(request)
    const id = await user.create('Отпуск')
    await user.target(id, 25000000)
    await user.post('savings/plan', { goal_id: id, expected_sequence: '0', monthly_kopecks: 1000000, deadline: user.deadline })
    await loginUI(page, user.login)
    const game = page.getByRole('button', { name: 'Игровой режим', exact: true })
    await expect(game).toHaveAttribute('aria-expanded', 'false')
    await open(page)
    await expect(monthly(page)).toHaveValue('10000')

    async function saveWithEnter(amount: string) {
      if (lost) {
        await page.route(endpoint, async route => {
          expect(route.request().method()).toBe('POST')
          const response = await route.fetch()
          expect(response.status()).toBe(200)
          await route.abort('failed')
        }, { times: 1 })
      }
      await monthly(page).fill(amount)
      await page.keyboard.press('Enter')
      if (lost) {
        await expect(dialog(page).getByRole('alert')).toContainText('Результат неизвестен')
        await dialog(page).getByRole('button', { name: 'Повторить команду', exact: true }).press('Enter')
      }
    }

    await saveWithEnter('50000')
    const result = dialog(page).getByRole('status').filter({ hasText: 'План сохранён.' })
    const dismiss = dialog(page).getByRole('button', { name: 'Закрыть', exact: true })
    await expect(result).toBeFocused()
    await page.keyboard.press('Tab')
    const onDismiss = await dismiss.evaluate(button => button === document.activeElement)
    await page.keyboard.press('Enter')
    await expect(game).toHaveAttribute('aria-expanded', 'false')
    expect(onDismiss).toBe(true)
    await expect(dialog(page)).toBeHidden()
    await expect(launch(page)).toBeFocused()
    expect(await user.plan(id)).toMatchObject({ sequence: '2', monthly_kopecks: '5000000' })

    await page.keyboard.press('Enter')
    await expect(monthly(page)).toHaveValue('50000')
    await saveWithEnter('60000')
    await expect(result).toBeFocused()
    await page.keyboard.press('Tab')
    await expect(dismiss).toBeFocused()
    await page.keyboard.press('Shift+Tab')
    await expect(result).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(dialog(page)).toBeHidden()
    await expect(launch(page)).toBeFocused()
    expect(await user.plan(id)).toMatchObject({ sequence: '3', monthly_kopecks: '6000000' })
    await expect(game).toHaveAttribute('aria-expanded', 'false')
  })
}

test('после сбоя чтения клавиатура остаётся в плане и во время обновления, и после ответа', async ({ page, request }) => {
  const user = await profile(request)
  const id = await user.create('Отпуск')
  await user.target(id, 25000000)
  await user.post('savings/plan', { goal_id: id, expected_sequence: '0', monthly_kopecks: 5000000, deadline: user.deadline })
  await loginUI(page, user.login)
  let release!: () => void
  const hold = new Promise<void>(resolve => { release = resolve })
  let reads = 0
  await page.route(endpoint + '?goal_id=' + id, async route => {
    expect(route.request().method()).toBe('GET')
    const attempt = ++reads
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    if (attempt === 1) return route.abort('failed')
    await hold
    await route.fulfill({ response })
  })
  const inside = () => dialog(page).evaluate(node => node.contains(document.activeElement))
  try {
    await launch(page).press('Enter')
    const refresh = dialog(page).getByRole('button', { name: 'Обновить данные', exact: true })
    await expect(refresh).toBeVisible()
    await expect(projection(page, 6)).toHaveCount(0)
    await refresh.press('Enter')
    await expect(dialog(page).getByRole('status')).toContainText('Обновляем план')
    await expect(refresh).toHaveCount(0)
    await expect(dialog(page)).toBeFocused()
  } finally {
    release()
  }
  await projections(page, [300000, 600000, 1200000])
  await expect(monthly(page)).toBeFocused()
  await page.keyboard.press('Tab')
  expect(await inside()).toBe(true)
  await page.keyboard.press('Shift+Tab')
  expect(await inside()).toBe(true)
  await page.keyboard.press('Escape')
  await expect(dialog(page)).toBeHidden()
  await expect(launch(page)).toBeFocused()
  expect(reads).toBe(2)
})

for (const draft of [false, true]) {
  test('московская полночь при задержке чтения — ' + (draft ? 'черновик остаётся в диалоге' : 'вчерашняя сумма «Нужно сегодня» скрыта'), async ({ page, request }) => {
    const user = await profile(request)
    const id = await user.create('Отпуск')
    await user.target(id, 25000000)
    await user.post('savings/plan', { goal_id: id, expected_sequence: '0', monthly_kopecks: 5000000, deadline: user.today })
    // Only the browser crosses midnight. The server keeps its own clock and real data.
    await page.clock.install({ time: user.today + 'T23:59:00+03:00' })
    await loginUI(page, user.login)
    await open(page)
    await expect(guideline(page, 'С сегодняшнего дня')).toContainText(/Нужно сегодня · 250\s*000\s*₽/)
    if (draft) {
      await monthly(page).fill('12345,67')
      await expect(save(page)).toBeEnabled()
    } else {
      await monthly(page).focus()
      await expect(monthly(page)).toBeFocused()
      await expect(save(page)).toBeDisabled()
    }
    let release!: () => void
    const hold = new Promise<void>(resolve => { release = resolve })
    const state = '/api/v1/savings/state'
    await page.route(/\/api\/v1\/savings\/(state|plan)(\?|$)/, async route => {
      await hold
      await route.continue()
    })
    try {
      const refresh = page.waitForRequest(state)
      await page.clock.fastForward(61_000)
      await refresh
      await expect(dialog(page)).toBeVisible()
      await expect(dialog(page).getByRole('status')).toContainText('Обновляем план')
      await expect(dialog(page)).not.toContainText('Нужно сегодня')
      await expect(guideline(page, 'С сегодняшнего дня')).toHaveCount(0)
      if (draft) {
        await expect(monthly(page)).toHaveValue('12345,67')
        await expect(date(page)).toHaveValue(user.today)
        await expect(save(page)).toBeDisabled()
      } else {
        await expect(monthly(page)).toHaveCount(0)
        const focus = await dialog(page).evaluate(node =>
          node.contains(document.activeElement) ? 'dialog' : document.activeElement?.tagName)
        expect.soft(focus, 'Фокус остался в плане при смене дня').toBe('dialog')
        await page.keyboard.press('Escape')
        await expect(dialog(page)).toBeHidden()
        await expect(launch(page)).toBeFocused()
      }
    } finally {
      release()
    }
    expect(await user.plan(id)).toMatchObject({ sequence: '1', monthly_kopecks: '5000000', deadline: user.today })
  })
}
