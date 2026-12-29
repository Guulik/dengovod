import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { StrictMode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '../../stores/authStore'
import { deferred, userA, userB } from '../../test/fixtures'
import { CushionCalculator } from './CushionCalculator'

const fetchMock = vi.fn<typeof fetch>()
const launch = () => screen.getByRole('button', { name: 'На сколько хватит подушки?' })
const button = (name: string) => screen.getByRole('button', { name })
const calculate = () => button('Рассчитать')
const status = () => screen.getByRole('status')
const input = (name: RegExp) => screen.getByLabelText(name)
const fill = (name: RegExp, value: string) => fireEvent.change(input(name), { target: { value } })
const reserve = /^Сумма подушки/
const expenses = /^Расходы за 30 дней/
const manual = { full_days: '120', current_milestone: 90, next_milestone: 180, remaining_kopecks: '30000000' }
const thirty = { full_days: '30', current_milestone: 30, next_milestone: 90, remaining_kopecks: '30000000' }
const base = {
  full_days: 4, lower_bound: false, no_expenses: false, shortfall_date: '2026-07-14',
  deficit_kopecks: '100000', daily_kopecks: '500000', required_kopecks: '600000', purchase_kopecks: '0',
  payments: [{ name: 'Аренда', amount_kopecks: '600000' }], current_milestone: null, next_milestone: 7,
  remaining_kopecks: '300000', target_kopecks: '1300000', target_remaining_kopecks: '300000',
}
const calendar = { today: '2026-07-10', through: '2027-07-10', target_days: 7, base, scenario: null }

function openManual() {
  fireEvent.click(button('Свои расходы'))
  fill(reserve, '600 000')
  fill(expenses, '150000')
}

async function respond(data: unknown) {
  fetchMock.mockResolvedValueOnce(Response.json(data))
  await act(async () => { fireEvent.click(calculate()) })
}

let mounted: ReturnType<typeof render>
beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime('2026-07-10T09:00:00Z')
  useAuthStore.getState().setAuth('test-a', userA)
  vi.stubGlobal('fetch', fetchMock)
  mounted = render(<StrictMode><CushionCalculator /></StrictMode>)
  launch().focus()
  fireEvent.click(launch())
})
afterEach(() => {
  act(() => useAuthStore.getState().logout())
  fetchMock.mockReset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('calendar coverage', () => {
  it('starts empty without an anchor, shows the first uncovered day, cost breakdown and full target', async () => {
    expect(input(reserve)).toHaveFocus()
    expect(input(reserve)).toHaveValue('')
    expect(input(/^Срок/)).toHaveValue('90')
    expect(screen.queryByLabelText(expenses)).toBeNull()
    expect(calculate()).toBeDisabled()
    fill(reserve, '10000')
    for (const invalid of ['0', '1.1', '-1', '367']) {
      fill(/^Срок/, invalid)
      expect(calculate()).toBeDisabled()
    }
    fill(/^Срок/, '7')
    expect(fetchMock).not.toHaveBeenCalled()
    await respond(calendar)
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/calculators/cushion/calendar', expect.objectContaining({
      body: JSON.stringify({ reserve_kopecks: 1000000, target_days: 7 }),
    }))
    for (const text of ['4 полных дня', '14 июля 2026', 'Не хватает 1 000 ₽', 'Аренда', '6 000 ₽', '5 000 ₽', '7 дней нужно 13 000 ₽', 'Осталось накопить 3 000 ₽']) {
      expect(status()).toHaveTextContent(text)
    }
    expect(within(status()).getAllByRole('listitem')[0]).toHaveTextContent('следующий')
    fill(/^Срок/, '90')
    expect(status()).toBeEmptyDOMElement()
  })

  it('shows a lower bound for an empty calendar and no invented date', async () => {
    fill(reserve, '0')
    const zero = {
      ...base, full_days: 366, lower_bound: true, no_expenses: true, shortfall_date: null, deficit_kopecks: null,
      payments: [], daily_kopecks: '0', required_kopecks: '0', current_milestone: 180, next_milestone: null,
      remaining_kopecks: null, target_kopecks: '0', target_remaining_kopecks: '0',
    }
    await respond({ ...calendar, target_days: 90, base: zero })
    expect(status()).toHaveTextContent('Не менее 366 дней')
    expect(status()).toHaveTextContent('расходов нет')
    expect(status()).not.toHaveTextContent('Первая нехватка')
    expect(status()).toHaveTextContent('Все четыре рубежа пройдены')
  })

  it('compares a purchase with the same snapshot and restores the base without posting again', async () => {
    fill(reserve, '10 000')
    fireEvent.click(button('Что если'))
    expect(calculate()).toBeDisabled()
    fill(/^Сумма покупки/, '3000')
    for (const date of ['2026-07-09', '2027-07-11']) {
      fill(/^Дата покупки/, date)
      expect(calculate()).toBeDisabled()
    }
    fill(/^Дата покупки/, '2026-07-11')
    const original = {
      ...base, full_days: 10, shortfall_date: '2026-07-20', daily_kopecks: '1100000', required_kopecks: '0', payments: [],
      current_milestone: 7, next_milestone: 30, remaining_kopecks: '2000000', target_kopecks: '9000000', target_remaining_kopecks: '8000000',
    }
    const scenario = {
      ...original, full_days: 7, shortfall_date: '2026-07-17', daily_kopecks: '800000', purchase_kopecks: '300000',
      remaining_kopecks: '2300000', target_kopecks: '9300000', target_remaining_kopecks: '8300000',
    }
    await respond({ ...calendar, target_days: 90, base: original, scenario })
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual({
      reserve_kopecks: 1000000, target_days: 90, scenario: { purchase: { amount_kopecks: 300000, date: '2026-07-11' } },
    })
    expect(status()).toHaveTextContent('7 полных дней')
    expect(status()).toHaveTextContent('20 июля 2026 → 17 июля 2026')
    expect(status()).toHaveTextContent('На 3 дня раньше')
    fireEvent.click(button('Показать исходный расчёт'))
    expect(status()).toHaveTextContent('10 полных дней')
    fireEvent.click(button('Скрыть исходный расчёт'))
    fill(/^Другая сумма/, '5000')
    expect(status()).toBeEmptyDOMElement()
    fireEvent.click(button('Сбросить сценарий'))
    expect(status()).toHaveTextContent('10 полных дней')
    expect(status()).not.toHaveTextContent('17 июля')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    fireEvent.click(button('Что если'))
    fill(reserve, '10100')
    fireEvent.click(button('Сбросить сценарий'))
    expect(status()).toBeEmptyDOMElement()
  })

  it('allows only a replacement, cancels comparison on reset and ignores a late response', async () => {
    fill(reserve, '10000')
    fill(/^Срок/, '7')
    await respond(calendar)
    fireEvent.click(button('Что если'))
    fill(/^Другая сумма/, '0')
    const old = deferred<Response>()
    fetchMock.mockReturnValueOnce(old.promise)
    fireEvent.click(calculate())
    expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body)).scenario).toEqual({ reserve_kopecks: 0 })
    fireEvent.click(button('Сбросить сценарий'))
    expect(fetchMock.mock.calls[1][1]?.signal?.aborted).toBe(true)
    await act(async () => old.resolve(Response.json({ ...calendar, scenario: base })))
    expect(status()).toHaveTextContent('4 полных дня')
    expect(status()).not.toHaveTextContent('Что если')
  })

  it('combines a replacement and purchase on the final date and shows the horizon as a bound', async () => {
    fill(reserve, '10000')
    fill(/^Срок/, '366')
    fireEvent.click(button('Что если'))
    fill(/^Другая сумма/, '373000')
    fill(/^Сумма покупки/, '1000')
    fill(/^Дата покупки/, '2027-07-10')
    const scenario = {
      ...base, full_days: 366, lower_bound: true, shortfall_date: null, deficit_kopecks: null, payments: [],
      daily_kopecks: '36600000', purchase_kopecks: '100000', current_milestone: 180, next_milestone: null,
      remaining_kopecks: null, target_kopecks: '37300000', target_remaining_kopecks: '0',
    }
    await respond({ ...calendar, target_days: 366, base: { ...base, target_kopecks: '37200000', target_remaining_kopecks: '36200000' }, scenario })
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual({
      reserve_kopecks: 1000000, target_days: 366,
      scenario: { reserve_kopecks: 37300000, purchase: { date: '2027-07-10', amount_kopecks: 100000 } },
    })
    expect(status()).toHaveTextContent('минимум на 362 дня больше')
    expect(status()).toHaveTextContent('Не менее 366 дней')
    expect(status()).toHaveTextContent('На 366 дней нужно 373 000 ₽')
    expect(status()).not.toHaveTextContent('позже')
  })

  it('rejects missing data, inconsistent coverage and a different target', async () => {
    fill(reserve, '10000')
    fill(/^Срок/, '7')
    for (const invalid of [{ ...calendar, target_days: 8 }, { ...calendar, base: { ...base, lower_bound: true } },
      { ...calendar, base: { ...base, deficit_kopecks: null } }, { ...calendar, scenario: base }]) {
      await respond(invalid)
      expect(status()).toBeEmptyDOMElement()
      expect(screen.getByRole('alert')).toBeVisible()
    }
  })
})

