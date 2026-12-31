import { useQuery } from '@tanstack/react-query'
import { z } from 'zod'
import { ApiError, apiRequest } from './client'
import { queryKeys, useSession } from './hooks'
import { moneySchema, planRangeFields } from './schemas'

const savingsGoalSchema = z.object({
  id: z.uuid(),
  name: z.string(),
  balance: moneySchema,
  archived_at: z.iso.datetime({ offset: true }).nullable(),
  forecast: moneySchema.nullable(),
})
const savingsPlanSchema = z.object({
  ...planRangeFields,
  operation_id: z.string().min(1),
  goal_id: z.uuid(),
  scheduled_date: z.iso.date(),
  amount: moneySchema,
  necessity: z.enum(['REQUIRED', 'OPTIONAL']),
  comment: z.string(),
  category_id: z.uuid().nullable(),
}).refine(plan => (!plan.date_to || plan.date_to > plan.scheduled_date) &&
  (!plan.amount_min || (plan.amount_min.amount > 0 && plan.amount_min.amount < plan.amount.amount)))
export const savingsStateSchema = z.object({
  as_of: z.iso.datetime({ offset: true }),
  financial_date: z.iso.date(),
  version: z.string().min(1),
  revision: z.string().regex(/^\d+$/),
  status: z.enum(['AVAILABLE', 'ANCHOR_REQUIRED']),
  needs_balance_review: z.boolean(),
  free: moneySchema.nullable(),
  in_goals: moneySchema,
  total: moneySchema.nullable(),
  horizon_date: z.iso.date(),
  goals: z.array(savingsGoalSchema),
  plans: z.array(savingsPlanSchema),
})
export type SavingsState = z.infer<typeof savingsStateSchema>
export type SavingsGoal = z.infer<typeof savingsGoalSchema>
export type SavingsPlan = z.infer<typeof savingsPlanSchema>

export function useSavings(enabled = true) {
  const session = useSession()
  return useQuery({
    networkMode: 'always',
    queryKey: queryKeys.savings(session.sessionId),
    queryFn: ({ signal }) => apiRequest('/savings/state', savingsStateSchema, { session, signal }),
    enabled: enabled && !!session.token,
  })
}

const previewSchema = z.object({ forecast: moneySchema, plans: z.array(savingsPlanSchema) })
type Preview = Pick<SavingsPlan, 'goal_id' | 'scheduled_date' | 'necessity'> & {
  expected_version: string
  operation_id?: string
  amount: number
}

function usePlanPreview(input: Preview | null) {
  const session = useSession()
  return useQuery({
    networkMode: 'always', retry: false, gcTime: 0,
    queryKey: [...queryKeys.session(session.sessionId), 'savings-preview', input],
    enabled: !!session.token && !!input,
    queryFn: ({ signal }) => apiRequest('/savings/preview', previewSchema, {
      method: 'POST', body: input, session, signal,
    }),
  })
}

export function activeSource(state: SavingsState | undefined, id: string | null) {
  return state?.goals.find(goal => goal.id === id && !goal.archived_at)
}

export function isPlanForecastOverflow(error: unknown) {
  return error instanceof ApiError && error.code === 'CALCULATION_OVERFLOW'
}

export function useForecastForPlan(state: SavingsState | undefined, goal: SavingsGoal | undefined, draft: (Pick<SavingsPlan, 'scheduled_date' | 'necessity' | 'amount'> & { operation_id?: string }) | null) {
  return usePlanPreview(state && goal && draft ? {
    expected_version: state.version,
    goal_id: goal.id,
    scheduled_date: draft.scheduled_date,
    necessity: draft.necessity,
    amount: draft.amount.amount,
    operation_id: draft.operation_id,
  } : null)
}
