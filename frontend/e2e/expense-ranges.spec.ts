import { randomUUID } from 'node:crypto'
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, calendar, dayCell, dayDetail, loginUI, monthOffset, moscowToday, seedProfile } from './helpers'
import { dayMetric, rublesPattern, selectDay, shiftDate } from './dv8-helpers'

const money = (amount: number) => ({ amount, currency: 'RUB' })
const rowFor = (page: Page, title: string) => dayDetail(page).getByRole('article').filter({ hasText: title })
const actualPrice = (row: Locator) => row.getByRole('textbox', { name: /^Фактическая сумма, ₽/ })
const confirm = (row: Locator) => row.getByRole('button', { name: 'Подтвердить факт', exact: true })
const rangePrice = /1\s*300–1\s*800\s*₽/
const balance = (page: Page) => page.getByRole('button', { name: /Текущий баланс/ })
const life = (page: Page) => page.getByRole('article').filter({ hasText: 'Деньги на жизнь' })

function displayedDate(date: string) {
  return new Date(date + 'T12:00:00Z').toLocaleDateString('ru-RU', {
    timeZone: 'Europe/Moscow', day: 'numeric', month: 'long', year: 'numeric',
  }).replace(/\s*г\.$/, '')
}

async function profile(request: APIRequestContext) {
  const today = moscowToday()
  const { login, headers } = await seedProfile(request, 10000)
  async function get(path: string) {
    const response = await request.get('/api/v1/' + path, { headers })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  async function send(path: string, body: Record<string, unknown>) {
    const response = await request.post('/api/v1/' + path, { headers, data: { command_id: randomUUID(), ...body } })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  const state = () => get('savings/state')
  async function savings(action: string, body: Record<string, unknown>) {
    return send('savings/' + action, { ...body, expected_version: (await state()).version })
  }
  async function seed(comment: string, date: string, date_to: string) {
    const { operation_id } = await send('operations/create', {
      funding_aware: true, plan: {
        date, date_to, amount: money(180000), amount_min: money(130000),
        kind: 'EXPENSE', necessity: 'REQUIRED', goal_id: null, category_id: null, comment,
      },
    })
    return operation_id as string
  }

  // Each projection must preserve the placement of every event, including empty days.
  async function read(from: string, to: string) {
    const path = 'calendar?from=' + from + '&to=' + to
    const normal = await get(path)
    const simple = await get(path + '&view=operations')
    expect(simple.summary).toBeNull()
    expect(simple.version).toBe(normal.version)
    expect(simple.ongoing_ranges ?? []).toEqual(normal.ongoing_ranges ?? [])
    expect(simple.days).toEqual(normal.days.map(({ date, day_cost, events }: {
      date: string; day_cost: unknown; events: unknown[]
    }) => ({ date, day_cost, events })))
    const events = normal.days.flatMap((day: { date: string; events: object[] }) =>
      day.events.map(event => ({ ...event, displayed_on: day.date })))
    return { events, ongoing: normal.ongoing_ranges ?? [], summary: normal.summary }
  }
  return { login, today, state, savings, seed, read, get }
}

function fields(modal: Locator) {
  return {
    variable: modal.getByRole('checkbox', { name: 'Диапазон суммы', exact: true }),
    period: modal.getByRole('checkbox', { name: 'Период', exact: true }),
    minimum: modal.getByRole('textbox', { name: /^Сумма от, ₽/ }),
    maximum: modal.getByRole('textbox', { name: /^Сумма до, ₽/ }),
    start: modal.getByLabel(/^Начало периода/),
    end: modal.getByLabel(/^Конец периода/),
    submit: modal.getByRole('button', { name: 'Сохранить', exact: true }),
  }
}

async function create(page: Page, date: string, title: string) {
  await selectDay(page, date)
  await dayDetail(page).getByRole('button', { name: 'Добавить', exact: true }).click()
  const modal = page.getByRole('dialog', { name: 'Новая операция', exact: true })
  await modal.getByLabel('Комментарий', { exact: true }).fill(title)
  return modal
}

async function edit(page: Page, row: Locator) {
  await row.getByRole('button', { name: /^Изменить операцию / }).press('Enter')
  const modal = page.getByRole('dialog', { name: 'Изменить операцию', exact: true })
  await expect(modal).toBeVisible()
  return modal
}

async function save(page: Page, modal: Locator, action: 'create' | 'edit') {
  const response = page.waitForResponse('**/api/v1/operations/' + action)
  await fields(modal).submit.click()
  const saved = await response
  expect(saved.status()).toBe(200)
  await expect(modal).toBeHidden()
  const body = saved.request().postDataJSON()
  if (action === 'edit') expect(body.range_aware).toBe(true)
  expect(body).not.toHaveProperty('fact')
  return { plan: body.plan, id: (await saved.json()).operation_id as string }
}

async function visiblePlan(row: Locator, start: string, end: string) {
  await expect(row).toHaveCount(1)
  await expect(row).toContainText('План · Обязательный расход')
  await expect(row).toContainText(displayedDate(start) + ' – ' + displayedDate(end))
  await expect(row).toContainText(rangePrice)
  await expect(row).not.toContainText('Просрочено')
}

test('расход через границу месяца виден до конца периода, после правки и повтора оплаты остаётся одна операция', async ({ page, request }) => {
  const owner = await profile(request)
  const { today } = owner
  const first = monthOffset(today, 0)
  const start = shiftDate(first, -1)
  const tomorrow = shiftDate(today, 1)
  await loginUI(page, owner.login)
  const modal = await create(page, start, 'Warcraft')
  const form = fields(modal)
  await form.variable.focus()
  await page.keyboard.press('Space')
  await page.keyboard.press('Tab')
  await expect(form.period).toBeFocused()
  await page.keyboard.press('Space')
  await page.keyboard.press('Tab')
  await expect(form.minimum).toBeFocused()
  await form.minimum.fill('1200,01')
  await page.keyboard.press('Tab')
  await expect(form.maximum).toBeFocused()
  await form.maximum.fill('1700')
  await expect(form.start).toHaveValue(start)
  await form.end.fill(today)
  await expect(modal).toContainText(/один раз учтём 1\s*700\s*₽/)
  await assertNoHorizontalOverflow(page)
  const { plan, id } = await save(page, modal, 'create')
  expect(plan).toMatchObject({ date: start, date_to: today, amount: money(170000), amount_min: money(120001) })
  const row = rowFor(page, 'Warcraft')
  await expect(row).toContainText(/1\s*200,01–1\s*700\s*₽/)
  await selectDay(page, today)
  await expect(row).toHaveCount(1)
  await expect(row).not.toContainText('Просрочено')
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(8300))
  const editor = await edit(page, row)
  const update = fields(editor)
  await expect(update.start).toHaveValue(start)
  await expect(update.end).toHaveValue(today)
  await expect(update.minimum).toHaveValue('1200,01')
  await expect(update.maximum).toHaveValue('1700')
  await update.minimum.fill('1300')
  await update.maximum.fill('1800')
  await update.end.fill(tomorrow)
  expect(await save(page, editor, 'edit')).toMatchObject({
    id, plan: { date: start, date_to: tomorrow, amount: money(180000), amount_min: money(130000) },
  })
  const bounds = { operation_id: id, scheduled_date: start, date_to: tomorrow, amount_min: money(130000) }
  const planned = { ...bounds, amount: money(180000), status: 'PLANNED' }
  await page.reload()
  await expect(balance(page)).toContainText(rublesPattern(10000))
  await expect(life(page)).toContainText(rublesPattern(8200))
  await expect(page.getByRole('article').filter({ hasText: 'Обязательные расходы' })).toContainText(rublesPattern(1800))
  expect(await owner.read(first, tomorrow)).toMatchObject({ ongoing: [planned], events: [] })
  expect(await owner.read(start, tomorrow)).toMatchObject({ ongoing: [], events: [{ ...planned, displayed_on: start }] })
  await selectDay(page, shiftDate(tomorrow, 1))
  await expect(row).toHaveCount(0)
  await selectDay(page, tomorrow)
  await visiblePlan(row, start, tomorrow)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(8200))
  await selectDay(page, today)
  await visiblePlan(row, start, tomorrow)
  await row.getByRole('button', { name: /^Подтвердить исполнение/ }).press('Enter')
  const price = actualPrice(row)
  await expect(price).toBeFocused()
  await expect(price).toHaveValue('')
  await expect(confirm(row)).toBeDisabled()
  await price.fill('0')
  await expect(confirm(row)).toBeDisabled()
  await price.fill('1500')
  await expect(row).not.toContainText('Сумма вне диапазона')
  await expect(row.getByLabel(/^Фактические дата и время/)).toHaveValue('')
  const commands: unknown[] = []
  const receipts: unknown[] = []
  await page.route('**/api/v1/operations/confirm', async route => {
    commands.push(route.request().postDataJSON())
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    receipts.push(await response.json())
    if (commands.length === 1) return route.abort('failed')
    await route.fulfill({ response })
  })
  await confirm(row).click()
  await expect(row.getByRole('alert')).toContainText('Результат неизвестен')
  await row.getByRole('button', { name: 'Повторить подтверждение' }).click()
  await expect(row).toContainText('Факт · Обязательный расход')
  expect(commands).toHaveLength(2)
  expect(commands[0]).toMatchObject({ operation_id: id, fact: { amount: money(150000) } })
  expect(commands[1]).toEqual(commands[0])
  expect(receipts[1]).toEqual(receipts[0])
  await page.reload()
  await expect(balance(page)).toContainText(rublesPattern(8500))
  await expect(life(page)).toContainText(rublesPattern(8500))
  await selectDay(page, today)
  await expect(row).toHaveCount(1)
  await expect(row).toContainText(rublesPattern(-1500))
  await expect(row.getByText(/^По плану/)).toContainText(rangePrice)
  expect(await owner.read(start, tomorrow)).toMatchObject({
    ongoing: [], events: [{ ...bounds, displayed_on: today, status: 'CONFIRMED', amount: money(150000), planned_amount: money(180000) }],
  })
  expect((await owner.read(first, tomorrow)).ongoing).toEqual([])
  await row.getByRole('button', { name: /^Снять подтверждение/ }).click()
  await visiblePlan(row, start, tomorrow)
  await expect(balance(page)).toContainText(rublesPattern(10000))
  await expect(life(page)).toContainText(rublesPattern(8200))
  expect(await owner.read(first, tomorrow)).toMatchObject({ events: [], ongoing: [planned] })
})