describe('manual coverage', () => {
  it('submits exactly two amounts by explicit command, marks all four steps and clears on edit', async () => {
    const local = vi.spyOn(localStorage, 'setItem')
    const tab = vi.spyOn(Storage.prototype, 'setItem')
    openManual()
    expect(input(reserve)).toHaveAttribute('autocomplete', 'off')
    expect(input(expenses)).toHaveAttribute('autocomplete', 'off')
    expect(fetchMock).not.toHaveBeenCalled()
    await respond(manual)
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith('/api/v1/calculators/cushion', expect.objectContaining({
      method: 'POST', cache: 'no-store', redirect: 'error', headers: { 'Content-Type': 'application/json', Authorization: 'Bearer test-a' },
      body: JSON.stringify({ reserve_kopecks: 60000000, expenses_30d_kopecks: 15000000 }),
    }))
    expect(status()).toHaveTextContent('120 полных дней')
    expect(status()).toHaveTextContent('Не хватает 300 000 ₽')
    const steps = within(status()).getAllByRole('listitem')
    expect(steps.map(step => step.textContent)).toEqual(['7 дней, пройден', '30 дней, пройден', '90 дней, текущий', '180 дней, следующий'])
    expect(steps[2]).toHaveAttribute('aria-current', 'step')
    for (const value of ['', '0', '-0', '-1', '1,002', '1 00', '1e2', '90071992547409,92']) {
      fill(expenses, value)
      expect(calculate()).toBeDisabled()
      expect(status()).toBeEmptyDOMElement()
    }
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(local).not.toHaveBeenCalled()
    expect(tab).not.toHaveBeenCalled()
  })

  it('changes milestones in both directions for a kopeck', async () => {
    openManual()
    const below = { full_days: '29', current_milestone: 7, next_milestone: 30, remaining_kopecks: '1' }
    for (const amount of ['149 999,99', '150000', '149999.99']) {
      fill(reserve, amount)
      expect(status()).toBeEmptyDOMElement()
      await respond(amount === '150000' ? thirty : below)
      expect(status()).toHaveTextContent(amount === '150000' ? '30 полных дней' : 'Не хватает 0,01 ₽')
      expect(JSON.parse(String(fetchMock.mock.lastCall?.[1]?.body)).reserve_kopecks).toBe(amount === '150000' ? 15000000 : 14999999)
    }
  })

  it('accepts an empty reserve of zero, never substitutes it for an empty field', async () => {
    openManual()
    fill(reserve, '')
    expect(calculate()).toBeDisabled()
    fill(reserve, '0')
    fill(expenses, '0,31')
    await respond({ full_days: '0', current_milestone: null, next_milestone: 7, remaining_kopecks: '8' })
    expect(status()).toHaveTextContent('0 полных дней')
    expect(status()).not.toHaveTextContent('Текущий рубеж')
    expect(status()).toHaveTextContent('Не хватает 0,08 ₽')
  })

  it('keeps every digit of large day and currency strings', async () => {
    openManual()
    fill(reserve, '90 071 992 547 409,91')
    fill(expenses, '0,01')
    await respond({ full_days: '270215977642229730', current_milestone: 180, next_milestone: null, remaining_kopecks: null })
    expect(status()).toHaveTextContent('270 215 977 642 229 730 полных дней')
    expect(fetchMock.mock.calls[0][1]?.body).toContain('9007199254740991')
    fill(expenses, '90071992547409.91')
    await respond({ ...thirty, remaining_kopecks: '18014398509481982' })
    expect(status()).toHaveTextContent('180 143 985 094 819,82 ₽')
  })

  it('preserves values on failures, never echoes or logs malformed responses and retries only on submit', async () => {
    const log = vi.spyOn(console, 'error')
    openManual()
    for (const invalid of [{ ...manual, full_days: '0120' }, { ...manual, remaining_kopecks: 1 },
      { ...manual, next_milestone: 30 }, { ...manual, unexpected: 'private' }]) {
      await respond(invalid)
      expect(screen.getByRole('alert')).not.toHaveTextContent('private')
      expect(status()).toBeEmptyDOMElement()
    }
    fetchMock.mockRejectedValueOnce(new TypeError('offline'))
    fireEvent.click(calculate())
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Не удалось'))
    expect(log).not.toHaveBeenCalled()
    expect(input(reserve)).toHaveValue('600 000')
    await respond(manual)
    expect(status()).toHaveTextContent('120 полных дней')
  })
})

