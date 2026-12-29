import { z } from 'zod'
import { forecastSchema, type Forecast } from '../../api/schemas'
import type { Scope } from '../../pwa/budgetIdentity'

const time = z.int().positive().max(253402300799999)
const metrics = z.strictObject({
  horizon: z.iso.date(),
  policy: forecastSchema.shape.horizon_policy,
  life: z.int(),
  free: z.int(),
  required: z.int(),
  days: z.int(),
})
const observation = z.strictObject({ at: time, values: metrics })
const history = z.strictObject({
  enabled: z.boolean(),
  latestResponse: time,
  entries: z.array(observation).min(1).max(30),
})

export type History = z.infer<typeof history>
export type Observation = z.infer<typeof observation>
export type Values = Observation['values']

// User UUIDs currently double as bearer tokens. Do not copy them into storage keys.
export async function historyKey(scope: Scope) {
  const encoded = new TextEncoder().encode(JSON.stringify([scope.owner, scope.dataset]))
  const bytes = new Uint8Array(await crypto.subtle.digest('SHA-256', encoded))
  return 'dengovod-forecast-v1-' + Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
}

export function valuesOf(forecast: Forecast): Values {
  return {
    horizon: forecast.horizon_date,
    policy: forecast.horizon_policy,
    life: forecast.money_for_life.amount,
    free: forecast.current_balance.amount,
    required: forecast.required_remaining.amount,
    days: forecast.day_cost_remaining.amount,
  }
}

export function readHistory(key: string): History | null {
  const raw = localStorage.getItem(key)
  return raw === null ? null : history.parse(JSON.parse(raw))
}

export type Action = 'enable' | 'record' | 'disable' | 'erase'

// Re-read under the cross-tab lock so a pending observation cannot re-enable a
// history another tab just stopped or erased.
export async function changeHistory(key: string, action: Action, values: Values, responseAt: number, active: () => boolean) {
  return navigator.locks.request(key, () => {
    if (!active()) return
    if (action === 'erase') {
      localStorage.removeItem(key)
      return
    }
    const prior = readHistory(key)
    if (action === 'disable') {
      if (prior?.enabled) localStorage.setItem(key, JSON.stringify({ ...prior, enabled: false }))
      return
    }
    if (action !== 'enable' && !prior?.enabled) return
    const latest = prior?.latestResponse ?? 0
    if (responseAt <= latest && prior?.enabled) return
    const entries = prior?.entries ?? []
    if (responseAt > latest && JSON.stringify(entries[0]?.values) !== JSON.stringify(values)) {
      entries.unshift({ at: Date.now(), values })
    }
    const updated = history.parse({ enabled: true, latestResponse: Math.max(responseAt, latest), entries: entries.slice(0, 30) })
    localStorage.setItem(key, JSON.stringify(updated))
  })
}
