import { randomUUID } from 'node:crypto'
import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, dayCell, dayDetail, loginUI, moscowToday, seedProfile } from './helpers'
import { rublesPattern, shiftDate } from './dv8-helpers'

const calculator = 'На сколько хватит подушки?'
const calendar = '/api/v1/calculators/cushion/calendar'
const launch = (page: Page) => page.getByRole('button', { name: calculator, exact: true })
const game = (page: Page) => page.getByRole('region', { name: 'Игровой режим', exact: true })

async function fixture(request: APIRequestContext, balance = 60000) {
  const { login, headers } = await seedProfile(request, balance)
  const today = moscowToday()
  const tomorrow = shiftDate(today, 1)
  const settings = await request.put('/api/v1/settings', { headers, data: {
    base_day_cost: { amount: 100000, currency: 'RUB' }, horizon_policy: 'CUSTOM_DATE', horizon_custom_date: shiftDate(today, 14),
  } })
  expect(settings.ok()).toBe(true)
  async function get(path: string) {
    const response = await request.get('/api/v1/' + path, { headers })
    expect(response.status()).toBe(200)
    return response.json()
  }
  async function send(path: string, body: Record<string, unknown>) {
    const response = await request.post('/api/v1/' + path, { headers, data: { command_id: randomUUID(), ...body } })
    expect(response.status(), path).toBe(200)
    return response.json()
  }
  async function savings(action: string, data: Record<string, unknown>) {
    return send('savings/' + action, { expected_version: (await get('savings/state')).version, ...data })
  }
  async function create(name: string): Promise<string> {
    return (await savings('create', { name })).created_goal_id
  }
  async function plan(goal_id: string | null, amount: number, comment: string, date = tomorrow) {
    return send('operations/create', {
      funding_aware: true,
      plan: { goal_id, date, comment, kind: 'EXPENSE', necessity: 'REQUIRED', category_id: null, amount: { amount, currency: 'RUB' } },
    })
  }
  async function snapshot() {
    const { revision, free, in_goals, total, goals, plans } = await get('savings/state')
    const { version, days, summary } = await get(`calendar?from=${today}&to=${tomorrow}`)
    expect(version).toBe(revision)
    return { revision, free, in_goals, total, goals, plans, days, summary }
  }
  return { login, today, tomorrow, get, send, savings, create, plan, snapshot }
}

async function payFromGoal(page: Page, today: string, id: string, comment: string) {
  await dayCell(page, today).click()
  const row = dayDetail(page).getByRole('article').filter({ hasText: comment })
  await row.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await expect(row.getByRole('combobox', { name: 'Откуда оплатить' })).toHaveValue(id)
  await row.getByRole('button', { name: 'Подтвердить факт', exact: true }).click()
  await expect(row).toContainText('Факт · Обязательный расход')
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
}

async function openGoal(page: Page, id: string) {
  await launch(page).click()
  const modal = page.getByRole('dialog', { name: calculator, exact: true })
  const source = modal.getByRole('combobox', { name: 'Источник подушки' })
  await source.selectOption(id)
  await expect(modal.getByRole('textbox', { name: /^Сумма подушки/ })).toBeHidden()
  await expect(modal).toContainText('Остальные цели остаются отдельно')
  const calculate = modal.getByRole('button', { name: 'Рассчитать', exact: true })
  const result = modal.getByRole('status')
  return { modal, source, calculate, result }
}

