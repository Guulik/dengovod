import { z } from 'zod'
import { apiRequest } from './client'
import type { Session } from './session'

const path = '/savings/plan'
const digits = z.string().regex(/^(0|[1-9]\d*)$/)
const signed = z.string().regex(/^(0|-?[1-9]\d*)$/)
const input = digits.refine(value => value !== '0' && BigInt(value) <= BigInt(Number.MAX_SAFE_INTEGER))
const estimate = z.object({
  start_date: z.iso.date(),
  contributions: z.int().nonnegative(),
  remaining_kopecks: digits,
  monthly_kopecks: digits.nullable(),
  status: z.enum(['monthly', 'lump_sum', 'due_today', 'overdue', 'reached']),
}).refine(row => {
  if (row.status === 'reached') return row.remaining_kopecks === '0' && row.monthly_kopecks === '0'
  if (row.remaining_kopecks === '0') return false
  if (row.status === 'monthly') return row.contributions > 0 && !!row.monthly_kopecks && row.monthly_kopecks !== '0'
  return row.contributions === 0 && row.monthly_kopecks === null
})

export const goalPlanSchema = z.object({
  goal_id: z.uuid(), version: z.string().min(1), sequence: digits, target_sequence: digits,
  today: z.iso.date(), created_date: z.iso.date(), deadline: z.iso.date().nullable(),
  balance_kopecks: signed, target_kopecks: input.nullable(), monthly_kopecks: input.nullable(),
  projections: z.array(z.object({ months: z.literal([6, 12, 24]), amount_kopecks: signed })),
  from_creation: estimate.nullable(), from_today: estimate.nullable(),
}).refine(plan => {
  if (plan.deadline && plan.deadline < plan.created_date) return false
  const months = plan.projections.map(item => item.months)
  if (plan.monthly_kopecks ? new Set(months).size !== 3 || months.length !== 3 : months.length) return false
  return plan.target_kopecks && plan.deadline
    ? plan.from_creation?.start_date === plan.created_date && plan.from_today?.start_date === plan.today
    : !plan.from_creation && !plan.from_today
})

export type GoalPlan = z.infer<typeof goalPlanSchema>
export type PlanChange = {
  command_id: string; goal_id: string; expected_sequence: string
  monthly_kopecks: number | null; deadline: string | null
}

export function readGoalPlan(id: string, session: Session, signal: AbortSignal) {
  return apiRequest(path + '?goal_id=' + id, goalPlanSchema, { session, signal })
}

const receipt = z.object({ command_id: z.uuid(), sequence: digits })

export async function saveGoalPlan(body: PlanChange, session: Session) {
  const result = await apiRequest(path, receipt, { method: 'POST', session, body })
  if (result.command_id !== body.command_id || BigInt(result.sequence) !== BigInt(body.expected_sequence) + 1n) {
    throw new Error('Unexpected plan receipt')
  }
  return result.sequence
}
