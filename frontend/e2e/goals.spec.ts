import { randomUUID } from 'node:crypto'
import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { assertNoHorizontalOverflow, dayCell, dayDetail, loginUI, moscowToday, seedProfile } from './helpers'
import { rublesPattern } from './dv8-helpers'
import { operationsOn } from './operations'

const savings = '/api/v1/savings'
const panel = (page: Page) => page.getByRole('region', { name: 'Деньги и цели' })
const card = (page: Page, name: string) => panel(page).getByRole('article', { name, exact: true })
const dialog = (page: Page, name: string) => page.getByRole('dialog', { name, exact: true })

async function totals(page: Page, free: number, allocated: number, total: number) {
  for (const [label, value] of [['Свободно сейчас', free], ['В целях', allocated], ['Всего денег', total]] as const) {
    const term = panel(page).getByRole('term').filter({ hasText: label })
    await expect(term.locator('..').getByRole('definition')).toContainText(rublesPattern(value))
  }
}

async function visibleProgress(page: Page, name: string, percent: number, remaining: number) {
  const goal = card(page, name)
  const bar = goal.getByRole('progressbar', { name: 'Прогресс цели «' + name + '»' })
  await expect(bar).toHaveAttribute('aria-valuenow', String(percent))
  await expect(goal.getByText(percent + '%', { exact: true })).toBeVisible()
  await expect(goal.getByText('Цель достигнута', { exact: true })).toHaveCount(percent === 100 ? 1 : 0)
  await expect(goal.getByText(/^Осталось накопить/)).toContainText(rublesPattern(remaining))
}
type Progress = { goal_id: string; target_kopecks: string | null; sequence: string; remaining_kopecks: string | null; percent: number | null; reached: boolean }

async function profile(request: APIRequestContext, rubles: number) {
  const { login, headers } = await seedProfile(request, rubles)
  async function state() {
    const response = await request.get(`${savings}/state`, { headers })
    expect(response.status()).toBe(200)
    const snapshot = await response.json()
    expect(snapshot.status).toBe('AVAILABLE')
    expect(snapshot.free.amount + snapshot.in_goals.amount).toBe(snapshot.total.amount)
    return snapshot
  }
  async function change(action: string, fields: Record<string, unknown>) {
    const data = { ...fields, command_id: randomUUID(), expected_version: (await state()).version }
    const response = await request.post(`${savings}/${action}`, { headers, data })
    expect(response.status(), action).toBe(200)
    return response.json()
  }
  async function create(name: string): Promise<string> {
    const receipt = await change('create', { name })
    expect(receipt.created_goal_id).toBeTruthy()
    return receipt.created_goal_id
  }
  async function progress(id: string): Promise<Progress> {
    const response = await request.get(`${savings}/progress`, { headers })
    expect(response.status()).toBe(200)
    const { version, goals } = await response.json()
    expect(version).toBe((await state()).version)
    const row = goals.find((item: Progress) => item.goal_id === id)
    expect(row).toBeDefined()
    return row
  }
  async function setInitialTarget(id: string, amount: number) {
    const data = { command_id: randomUUID(), goal_id: id, expected_sequence: '0', target_kopecks: amount }
    const response = await request.post(`${savings}/progress`, { headers, data })
    expect(response.status()).toBe(200)
    return (await response.json()).sequence as string
  }
  return { login, headers, state, change, create, progress, setInitialTarget }
}

async function planExpense(page: Page, goal: string, value: string, comment: string) {
  await dayCell(page, moscowToday()).click()
  await dayDetail(page).getByRole('button', { name: 'Добавить', exact: true }).click()
  const modal = page.getByRole('dialog', { name: 'Новая операция', exact: true })
  const source = modal.getByRole('combobox', { name: 'Источник', exact: true })
  await expect(source).toHaveValue('')
  await modal.getByLabel('Сумма, ₽', { exact: true }).fill(value)
  await modal.getByLabel('Комментарий', { exact: true }).fill(comment)
  await source.selectOption(goal)
  await expect(modal.getByText(/Прогноз на/)).toBeVisible()
  return modal
}

