import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { z } from 'zod'
import { ApiError, apiRequest } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { isCurrentSession } from '../../api/session'
import { commandId } from '../events/useOperationCommand'

const badge = z.object({
  goal_id: z.uuid(),
  kind: z.enum(['quarter', 'half', 'complete', 'first', 'five']),
  earned_at: z.union([z.iso.date(), z.iso.datetime({ offset: true })]),
})
const challenge = z.object({
  kind: z.enum(['save', 'runway']),
  goal_id: z.uuid(),
  deadline: z.iso.date().nullish(),
  target_kopecks: z.string().regex(/^[1-9]\d*$/).nullish(),
  initial_days: z.int().min(0).max(366).nullish(),
  extra_days: z.int().min(1).max(366).nullish(),
  current_days: z.int().min(0).max(366).nullish(),
  status: z.enum(['active', 'success', 'expired', 'unavailable']).nullish(),
})
const snapshot = z.object({
  version: z.string().min(1),
  financial_version: z.string(),
  finance_unavailable: z.boolean().optional(),
  today: z.iso.date(),
  available: z.object({ achievements: z.boolean(), boss: z.boolean(), challenges: z.boolean() }),
  enabled: z.boolean(),
  boss_goal_id: z.uuid().nullable(),
  badges: badge.array().nullish(),
  badge_error: z.boolean().optional(),
  challenges: challenge.array().nullable().transform(value => value ?? []),
})
const receipt = z.object({ command_id: z.uuid(), version: z.string().min(1) })
export type PlayState = z.infer<typeof snapshot>
type CachedPlay = PlayState & { needsRead?: true }
export type Challenge = z.infer<typeof challenge>
type Goal = { goal_id: string; expected_financial_version: string }
export type PlayAction =
  | { action: 'enable' | 'disable' | 'stop_boss' | 'stop_save' | 'stop_runway' }
  | Goal & { action: 'boss'; expected_target_sequence: string }
  | Goal & { action: 'save'; expected_target_sequence: string; deadline: string }
  | Goal & { action: 'runway'; extra_days: number }
type Request = PlayAction & { command_id: string; expected_version: string }

function rejected(error: ApiError) {
  if (error.code === 'RUNWAY_UNAVAILABLE') return 'Нужен точный запас на старте. Проверьте сумму в цели и расходы в календаре. При запасе от 366 дней точной оценки нет.'
  if (error.details.some(detail => detail.field === 'extra_days')) return 'Запас на старте вместе с прибавкой должен укладываться в 366 дней. Уменьшите прибавку.'
  if (error.details.some(detail => detail.field === 'deadline')) return 'Выберите сегодняшнюю или более позднюю дату по Москве.'
  if (error.status === 409 || error.status === 404) return 'Данные изменились. Проверьте условия и подтвердите свой выбор заново.'
  if (error.code === 'OFFLINE') return 'Нет сети. Подключитесь и повторите действие.'
  return 'Не удалось изменить настройки. Проверьте выбор и доступность игры.'
}

export function usePlay(open: boolean) {
  const session = useSession()
  const client = useQueryClient()
  const queryKey = [...queryKeys.session(session.sessionId), 'play']
  const query = useQuery<CachedPlay>({
    queryKey, gcTime: 0, staleTime: 0, retry: false, networkMode: 'always', enabled: open && !!session.token,
    refetchOnMount: 'always', refetchOnWindowFocus: 'always',
    queryFn: ({ signal }) => apiRequest('/play', snapshot, { session, signal }),
  })
  const [pending, setPending] = useState(false)
  const [retry, setRetry] = useState<Request>()
  const [error, setError] = useState('')
  const lock = useRef(false)
  const refresh = () => client.invalidateQueries({ queryKey: queryKeys.session(session.sessionId) })

  async function send(body: Request) {
    if (lock.current || !isCurrentSession(session) || (retry && body !== retry)) return
    lock.current = true
    setPending(true)
    setError('')
    try {
      const result = await apiRequest('/play', receipt, { method: 'POST', body, session })
      if (!isCurrentSession(session)) return
      if (result.command_id !== body.command_id) throw new Error('Mismatched receipt')
      setRetry(undefined)
      if (body.action === 'disable') {
        // A failed refresh must not bring back results from before the receipt.
        await client.cancelQueries({ queryKey })
        if (!isCurrentSession(session)) return
        client.setQueryData<CachedPlay>(queryKey, previous => {
          if (!previous) return
          // A replay can acknowledge an older disable after another device
          // re-enabled play. Only a fresh GET can settle conflicting versions.
          if (previous.version !== body.expected_version && previous.version !== result.version) {
            return { ...previous, needsRead: true }
          }
          return { ...previous, enabled: false, version: result.version }
        })
      }
      await client.invalidateQueries({ queryKey })
    } catch (cause) {
      if (!isCurrentSession(session)) return
      if (cause instanceof ApiError && (cause.code === 'OFFLINE' || (cause.status >= 400 && cause.status < 500))) {
        if (cause.code !== 'OFFLINE') setRetry(undefined)
        setError(rejected(cause))
        if (cause.status === 409 || cause.status === 404) await refresh()
      } else {
        setRetry(body)
      }
    } finally {
      lock.current = false
      if (isCurrentSession(session)) setPending(false)
    }
  }

  // Keep the last form mounted if a background refresh fails. It cannot submit
  // a new action until a fresh settings version has been read.
  const state = query.data?.needsRead ? undefined : query.data
  return {
    state, readFailed: !!query.error, loading: query.isFetching, refresh, pending, error,
    repeat: retry ? () => send(retry) : undefined,
    submit: (action: PlayAction) => {
      if (!open || !state || query.error || query.isFetching || retry) return
      return send({ ...action, command_id: commandId(), expected_version: state.version })
    },
  }
}
