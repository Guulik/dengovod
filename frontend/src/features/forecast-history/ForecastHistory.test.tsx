import { webcrypto } from 'node:crypto'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Forecast } from '../../api/schemas'
import { useBudgetStatus } from '../../pwa/budgetIdentity'
import { usePwaState } from '../../pwa/state'
import { useAuthStore } from '../../stores/authStore'
import { deferred, userA, userB } from '../../test/fixtures'
import { ForecastHistory } from './ForecastHistory'
import { changeHistory, historyKey, readHistory, valuesOf } from './history'

const dataset = 'aaaa1111-1111-4111-8111-111111111111'
const scope = { owner: userA.id, dataset }
const sessionId = 27
const money = (amount: number) => ({ amount, currency: 'RUB' as const })
const value: Forecast = {
  current_balance: money(125000), money_for_life: money(-1),
  horizon_date: '2027-07-15', horizon_policy: 'CUSTOM_DATE', days_until_horizon: 4,
  required_remaining: money(75000), day_cost_remaining: money(50001), optional_remaining: money(333),
}
const forecast = (at: number, life = -1) => ({
  ...value, money_for_life: money(life), stamp: { ...scope, sessionId, at },
})
vi.mock('../../api/snapshots', () => ({ onlineSnapshot: (data?: { stamp: object }) => data?.stamp }))
let intersect: (visible: boolean) => void
let key: string

beforeEach(async () => {
  vi.stubGlobal('crypto', webcrypto)
  vi.stubGlobal('navigator', { onLine: true, locks: { request: async (_key: string, fn: () => void) => fn() } })
  vi.stubGlobal('IntersectionObserver', class {
    constructor(callback: (entries: { isIntersecting: boolean; intersectionRatio: number; target: Element }[]) => void) {
      intersect = visible => callback([{ isIntersecting: visible, intersectionRatio: visible ? 1 : 0, target: document.body }])
    }
    observe() {}
    disconnect() {}
  })
  localStorage.clear()
  useAuthStore.setState({ user: userA, token: userA.id, sessionId, dataset })
  usePwaState.setState({ offline: false })
  useBudgetStatus.setState({ identityError: false })
  key = await historyKey(scope)
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  useAuthStore.getState().logout()
  localStorage.clear()
})

it.each(['Выключить запись', 'Удалить историю'])('после смены вкладки выполняет «%s» при освобождении блокировки', async action => {
  render(<ForecastHistory forecast={forecast(1)} />)
  await enable()
  const lock = deferred<void>()
  vi.stubGlobal('navigator', { onLine: true, locks: { request: async (_name: string, apply: () => void) => {
    await lock.promise
    apply()
  } } })
  vi.spyOn(window, 'confirm').mockReturnValue(true)
  fireEvent.click(screen.getByRole('button', { name: action }))
  expect(readHistory(key)?.enabled).toBe(true)
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  await act(async () => lock.resolve())
  if (action === 'Удалить историю') expect(readHistory(key)).toBeNull()
  else expect(readHistory(key)?.enabled).toBe(false)
})

it('не забирает фокус у нового окна во время удаления', async () => {
  render(<><ForecastHistory forecast={forecast(1)} /><button type="button">Новая форма</button></>)
  await enable()
  const lock = deferred<void>()
  vi.stubGlobal('navigator', { onLine: true, locks: { request: async (_name: string, apply: () => void) => {
    await lock.promise
    apply()
  } } })
  vi.spyOn(window, 'confirm').mockReturnValue(true)
  fireEvent.click(screen.getByRole('button', { name: 'Удалить историю' }))
  const other = screen.getByRole('button', { name: 'Новая форма' })
  other.focus()
  await act(async () => lock.resolve())
  expect(readHistory(key)).toBeNull()
  expect(other).toHaveFocus()
})

async function enable() {
  fireEvent.click(screen.getByRole('button', { name: 'История прогноза' }))
  const start = screen.getByRole('button', { name: 'Включить историю' })
  await waitFor(() => expect(start).toBeEnabled())
  fireEvent.click(start)
  await screen.findByRole('button', { name: 'Выключить запись' })
}

it('изолирует профили и базы, хранит 30 наблюдений без копий UUID, комментариев и операций', async () => {
  expect(key).not.toContain(userA.id)
  expect(key).not.toBe(await historyKey({ ...scope, owner: userB.id }))
  expect(key).not.toBe(await historyKey({ ...scope, dataset: userB.id }))
  const server = { ...value, comment: 'Секрет', operation_id: 'id', token: userA.id }
  const save = (at: number, life: number) => changeHistory(key, at === 1 ? 'enable' : 'record',
    { ...valuesOf(server), life }, at, () => true)
  await save(1, 0)
  for (let n = 1; n <= 32; n++) await save(n + 1, n)
  await save(34, 32)
  await save(23, 999)
  const record = readHistory(key)
  expect(record?.entries).toHaveLength(30)
  expect(record?.entries.map(entry => entry.values.life)).toEqual(Array.from({ length: 30 }, (_, i) => 32 - i))
  const raw = localStorage.getItem(key)!
  expect(raw).not.toContain(userA.id)
  expect(raw).not.toMatch(/Секрет|operation_id|token|comment|optional_remaining/)
  await changeHistory(key, 'record', { ...valuesOf(value), life: 32, horizon: '2027-07-16' }, 35, () => true)
  expect(readHistory(key)?.entries[0].values.horizon).toBe('2027-07-16')
})