async function saveExpense(page: Page, goal: string, comment: string) {
  const created = page.waitForResponse('**/api/v1/operations/create')
  await page.getByRole('dialog', { name: 'Новая операция' }).getByRole('button', { name: 'Сохранить', exact: true }).click()
  const response = await created
  expect(response.status()).toBe(200)
  const body = response.request().postDataJSON()
  expect(body).toMatchObject({ funding_aware: true, plan: { goal_id: goal, comment } })
  expect(body).not.toHaveProperty('fact')
  const row = dayDetail(page).getByRole('article').filter({ hasText: comment })
  await expect(row).toContainText('План · Обязательный расход')
  return { row, id: (await response.json()).operation_id as string }
}

test('план уменьшает только прогноз цели, оплата меняет прогресс, снятие возвращает деньги и тот же план', async ({ page, request }) => {
  const owner = await profile(request, 50000)
  const goal = await owner.create('Отпуск')
  await owner.change('allocate', { lines: [{ goal_id: goal, amount: 1000000 }] })
  const sequence = await owner.setInitialTarget(goal, 1000000)
  await loginUI(page, owner.login)
  const modal = await planExpense(page, goal, '4000', 'Гостиница')
  await expect(modal.getByText(/Прогноз на/)).toContainText(rublesPattern(6000))
  const { row, id } = await saveExpense(page, goal, 'Гостиница')
  await expect(row).toContainText('Из цели «Отпуск»')
  const planned = await owner.state()
  expect(planned).toMatchObject({
    free: { amount: 4000000 }, in_goals: { amount: 1000000 }, total: { amount: 5000000 },
    goals: [{ id: goal, balance: { amount: 1000000 }, forecast: { amount: 600000 } }],
    plans: [{ operation_id: id, goal_id: goal }],
  })
  await totals(page, 40000, 10000, 50000)
  await visibleProgress(page, 'Отпуск', 100, 0)
  await expect(card(page, 'Отпуск').getByText(/Прогноз на/)).toContainText(rublesPattern(6000))
  const full = await owner.progress(goal)
  expect(full).toMatchObject({ sequence, percent: 100, remaining_kopecks: '0', reached: true })
  await row.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await expect(row.getByRole('combobox', { name: 'Откуда оплатить' })).toHaveValue(goal)
  await expect(row.getByLabel(/Повседневная трата/)).toHaveCount(0)
  await expect(row).toContainText(/Бюджет дня и свободные деньги не изменятся/)
  await assertNoHorizontalOverflow(page)
  const paid = page.waitForResponse('**/api/v1/operations/confirm')
  await row.getByRole('button', { name: 'Подтвердить факт', exact: true }).click()
  const response = await paid
  expect(response.status()).toBe(200)
  expect(response.request().postDataJSON()).toMatchObject({
    operation_id: id, funding_aware: true, fact: { goal_id: goal, counts_toward_day_budget: false },
  })
  await expect(row).toContainText('Факт · Обязательный расход')
  expect(await owner.state()).toMatchObject({
    free: { amount: 4000000 }, in_goals: { amount: 600000 }, total: { amount: 4600000 },
    goals: [{ id: goal, balance: { amount: 600000 }, forecast: { amount: 600000 } }], plans: [],
  })
  await totals(page, 40000, 6000, 46000)
  await visibleProgress(page, 'Отпуск', 60, 4000)
  expect(await owner.progress(goal)).toMatchObject({ sequence, percent: 60, remaining_kopecks: '400000', reached: false })
  expect(await operationsOn(request, owner.headers)).toMatchObject([
    { operation_id: id, planned_goal_id: goal, funded_goal_id: goal, status: 'CONFIRMED' },
  ])
  await row.getByRole('button', { name: /^Снять подтверждение/ }).click()
  const review = page.getByRole('dialog', { name: /Снять подтверждение/ })
  await expect(review).toContainText('Отпуск')
  await review.getByRole('button', { name: /^Снять подтверждение/ }).click()
  await expect(row).toContainText('План · Обязательный расход')
  expect(await owner.state()).toMatchObject({
    free: planned.free, in_goals: planned.in_goals, total: planned.total, goals: planned.goals, plans: planned.plans,
  })
  await totals(page, 40000, 10000, 50000)
  await visibleProgress(page, 'Отпуск', 100, 0)
  expect(await owner.progress(goal)).toEqual(full)
  expect(await operationsOn(request, owner.headers)).toMatchObject([
    { operation_id: id, status: 'PLANNED', planned_goal_id: goal, funded_goal_id: null },
  ])
})

