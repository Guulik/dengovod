import { differenceInCalendarDays, parseISO } from 'date-fns'
import { createOperation } from './outbox'
import { snapshotRequest, completeInterval } from './snapshots'
import { today } from '../lib/dates'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  balanceSchema, calendarSchema, categoriesSchema, operationsCalendarSchema, operationReceiptSchema,
  forecastSchema, loginSchema, overrideSchema, overridesSchema, settingsSchema, type Money, type Occurrence,
} from './schemas'
import { ApiError, apiNoContent, apiRequest } from './client'
import { useAuthStore } from '../stores/authStore'
import { assertCurrentSession, isCurrentSession, type Session } from './session'
import { productionCalendarSchemaForYear, productionCalendarYearsSchema } from './productionCalendar'

export const queryKeys = {
  session: (sessionId: number) => ['private', sessionId] as const,
  forecast: (sessionId: number) => ['private', sessionId, 'forecast'] as const,
  balance: (sessionId: number) => ['private', sessionId, 'balance'] as const,
  savings: (sessionId: number) => ['private', sessionId, 'savings'] as const,
  categories: (sessionId: number) => ['private', sessionId, 'categories'] as const,
  settings: (sessionId: number) => ['private', sessionId, 'settings'] as const,
  overrides: (sessionId: number) => ['private', sessionId, 'day-cost-overrides'] as const,
  productionCalendarYears: (sessionId: number) => ['private', sessionId, 'production-calendar'] as const,
  productionCalendar: (sessionId: number, year: number) => ['private', sessionId, 'production-calendar', year] as const,
  calendar: (sessionId: number, from: string, to: string) => ['private', sessionId, 'calendar', from, to] as const,
}
export function useSession(): Session {
  const token = useAuthStore((state) => state.token)
  const sessionId = useAuthStore((state) => state.sessionId)
  return { token, sessionId }
}
const rub = (amount: number) => ({ amount, currency: 'RUB' as const })

export function useProductionCalendarYears(enabled: boolean) {
  const session = useSession()
  return useQuery({ networkMode: 'always', queryKey: queryKeys.productionCalendarYears(session.sessionId), queryFn: ({ signal }) => apiRequest('/production-calendar', productionCalendarYearsSchema, { session, signal }), enabled: enabled && !!session.token })
}
export function useProductionCalendar(year: number, enabled: boolean) {
  const session = useSession()
  return useQuery({ networkMode: 'always',
    queryKey: queryKeys.productionCalendar(session.sessionId, year),
    queryFn: ({ signal }) => apiRequest(`/production-calendar/${String(year).padStart(4, '0')}`, productionCalendarSchemaForYear(year), { session, signal }),
    enabled: enabled && !!session.token && Number.isInteger(year) && year >= 1 && year <= 9999,
  })
}

export function useLogin() {
  const session = useSession()
  return useMutation({ networkMode: 'always',
    mutationFn: (login: string) => apiRequest('/auth/login', loginSchema, { method: 'POST', body: { login }, session }),
    onSuccess: ({ token, user }) => {
      if (isCurrentSession(session)) useAuthStore.getState().setAuth(token, user)
    },
  })
}
export function useForecast() {
  const session = useSession()
  return useQuery({ networkMode: 'always', queryKey: queryKeys.forecast(session.sessionId), structuralSharing: false, queryFn: ({ signal }) => snapshotRequest('/forecast', forecastSchema, { session, signal }), enabled: !!session.token })
}
export function useBalance() {
  const session = useSession()
  return useQuery({ networkMode: 'always', queryKey: queryKeys.balance(session.sessionId), structuralSharing: false, queryFn: ({ signal }) => snapshotRequest('/balance', balanceSchema, { session, signal }), enabled: !!session.token })
}
export function useCalendar(from: string, to: string) {
  const session = useSession()
  const enabled = Boolean(session.token && from && to)
  const distant = differenceInCalendarDays(parseISO(to), parseISO(today())) > 3660
  const queryKey = queryKeys.calendar(session.sessionId, from, to)
  const calculated = useQuery({ networkMode: 'always', queryKey,
    structuralSharing: false, queryFn: ({ signal }) => snapshotRequest(`/calendar?${new URLSearchParams({ from, to })}`, calendarSchema, { session, signal }, data => completeInterval(data.days, from, to)),
    enabled: enabled && !distant,
  })
  const error = calculated.error instanceof ApiError ? calculated.error : null
  const tooMany = error?.status === 400 && error.code === 'VALIDATION_ERROR' && error.details.some(detail => detail.field === 'range')
  const reason = distant ? 'distance' : tooMany ? 'limit' : error?.code === 'CALCULATION_OVERFLOW' ? 'overflow'
    : error?.code === 'NO_SNAPSHOT' ? 'saved-operations' : null
  // Keep the normal query active after a calculation failure so invalidation can restore totals.
  const operations = useQuery({ networkMode: 'always', queryKey: [...queryKey, 'operations'],
    structuralSharing: false, queryFn: ({ signal }) => snapshotRequest(`/calendar?${new URLSearchParams({ view: 'operations', from, to })}`, operationsCalendarSchema, { session, signal }, data => completeInterval(data.days, from, to)),
    enabled: enabled && Boolean(reason),
  })
  const query = reason ? operations : calculated
  return { data: query.error ? undefined : query.data, error: query.error, reason }
}
export function useCategories(enabled = true) {
  const session = useSession()
  return useQuery({ networkMode: 'always', queryKey: queryKeys.categories(session.sessionId), queryFn: ({ signal }) => snapshotRequest('/categories', categoriesSchema, { session, signal }), enabled: !!session.token && enabled })
}
export function useSettings() {
  const session = useSession()
  return useQuery({ networkMode: 'always', queryKey: queryKeys.settings(session.sessionId), queryFn: ({ signal }) => snapshotRequest('/settings', settingsSchema, { session, signal }), enabled: !!session.token })
}
export function useOverrides() {
  const session = useSession()
  return useQuery({ networkMode: 'always', queryKey: queryKeys.overrides(session.sessionId), queryFn: ({ signal }) => snapshotRequest('/day-cost-overrides', overridesSchema, { session, signal }), enabled: !!session.token })
}