it('начинает с явного согласия, не записывает фоновую сводку и показывает точные суммы рядом', async () => {
  const { rerender } = render(<ForecastHistory forecast={forecast(1)} />)
  expect(localStorage.getItem(key)).toBeNull()
  await enable()
  expect(readHistory(key)?.entries).toHaveLength(1)
  rerender(<ForecastHistory forecast={forecast(2, 111)} />)
  await act(async () => intersect(false))
  expect(readHistory(key)?.entries).toHaveLength(1)
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  await act(async () => intersect(true))
  expect(readHistory(key)?.entries).toHaveLength(1)
  hidden.mockRestore()
  rerender(<ForecastHistory forecast={forecast(3, 12345)} />)
  await act(async () => intersect(true))
  const list = await screen.findByRole('combobox')
  expect(list.children).toHaveLength(2)
  expect(screen.getByRole('region')).toHaveTextContent('-0,01 ₽')
  expect(screen.getByRole('region')).toHaveTextContent('123,45 ₽')
  fireEvent.click(screen.getByRole('button', { name: 'Выключить запись' }))
  await screen.findByText(/Запись выключена/)
  await changeHistory(key, 'record', valuesOf(value), 4, () => true)
  expect(readHistory(key)?.entries).toHaveLength(2)
  const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
  const erase = screen.getByRole('button', { name: 'Удалить историю' })
  fireEvent.click(erase)
  expect(readHistory(key)?.entries).toHaveLength(2)
  fireEvent.click(erase)
  await waitFor(() => expect(readHistory(key)).toBeNull())
  expect(confirm).toHaveBeenCalledTimes(2)
  await changeHistory(key, 'record', valuesOf(value), 5, () => true)
  expect(readHistory(key)).toBeNull()
})

it('скрывает прежнюю сессию, локальный снимок и ответ до переподключения', async () => {
  const first = forecast(1)
  const { rerender } = render(<ForecastHistory forecast={first} />)
  await enable()
  act(() => usePwaState.setState({ offline: true }))
  expect(screen.queryByRole('region')).toBeNull()
  act(() => {
    usePwaState.setState({ offline: false })
    window.dispatchEvent(new Event('online'))
  })
  expect(screen.queryByRole('region')).toBeNull()
  rerender(<ForecastHistory forecast={value} />)
  expect(screen.queryByRole('region')).toBeNull()
  const second = forecast(Date.now() + 1000, 100)
  rerender(<ForecastHistory forecast={second} />)
  expect(screen.getByRole('region')).toBeVisible()
  act(() => useBudgetStatus.setState({ identityError: true }))
  expect(screen.queryByRole('region')).toBeNull()
  act(() => {
    useBudgetStatus.setState({ identityError: false })
    useAuthStore.setState({ dataset: userB.id })
  })
  expect(screen.queryByRole('region')).toBeNull()
  act(() => useAuthStore.setState({ dataset, user: userB }))
  expect(screen.queryByRole('region')).toBeNull()
  act(() => useAuthStore.setState({ user: userA, sessionId: sessionId + 1 }))
  expect(screen.queryByRole('region')).toBeNull()
  act(() => useAuthStore.getState().logout())
  expect(screen.queryByRole('region')).toBeNull()
  expect(readHistory(key)?.entries).toHaveLength(1)
})

it('отклоняет неизвестный формат и не перезаписывает его автоматически', async () => {
  localStorage.setItem(key, '{"unknown":true}')
  render(<ForecastHistory forecast={forecast(1)} />)
  fireEvent.click(screen.getByRole('button', { name: 'История прогноза' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('История недоступна')
  expect(localStorage.getItem(key)).toBe('{"unknown":true}')
})

it('отказывает после смены контекста и не выдаёт неудачную запись за успешную', async () => {
  await changeHistory(key, 'enable', valuesOf(value), 1, () => false)
  expect(readHistory(key)).toBeNull()
  render(<ForecastHistory forecast={forecast(1)} />)
  fireEvent.click(screen.getByRole('button', { name: 'История прогноза' }))
  const button = screen.getByRole('button', { name: 'Включить историю' })
  await waitFor(() => expect(button).toBeEnabled())
  vi.spyOn(localStorage, 'setItem').mockImplementationOnce(() => { throw new Error('Quota') })
  fireEvent.click(button)
  expect(await screen.findByRole('alert')).toHaveTextContent('История недоступна')
  expect(readHistory(key)).toBeNull()
})

it('при ожидании другой вкладки заново проверяет видимость сводки', async () => {
  const { rerender } = render(<ForecastHistory forecast={forecast(1)} />)
  await enable()
  const lock = deferred<void>()
  vi.stubGlobal('navigator', { onLine: true, locks: { request: async (_key: string, fn: () => void) => {
    await lock.promise
    fn()
  } } })
  rerender(<ForecastHistory forecast={forecast(2, 700)} />)
  await act(async () => {
    intersect(true)
    intersect(false)
    lock.resolve()
  })
  expect(readHistory(key)?.entries).toHaveLength(1)
})