test('обязательный расход на копейку сверх остатка показывает минус и сохраняет покупку без списания из свободных', async ({ page, request }) => {
  const owner = await profile(request, 500)
  const goal = await owner.create('Поездка')
  await owner.change('allocate', { lines: [{ goal_id: goal, amount: 10000 }] })
  await owner.setInitialTarget(goal, 10000)
  await loginUI(page, owner.login)
  const modal = await planExpense(page, goal, '100,01', 'Такси')
  await expect(modal.getByText(/Прогноз на/)).toContainText(/−0,01\s*₽/)
  await expect(modal).toContainText(/К дате платежа не хватает 0,01\s*₽/)
  await modal.getByText('Какие платежи учтены').click()
  await expect(modal.getByRole('listitem')).toHaveText([/Такси.*100,01\s*₽/])
  const { row } = await saveExpense(page, goal, 'Такси')
  await row.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await expect(row.getByText(/В цели «Поездка»/)).toContainText(/−0,01\s*₽/)
  await row.getByRole('button', { name: 'Подтвердить факт', exact: true }).click()
  await expect(row).toContainText('Факт · Обязательный расход')
  await page.reload()
  await dayCell(page, moscowToday()).click()
  await expect(row).toContainText('Из цели «Поездка»')
  expect(await owner.state()).toMatchObject({
    free: { amount: 40000 }, in_goals: { amount: -1 }, total: { amount: 39999 },
    goals: [{ id: goal, balance: { amount: -1 }, forecast: { amount: -1 } }], plans: [],
  })
  await expect(card(page, 'Поездка').getByRole('paragraph').filter({ hasText: /^Сейчас/ })).toContainText(/минус\s*−0,01\s*₽/)
  await expect(card(page, 'Поездка').getByRole('button', { name: 'Вернуть', exact: true })).toBeDisabled()
  await expect(card(page, 'Поездка').getByText(/^Осталось накопить/)).toContainText(/100,01\s*₽/)
  expect(await owner.progress(goal)).toMatchObject({ percent: 0, remaining_kopecks: '10001', reached: false })
  await assertNoHorizontalOverflow(page)
})