test('платёж из цели выше максимума заменяет прогноз фактом, снятие возвращает обе границы и деньги', async ({ page, request }) => {
  const owner = await profile(request)
  const { today } = owner
  const end = shiftDate(today, 2)
  const { created_goal_id: goal } = await owner.savings('create', { name: 'Отдых' })
  await owner.savings('allocate', { lines: [{ goal_id: goal, amount: 300000 }] })
  await loginUI(page, owner.login)
  const modal = await create(page, today, 'Экскурсия')
  const form = fields(modal)
  await form.period.check()
  await form.end.fill(end)
  await form.variable.check()
  await form.minimum.fill('1300')
  await form.maximum.fill('1800')
  const preview = page.waitForResponse('**/api/v1/savings/preview')
  await modal.getByRole('combobox', { name: 'Источник', exact: true }).selectOption(goal)
  const response = await preview
  expect(response.status()).toBe(200)
  const draft = response.request().postDataJSON()
  expect(draft).toMatchObject({ goal_id: goal, scheduled_date: today, amount: 180000 })
  expect(draft).not.toHaveProperty('amount_min')
  expect(draft).not.toHaveProperty('date_to')
  await expect(modal.getByText(/^План ·/)).toContainText(rangePrice)
  await expect(modal.getByText(/^План ·/)).toContainText(displayedDate(end))
  await expect(modal.getByText(/^Прогноз на/)).toContainText(rublesPattern(1200))
  expect((await owner.state()).plans).toEqual([])
  const { id } = await save(page, modal, 'create')
  const row = rowFor(page, 'Экскурсия')
  await visiblePlan(row, today, end)
  await expect(row).toContainText('Из цели «Отдых»')
  const planned = {
    free: money(700000), in_goals: money(300000), total: money(1000000),
    goals: [{ id: goal, balance: money(300000), forecast: money(120000) }],
    plans: [{ operation_id: id, goal_id: goal, scheduled_date: today, date_to: end, amount_min: money(130000), amount: money(180000) }],
  }
  expect(await owner.state()).toMatchObject(planned)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(7000))
  await row.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await expect(row.getByRole('combobox', { name: 'Откуда оплатить' })).toHaveValue(goal)
  await expect(row.getByLabel(/Повседневная трата/)).toHaveCount(0)
  await actualPrice(row).fill('1950')
  await expect(row).toContainText(/Сумма вне диапазона.*Учтём фактическую цену/)
  await expect(row.getByText(/^В цели «Отдых»/)).toContainText(/3\s*000\s*₽ → 1\s*050\s*₽/)
  await expect(row).toContainText('Бюджет дня и свободные деньги не изменятся')
  await assertNoHorizontalOverflow(page)
  const paid = page.waitForResponse('**/api/v1/operations/confirm')
  await confirm(row).click()
  const payment = await paid
  expect(payment.status()).toBe(200)
  expect(payment.request().postDataJSON()).toMatchObject({
    operation_id: id, fact: { amount: money(195000), goal_id: goal, counts_toward_day_budget: false },
  })
  await expect(row).toContainText('Факт · Обязательный расход')
  await page.reload()
  await expect(balance(page)).toContainText(rublesPattern(7000))
  const card = page.getByRole('article', { name: 'Отдых', exact: true })
  await expect(card.getByText(/^Прогноз на/)).toContainText(rublesPattern(1050))
  expect(await owner.state()).toMatchObject({
    free: money(700000), in_goals: money(105000), total: money(805000), plans: [],
    goals: [{ id: goal, balance: money(105000), forecast: money(105000) }],
  })
  const bounds = { operation_id: id, planned_goal_id: goal, date_to: end, amount_min: money(130000) }
  expect((await owner.read(today, end)).events).toMatchObject([{
    ...bounds, status: 'CONFIRMED', displayed_on: today, amount: money(195000), planned_amount: money(180000), funded_goal_id: goal,
  }])
  await selectDay(page, end)
  await expect(row).toHaveCount(0)
  await selectDay(page, today)
  await expect(row).toContainText(rublesPattern(-1950))
  await expect(row.getByText(/^По плану/)).toContainText(rangePrice)
  await row.getByRole('button', { name: /^Снять подтверждение/ }).click()
  const review = page.getByRole('dialog', { name: 'Снять подтверждение?', exact: true })
  await expect(review.getByText(/^Вернётся план/)).toContainText(rangePrice)
  await expect(review.getByText(/^Вернётся план/)).toContainText('из цели «Отдых»')
  await review.getByRole('button', { name: /^Снять подтверждение/ }).click()
  await visiblePlan(row, today, end)
  await expect(card.getByText(/^Прогноз на/)).toContainText(rublesPattern(1200))
  expect(await owner.state()).toMatchObject(planned)
  expect((await owner.read(today, end)).events).toMatchObject([{ ...bounds, status: 'PLANNED', amount: money(180000) }])
  await selectDay(page, end)
  await visiblePlan(row, today, end)
})

