import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { z } from 'zod'
import { createElement, type ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, renderHook, screen, waitFor } from '@testing-library/react'
import { useCalendar, useForecast } from './hooks'
import { ApiError } from './client'
import { createOperation, parseQueue, rejectedStatus, syncQueue, type Entry } from './outbox'
import { completeInterval, onlineSnapshot, snapshotRequest, snapshotTime } from './snapshots'
import { useOperationCommand } from '../features/events/useOperationCommand'
import { OfflineBudget } from '../pwa/OfflineBudget'
import { budgetScope, replaceDataset } from '../pwa/budgetIdentity'
import { currentSession } from './session'
import { useAuthStore } from '../stores/authStore'
import { deferred, receipt, userA, userB } from '../test/fixtures'

const db = vi.hoisted(() => new Map<string, unknown>())
const write = vi.hoisted(() => vi.fn((item, key) => db.set(JSON.stringify(key), structuredClone(item))))
vi.mock('../pwa/budgetDB', () => ({
  transaction: async (_store: string, _mode: string, run: (store: unknown) => unknown) => run({
    put: write, get: (key: unknown) => db.get(JSON.stringify(key)), getAll: () => [...db.values()],
    delete: (key: unknown) => db.delete(JSON.stringify(key)),
  }),
  purgeSnapshots: async () => undefined,
  ownerRange: () => undefined,
}))

const scope = { owner: userA.id, dataset: '11111111-2222-4111-8111-111111111111' }
const command = {
  action: 'create' as const, command_id: '11111111-3333-4111-8111-111111111111',
  plan: { amount: { amount: 12001, currency: 'RUB' as const }, comment: 'Чай', goal_id: null,
    category_id: null, date: '2026-02-27', necessity: 'REQUIRED' as const, kind: 'EXPENSE' as const },
  fact: { goal_id: null, effective_at: '2026-02-27T20:59:59.999Z', counts_toward_day_budget: true },
}
const item: Entry = {
  format: 1, owner: scope.owner, created: 100, status: 'pending',
  body: { command_id: command.command_id, plan: command.plan, fact: command.fact, expected_dataset_id: scope.dataset, funding_aware: true },
}
const fetchMock = vi.fn()
function online(value: boolean) { vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(value) }