test('подушка из одной цели учитывает её обязательства и общие расходы, исключает вторую цель и баланс', async ({ page, request }) => {
  const user = await fixture(request)
  const a = await user.create('Запас')
  const b = await user.create('Ремонт')
  await user.savings('allocate', { lines: [{ goal_id: a, amount: 1000000 }, { goal_id: b, amount: 2000000 }] })
  await user.plan(null, 100000, 'Связь')
  await user.plan(a, 200000, 'Страховка')
  await user.plan(b, 500000, 'Краска')
  const before = await user.snapshot()
  expect(before).toMatchObject({ free: { amount: 3000000 }, in_goals: { amount: 3000000 }, total: { amount: 6000000 } })
  await loginUI(page, user.login)
  const { modal, source, calculate, result } = await openGoal(page, a)
  const first = page.waitForResponse(calendar)
  await calculate.click()
  const response = await first
  expect(response.status()).toBe(200)
  expect(response.request().postDataJSON()).toEqual({ goal_id: a, target_days: 90 })
  expect(await response.headerValue('cache-control')).toMatch(/\bno-store\b/i)
  expect(await response.json()).toMatchObject({
    reserve_kopecks: '1000000', base: { full_days: 7, required_kopecks: '300000', shortfall_date: shiftDate(user.today, 7) },
  })
  await expect(result.getByText(/На момент расчёта в цели/)).toContainText(rublesPattern(10000))
  await expect(result.getByText('7 полных дней', { exact: true })).toBeVisible()
  const obligations = result.getByRole('listitem').filter({ hasText: 'Обязательные' })
  await expect(obligations).toContainText(rublesPattern(3000))
  await source.selectOption('')
  await expect(result).toBeEmpty()
  await modal.getByRole('textbox', { name: /^Сумма подушки/ }).fill('10000')
  const manual = page.waitForResponse(calendar)
  await calculate.click()
  expect((await manual).request().postDataJSON()).toEqual({ reserve_kopecks: 1000000, target_days: 90 })
  await expect(result.getByText('9 полных дней', { exact: true })).toBeVisible()
  await expect(obligations).toContainText(rublesPattern(1000))

  await modal.getByRole('button', { name: 'Что если' }).click()
  await modal.getByLabel(/^Сумма покупки/).fill('3000')
  await modal.getByLabel(/^Дата покупки/).fill(user.tomorrow)
  await calculate.click()
  await expect(result.getByText('6 полных дней', { exact: true })).toBeVisible()
  const output = modal.getByRole('region', { name: 'Результат расчёта' })
  await expect(output).toBeFocused()
  const original = modal.getByRole('button', { name: /исходный расчёт/i })
  const close = modal.getByRole('button', { name: 'Закрыть', exact: true })
  await page.keyboard.press('Tab')
  await expect(original).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(original).toHaveAttribute('aria-expanded', 'true')
  await expect(result.getByText('9 полных дней', { exact: true })).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(close).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(original).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(output).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(calculate).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(output).toBeFocused()
  await assertNoHorizontalOverflow(page)
  await page.keyboard.press('Escape')
  await expect(modal).toBeHidden()
  await expect(launch(page)).toBeFocused()
  expect(await user.snapshot()).toEqual(before)
})

test('после оплаты из цели расчёт видит новый остаток и не вычитает использованный план второй раз', async ({ page, request }) => {
  const user = await fixture(request)
  const id = await user.create('Резерв')
  await user.savings('allocate', { lines: [{ goal_id: id, amount: 1000000 }] })
  await user.plan(id, 200000, 'Лечение', user.today)
  await loginUI(page, user.login)
  const { result, calculate } = await openGoal(page, id)
  await calculate.click()
  await expect(result.getByText(/На момент расчёта в цели/)).toContainText(rublesPattern(10000))
  await expect(result.getByText('8 полных дней', { exact: true })).toBeVisible()
  const obligations = result.getByRole('listitem').filter({ hasText: 'Обязательные' })
  await expect(obligations).toContainText(rublesPattern(2000))
  await page.keyboard.press('Escape')
  await payFromGoal(page, user.today, id, 'Лечение')
  await openGoal(page, id)
  await calculate.click()
  await expect(result.getByText(/На момент расчёта в цели/)).toContainText(rublesPattern(8000))
  await expect(result.getByText('8 полных дней', { exact: true })).toBeVisible()
  await expect(obligations).toContainText(rublesPattern(0))
  expect(await user.snapshot()).toMatchObject({ free: { amount: 5000000 }, in_goals: { amount: 800000 }, total: { amount: 5800000 }, plans: [] })
})