test('проверка порядка границ, независимый выбор и явное снятие диапазона цены', async ({ page, request }) => {
  const owner = await profile(request)
  const { today } = owner
  const end = shiftDate(today, 1)
  await loginUI(page, owner.login)
  const modal = await create(page, today, 'Ремонт')
  const form = fields(modal)
  await modal.getByRole('combobox', { name: 'Состояние' }).selectOption('CONFIRMED')
  await expect(form.period).toHaveCount(0)
  await expect(form.variable).toHaveCount(0)
  await modal.getByRole('combobox', { name: 'Состояние' }).selectOption('PLANNED')
  await form.period.check()
  await form.variable.check()
  await form.minimum.fill('1800,01')
  await form.maximum.fill('1800')
  await form.end.fill(today)
  await form.submit.click()
  await expect(modal).toContainText('Минимум должен быть меньше максимума')
  await expect(modal).toContainText('Конец периода должен быть позже начала')
  await expect(form.minimum).toHaveAttribute('aria-invalid', 'true')
  await expect(form.maximum).toHaveValue('1800')
  await expect(form.start).toHaveValue(today)
  await assertNoHorizontalOverflow(page)
  expect((await owner.read(today, end)).events).toEqual([])
  await form.minimum.fill('1799,99')
  await form.period.uncheck()
  const { id, plan } = await save(page, modal, 'create')
  expect(plan).toMatchObject({ date: today, amount: money(180000), amount_min: money(179999) })
  expect(plan).not.toHaveProperty('date_to')
  const row = rowFor(page, 'Ремонт')
  await expect(row).toContainText(/1\s*799,99–1\s*800\s*₽/)
  const editor = await edit(page, row)
  const updated = fields(editor)
  await expect(updated.minimum).toHaveValue('1799,99')
  await expect(updated.period).not.toBeChecked()
  await updated.variable.uncheck()
  await updated.period.check()
  await updated.end.fill(end)
  await expect(editor.getByLabel('Сумма, ₽', { exact: true })).toHaveValue('1800')
  const changed = await save(page, editor, 'edit')
  expect(changed.id).toBe(id)
  expect(changed.plan).toMatchObject({ date: today, date_to: end, amount: money(180000) })
  expect(changed.plan).not.toHaveProperty('amount_min')
  await selectDay(page, end)
  await expect(row).toContainText(rublesPattern(-1800))
  await row.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await expect(actualPrice(row)).toHaveCount(0)
  const paid = page.waitForResponse('**/api/v1/operations/confirm')
  await confirm(row).click()
  const response = await paid
  expect(response.status()).toBe(200)
  expect(response.request().postDataJSON().fact).not.toHaveProperty('amount')
  await expect(balance(page)).toContainText(rublesPattern(8200))
  const { events } = await owner.read(today, end)
  expect(events).toMatchObject([{ operation_id: id, status: 'CONFIRMED', displayed_on: today, date_to: end, amount: money(180000) }])
  expect(events[0]).not.toHaveProperty('amount_min')
  expect(events[0]).not.toHaveProperty('planned_amount')
})