test('порог задаётся независимо от остатка, снижение и повышение меняют достижение, снятие сохраняется', async ({ page, request }) => {
  const owner = await profile(request, 20000)
  const id = await owner.create('Резерв')
  await owner.change('allocate', { lines: [{ goal_id: id, amount: 600000 }] })
  const before = await owner.state()
  expect(await owner.progress(id)).toMatchObject({
    sequence: '0', target_kopecks: null, remaining_kopecks: null, percent: null, reached: false,
  })
  await loginUI(page, owner.login)
  const goal = card(page, 'Резерв')
  await expect(goal.getByRole('progressbar')).toHaveCount(0)
  let sequence = '0'
  for (const [target, percent, remaining] of [[10000, 60, 4000], [5000, 100, 0], [12000, 50, 6000]]) {
    await goal.getByRole('button', { name: /^(Задать|Изменить) сумму цели$/ }).click()
    const amount = goal.getByRole('textbox', { name: /^Сумма цели/ })
    await expect(amount).toBeFocused()
    await amount.fill('0')
    await expect(goal.getByRole('button', { name: 'Сохранить сумму' })).toBeDisabled()
    await amount.fill(String(target))
    await amount.press('Enter')
    await visibleProgress(page, 'Резерв', percent, remaining)
    const row = await owner.progress(id)
    expect(row.sequence).not.toBe(sequence)
    expect(row).toMatchObject({
      percent, reached: percent === 100, target_kopecks: String(target * 100), remaining_kopecks: String(remaining * 100),
    })
    sequence = row.sequence
    await assertNoHorizontalOverflow(page)
  }
  await goal.getByRole('button', { name: 'Изменить сумму цели' }).click()
  await goal.getByRole('button', { name: 'Убрать ориентир' }).click()
  await expect(goal.getByRole('button', { name: 'Задать сумму цели' })).toBeVisible()
  await page.reload()
  await expect(goal.getByRole('paragraph').filter({ hasText: /^Сейчас/ })).toContainText(rublesPattern(6000))
  await expect(goal.getByRole('button', { name: 'Задать сумму цели' })).toBeVisible()
  await expect(goal.getByRole('progressbar')).toHaveCount(0)
  await expect(goal).not.toContainText(/%|Осталось накопить|Цель достигнута/)
  const removed = await owner.progress(id)
  expect(removed).toMatchObject({ target_kopecks: null, remaining_kopecks: null, percent: null, reached: false })
  expect(['0', sequence]).not.toContain(removed.sequence)
  expect(await owner.state()).toMatchObject({
    revision: before.revision, free: before.free, in_goals: before.in_goals, total: before.total, goals: before.goals, plans: [],
  })
})

test('две строки распределяются одной командой до нуля, потерянный ответ не приводит ко второму списанию', async ({ page, request }) => {
  const owner = await profile(request, 10000)
  await loginUI(page, owner.login)
  const create = 'Создать цель'
  await panel(page).getByRole('button', { name: create, exact: true }).click()
  await dialog(page, create).getByRole('textbox', { name: /^Название/ }).fill('Аренда')
  await dialog(page, create).getByRole('button', { name: create, exact: true }).click()
  await expect(card(page, 'Аренда')).toBeVisible()
  const first = (await owner.state()).goals[0].id
  const title = 'Распределить деньги'
  await panel(page).getByRole('button', { name: title }).click()
  const form = dialog(page, title)
  await expect(form.locator('input[type=date],input[type=time],input[type=datetime-local]')).toHaveCount(0)
  await form.getByRole('combobox', { name: 'Цель 1' }).selectOption(first)
  const rent = form.getByRole('textbox', { name: /Сумма.*Аренда/ })
  await rent.fill('6000')
  await form.getByRole('button', { name: 'Ещё цель' }).click()
  await form.getByRole('button', { name: /Создать цель.*строка 2/ }).click()
  await form.getByRole('textbox', { name: /^Название/ }).fill('Отпуск')
  await form.getByRole('button', { name: create, exact: true }).click()
  await expect(rent).toHaveValue('6000')
  const second = await form.getByRole('combobox', { name: 'Цель 2' }).inputValue()
  expect(second).not.toBe(first)
  const trip = form.getByRole('textbox', { name: /Сумма.*Отпуск/ })
  await trip.fill('4000,01')
  await expect(form.getByRole('alert')).toContainText(/Не хватает 0,01\s*₽/)
  await expect(form.getByRole('button', { name: 'Проверить' })).toBeDisabled()
  const before = await owner.state()
  expect(before.in_goals.amount).toBe(0)
  await trip.fill('4000')
  await form.getByRole('button', { name: 'Проверить' }).click()
  await expect(form.getByRole('alert')).toHaveCount(0)
  await expect(form).toContainText(/10\s*000\s*₽ → 0\s*₽/)
  await assertNoHorizontalOverflow(page)
  const commands: unknown[] = []
  const receipts: unknown[] = []
  await page.route(savings + '/allocate', async route => {
    commands.push(route.request().postDataJSON())
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    receipts.push(await response.json())
    if (commands.length === 1) return route.abort('failed')
    await route.fulfill({ response })
  })
  await form.getByRole('button', { name: /^Распределить 10\s*000/ }).click()
  await expect(form.getByRole('alert')).toContainText('Результат пока неизвестен')
  const committed = await owner.state()
  expect(committed).toMatchObject({
    free: { amount: 0 }, in_goals: { amount: 1000000 }, total: before.total,
    goals: expect.arrayContaining([
      expect.objectContaining({ id: first, balance: { amount: 600000, currency: 'RUB' } }),
      expect.objectContaining({ id: second, balance: { amount: 400000, currency: 'RUB' } }),
    ]),
  })
  await form.getByRole('button', { name: 'Повторить действие' }).click()
  await expect(form).toBeHidden()
  expect(commands).toHaveLength(2)
  expect(commands[0]).toMatchObject({
    expected_version: before.version, lines: [{ goal_id: first, amount: 600000 }, { goal_id: second, amount: 400000 }],
  })
  expect(commands[1]).toEqual(commands[0])
  expect(receipts[1]).toEqual(receipts[0])
  expect((await owner.state()).revision).toBe(committed.revision)
  await totals(page, 0, 10000, 10000)
  await expect(panel(page).getByRole('button', { name: title })).toBeDisabled()
  await expect(card(page, 'Аренда').getByRole('paragraph').filter({ hasText: /^Сейчас/ })).toContainText(rublesPattern(6000))
  await expect(card(page, 'Отпуск').getByRole('paragraph').filter({ hasText: /^Сейчас/ })).toContainText(rublesPattern(4000))
  expect(await operationsOn(request, owner.headers)).toEqual([])
})

