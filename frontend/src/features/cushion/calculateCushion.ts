import { addDays, parseISO } from 'date-fns'
import { z } from 'zod'
import { apiRequest } from '../../api/client'
import { toApiDate } from '../../lib/dates'

export const milestones = [7, 30, 90, 180] as const
const milestone = z.literal(milestones).nullable()
const decimal = z.string().regex(/^(0|[1-9]\d*)$/).transform(BigInt)
const positive = decimal.pipe(z.bigint().positive())
const marks = {
  current_milestone: milestone,
  next_milestone: milestone,
  remaining_kopecks: positive.nullable(),
}
const estimate = z.strictObject({ full_days: decimal, ...marks })
export type Estimate = z.infer<typeof estimate>

function consistentMarks(result: Estimate) {
  const reached = milestones.filter(mark => result.full_days >= mark)
  return result.current_milestone === (reached.at(-1) ?? null)
    && result.next_milestone === (milestones[reached.length] ?? null)
    && (result.remaining_kopecks === null) === (result.next_milestone === null)
}

const coverage = z.strictObject({
  ...marks,
  full_days: z.int().min(0).max(366).transform(BigInt),
  lower_bound: z.boolean(),
  no_expenses: z.boolean(),
  shortfall_date: z.iso.date().nullable(),
  deficit_kopecks: positive.nullable(),
  daily_kopecks: decimal,
  required_kopecks: decimal,
  purchase_kopecks: decimal,
  payments: z.array(z.strictObject({ name: z.string().trim().min(1), amount_kopecks: positive })),
  target_kopecks: decimal,
  target_remaining_kopecks: decimal,
}).refine(consistentMarks)

const calendar = z.strictObject({
  reserve_kopecks: decimal.optional(),
  today: z.iso.date(), through: z.iso.date(), target_days: z.int().min(1).max(366),
  base: coverage, scenario: coverage.nullable(),
}).refine(({ today, through, base, scenario }) => {
  const date = (offset: number) => toApiDate(addDays(parseISO(today), offset))
  return through === date(365) && [base, scenario].every(item => {
    if (!item) return true
    if (item.lower_bound) return item.full_days === 366n && !item.shortfall_date && item.deficit_kopecks === null && !item.payments.length
    return !item.no_expenses && item.full_days < 366n && item.deficit_kopecks !== null
      && item.shortfall_date === date(Number(item.full_days))
  })
})

export type CalendarEstimate = z.infer<typeof calendar>
export type Scenario = { reserve_kopecks?: number; purchase?: { date: string; amount_kopecks: number } }

// Validate locally to keep malformed responses out of the API client's diagnostic log.
function post(path: string, body: unknown, signal: AbortSignal) {
  return apiRequest(path, z.unknown(), { method: 'POST', signal, redirect: 'error', mode: 'same-origin', body })
}

export async function calculateCushion(reserve: number, expenses: number, signal: AbortSignal) {
  const body = { reserve_kopecks: reserve, expenses_30d_kopecks: expenses }
  return estimate.refine(consistentMarks).parse(await post('/calculators/cushion', body, signal))
}

export async function calculateCalendar(reserve: number | string, target: number, scenario: Scenario | undefined, signal: AbortSignal) {
  const source = typeof reserve === 'string' ? { goal_id: reserve } : { reserve_kopecks: reserve }
  const body = { ...source, target_days: target, scenario }
  const result = calendar.parse(await post('/calculators/cushion/calendar', body, signal))
  if ((typeof reserve === 'string') !== (result.reserve_kopecks !== undefined) || target !== result.target_days || !!scenario !== !!result.scenario) throw new Error('Unexpected calculation')
  return result
}
