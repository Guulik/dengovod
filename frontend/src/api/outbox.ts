import { z } from 'zod'
import { ApiError, apiRequest } from './client'
import type { OperationCommand } from './hooks'
import { moneySchema, operationReceiptSchema, planRangeFields } from './schemas'
import { assertCurrentSession, type Session } from './session'
import { ownerRange, transaction } from '../pwa/budgetDB'
import { assertScope, budgetScope, replaceDataset, storageFailure, useBudgetStatus, type Scope } from '../pwa/budgetIdentity'

type Create = Extract<OperationCommand, { action: 'create' }>
const payload = z.strictObject({
  command_id: z.uuid(), expected_dataset_id: z.uuid(), funding_aware: z.literal(true),
  plan: z.strictObject({
    ...planRangeFields, date: z.iso.date(), amount: moneySchema, goal_id: z.uuid().nullable(),
    kind: z.enum(['INCOME', 'EXPENSE']), necessity: z.enum(['REQUIRED', 'OPTIONAL']),
    category_id: z.uuid().nullable(), comment: z.string(),
  }),
  fact: z.strictObject({
    effective_at: z.iso.datetime(), goal_id: z.uuid().nullable(), counts_toward_day_budget: z.boolean(),
  }).optional(),
})
const entry = z.strictObject({
  format: z.literal(1), owner: z.uuid(), body: payload, created: z.number().int(),
  status: z.enum(['pending', 'unknown', 'rejected', 'changed']),
  reason: z.string().optional(),
})
export type Entry = z.infer<typeof entry>
export function parseQueue(values: unknown[], scope: Scope) {
  const entries: Entry[] = []
  let incompatible = false
  let changed = false
  for (const value of values) {
    const parsed = entry.safeParse(value)
    if (!parsed.success || parsed.data.owner !== scope.owner) incompatible = true
    else if (parsed.data.body.expected_dataset_id !== scope.dataset || parsed.data.status === 'changed') changed = true
    else entries.push(parsed.data)
  }
  return { entries: entries.sort((a, b) => a.created - b.created), incompatible, changed }
}

const changedEvent = 'dengovod-outbox'
// One channel per document. Local changes are already invalidated by the mutation.
let channel: BroadcastChannel | undefined
function notify(confirmed: boolean) {
  window.dispatchEvent(new Event(changedEvent))
  channel?.postMessage(confirmed ? 'confirmed' : 'refresh')
}
export function observeQueue(refresh: () => void, confirmed: () => void) {
  if (typeof BroadcastChannel !== 'undefined') channel ??= new BroadcastChannel(changedEvent)
  const onMessage = (event: MessageEvent) => {
    refresh()
    if (event.data === 'confirmed') confirmed()
  }
  channel?.addEventListener('message', onMessage)
  window.addEventListener(changedEvent, refresh)
  return () => {
    channel?.removeEventListener('message', onMessage)
    window.removeEventListener(changedEvent, refresh)
  }
}

export async function readQueue(session: Session, scope: Scope) {
  const values = await transaction('outbox', 'readonly', store => store.getAll(ownerRange(scope.owner)))
  assertScope(session, scope)
  return parseQueue(values, scope)
}

function key(item: Entry) {
  return [item.owner, item.body.expected_dataset_id, item.body.command_id]
}

async function write(item: Entry, remove = false) {
  try {
    if (remove) await transaction('outbox', 'readwrite', store => store.delete(key(item)))
    else await transaction('outbox', 'readwrite', store => store.put(item, key(item)))
  } catch {
    storageFailure()
    throw new ApiError(0, 'STORAGE', 'Не удалось записать данные на устройстве. Проверьте свободное место и доступ к хранилищу.')
  }
  notify(remove && item.status !== 'rejected')
}

function exclusive<T>(scope: Scope, action: () => Promise<T>): Promise<T> {
  return navigator.locks ? navigator.locks.request('dengovod-outbox-' + scope.owner, action) : action()
}

// The editor and the outbox must agree whether a new UUID could duplicate an effect.
export function uncertainOperation(error: unknown) {
  return !(error instanceof ApiError) || error.status >= 500 || error.status === 408 || error.status === 429 ||
    error.code === 'NETWORK_ERROR' || error.code === 'INVALID_RESPONSE'
}

export function rejectedStatus(error: unknown): Entry['status'] {
  if (uncertainOperation(error) || !(error instanceof ApiError) || error.status < 400 || error.status === 401) return 'unknown'
  return error.code === 'DATASET_CHANGED' ? 'changed' : 'rejected'
}

async function deliver(session: Session, scope: Scope, item: Entry) {
  assertScope(session, scope)
  if (item.owner !== scope.owner || item.body.expected_dataset_id !== scope.dataset) throw new Error('Wrong queue')
  // Even a page closed while fetch is pending must remember its outcome is uncertain.
  const attempt = { ...item, status: 'unknown' as const }
  if (item.status !== 'unknown') await write(attempt)
  assertScope(session, scope)
  let result
  try {
    result = await apiRequest('/operations/create', operationReceiptSchema, {
      method: 'POST', body: item.body, session, signal: AbortSignal.timeout(30000),
    })
  } catch (error) {
    const status = rejectedStatus(error)
    if (status === 'changed') replaceDataset(session, null)
    if (status !== 'unknown' && error instanceof ApiError) {
      await write({ ...item, status, reason: error.code })
    }
    throw error
  }
  // An undeleted receipt is safe to replay. Don't prompt for another new operation.
  await write(item, true).catch(storageFailure)
  return result
}

export async function createOperation(command: Create, session: Session) {
  assertCurrentSession(session)
  const { command_id, plan, fact } = command
  const body = { command_id, plan, fact, funding_aware: true as const }
  if (typeof indexedDB === 'undefined') {
    // Older browsers without offline support keep the original online-only path.
    return apiRequest('/operations/create', operationReceiptSchema, { method: 'POST', session, body })
  }
  const scope = await budgetScope(session)
  if (!scope || navigator.onLine && useBudgetStatus.getState().identityError) throw new ApiError(0, 'NO_SCOPE', 'Сначала подключитесь к серверу и обновите данные профиля.')
  return exclusive(scope, async () => {
    assertScope(session, scope)
    const item: Entry = {
      owner: scope.owner, format: 1, created: Date.now(), body: { ...body, expected_dataset_id: scope.dataset },
      status: navigator.onLine ? 'unknown' : 'pending',
    }
    await write(item)
    if (!navigator.onLine) throw new ApiError(0, 'QUEUED', 'Операция ожидает синхронизации.')
    return deliver(session, scope, item)
  })
}

export async function syncQueue(session: Session, scope: Scope, update: () => Promise<void>) {
  return exclusive(scope, async () => {
    const { entries } = await readQueue(session, scope)
    for (const item of entries) {
      if (!navigator.onLine) return
      if (item.status === 'rejected') continue
      try {
        await deliver(session, scope, item)
      } catch (error) {
        if (rejectedStatus(error) !== 'rejected') return
        continue
      }
      assertScope(session, scope)
      await update()
    }
  })
}

export async function dismissRejection(session: Session, scope: Scope, id: string) {
  return exclusive(scope, async () => {
    const { entries } = await readQueue(session, scope)
    const item = entries.find(row => row.body.command_id === id && row.status === 'rejected')
    if (item) await write(item, true)
  })
}