test('пересекающиеся периоды не дублируют расходы, отмена и восстановление сохраняют границы', async ({ page, request }) => {
  const owner = await profile(request)
  const { today } = owner
  const first = monthOffset(today, 0)
  // Start before the leading week FullCalendar can fetch with this month.
  const earlier = shiftDate(first, -8)
  const tomorrow = shiftDate(today, 1)
  const a = await owner.seed('Пошлина', earlier, today)
  const b = await owner.seed('Сбор', first, tomorrow)
  const earlierPlan = { operation_id: a, scheduled_date: earlier, date_to: today, amount_min: money(130000), amount: money(180000) }
  expect(await owner.read(first, tomorrow)).toMatchObject({
    ongoing: [earlierPlan], events: [{ operation_id: b, displayed_on: first, date_to: tomorrow }],
  })
  await loginUI(page, owner.login)
  await expect(life(page)).toContainText(rublesPattern(6400))
  await expect(dayCell(page, today)).toHaveAccessibleDescription(/^Продолжается период расхода\. Баланс на конец дня 6\s400\s₽$/)
  await selectDay(page, today)
  const one = rowFor(page, 'Пошлина')
  const two = rowFor(page, 'Сбор')
  await visiblePlan(one, earlier, today)
  await visiblePlan(two, first, tomorrow)
  await expect(dayMetric(page, 'Баланс вечером')).toContainText(rublesPattern(6400))
  await selectDay(page, tomorrow)
  await visiblePlan(two, first, tomorrow)
  await expect(one).toHaveCount(0)
  await selectDay(page, today)
  await one.getByRole('button', { name: /^Отменить план/ }).click()
  await expect(life(page)).toContainText(rublesPattern(8200))
  expect((await owner.read(first, tomorrow)).ongoing).toEqual([])
  await expect(dayDetail(page).getByRole('heading', { name: displayedDate(earlier), exact: true })).toBeVisible()
  await expect(one).toContainText('Отменено · Обязательный расход')
  await expect(one).toContainText(rangePrice)
  await expect(one).toContainText(displayedDate(today))
  expect((await owner.read(earlier, earlier)).events).toMatchObject([{ ...earlierPlan, status: 'CANCELLED' }])
  await one.getByRole('button', { name: /^Восстановить план/ }).click()
  await visiblePlan(one, earlier, today)
  await selectDay(page, today)
  await visiblePlan(one, earlier, today)
  await visiblePlan(two, first, tomorrow)
  await expect(life(page)).toContainText(rublesPattern(6400))
  expect((await owner.read(first, tomorrow)).ongoing).toMatchObject([{ ...earlierPlan, status: 'PLANNED' }])
})