type Owner = Awaited<ReturnType<typeof fixture>>

async function reserve(user: Owner, target: number, amount: number) {
  const id = await user.create('Резерв')
  await user.send('savings/progress', { goal_id: id, expected_sequence: '0', target_kopecks: target * 100 })
  await user.savings('allocate', { lines: [{ goal_id: id, amount: amount * 100 }] })
  return id
}

const button = (page: Page, name: string) => game(page).getByRole('button', { name, exact: true })
const progress = (page: Page) => page.getByRole('progressbar', { name: 'Прогресс цели «Резерв»' })

async function openGame(page: Page) {
  const toggle = button(page, 'Игровой режим')
  await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await toggle.press('Enter')
  await expect(toggle).toHaveAttribute('aria-expanded', 'true')
}

async function enable(page: Page) {
  await openGame(page)
  await expect(game(page)).toContainText('Режим выключен')
  await expect(game(page).getByRole('heading')).toHaveCount(0)
  const start = button(page, 'Включить игру')
  await expect(start).toBeEnabled()
  await page.keyboard.press('Tab')
  await expect(start).toBeFocused()
  await start.press('Space')
  await expect(button(page, 'Выключить игру')).toBeFocused()
  await expect(game(page).getByRole('heading', { name: 'Достижения за пополнения' })).toBeVisible()
}

async function chooseBoss(page: Page, id: string) {
  await game(page).getByRole('combobox', { name: 'Цель для босса' }).selectOption(id)
  await button(page, 'Выбрать босса').press('Enter')
  await expect(button(page, 'Отключить босса')).toBeFocused()
}

async function saveBy(page: Page, id: string, date: string) {
  await game(page).getByRole('combobox', { name: 'Цель для накопления' }).selectOption(id)
  await game(page).getByLabel('Дата включительно (Москва)').fill(date)
  await button(page, 'Начать испытание на сумму').click()
  await expect(button(page, 'Отказаться от испытания на сумму')).toBeEnabled()
}

async function extend(page: Page, id: string, days: number) {
  await game(page).getByRole('combobox', { name: 'Цель для подушки' }).selectOption(id)
  await game(page).getByRole('textbox', { name: 'На сколько дней увеличить запас' }).fill(String(days))
  await button(page, 'Начать испытание на дни').click()
}

async function collection(page: Page, date: string, complete: boolean) {
  const labels = ['25 % цели', '50 % цели']
  if (complete) labels.push('100 % цели', 'Первая собранная цель')
  const badges = game(page).getByRole('listitem')
  await expect(badges).toHaveCount(labels.length)
  for (const label of labels) {
    const item = badges.filter({ has: page.getByText(label, { exact: true }) })
    await expect(item.getByText('Резерв', { exact: true })).toBeVisible()
    await expect(item.locator('time')).toHaveAttribute('datetime', date)
  }
}