describe('session, keyboard and stale results', () => {
  it('discards a request even if the same values return and ignores an older response after a newer success', async () => {
    openManual()
    for (const repeat of [false, true]) {
      const old = deferred<Response>()
      fetchMock.mockReturnValueOnce(old.promise)
      fireEvent.click(calculate())
      fireEvent.click(calculate())
      expect(status()).toHaveTextContent('Рассчитываем')
      fill(reserve, '1')
      fill(reserve, repeat ? '150000' : '600 000')
      if (repeat) await respond(thirty)
      await act(async () => old.resolve(Response.json(manual)))
      if (repeat) expect(status()).toHaveTextContent('30 полных дней')
      else expect(status()).toBeEmptyDOMElement()
    }
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it.each(['close', 'logout', 'mode'])('aborts and clears values after %s', async action => {
    openManual()
    const old = deferred<Response>()
    fetchMock.mockReturnValueOnce(old.promise)
    fireEvent.click(calculate())
    if (action === 'logout') act(() => useAuthStore.getState().setAuth('test-b', userB))
    if (action === 'close') {
      // jsdom groups compound selectors by element type. Test entry and Escape here.
      const dialog = screen.getByRole('dialog')
      dialog.focus()
      fireEvent.keyDown(dialog, { key: 'Tab' })
      expect(button('Закрыть')).toHaveFocus()
      fireEvent.keyDown(button('Закрыть'), { key: 'Escape' })
      expect(launch()).toHaveFocus()
    }
    if (action === 'mode') fireEvent.click(button('По календарю'))
    else fireEvent.click(launch())
    expect(fetchMock.mock.calls[0][1]?.signal?.aborted).toBe(true)
    fireEvent.click(button('Свои расходы'))
    await act(async () => old.resolve(Response.json(manual)))
    expect(input(reserve)).toHaveValue('')
    expect(input(expenses)).toHaveValue('')
    expect(status()).toBeEmptyDOMElement()
  })
})

it('clears the result and pending request at midnight while keeping the amount', async () => {
  fill(reserve, '10000')
  fill(/^Срок/, '7')
  await respond(calendar)
  expect(screen.getByRole('region', { name: 'Результат расчёта' })).toHaveFocus()
  fireEvent.click(button('Что если'))
  fill(/^Другая сумма/, '5000')
  const response = deferred<Response>()
  fetchMock.mockReturnValueOnce(response.promise)
  fireEvent.click(calculate())
  mounted.rerender(<StrictMode><CushionCalculator financialDate="2026-07-11" /></StrictMode>)
  expect(fetchMock.mock.calls.at(-1)?.[1]?.signal?.aborted).toBe(true)
  await act(async () => response.resolve(Response.json(calendar)))
  fireEvent.click(button('Сбросить сценарий'))
  expect(input(reserve)).toHaveValue('10000')
  expect(screen.getByText(/Начался новый день/)).toBeVisible()
  expect(screen.queryByText(/Первая нехватка/)).toBeNull()
})

it('explains calendar limits separately from invalid input', async () => {
  fill(reserve, '1000')
  fetchMock.mockResolvedValueOnce(Response.json({ error: { code: 'VALIDATION_ERROR', message: 'limit', details: [{ field: 'range', message: 'range' }] } }, { status: 400 }))
  await act(async () => { fireEvent.click(calculate()) })
  expect(screen.getByRole('alert')).toHaveTextContent('Свои расходы')
})

it('removes an earlier estimate after the calendar revision changes in another tab', async () => {
  fill(reserve, '10000')
  fill(/^Срок/, '7')
  await respond(calendar)
  mounted.rerender(<StrictMode><CushionCalculator calendarVersion="10" dayCost={{ currency: 'RUB', amount: 100000 }} /></StrictMode>)
  expect(screen.getByText(/Изменился календарь/)).toBeVisible()
  expect(input(reserve)).toHaveFocus()
  expect(input(reserve)).toHaveValue('10000')
  expect(screen.queryByText(/Первая нехватка/)).toBeNull()
})

it('uses exactly one goal, even with duplicate names, rejects a negative reserve and never silently switches to cash', async () => {
  const goal = { id: userA.id, name: 'Запас', balance: { amount: 1000000, currency: 'RUB' as const }, forecast: null, archived_at: null }
  const other = { ...goal, id: userB.id, balance: { ...goal.balance, amount: -1 } }
  mounted.rerender(<StrictMode><CushionCalculator goals={[goal, other]} /></StrictMode>)
  fill(/^Срок/, '7')
  fill(/^Источник подушки/, other.id)
  expect(calculate()).toBeDisabled()
  fill(/^Источник подушки/, goal.id)
  expect(screen.queryByLabelText(reserve)).toBeNull()
  await respond({ ...calendar, reserve_kopecks: '1000000' })
  expect(JSON.parse(fetchMock.mock.calls[0][1]?.body as string)).toEqual({ target_days: 7, goal_id: goal.id })
  expect(status()).toHaveTextContent('10 000 ₽')
  mounted.rerender(<StrictMode><CushionCalculator goals={[other]} calendarVersion="2" /></StrictMode>)
  expect(calculate()).toBeDisabled()
  expect(screen.queryByText(/На момент расчёта в цели/)).toBeNull()
  expect(screen.queryByLabelText(reserve)).toBeNull()
})

it('does not resurrect a previously valid goal after the server rejects the source', async () => {
  const goal = { id: userA.id, name: 'Цель', balance: { amount: 1000000, currency: 'RUB' as const }, forecast: null, archived_at: null }
  mounted.rerender(<StrictMode><CushionCalculator goals={[goal]} /></StrictMode>)
  fill(/^Срок/, '7')
  fill(/^Источник подушки/, goal.id)
  await respond({ ...calendar, reserve_kopecks: '1000000' })
  fireEvent.click(button('Что если'))
  fill(/^Другая сумма/, '5000')
  fetchMock.mockResolvedValueOnce(Response.json({ error: { code: 'NEGATIVE_GOAL_BALANCE', message: 'negative' } }, { status: 409 }))
  await act(async () => { fireEvent.click(calculate()) })
  expect(screen.getByRole('alert')).toHaveTextContent(/Проверьте/)
  fireEvent.click(button('Сбросить сценарий'))
  expect(status()).toBeEmptyDOMElement()
  expect(screen.queryByText(/На момент расчёта в цели/)).toBeNull()
})
