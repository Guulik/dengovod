import { useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { uncertainOperation } from '../../api/outbox'
import { ApiError, errorMessage } from '../../api/client'
import { queryKeys, useOperation, type OperationCommand } from '../../api/hooks'
import { useUIStore } from '../../stores/uiStore'
import type { Occurrence } from '../../api/schemas'
import { currentSession, isCurrentSession } from '../../api/session'

// Automatic navigation must not discard a different payment's time, source or retry key.
export function selectOperationDay(date: string, completed: HTMLElement) {
  const ui = useUIStore.getState()
  const otherDraft = [...document.querySelectorAll('[data-day-draft]')].some(node => !completed.contains(node))
  if (date !== ui.selectedDate && otherDraft) return
  ui.setSelectedDate(date)
}

export function commandId(): string {
  if (crypto.randomUUID) return crypto.randomUUID()
  // Explicit HTTP development hosts may only expose getRandomValues.
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-')
}

export function target(operation: Occurrence) {
  return { command_id: commandId(), operation_id: operation.operation_id, expected_version: operation.version }
}

function operationError(error: Error | null) {
  if (!error) return ''
  if (error instanceof ApiError) {
    if (error.code === 'CALCULATION_OVERFLOW') return 'Слишком большая сумма для расчёта баланса или прогноза. Изменения не сохранены.'
    if (error.code === 'VALIDATION_ERROR') {
      const field = error.details[0]?.field
      if (field === 'fact.amount') return 'Проверьте фактическую сумму покупки.'
      if (field === 'plan.amount_min') return 'Минимальная сумма должна быть положительной и меньше максимальной.'
      if (field === 'plan.date_to') return 'Дата окончания должна быть позже даты начала.'
      if (field === 'category_id') return 'Выберите категорию для этого вида операции.'
      if (field === 'effective_at' || field === 'plan.date') return 'Проверьте дату и время. Будущую операцию можно сохранить только как план.'
      return 'Проверьте данные операции. Изменения не сохранены.'
    }
    if (error.status >= 500) return 'Сервер временно недоступен.'
  }
  return errorMessage(error)
}

export function useOperationCommand() {
  const client = useQueryClient()
  const mutation = useOperation()
  const locked = useRef(false)
  const [retry, setRetry] = useState<OperationCommand>()
  const error = mutation.error
  const stale = error instanceof ApiError && error.code !== 'CALCULATION_OVERFLOW' && (error.status === 409 || error.status === 404)
  const message = stale ? 'Данные изменились. Откройте операцию заново и проверьте её перед сохранением.'
    : operationError(error)

  async function send(command: OperationCommand) {
    if (locked.current || (retry && command !== retry)) return
    const session = currentSession()
    locked.current = true
    try {
      const result = await mutation.mutateAsync(command)
      if (!isCurrentSession(session)) return
      setRetry(undefined)
      // The receipt may describe an earlier state even on the first delivery.
      // mutateAsync has awaited invalidation. Ignore failed reads and old caches.
      const calendars = client.getQueriesData<{ version: string }>({
        queryKey: [...queryKeys.session(session.sessionId), 'calendar'],
        type: 'active',
        predicate: ({ state }) => state.status === 'success' && !state.isInvalidated && state.fetchStatus === 'idle',
      })
      const matchesCalendar = calendars.length > 0 && calendars.every(([, data]) => data?.version === result.version)
      const hasCalendar = client.getQueryCache().findAll({
        queryKey: [...queryKeys.session(session.sessionId), 'calendar'], type: 'active',
      }).length > 0
      return { ...result, matchesCalendar, hasCalendar }
    } catch (cause) {
      if (!isCurrentSession(session)) return
      if (cause instanceof ApiError && cause.code === 'QUEUED') {
        useUIStore.getState().closeEvent()
        return
      }
      // A lost or unreadable response may follow a successful commit. Keep the
      // original key and body even if the next attempt is made while offline.
      if (uncertainOperation(cause)) {
        setRetry(command)
      } else if (cause instanceof ApiError && cause.status >= 400) {
        // A local failure before the retry POST (storage, scope or connection)
        // says nothing about the outcome of the original request.
        setRetry(undefined)
      }
    } finally {
      locked.current = false
    }
  }
  return { send, pending: mutation.isPending, retry, message, stale, reset: () => { mutation.reset(); setRetry(undefined) } }
}
