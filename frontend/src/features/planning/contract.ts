import { z } from 'zod'
import { ApiError } from '../../api/client'
import { formatKopecks } from '../../lib/money'

const amount = z.string().regex(/^(0|-?[1-9]\d*)$/)
const nonnegative = z.string().regex(/^(0|[1-9]\d*)$/)
const date = z.iso.date()
const day = z.object({ date, balance_kopecks: amount })
const cause = z.object({
  date,
  kind: z.enum(['opening', 'income', 'required', 'optional', 'reserve', 'contribution', 'purchase']),
  name: z.string(), amount_kopecks: nonnegative,
})
const gap = z.object({
  date, shortfall_kopecks: z.string().regex(/^[1-9]\d*$/), recovery_date: date.nullable(),
  causes: z.array(cause),
})
const goal = z.object({
  goal_id: z.uuid(), name: z.string(), balance_kopecks: amount, target_kopecks: nonnegative.nullable(),
  deadline: date.nullable(), monthly_kopecks: nonnegative.nullable(), required_kopecks: nonnegative.nullable(),
  remaining_kopecks: nonnegative.nullable(), contributions: z.int().nonnegative().nullable(),
  status: z.enum(['monthly', 'reached', 'lump_sum', 'due_today', 'overdue', 'missing_target', 'missing_deadline']),
})
const goals = z.object({
  items: z.array(goal), required_kopecks: nonnegative, first_gap: gap.nullable(), complete: z.boolean(),
})
const cash = z.object({
  days: z.array(day).min(1).max(366), first_gap: gap.nullable(), minimum: day,
  end_kopecks: amount, daily_kopecks: nonnegative,
})
const days = z.int().min(0).max(366).nullable()
const simulation = z.object({
  days: z.array(day).max(366),
  first_gap: gap.nullable(), minimum: day.nullable(), end_kopecks: amount.nullable(),
  daily_kopecks: nonnegative.nullable(), safe_date: date.nullable(), safe_purchase_index: z.int().min(0).max(19).nullable(), goals,
  runways: z.array(z.object({ goal_id: z.uuid(), before_days: days, after_days: days })),
})
const snapshot = z.object({
  today: date, through: date, free_kopecks: amount.nullable(), cash: cash.nullable(), goals,
})
export const baselineSchema = snapshot.extend({ simulation: z.null() })
export const comparisonSchema = snapshot.extend({ simulation })
export type Budget = z.infer<typeof snapshot>
export type Comparison = z.infer<typeof comparisonSchema>
export type Gap = z.infer<typeof gap>
export type Goal = z.infer<typeof goal>
export type Purchase = { date: string; amount_kopecks: number; goal_id: string | null }

export const money = (value: string | null) => value === null ? 'Нет данных' : formatKopecks(BigInt(value))

export function planningError(error: unknown) {
  if (error instanceof ApiError) {
    if (error.code === 'OFFLINE') return 'Для расчёта подключитесь к сети.'
    if (error.code === 'CALCULATION_OVERFLOW') return 'Суммы выходят за границы расчёта.'
    if (error.code === 'GOAL_ARCHIVED' || error.status === 404) return 'Цель недоступна. Обновите данные и проверьте источник.'
    if (error.status === 400) return 'Проверьте суммы и даты покупок.'
  }
  return 'Не удалось получить расчёт. Попробуйте ещё раз.'
}
