import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { z } from 'zod'
import { ApiError, apiRequest } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { isCurrentSession } from '../../api/session'
import { useUpdateBlocker } from '../../pwa/updateGuard'
import { useUIStore } from '../../stores/uiStore'
import { commandId } from '../events/useOperationCommand'
import type { AllocationLine } from './AllocationForm'

type Action =
  | { action: 'create'; name: string }
  | { action: 'rename'; goal_id: string; name: string }
  | { action: 'archive' | 'restore'; goal_id: string }
  | { action: 'allocate'; lines: AllocationLine[] }
  | { action: 'return'; goal_id: string; amount: number }
  | { action: 'move'; from_goal_id: string; to_goal_id: string; amount: number }
  | { action: 'reconcile'; amount: number }

const receipt = z.object({
  command_id: z.uuid(), created_goal_id: z.uuid().nullable(), version: z.string().min(1),
  executed_at: z.iso.datetime({ offset: true }),
})
export type Receipt = z.infer<typeof receipt>
type Request = {
  command: Action & { command_id: string; expected_version: string }
  done: (result: Receipt) => void
}

const messages: Record<string, string> = {
  GOAL_NAME_TAKEN: 'Название занято. Выберите другое или восстановите цель из архива.',
  GOAL_ARCHIVED: 'Цель уже в архиве. Проверьте выбор.',
  GOAL_NOT_EMPTY: 'Для архива нужен нулевой остаток. Если уже показано 0 ₽, в истории цели могут быть операции позже текущего времени. Проверьте время и обновите данные.',
  GOAL_HAS_PLANS: 'У цели остались запланированные расходы.',
  STALE_VERSION: 'Данные изменились. Проверьте новые суммы и подтвердите действие заново.',
  CALCULATION_OVERFLOW: 'Сумма выходит за допустимый диапазон. Изменения не сохранены.',
  OFFLINE: 'Нет сети. Подключитесь и повторите действие.',
  INSUFFICIENT_FREE: 'Недостаточно свободных денег.',
  INSUFFICIENT_GOAL: 'Недостаточно денег в цели для возврата.',
}

export function useSavingsCommand() {
  const session = useSession()
  const client = useQueryClient()
  const locked = useRef(false)
  const [pending, setPending] = useState(false)
  const [retry, setRetry] = useState<Request>()
  const [error, setError] = useState('')

  const refresh = () => client.invalidateQueries({ queryKey: queryKeys.session(session.sessionId) })

  async function execute(request: Request) {
    if (locked.current || !isCurrentSession(session) || (retry && request !== retry)) return false
    locked.current = true
    setPending(true)
    setError('')
    const { action, ...body } = request.command
    let result: Receipt
    try {
      result = await apiRequest(`/savings/${action}`, receipt, { method: 'POST', body, session })
      if (result.command_id !== body.command_id || (action === 'create' && !result.created_goal_id)) {
        throw new Error('Invalid receipt')
      }
      if (!isCurrentSession(session)) return false
      setRetry(undefined)
      await refresh()
    } catch (cause) {
      if (!isCurrentSession(session)) return false
      if (!(cause instanceof ApiError) || cause.status >= 500 || cause.code === 'INVALID_RESPONSE' || cause.code === 'NETWORK_ERROR') {
        setRetry(request)
      } else {
        if (cause.code !== 'OFFLINE') setRetry(undefined)
        setError(messages[cause.code] ?? 'Не удалось сохранить изменения. Проверьте данные.')
        if (cause.status === 409 || cause.status === 404) await refresh()
      }
      return false
    } finally {
      locked.current = false
      setPending(false)
    }
    if (!isCurrentSession(session)) return false
    request.done(result)
    return true
  }

  function send(version: string, action: Action, done: Request['done']) {
    return execute({ command: { ...action, expected_version: version, command_id: commandId() }, done })
  }

  return {
    send, pending, error, locked: pending || !!retry, clear: () => setError(''),
    repeat: retry ? () => execute(retry) : undefined,
    refresh,
  }
}

export type SavingsCommand = ReturnType<typeof useSavingsCommand>

let openDrafts = 0

export function hasOpenDraft() {
  return openDrafts > 0
}

export function selectDay(date: string | null) {
  const ui = useUIStore.getState()
  if (date !== ui.selectedDate && document.querySelector('[data-day-draft]')
    && !window.confirm('Закрыть день и отказаться от ввода? Отправленные операции не отменятся.')) return false
  ui.setSelectedDate(date)
  return true
}

export function useDraftGuard(active: boolean) {
  useUpdateBlocker(active)
  useEffect(() => {
    if (!active) return
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault()
      event.returnValue = true
    }
    openDrafts++
    window.addEventListener('beforeunload', warn)
    return () => {
      openDrafts--
      window.removeEventListener('beforeunload', warn)
    }
  }, [active])
}
