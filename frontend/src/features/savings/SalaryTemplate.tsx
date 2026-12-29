import { useLayoutEffect, useRef, useState } from 'react'
import { z } from 'zod'
import { apiRequest, errorMessage } from '../../api/client'
import { currentSession, isCurrentSession } from '../../api/session'
import { Button } from '../../components/ui'
import type { AllocationLine } from './AllocationForm'

const template = z.object({ lines: z.array(z.object({
  goal_id: z.string().uuid(), amount: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
})) })

export function SalaryTemplate({ apply }: { apply: (lines: AllocationLine[]) => void }) {
  const request = useRef<AbortController | null>(null)
  const [loading, setLoading] = useState(false)
  const [notice, setNotice] = useState('')
  // A manual edit unmounts this control. Never replace what was typed while loading.
  useLayoutEffect(() => () => request.current?.abort(), [])
  async function load() {
    if (request.current) return
    const session = currentSession()
    const controller = new AbortController()
    request.current = controller
    const active = () => !controller.signal.aborted && isCurrentSession(session)
    setLoading(true)
    setNotice('')
    try {
      const { lines } = await apiRequest('/savings/salary-template', template, { session, signal: controller.signal })
      if (!active()) return
      if (lines.length) apply(lines)
      else setNotice('Сначала задайте ежемесячный взнос в плане накоплений хотя бы одной активной цели.')
    } catch (err) {
      if (active()) setNotice(errorMessage(err))
    } finally {
      if (active()) setLoading(false)
      request.current = null
    }
  }
  return (
    <div className="grid gap-2">
      <Button data-template-action type="button" variant="secondary" aria-disabled={loading} aria-busy={loading} onClick={load}>
        {loading ? 'Загружаем…' : 'По шаблону зарплаты'}
      </Button>
      <p className="text-sm text-stone-600">Подставим месячные взносы из планов целей. Их можно поправить на этот раз. Перевод только после подтверждения.</p>
      {notice && <p role="status">{notice}</p>}
    </div>
  )
}