test('игра включается явно, сохраняет коллекцию и испытания, отключается независимо от прогресса и расчёта', async ({ page, request }) => {
  const user = await fixture(request)
  const id = await reserve(user, 10000, 10000)
  const before = await user.snapshot()
  await loginUI(page, user.login)
  expect((await user.get('play')).enabled).toBe(false)
  await enable(page)
  await collection(page, user.today, true)
  await chooseBoss(page, id)
  await expect(game(page)).toContainText(/Победа! HP · 0\s*₽/)
  await saveBy(page, id, user.today)
  await expect(game(page)).toContainText('Сумма достигнута')
  await extend(page, id, 3)
  await expect(game(page)).toContainText('На старте 10 дней. Нужно добавить 3 дня.')
  await expect(game(page)).toContainText('Осталось добавить 3 дня')
  await assertNoHorizontalOverflow(page)
  const state = await user.get('play')
  expect(state).toMatchObject({ enabled: true, boss_goal_id: id })
  expect(state.challenges).toHaveLength(2)
  expect(state.challenges).toEqual(expect.arrayContaining([
    expect.objectContaining({ kind: 'save', goal_id: id, deadline: user.today, target_kopecks: '1000000', status: 'success' }),
    expect.objectContaining({ kind: 'runway', goal_id: id, initial_days: 10, extra_days: 3, current_days: 10, status: 'active' }),
  ]))
  await button(page, 'Выключить игру').click()
  await expect(button(page, 'Включить игру')).toBeEnabled()
  await expect(game(page).getByRole('heading')).toHaveCount(0)
  await expect(game(page)).not.toContainText(/HP|Победа|% цели|Сумма достигнута|На старте/)
  await expect(progress(page)).toHaveAttribute('aria-valuenow', '100')
  const { calculate, result } = await openGoal(page, id)
  await calculate.click()
  await expect(result.getByText('10 полных дней', { exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.reload()
  await enable(page)
  await collection(page, user.today, true)
  await expect(game(page)).toContainText(/Победа! HP · 0\s*₽/)
  await expect(game(page)).toContainText('Сумма достигнута')
  await expect(game(page)).toContainText('Осталось добавить 3 дня')
  await button(page, 'Отказаться от испытания на сумму').click()
  await expect(button(page, 'Начать испытание на сумму')).toBeVisible()
  expect((await user.get('play')).challenges).toMatchObject([{ kind: 'runway', goal_id: id, extra_days: 3 }])
  await button(page, 'Отказаться от испытания на дни').click()
  await expect(button(page, 'Начать испытание на дни')).toBeVisible()
  await button(page, 'Отключить босса').click()
  await expect(button(page, 'Выбрать босса')).toBeVisible()
  const ended = await user.get('play')
  expect(ended.boss_goal_id).toBeNull()
  expect(ended.challenges ?? []).toEqual([])
  await collection(page, user.today, true)
  expect(await user.snapshot()).toEqual(before)
})

test('босс следует текущему порогу и оплате из цели, награды и условие испытания остаются прежними', async ({ page, request }) => {
  const user = await fixture(request)
  const id = await reserve(user, 1000, 750)
  await user.plan(id, 10000, 'Тетради', user.today)
  await loginUI(page, user.login)
  await enable(page)
  await collection(page, user.today, false)
  await chooseBoss(page, id)
  const hp = game(page).getByText(/HP ·/)
  await expect(hp).toHaveText(/^HP · 250\s*₽$/)
  await saveBy(page, id, user.today)
  await expect(game(page)).toContainText('Испытание продолжается')
  const goal = page.getByRole('article', { name: 'Резерв', exact: true })
  await goal.getByRole('button', { name: 'Изменить сумму цели' }).click()
  await goal.getByRole('textbox', { name: /^Сумма цели/ }).fill('750')
  await goal.getByRole('button', { name: 'Сохранить сумму' }).click()
  await expect(progress(page)).toHaveAttribute('aria-valuenow', '100')
  await expect(hp).toHaveText(/^Победа! HP · 0\s*₽$/)
  await expect(game(page)).toContainText(/Накопить 1\s*000\s*₽ по/)
  await expect(game(page)).toContainText('Испытание продолжается')
  await collection(page, user.today, false)
  await payFromGoal(page, user.today, id, 'Тетради')
  await expect(progress(page)).toHaveAttribute('aria-valuenow', '86')
  await expect(hp).toHaveText(/^HP · 100\s*₽$/)
  await expect(game(page)).not.toContainText('Победа!')
  await collection(page, user.today, false)
  expect((await user.get('play')).challenges).toMatchObject([{ kind: 'save', target_kopecks: '100000', status: 'active' }])
  expect(await user.snapshot()).toMatchObject({ in_goals: { amount: 65000 }, total: { amount: 5990000 }, plans: [] })
})

test('запас 360 дней допускает прибавку 5, при 366 видна нижняя граница и новый старт невозможен', async ({ page, request }) => {
  const user = await fixture(request, 400000)
  const id = await reserve(user, 366000, 360000)
  await loginUI(page, user.login)
  await enable(page)
  await extend(page, id, 7)
  await expect(game(page).getByRole('alert')).toContainText('должен укладываться в 366 дней')
  expect((await user.get('play')).challenges ?? []).toEqual([])
  await extend(page, id, 5)
  await expect(game(page)).toContainText('На старте 360 дней. Нужно добавить 5 дней.')
  await expect(game(page)).toContainText('Осталось добавить 5 дней')
  const title = 'Распределить деньги'
  await page.getByRole('button', { name: title, exact: true }).click()
  const form = page.getByRole('dialog', { name: title })
  await form.getByRole('combobox', { name: 'Цель 1' }).selectOption(id)
  await form.getByRole('textbox', { name: /Сумма.*Резерв/ }).fill('6000')
  await form.getByRole('button', { name: 'Проверить' }).click()
  await form.getByRole('button', { name: /^Распределить 6\s*000/ }).click()
  await expect(form).toBeHidden()
  await expect(game(page)).toContainText('Сейчас не менее 366 дней.')
  await expect(game(page)).toContainText('Условие выполнено')
  await assertNoHorizontalOverflow(page)
  expect((await user.get('play')).challenges).toMatchObject([{ kind: 'runway', initial_days: 360, extra_days: 5, current_days: 366, status: 'success' }])
  await button(page, 'Отказаться от испытания на дни').click()
  await extend(page, id, 1)
  await expect(game(page).getByRole('alert')).toContainText('Нужен точный запас на старте')
  await expect(game(page)).not.toContainText('Условие выполнено')
  expect((await user.get('play')).challenges ?? []).toEqual([])
  expect(await user.snapshot()).toMatchObject({ free: { amount: 3400000 }, in_goals: { amount: 36600000 }, total: { amount: 40000000 } })
})

test('при смене профиля поздний ответ об испытании не попадает к владельцу одноимённой цели', async ({ page, request }) => {
  const first = await fixture(request)
  const second = await fixture(request)
  const firstId = await reserve(first, 10000, 10000)
  const secondId = await reserve(second, 10000, 1000)
  await loginUI(page, first.login)
  await enable(page)
  await extend(page, firstId, 3)
  await expect(game(page)).toContainText('Осталось добавить 3 дня')
  const original = await first.get('play')
  const other = await second.get('play')
  await button(page, 'Игровой режим').click()
  await expect(button(page, 'Игровой режим')).toHaveAttribute('aria-expanded', 'false')

  // Hold only the real response for the first session. The next profile reads normally.
  let release!: () => void
  const hold = new Promise<void>(resolve => { release = resolve })
  let received = false
  let finished = false
  await page.route('/api/v1/play', async route => {
    const response = await route.fetch()
    expect((await response.json()).challenges).toMatchObject([{ goal_id: firstId, kind: 'runway' }])
    received = true
    await hold
    await route.fulfill({ response })
    finished = true
  }, { times: 1 })
  try {
    await openGame(page)
    await expect.poll(() => received).toBe(true)
    await page.getByRole('button', { name: 'Выйти' }).click()
    await page.getByRole('textbox', { name: 'Имя пользователя' }).fill(second.login)
    await page.getByRole('button', { name: 'Продолжить', exact: true }).click()
    await expect(progress(page)).toHaveAttribute('aria-valuenow', '10')
    await openGame(page)
    await expect(button(page, 'Включить игру')).toBeEnabled()
  } finally {
    release()
  }
  await expect.poll(() => finished).toBe(true)
  await expect(game(page)).toContainText('Режим выключен')
  await expect(game(page).getByRole('heading')).toHaveCount(0)
  await expect(game(page)).not.toContainText(/Отказаться|Осталось добавить|Первая собранная цель/)
  const { source, calculate, result } = await openGoal(page, secondId)
  await expect(source.locator('option', { hasText: 'Резерв' })).toHaveCount(1)
  await expect(source.locator('option[value="' + firstId + '"]')).toHaveCount(0)
  await calculate.click()
  await expect(result.getByText(/На момент расчёта в цели/)).toContainText(rublesPattern(1000))
  expect(await second.get('play')).toEqual(other)
  expect(await first.get('play')).toEqual(original)
})

// Run separately with DENGOVOD_RULES_FILE=e2e-missing-rules.yaml and -g 'нет файла правил'.
// The server starts in a new empty scratch directory for every run.
if (process.env.DENGOVOD_RULES_FILE === 'e2e-missing-rules.yaml') {
  test('нет файла правил при запуске — игра закрыта, прогресс и оба расчёта доступны', async ({ page, request }) => {
    const user = await fixture(request)
    const id = await reserve(user, 10000, 7500)
    const before = await user.snapshot()
    await loginUI(page, user.login)
    await openGame(page)
    await expect(game(page)).toContainText('Игровые возможности сейчас недоступны')
    await expect(button(page, 'Включить игру')).toHaveCount(0)
    await expect(game(page).getByRole('heading')).toHaveCount(0)
    await expect(progress(page)).toHaveAttribute('aria-valuenow', '75')
    const { modal, calculate, result } = await openGoal(page, id)
    await calculate.click()
    await expect(result.getByText('7 полных дней', { exact: true })).toBeVisible()
    await modal.getByRole('button', { name: 'Свои расходы', exact: true }).click()
    await modal.getByRole('textbox', { name: /^Сумма подушки/ }).fill('7500')
    await modal.getByRole('textbox', { name: /^Расходы за 30 дней/ }).fill('15000')
    await calculate.click()
    await expect(result).toContainText(/15\s+полных дней/)
    expect(await user.snapshot()).toEqual(before)
  })
}

test('потеря ответа на старт и сворачивание панели сохраняют команду для однократного повтора', async ({ page, request }) => {
  const user = await fixture(request)
  const id = await reserve(user, 10000, 5000)
  const before = await user.snapshot()
  await loginUI(page, user.login)
  await enable(page)
  const commands: unknown[] = []
  const receipts: unknown[] = []
  await page.route('/api/v1/play', async route => {
    if (route.request().method() !== 'POST') return route.continue()
    commands.push(route.request().postDataJSON())
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    receipts.push(await response.json())
    if (commands.length === 1) return route.abort('failed')
    await route.fulfill({ response })
  })
  await extend(page, id, 2)
  const repeat = button(page, 'Повторить действие')
  await expect(repeat).toBeVisible()
  const committed = await user.get('play')
  expect(committed.challenges).toMatchObject([{ kind: 'runway', goal_id: id, initial_days: 5, extra_days: 2 }])
  await button(page, 'Игровой режим').press('Enter')
  await expect(repeat).toBeHidden()
  await openGame(page)
  await expect(repeat).toBeEnabled()
  await expect(button(page, 'Выключить игру')).toBeDisabled()
  await repeat.press('Enter')
  await expect(repeat).toBeHidden()
  await expect(button(page, 'Отказаться от испытания на дни')).toBeEnabled()
  await expect(game(page)).toContainText('Осталось добавить 2 дня')
  expect(commands).toHaveLength(2)
  expect(commands[0]).toMatchObject({ action: 'runway', goal_id: id, extra_days: 2 })
  expect(commands[1]).toEqual(commands[0])
  expect(receipts[1]).toEqual(receipts[0])
  expect(await user.get('play')).toEqual(committed)
  expect(await user.snapshot()).toEqual(before)
})