beforeEach(() => {
  db.clear()
  write.mockClear()
  fetchMock.mockReset()
  vi.stubGlobal('indexedDB', {})
  vi.stubGlobal('fetch', fetchMock)
  vi.stubGlobal('BroadcastChannel', undefined)
  useAuthStore.getState().setAuth('token-a', userA)
  useAuthStore.setState({ dataset: scope.dataset })
  online(false)
})
afterEach(() => {
  useAuthStore.getState().logout()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('финансовый снимок устройства', () => {
  it('проверяет каждый день, включая високосный и границы месяца', () => {
    const complete = (dates: string[]) => completeInterval(dates.map(date => ({ date })), '2028-02-28', '2028-03-01')
    expect(complete(['2028-02-28', '2028-02-29', '2028-03-01'])).toBe(true)
    expect(complete(['2028-02-28', '2028-03-01'])).toBe(false)
    expect(complete(['2028-02-28', '2028-02-28', '2028-03-01'])).toBe(false)
    expect(complete(['2028-02-28', '2028-03-01', '2028-02-29'])).toBe(false)
  })
  it('не заменяет полный снимок частичным и не помечает копию как свежий ответ', async () => {
    online(true)
    const session = currentSession()
    const schema = z.object({ days: z.array(z.object({ date: z.string() })) })
    const options = { session, signal: new AbortController().signal }
    const load = () => snapshotRequest('/calendar', schema, options,
      value => completeInterval(value.days, '2026-02-28', '2026-03-01'))
    const valid = { days: [{ date: '2026-02-28' }, { date: '2026-03-01' }] }
    fetchMock.mockResolvedValueOnce(Response.json({ user_id: scope.owner, dataset_id: scope.dataset }))
      .mockResolvedValueOnce(Response.json(valid))
      .mockResolvedValueOnce(Response.json({ user_id: scope.owner, dataset_id: scope.dataset }))
      .mockResolvedValueOnce(Response.json({ days: [valid.days[0]] }))
    const original = await load()
    expect(snapshotTime(original, false)).toBeUndefined()
    await expect(load()).rejects.toMatchObject({ code: 'INVALID_RESPONSE' })
    online(false)
    const copy = await load()
    expect(copy.days).toEqual(valid.days)
    expect(snapshotTime(copy, false)).toBe(snapshotTime(original, true))
    expect(onlineSnapshot(copy)).toBeUndefined()
    expect(onlineSnapshot(original)).toEqual({ ...scope, at: snapshotTime(original, true), sessionId: session.sessionId })
    expect(write).toHaveBeenCalledOnce()
  })
  it('не использует данные другого профиля при несовпадении токена и UUID', async () => {
    online(true)
    fetchMock.mockResolvedValueOnce(Response.json({ user_id: userB.id, dataset_id: scope.dataset }))
    await expect(budgetScope(currentSession())).rejects.toMatchObject({ name: 'AbortError' })
    expect(useAuthStore.getState().token).toBeNull()
  })
})

describe('доставка команды создания', () => {
  it('не записывает неизвестный формат, чужую команду или изменённый набор', () => {
    const queue = parseQueue([{ ...item, format: 2 }, { ...item, owner: userB.id },
      { ...item, body: { ...item.body, expected_dataset_id: userB.id } }], scope)
    expect(queue).toEqual({ entries: [], incompatible: true, changed: true })
  })
  it('без идентификатора не сохраняет команду и не отправляет её', async () => {
    useAuthStore.setState({ dataset: null })
    await expect(createOperation(command, currentSession())).rejects.toMatchObject({ code: 'NO_SCOPE' })
    expect(write).not.toHaveBeenCalled()
    expect(fetchMock).not.toHaveBeenCalled()
  })
  it('при отказе хранилища сохраняет возможность исправления без отправки POST', async () => {
    online(true)
    fetchMock.mockResolvedValueOnce(Response.json({ user_id: scope.owner, dataset_id: scope.dataset }))
    write.mockImplementationOnce(() => { throw new DOMException('Нет места', 'QuotaExceededError') })
    await expect(createOperation(command, currentSession())).rejects.toMatchObject({ code: 'STORAGE' })
    expect(fetchMock).toHaveBeenCalledOnce()
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/sync/identity')
  })
  it('сохраняет тело до отправки и удаляет запись только по квитанции', async () => {
    const session = currentSession()
    const update = vi.fn()
    await expect(createOperation(command, session)).rejects.toMatchObject({ code: 'QUEUED' })
    expect(fetchMock).not.toHaveBeenCalled()
    expect([...db.values()]).toMatchObject([{ status: 'pending', body: item.body }])
    expect(JSON.stringify([...db.values()])).not.toContain('token-a')
    online(true)
    fetchMock.mockRejectedValueOnce(new TypeError('connection reset')).mockResolvedValueOnce(Response.json(receipt))
    await syncQueue(session, scope, update)
    expect([...db.values()]).toMatchObject([{ status: 'unknown' }])
    expect(update).not.toHaveBeenCalled()
    await syncQueue(session, scope, update)
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual(item.body)
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual(item.body)
    expect(db.size).toBe(0)
    expect(update).toHaveBeenCalledOnce()
  })
  it('при запоздалой квитанции и смене профиля оставляет A только его запись', async () => {
    const session = currentSession()
    await expect(createOperation(command, session)).rejects.toMatchObject({ code: 'QUEUED' })
    online(true)
    const late = deferred<Response>()
    fetchMock.mockReturnValueOnce(late.promise)
    const sync = syncQueue(session, scope, vi.fn())
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledOnce())
    useAuthStore.getState().setAuth('token-b', userB)
    useAuthStore.setState({ dataset: scope.dataset })
    late.resolve(Response.json(receipt))
    await sync
    await syncQueue(currentSession(), { ...scope, owner: userB.id }, vi.fn())
    expect(fetchMock).toHaveBeenCalledOnce()
    expect(db.size).toBe(1)
  })
  it.each([
    [401, 'UNAUTHORIZED', 'unknown'], [409, 'DATASET_CHANGED', 'changed'],
    [400, 'VALIDATION_ERROR', 'rejected'], [409, 'COMMAND_ID_REUSED', 'rejected'],
    [408, 'UNKNOWN_ERROR', 'unknown'], [429, 'UNKNOWN_ERROR', 'unknown'],
    [503, 'UNKNOWN_ERROR', 'unknown'], [200, 'INVALID_RESPONSE', 'unknown'],
  ] as const)('классифицирует %s %s', (status, code, state) => {
    expect(rejectedStatus(new ApiError(status, code, 'Ошибка'))).toBe(state)
  })
})

describe('смена базы в открытой сессии', () => {
  it('после 409 очищает идентификатор до любой следующей попытки и не переносит команду на новую базу', async () => {
    online(true)
    const session = currentSession()
    fetchMock.mockResolvedValueOnce(Response.json({ user_id: scope.owner, dataset_id: scope.dataset }))
      .mockResolvedValueOnce(Response.json({ error: { code: 'DATASET_CHANGED', message: 'База изменилась' } }, { status: 409 }))
    await expect(createOperation(command, session)).rejects.toMatchObject({ code: 'DATASET_CHANGED' })
    expect(useAuthStore.getState().dataset).toBeNull()
    expect([...db.values()]).toMatchObject([{ status: 'changed', body: item.body }])
    await expect(createOperation(command, session)).rejects.toMatchObject({ name: 'AbortError' })
    online(false)
    await expect(createOperation(command, currentSession())).rejects.toMatchObject({ code: 'NO_SCOPE' })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    online(true)
    fetchMock.mockResolvedValueOnce(Response.json({ user_id: scope.owner, dataset_id: userB.id }))
    const next = await budgetScope(currentSession())
    expect(next?.dataset).toBe(userB.id)
    await syncQueue(currentSession(), next!, vi.fn())
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('повторное чтение обнаруживает восстановление без выхода или сетевого события', async () => {
    online(true)
    const session = currentSession()
    const schema = z.object({ balance: z.number() })
    const load = () => snapshotRequest('/balance', schema, { session, signal: new AbortController().signal })
    fetchMock.mockResolvedValueOnce(Response.json({ user_id: scope.owner, dataset_id: scope.dataset }))
      .mockResolvedValueOnce(Response.json({ balance: 10000 }))
      .mockResolvedValueOnce(Response.json({ user_id: scope.owner, dataset_id: userB.id }))
    expect((await load()).balance).toBe(10000)
    await expect(load()).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetchMock.mock.calls[2][0]).toBe('/api/v1/sync/identity')
    expect(write).toHaveBeenCalledOnce()
    expect(useAuthStore.getState().dataset).toBe(userB.id)
  })
})

it('находит локальные операции без итогов при отсутствии полного календаря после перезапуска', async () => {
  const date = '2026-02-27'
  const path = '/calendar?view=operations&from=' + date + '&to=' + date
  const day = { date, day_cost: { amount: 400, currency: 'RUB' }, events: [] }
  db.set(JSON.stringify([scope.owner, scope.dataset, path]), {
    at: 1000, format: 1, value: { version: '7', summary: null, days: [day] },
  })
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const hook = renderHook(() => useCalendar(date, date), {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  })
  await waitFor(() => expect(hook.result.current.data?.days).toEqual([day]))
  expect(hook.result.current.reason).toBe('saved-operations')
  expect(hook.result.current.data?.summary).toBeNull()
  expect(fetchMock).not.toHaveBeenCalled()
  hook.unmount()
  client.clear()
})

it('React Query сохраняет происхождение прогноза при равных суммах и смене источника', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const money = { amount: 0, currency: 'RUB' }
  const forecast = {
    current_balance: money, money_for_life: money, horizon_date: '2026-02-28',
    horizon_policy: 'END_OF_MONTH', required_remaining: money, day_cost_remaining: money,
    optional_remaining: money, days_until_horizon: 1,
  }
  fetchMock.mockImplementation(async (path: string) => Response.json(path === '/api/v1/forecast'
    ? forecast : { user_id: scope.owner, dataset_id: scope.dataset }))
  online(true)
  const hook = renderHook(useForecast, {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  })
  await waitFor(() => expect(onlineSnapshot(hook.result.current.data)).toMatchObject(scope))
  online(false)
  const local = await hook.result.current.refetch()
  expect(local.data?.current_balance).toEqual(money)
  expect(onlineSnapshot(local.data)).toBeUndefined()
  online(true)
  const refreshed = await hook.result.current.refetch()
  expect(onlineSnapshot(refreshed.data)).toMatchObject({ ...scope, sessionId: currentSession().sessionId })
  hook.unmount()
  client.clear()
})

it.each([408, 429])('локальный сбой при повторе после %i не разрешает ввести новый UUID', async status => {
  online(true)
  const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  const hook = renderHook(useOperationCommand, {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  })
  const identity = () => Response.json({ user_id: scope.owner, dataset_id: scope.dataset })
  fetchMock.mockResolvedValueOnce(identity()).mockResolvedValueOnce(new Response('', { status }))
    .mockResolvedValueOnce(new Response('', { status: 503 }))
    .mockResolvedValueOnce(identity()).mockResolvedValueOnce(identity()).mockResolvedValueOnce(Response.json(receipt))
  const send = async () => {
    await act(async () => { await hook.result.current.send(command) })
  }
  await send()
  await waitFor(() => expect(hook.result.current.retry).toBe(command))
  await send()
  expect(hook.result.current.retry).toBe(command)
  write.mockImplementationOnce(() => { throw new DOMException('Недоступно', 'QuotaExceededError') })
  await send()
  expect(hook.result.current.retry).toBe(command)
  await act(async () => { await hook.result.current.send({ ...command, command_id: userB.id }) })
  expect(fetchMock).toHaveBeenCalledTimes(4)
  await send()
  expect(hook.result.current.retry).toBeUndefined()
  const posts = fetchMock.mock.calls.filter(([, options]) => options.method === 'POST')
  expect(posts).toHaveLength(2)
  expect(posts[1][1].body).toBe(posts[0][1].body)
  hook.unmount()
  client.clear()
})

it('предупреждает о закрытии формы при смене базы без записей в очереди', async () => {
  const client = new QueryClient()
  replaceDataset(currentSession(), userB.id)
  const view = render(createElement(QueryClientProvider, { client }, createElement(OfflineBudget)))
  expect(await screen.findByRole('alert')).toHaveTextContent('База изменилась. Прежние формы закрыты.')
  expect(screen.queryByText(/Операции на устройстве/)).not.toBeInTheDocument()
  view.unmount()
  client.clear()
})