test('перемещение из нулевой цели допускает минус, возврат ограничен, архив сохраняет порог и историю', async ({ page, request }) => {
  const owner = await profile(request, 1000)
  const a = await owner.create('Компьютер')
  const b = await owner.create('Связь')
  const sequence = await owner.setInitialTarget(a, 50000)
  await loginUI(page, owner.login)
  const source = card(page, 'Компьютер')
  const destination = card(page, 'Связь')
  const transfer = dialog(page, 'Переместить в другую цель')
  await expect(source.getByRole('button', { name: 'Вернуть', exact: true })).toBeDisabled()
  await source.getByRole('button', { name: 'Переместить' }).click()
  await expect(transfer.locator('input[type=date],input[type=time],input[type=datetime-local]')).toHaveCount(0)
  await transfer.getByRole('combobox', { name: 'В какую цель' }).selectOption(b)
  await transfer.getByRole('textbox', { name: /^Сумма/ }).fill('0,01')
  await expect(transfer).toContainText(/[-−]0,01\s*₽/)
  await transfer.getByRole('button', { name: /^Переместить 0,01/ }).click()
  await expect(transfer).toBeHidden()
  await expect(source.getByRole('paragraph').filter({ hasText: /^Сейчас/ })).toContainText(/−0,01\s*₽/)
  await expect(source.getByRole('button', { name: 'Вернуть', exact: true })).toBeDisabled()
  await expect(destination.getByRole('paragraph').filter({ hasText: /^Сейчас/ })).toContainText(/0,01\s*₽/)
  await totals(page, 1000, 0, 1000)
  const moved = await owner.state()
  expect(moved).toMatchObject({ free: { amount: 100000 }, in_goals: { amount: 0 }, total: { amount: 100000 } })
  expect(await owner.progress(a)).toMatchObject({ sequence, percent: 0, remaining_kopecks: '50001' })
  await destination.getByRole('button', { name: 'Вернуть', exact: true }).click()
  const back = dialog(page, 'Вернуть в свободные')
  const amount = back.getByRole('textbox', { name: /^Сумма/ })
  await amount.fill('0,02')
  await expect(back.getByRole('button', { name: /^Вернуть в свободные/ })).toBeDisabled()
  await amount.fill('0,01')
  await back.getByRole('button', { name: /^Вернуть в свободные 0,01/ }).click()
  await expect(back).toBeHidden()
  expect(await owner.state()).toMatchObject({ free: { amount: 100001 }, in_goals: { amount: -1 }, total: moved.total })
  await owner.change('allocate', { lines: [{ goal_id: a, amount: 1 }] })
  await page.reload()
  await source.getByRole('button', { name: 'Архивировать' }).click()
  await dialog(page, 'Архивировать цель').getByRole('button', { name: 'Архивировать' }).click()
  await expect(source).toHaveCount(0)
  await panel(page).getByRole('button', { name: /Архив целей/ }).click()
  await panel(page).getByRole('button', { name: 'Восстановить цель' }).click()
  await dialog(page, 'Восстановить цель').getByRole('button', { name: 'Восстановить цель' }).click()
  await visibleProgress(page, 'Компьютер', 0, 500)
  await source.getByRole('button', { name: 'Переименовать' }).click()
  const rename = dialog(page, 'Переименовать цель')
  await rename.getByRole('textbox', { name: /^Название/ }).fill('Ноутбук')
  await rename.getByRole('button', { name: 'Сохранить название' }).click()
  await visibleProgress(page, 'Ноутбук', 0, 500)
  expect((await owner.state()).goals).toContainEqual(expect.objectContaining({ id: a, archived_at: null, name: 'Ноутбук' }))
  expect(await owner.progress(a)).toMatchObject({ sequence, target_kopecks: '50000' })
  expect(await operationsOn(request, owner.headers)).toEqual([])
  await assertNoHorizontalOverflow(page)
})

