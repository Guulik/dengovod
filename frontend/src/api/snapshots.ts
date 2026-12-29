import type { ZodType } from 'zod'
import { addDays, differenceInCalendarDays, parseISO } from 'date-fns'
import { toApiDate } from '../lib/dates'
import { assertScope, budgetScope, storageFailure } from '../pwa/budgetIdentity'
import { transaction } from '../pwa/budgetDB'
import { ApiError, apiRequest } from './client'
import { assertCurrentSession, type Session } from './session'

export function completeInterval(days: { date: string }[], from: string, to: string) {
  const start = parseISO(from)
  return days.length > 0 && days.length === differenceInCalendarDays(parseISO(to), start) + 1 &&
    days.every((day, index) => day.date === toApiDate(addDays(start, index)))
}

const stamp = Symbol('snapshot')
export function snapshotTime(data: unknown, offline: boolean): number | undefined {
  const meta = (data as { [stamp]?: { at: number; local: boolean } } | undefined)?.[stamp]
  return meta && (offline || meta.local) ? meta.at : undefined
}

type Options = { session: Session; signal: AbortSignal }

// Only explicit read models opt in. Never cache a rejected mutation, a credential or arbitrary JSON.
export async function snapshotRequest<T extends object>(
  path: string, schema: ZodType<T>, options: Options, complete?: (data: T) => boolean,
): Promise<T> {
  const { session, signal } = options
  const scope = await budgetScope(session)
  if (!scope) return apiRequest(path, schema, options)
  const key = [scope.owner, scope.dataset, path]
  function check() {
    signal.throwIfAborted()
    assertCurrentSession(session)
    if (scope) assertScope(session, scope)
  }
  check()
  let value: T
  try {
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
  return Object.assign(value, { [stamp]: { local: false, at } })
}
