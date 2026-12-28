import type { Occurrence, User } from '../api/schemas'

export const userA: User = { id: '11111111-1111-4111-8111-111111111111', login: 'A', created_at: '2026-11-01T00:00:00Z' }
export const userB: User = { ...userA, id: '22222222-2222-4222-8222-222222222222', login: 'B' }
const eventId = '33333333-3333-4333-8333-333333333333'
export const occurrenceFixture: Occurrence = {
  operation_id: `${eventId}:2026-11-15`, scheduled_date: '2026-11-15', version: '17',
  event_id: eventId, occurrence_date: '2026-11-15', status: 'PLANNED', effective_at: null,
  planned_goal_id: null, funded_goal_id: null,
  counts_toward_day_budget: false, series_deleted: false, plan_available: true, kind: 'INCOME', necessity: 'REQUIRED',
  amount: { amount: 870000, currency: 'RUB' }, category_id: null, comment: 'Зарплата',
}
export const receipt = { operation_id: occurrenceFixture.operation_id, version: '18', plan_restored: false }
export function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}