test('календарь без итогов показывает продолжающийся период в следующем месяце и разрешает его исправить', async ({ page, request }) => {
  const owner = await profile(request)
  const farMonth = monthOffset(owner.today, 132)
  const start = shiftDate(farMonth, -8)
  const end = shiftDate(farMonth, 2)
  await loginUI(page, owner.login)
  const modal = await create(page, owner.today, 'Дальний план')
  const form = fields(modal)
  await form.period.check()
  await form.start.fill(start)
  await form.end.fill(end)
  await form.variable.check()
  await form.minimum.fill('1300')
  await form.maximum.fill('1800')
  const { id } = await save(page, modal, 'create')
  const row = rowFor(page, 'Дальний план')
  await visiblePlan(row, start, end)
  await expect(dayDetail(page)).toContainText(/Итоги месяца недоступны.*3660/)
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  await calendar(page).locator('.fc-next-button').click()
  await expect(dayCell(page, end)).toHaveAccessibleDescription('Продолжается период расхода')
  await dayCell(page, end).press('Enter')
  await visiblePlan(row, start, end)
  await expect(dayMetric(page, 'Баланс вечером')).toHaveText(/^Баланс вечером\s*—$/)
  await expect(row.getByRole('button', { name: /^Подтвердить исполнение/ })).toHaveCount(0)
  const editor = await edit(page, row)
  await expect(fields(editor).start).toHaveValue(start)
  await expect(fields(editor).end).toHaveValue(end)
  await fields(editor).maximum.fill('1800,01')
  expect((await save(page, editor, 'edit')).id).toBe(id)
  await expect(row).toContainText(/1\s*300–1\s*800,01\s*₽/)
  const data = await owner.get('calendar?from=' + farMonth + '&to=' + end + '&view=operations')
  expect(data.summary).toBeNull()
  expect(data.ongoing_ranges).toMatchObject([{
    operation_id: id, scheduled_date: start, date_to: end, amount_min: money(130000), amount: money(180001),
  }])
  expect(data.days).toMatchObject([{ events: [] }, { events: [] }, { events: [] }])
  await assertNoHorizontalOverflow(page)
})