function useInvalidateFinancials(session: Session) {
  const client = useQueryClient()
  return async () => {
    assertCurrentSession(session)
    await client.invalidateQueries({ queryKey: queryKeys.session(session.sessionId) })
    // Stop chained mutations and modal callbacks if the login changed while refetching.
    assertCurrentSession(session)
  }
}

export type OperationPlan = Pick<Occurrence, 'kind' | 'necessity' | 'category_id' | 'comment'> & {
  date: string
  date_to?: string
  amount: Money
  amount_min?: Money
  goal_id: string | null
}
type Fact = { amount?: Money; goal_id: string | null; effective_at: string; counts_toward_day_budget: boolean }
type Target = { operation_id: string; expected_version: string }
export type OperationCommand = { command_id: string } & (
  | { action: 'create'; plan: OperationPlan; fact?: Fact }
  | Target & { action: 'edit'; plan: OperationPlan }
  | Target & { action: 'confirm'; fact: Fact }
  | Target & { action: 'cancel' }
  | Target & { action: 'unconfirm' | 'restore' | 'delete'; restore_archived_goal_ids?: string[] }
)

export function useOperation() {
  const session = useSession()
  const invalidate = useInvalidateFinancials(session)
  return useMutation({ networkMode: 'always', retry: false,
    mutationFn: (command: OperationCommand) => {
      if (command.action === 'create') return createOperation(command, session)
      const { action, ...body } = command
      return apiRequest(`/operations/${action}`, operationReceiptSchema, {
        method: 'POST', body: { ...body, funding_aware: true, range_aware: action === 'edit' ? true : undefined }, session,
      })
    },
    onSuccess: invalidate,
    onError: (error) => {
      if (isCurrentSession(session) && error instanceof ApiError && (error.status === 409 || error.status === 404)) return invalidate()
    },
  })
}

export type SettingsPayload = {
  base_day_cost: { amount: number; currency: 'RUB' }
  horizon_policy: 'END_OF_MONTH' | 'NEXT_INCOME' | 'CUSTOM_DATE'
  horizon_custom_date: string | null
}
export function useSaveSettings() {
  const session = useSession()
  const invalidate = useInvalidateFinancials(session)
  return useMutation({ networkMode: 'always',
    mutationFn: (payload: SettingsPayload) => apiRequest('/settings', settingsSchema, { method: 'PUT', body: payload, session }),
    onSuccess: invalidate,
  })
}
export function useSetAnchor() {
  const session = useSession()
  const invalidate = useInvalidateFinancials(session)
  return useMutation({ networkMode: 'always',
    mutationFn: (amount: number) => apiRequest('/balance/anchor', balanceSchema, {
      method: 'POST', body: { amount: rub(amount), anchored_at: new Date().toISOString() }, session,
    }),
    onSuccess: invalidate,
  })
}
export type OverridePayload = {
  date_from: string
  date_to: string
  daily_amount: { amount: number; currency: 'RUB' }
  comment: string
}
export function useSaveOverride(id?: string) {
  const session = useSession()
  const invalidate = useInvalidateFinancials(session)
  return useMutation({ networkMode: 'always',
    mutationFn: (payload: OverridePayload) => apiRequest(id ? `/day-cost-overrides/${id}` : '/day-cost-overrides', overrideSchema, {
      method: id ? 'PUT' : 'POST', body: payload, session,
    }),
    onSuccess: invalidate,
  })
}
export function useDeleteOverride() {
  const session = useSession()
  const invalidate = useInvalidateFinancials(session)
  return useMutation({ networkMode: 'always',
    mutationFn: (id: string) => apiNoContent(`/day-cost-overrides/${id}`, { method: 'DELETE', session }),
    onSuccess: invalidate,
  })
}