test('снятие оплаты с архивной целью требует согласия, возвращает план и не позволяет спрятать его в архив', async ({ page, request }) => {
  const owner = await profile(request, 1000)
  const id = await owner.create('Обучение')
  await owner.change('allocate', { lines: [{ goal_id: id, amount: 30000 }] })
  await loginUI(page, owner.login)
  await planExpense(page, id, '300', 'Учебники')
  const { row, id: operation } = await saveExpense(page, id, 'Учебники')
  await row.getByRole('button', { name: /^Подтвердить исполнение/ }).click()
  await row.getByRole('button', { name: 'Подтвердить факт', exact: true }).click()
  await expect(row).toContainText('Факт · Обязательный расход')
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  const goal = card(page, 'Обучение')
  await goal.getByRole('button', { name: 'Архивировать' }).click()
  const archive = dialog(page, 'Архивировать цель')
  await archive.getByRole('button', { name: 'Архивировать' }).click()
  await expect(goal).toHaveCount(0)
  const archived = await owner.state()
  expect(archived.goals[0].archived_at).toBeTruthy()
  await page.reload()
  await dayCell(page, moscowToday()).click()
  const undo = row.getByRole('button', { name: /^Снять подтверждение/ })
  await undo.click()
  const confirm = dialog(page, 'Снять подтверждение?')
  await expect(confirm).toContainText('Обучение')
  await expect(confirm).toContainText(/Вернётся план/)
  await confirm.getByRole('button', { name: 'Отмена' }).click()
  expect((await owner.state()).revision).toBe(archived.revision)
  await expect(row).toContainText('Факт · Обязательный расход')
  await undo.click()
  const restored = page.waitForResponse('**/api/v1/operations/unconfirm')
  await confirm.getByRole('button', { name: 'Восстановить цель и снять подтверждение', exact: true }).click()
  const response = await restored
  expect(response.status()).toBe(200)
  expect(response.request().postDataJSON()).toMatchObject({
    operation_id: operation, restore_archived_goal_ids: [id], funding_aware: true,
  })
  await expect(row).toContainText('План · Обязательный расход')
  await dayDetail(page).getByRole('button', { name: 'Закрыть', exact: true }).click()
  expect(await owner.state()).toMatchObject({
    free: { amount: 70000 }, total: { amount: 100000 }, in_goals: { amount: 30000 },
    goals: [{ id, archived_at: null }], plans: [{ goal_id: id, operation_id: operation }],
  })
  await goal.getByRole('button', { name: 'Архивировать' }).click()
  await expect(archive).toContainText('остались запланированные расходы')
  await expect(archive.getByRole('button', { name: /Учебники/ })).toBeVisible()
  await expect(archive.getByRole('button', { name: 'Архивировать', exact: true })).toHaveCount(0)
  await assertNoHorizontalOverflow(page)
})