test('крайние цены включены в диапазон, подушка до оплаты считает максимум один раз', async ({ page, request }) => {
  const owner = await profile(request)
  const { today } = owner
  const start = shiftDate(today, -2)
  const end = shiftDate(today, 1)
  const id = await owner.seed('Страховка', start, end)
  await loginUI(page, owner.login)
  const title = 'На сколько хватит подушки?'
  await page.getByRole('button', { name: title, exact: true }).click()
  const modal = page.getByRole('dialog', { name: title, exact: true })
  await modal.getByRole('textbox', { name: /^Сумма подушки/ }).fill('1500')
  await modal.getByRole('textbox', { name: 'Срок, дней', exact: true }).fill('2')
  await modal.getByRole('button', { name: 'Рассчитать', exact: true }).click()
  const result = modal.getByRole('status')
  await expect(result).toContainText('0 полных дней')
  await expect(result).toContainText('Первая нехватка — ' + displayedDate(today))
  await expect(result).toContainText(/Не хватает 300\s*₽/)
  await expect(result.getByRole('listitem').filter({ hasText: 'Страховка' })).toHaveCount(1)
  await expect(result.getByText(/^На 2 дня нужно/)).toContainText(rublesPattern(1800))
  await page.keyboard.press('Escape')
  await expect(modal).toBeHidden()

  const row = rowFor(page, 'Страховка')
  for (const amount of [1300, 1800]) {
    await selectDay(page, today)
    await visiblePlan(row, start, end)
    await row.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
    const price = actualPrice(row)
    await price.fill('1299,99')
    await expect(row).toContainText('Сумма вне диапазона')
    await expect(confirm(row)).toBeEnabled()
    await price.fill(String(amount))
    await expect(row).not.toContainText('Сумма вне диапазона')
    const sent = page.waitForResponse('**/api/v1/operations/confirm')
    await confirm(row).click()
    const response = await sent
    expect(response.status()).toBe(200)
    expect(response.request().postDataJSON()).toMatchObject({ operation_id: id, fact: { amount: money(amount * 100) } })
    await expect(row).toContainText('Факт · Обязательный расход')
    await expect(row).toContainText(rublesPattern(-amount))
    await expect(balance(page)).toContainText(rublesPattern(10000 - amount))
    expect((await owner.read(start, end)).events).toMatchObject([{
      operation_id: id, displayed_on: today, amount: money(amount * 100), amount_min: money(130000), planned_amount: money(180000),
    }])
    await row.getByRole('button', { name: /^Снять подтверждение/ }).click()
    await visiblePlan(row, start, end)
    await expect(balance(page)).toContainText(rublesPattern(10000))
  }
})
