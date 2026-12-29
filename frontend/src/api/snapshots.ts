import type { ZodType } from 'zod'
import { addDays, differenceInCalendarDays, parseISO } from 'date-fns'
import { toApiDate } from '../lib/dates'
import { assertScope, budgetScope, storageFailure, useBudgetStatus } from '../pwa/budgetIdentity'
import { transaction } from '../pwa/budgetDB'
import { ApiError, apiRequest } from './client'
import type { Session } from './session'

export function completeInterval(days: { date: string }[], from: string, to: string) {
  const start = parseISO(from)
  return days.length > 0 && days.length === differenceInCalendarDays(parseISO(to), start) + 1 &&
    days.every((day, index) => day.date === toApiDate(addDays(start, index)))
}

const stamp = Symbol('snapshot')
type OnlineSnapshot = { at: number; owner: string; dataset: string; sessionId: number }
type Stamp = ({ local: false } & OnlineSnapshot) | { local: true; at: number }
const metadata = (data: unknown) => (data as { [stamp]?: Stamp } | undefined)?.[stamp]

export function onlineSnapshot(data: unknown): OnlineSnapshot | undefined {
  const meta = metadata(data)
  if (meta?.local !== false) return
  const { at, owner, dataset, sessionId } = meta
  return { at, owner, dataset, sessionId }
}

export function snapshotTime(data: unknown, offline: boolean): number | undefined {
  const meta = metadata(data)
  return meta && (offline || meta.local) ? meta.at : undefined
}

type Options = { session: Session; signal: AbortSignal }

// Only explicit read models opt in. Never cache a rejected mutation, a credential or arbitrary JSON.
export async function snapshotRequest<T extends object>(
  path: string, schema: ZodType<T>, options: Options, complete?: (data: T) => boolean,
): Promise<T> {
  const { session, signal } = options
  const scope = await budgetScope(session)
  if (!scope) {
    if (useBudgetStatus.getState().identityError) throw new ApiError(0, 'NO_SCOPE', 'Не удалось проверить данные профиля.')
    return apiRequest(path, schema, options)
  }
  const key = [scope.owner, scope.dataset, path]
  const check = () => {
    signal.throwIfAborted()
    assertScope(session, scope)
  }
  check()
  let value: T
  try {
    if (useBudgetStatus.getState().identityError) throw new ApiError(0, 'NETWORK_ERROR', 'Нет связи с сервером.')
    value = await apiRequest(path, schema, options)
    if (complete && !complete(value)) throw new ApiError(200, 'INVALID_RESPONSE', 'Сервер вернул неполный календарь.')
  } catch (error) {
    check()
    if (!(error instanceof ApiError) || !['OFFLINE', 'NETWORK_ERROR'].includes(error.code)) throw error
    const saved = await transaction('snapshots', 'readonly', store => store.get(key)).catch(storageFailure)
    check()
    const parsed = schema.safeParse(saved?.value)
    if (saved?.format === 1 && Number.isSafeInteger(saved.at) && parsed.success && (!complete || complete(parsed.data))) {
      return Object.assign(parsed.data, { [stamp]: { local: true, at: saved.at } })
    }
    if (complete) throw new ApiError(0, 'NO_SNAPSHOT', 'Этот период не сохранён на устройстве. Откройте его при подключении к сети.')
    throw error
  }
  check()
  const at = Date.now()
  await transaction('snapshots', 'readwrite', store => {
    check()
    return store.put({ format: 1, value, at }, key)
  }).catch(() => { check(); storageFailure() })
  check()
  return Object.assign(value, { [stamp]: { local: false, at, ...scope, sessionId: session.sessionId } })
}