test('повтор потерянного ответа о пороге не отменяет новое решение из второй вкладки', async ({ page, request, context }) => {
  const owner = await profile(request, 300)
  const id = await owner.create('Книги')
  await owner.change('allocate', { lines: [{ goal_id: id, amount: 6000 }] })
  const sequence = await owner.setInitialTarget(id, 10000)
  const revision = (await owner.state()).revision
  await loginUI(page, owner.login)
  const goal = card(page, 'Книги')
  const commands: unknown[] = []
  const receipts: unknown[] = []
  await page.route(savings + '/progress', async route => {
    if (route.request().method() !== 'POST') return route.continue()
    commands.push(route.request().postDataJSON())
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    receipts.push(await response.json())
    if (commands.length === 1) return route.abort('failed')
    await route.fulfill({ response })
  })
  await visibleProgress(page, 'Книги', 60, 40)
  await goal.getByRole('button', { name: 'Изменить сумму цели' }).click()
  await goal.getByRole('textbox', { name: /^Сумма цели/ }).fill('200')
  await goal.getByRole('button', { name: 'Сохранить сумму' }).click()
  const retry = goal.getByRole('button', { name: 'Повторить команду' })
  await expect(retry).toBeVisible()
  expect(commands[0]).toMatchObject({ expected_sequence: sequence, target_kopecks: 20000, goal_id: id })
  expect(await owner.progress(id)).toMatchObject({ percent: 30, target_kopecks: '20000' })

  const second = await context.newPage()
  await second.goto('/')
  await visibleProgress(second, 'Книги', 30, 140)
  const updated = card(second, 'Книги')
  await updated.getByRole('button', { name: 'Изменить сумму цели' }).click()
  await updated.getByRole('textbox', { name: /^Сумма цели/ }).fill('120')
  await updated.getByRole('button', { name: 'Сохранить сумму' }).click()
  await visibleProgress(second, 'Книги', 50, 60)
  const latest = await owner.progress(id)

  await page.bringToFront()
  await retry.click()
  await expect(goal.getByRole('button', { name: 'Изменить сумму цели' })).toBeVisible()
  await visibleProgress(page, 'Книги', 50, 60)
  expect(commands).toHaveLength(2)
  expect(commands[1]).toEqual(commands[0])
  expect(receipts[1]).toEqual(receipts[0])
  expect(await owner.progress(id)).toEqual(latest)
  expect((await owner.state()).revision).toBe(revision)
})

test('за копейку до максимального порога остаются 99 процентов, сумма и прогресс не округляются', async ({ page, request }) => {
  const owner = await profile(request, 0)
  const goal = await owner.create('Накопления')
  const almost = Number.MAX_SAFE_INTEGER - 1
  await owner.change('reconcile', { amount: almost })
  await owner.change('allocate', { lines: [{ goal_id: goal, amount: almost }] })
  const before = await owner.state()
  await loginUI(page, owner.login)
  const item = card(page, 'Накопления')
  await item.getByRole('button', { name: 'Задать сумму цели' }).click()
  const input = item.getByRole('textbox', { name: /^Сумма цели/ })
  const save = item.getByRole('button', { name: 'Сохранить сумму' })
  await input.fill('90071992547409,92')
  await expect(save).toBeDisabled()
  await input.fill('90071992547409,91')
  await save.click()
  await expect(item.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '99')
  await expect(item.getByText('99%', { exact: true })).toBeVisible()
  await expect(item.getByText(/^Осталось накопить/)).toContainText(/0,01\s*₽/)
  await expect(item).not.toContainText('Цель достигнута')
  await expect(item.getByText(/^Из /)).toContainText(/90\s*071\s*992\s*547\s*409,91\s*₽/)
  expect(await owner.progress(goal)).toMatchObject({
    target_kopecks: '9007199254740991', remaining_kopecks: '1', percent: 99, reached: false,
  })
  expect((await owner.state()).revision).toBe(before.revision)
  await assertNoHorizontalOverflow(page)
})
