import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'

type Feedback<T> = { pending?: boolean; result?: T; error?: string }

export function useCalculation<T>() {
  const [feedback, setFeedback] = useState<Feedback<T>>({})
  const request = useRef<AbortController | null>(null)
  useLayoutEffect(() => () => request.current?.abort(), [])

  const reset = useCallback((result?: T) => {
    request.current?.abort()
    request.current = null
    setFeedback({ result })
  }, [])

  async function run(load: (signal: AbortSignal) => Promise<T>) {
    if (request.current) return
    const controller = new AbortController()
    request.current = controller
    setFeedback({ pending: true })
    try {
      const result = await load(controller.signal)
      if (controller.signal.aborted) return
      setFeedback({ result })
      return result
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof ApiError && (error.status === 404 || error.status === 409)) {
        setFeedback({ error: 'Проверьте, что цель активна и её остаток не отрицательный. Можно выбрать другой источник.' })
        return
      }
      if (error instanceof ApiError && error.details.some(detail => detail.field === 'range')) {
        setFeedback({ error: 'Для календарного расчёта слишком много операций. Выберите «Свои расходы» для ручной оценки.' })
        return
      }
      setFeedback({ error: error instanceof ApiError && error.status === 400
        ? 'Проверьте введённые данные и повторите расчёт.'
        : 'Не удалось рассчитать срок. Попробуйте ещё раз.' })
    } finally {
      if (request.current === controller) request.current = null
    }
  }

  return { ...feedback, reset, run }
}
