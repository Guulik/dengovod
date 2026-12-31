import { z } from 'zod'

export const moneySchema = z.object({
  amount: z.number().int().safe(),
  currency: z.literal('RUB'),
})

const isoDate = z.string().regex(/^\d{4}-\d{2}-\d{2}$/)
const version = z.string().regex(/^\d+$/)
const operationId = z.string().min(1)

export const userSchema = z.object({
  id: z.string().uuid(),
  login: z.string(),
  created_at: z.string(),
})

export const loginSchema = z.object({ user: userSchema, token: z.string().uuid() })

export const categorySchema = z.object({
  id: z.string().uuid(),
  name: z.string(),
  kind: z.enum(['INCOME', 'EXPENSE']),
  is_default: z.boolean(),
  system_code: z.string().nullable().optional(),
})
export const categoriesSchema = z.object({ categories: z.array(categorySchema) })

export const planRangeFields = {
  date_to: z.iso.date().optional(),
  amount_min: moneySchema.optional(),
}

export const occurrenceSchema = z.object({
  ...planRangeFields,
  planned_amount: moneySchema.optional(),
  operation_id: operationId,
  scheduled_date: isoDate,
  version,
  event_id: z.string().uuid(),
  occurrence_date: isoDate,
  status: z.enum(['PLANNED', 'CONFIRMED', 'CANCELLED']),
  effective_at: z.string().nullable(),
  counts_toward_day_budget: z.boolean(),
  series_deleted: z.boolean(),
  plan_available: z.boolean(),
  planned_goal_id: z.uuid().nullable(),
  funded_goal_id: z.uuid().nullable(),
  kind: z.enum(['INCOME', 'EXPENSE']),
  necessity: z.enum(['REQUIRED', 'OPTIONAL']),
  amount: moneySchema,
  category_id: z.string().uuid().nullable(),
  comment: z.string(),
}).refine(item => {
  const variableFact = item.status === 'CONFIRMED' && !!item.amount_min
  if (variableFact !== !!item.planned_amount) return false
  if (!item.amount_min && !item.date_to) return true
  return item.kind === 'EXPENSE' && (!item.date_to || item.date_to > item.scheduled_date) &&
    (!item.amount_min || (item.amount_min.amount > 0 && item.amount_min.amount < (item.planned_amount ?? item.amount).amount))
})

const ongoingRanges = z.array(occurrenceSchema.refine(item => item.status === 'PLANNED' && !!item.date_to)).optional()

export const forecastSchema = z.object({
  current_balance: moneySchema,
  money_for_life: moneySchema,
  horizon_date: isoDate,
  horizon_policy: z.enum(['END_OF_MONTH', 'NEXT_INCOME', 'CUSTOM_DATE']),
  required_remaining: moneySchema,
  day_cost_remaining: moneySchema,
  optional_remaining: moneySchema,
  days_until_horizon: z.number().int(),
})

export const operationReceiptSchema = z.object({ operation_id: operationId, version, plan_restored: z.boolean() })

const operationsDaySchema = z.object({
  date: isoDate,
  day_cost: moneySchema,
  events: z.array(occurrenceSchema),
})
export const operationsCalendarSchema = z.object({
  version,
  ongoing_ranges: ongoingRanges,
  days: z.array(operationsDaySchema),
  summary: z.null(),
})

export const calendarDaySchema = operationsDaySchema.extend({
  expected_balance: moneySchema.nullable(),
  money_for_life: moneySchema.nullable(),
  income_total: moneySchema,
  required_total: moneySchema,
  optional_total: moneySchema,
})
export const calendarSchema = z.object({
  version,
  ongoing_ranges: ongoingRanges,
  days: z.array(calendarDaySchema),
  summary: forecastSchema.nullable(),
})

export const settingsSchema = z.object({
  base_day_cost: moneySchema,
  horizon_policy: z.enum(['END_OF_MONTH', 'NEXT_INCOME', 'CUSTOM_DATE']),
  horizon_custom_date: isoDate.nullable(),
  currency: z.literal('RUB'),
  updated_at: z.string(),
})

export const balanceSchema = z.object({
  needs_balance_review: z.boolean(),
  anchor: z.object({
    id: z.string().uuid(),
    amount: moneySchema,
    anchored_at: z.string(),
  }),
  computed_balance: moneySchema,
  as_of: z.string(),
})

export const overrideSchema = z.object({
  id: z.string().uuid(),
  date_from: isoDate,
  date_to: isoDate,
  daily_amount: moneySchema,
  comment: z.string(),
  created_at: z.string(),
})
export const overridesSchema = z.object({ overrides: z.array(overrideSchema) })

export const apiErrorSchema = z.object({
  error: z.object({
    code: z.string(),
    message: z.string(),
    details: z.array(z.object({ field: z.string(), message: z.string() })).default([]),
  }),
})

export type Money = z.infer<typeof moneySchema>
export type User = z.infer<typeof userSchema>
export type Category = z.infer<typeof categorySchema>
export type Forecast = z.infer<typeof forecastSchema>
export type CalendarDay = z.infer<typeof calendarDaySchema> | z.infer<typeof operationsDaySchema>
export type Occurrence = z.infer<typeof occurrenceSchema>
export type Settings = z.infer<typeof settingsSchema>
export type DayCostOverride = z.infer<typeof overrideSchema>
