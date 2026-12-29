import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useLayoutEffect, useRef, useState } from 'react'
import { z } from 'zod'
import { ApiError, apiRequest } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { isCurrentSession } from '../../api/session'
import type { SavingsGoal } from '../../api/savings'
import { Button, ErrorNotice, Field, Input } from '../../components/ui'
import { formatKopecks, kopecksToInput, parseRubles } from '../../lib/money'
import { useUpdateBlocker } from '../../pwa/updateGuard'
import { useDraftGuard } from './useSavingsCommand'
import { commandId } from '../events/useOperationCommand'

const path = '/savings/progress'
const digits = z.string().regex(/^(0|[1-9]\d*)$/)
const response = z.object({
  version: z.string(),
  goals: z.array(z.object({
    goal_id: z.uuid(), sequence: digits, target_kopecks: digits.nullable(),
    remaining_kopecks: digits.nullable(), percent: z.int().min(0).max(100).nullable(), reached: z.boolean(),
  })),
})
const receipt = z.object({ command_id: z.uuid(), sequence: digits })
type Draft = { value: string; sequence: string }
type Change = { command_id: string; expected_sequence: string; goal_id: string; target_kopecks: number | null }
type Props = { goal: SavingsGoal; version: string; onPlan?: (editTarget: () => void) => void }

export function Progress(props: Props) {
  const session = useSession()
  return <TargetEditor key={`${session.sessionId}-${props.goal.id}`} {...props} />
}

// oxlint-disable-next-line react/only-export-components -- Share the same response schema and query key with the optional goal display.
export function useGoalProgress(version?: string) {
  const session = useSession()
  const queryKey = [...queryKeys.session(session.sessionId), 'goal-progress', version]
  return useQuery({
    queryKey, networkMode: 'always', enabled: !!session.token && !!version, retry: false,
    queryFn: ({ signal }) => apiRequest(path, response, { signal, session }),
  })
}

function TargetEditor({ goal, version, onPlan }: Props) {
  const session = useSession()
  const client = useQueryClient()
  const progress = useGoalProgress(version)
  const row = !progress.error && progress.data?.version === version
    ? progress.data.goals.find(item => item.goal_id === goal.id) : undefined
  const [draft, setDraft] = useState<Draft>()
  useDraftGuard(!!draft)
  useUpdateBlocker(!!draft)
  const [retry, setRetry] = useState<Change>()
  const [issue, setIssue] = useState('')
  const [sending, setSending] = useState(false)
  const lock = useRef(false)
  const amount = draft ? parseRubles(draft.value) : NaN
  const invalid = !Number.isSafeInteger(amount) || amount <= 0
  const outdated = draft && row && draft.sequence !== row.sequence
  const editing = useRef<HTMLButtonElement>(null)
  const returnFocus = useRef(false)
  useLayoutEffect(() => {
    if (draft || !returnFocus.current) return
    returnFocus.current = false
    if (document.activeElement === document.body) editing.current?.focus()
  }, [draft])
  const refresh = () => client.invalidateQueries({ queryKey: queryKeys.session(session.sessionId) })

  function close() {
    returnFocus.current = true
    setDraft(undefined)
    setIssue('')
    setRetry(undefined)
  }

  async function save(value: number | null) {
    if (lock.current || !draft || !isCurrentSession(session)) return
    if (!retry && (!row || outdated || (value !== null && invalid))) return
    const body = retry ?? { command_id: commandId(), goal_id: goal.id, expected_sequence: draft.sequence, target_kopecks: value }
    lock.current = true
    setSending(true)
    setIssue('')
    try {
      const accepted = await apiRequest(path, receipt, { session, method: 'POST', body })
      if (accepted.command_id !== body.command_id || BigInt(accepted.sequence) !== BigInt(body.expected_sequence) + 1n) {
        throw new Error('Unexpected receipt')
      }
      if (!isCurrentSession(session)) return
      await client.invalidateQueries({ queryKey: [...queryKeys.session(session.sessionId), 'goal-progress'] })
      if (isCurrentSession(session)) close()
    } catch (err) {
      if (!isCurrentSession(session)) return
      if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
        setRetry(undefined)
        setIssue(err.status === 409 ? 'Данные изменились. Проверьте сумму перед сохранением.' : 'Изменение отклонено. Проверьте данные цели.')
        await refresh()
      } else {
        setRetry(body)
        setIssue('Ответ не получен. Можно повторить ту же команду или обновить данные.')
      }
    } finally {
      lock.current = false
      setSending(false)
    }
  }

  return <div className="space-y-2 text-sm text-stone-700">
    {row?.target_kopecks && <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-1">
        <span>Из {formatKopecks(BigInt(row.target_kopecks))}</span>
        <strong className="text-teal-900">{row.percent}%</strong>
      </div>
      <div role="progressbar" aria-label={`Прогресс цели «${goal.name}»`} aria-valuenow={row.percent ?? 0}
        className="h-2 overflow-hidden rounded-full bg-stone-200">
        <div className="h-full rounded-full bg-teal-700" style={{ width: `${row.percent}%` }} />
      </div>
      {row.reached && <p className="font-semibold text-teal-800">Цель достигнута</p>}
      {row.remaining_kopecks !== null && <p className="font-semibold text-teal-800">Осталось накопить {formatKopecks(BigInt(row.remaining_kopecks))}</p>}
    </div>}
    {!row && (progress.isFetching ? <p>Обновляем прогресс…</p> :
      <Button variant="secondary" type="button" onClick={() => void refresh()}>Обновить данные цели</Button>)}
    {!draft && row && <button type="button" ref={editing} className="min-h-10 font-semibold text-teal-800 underline underline-offset-4"
      onClick={() => setDraft({ value: row.target_kopecks ? kopecksToInput(BigInt(row.target_kopecks)) : '', sequence: row.sequence })}>
      {row.target_kopecks ? 'Изменить сумму цели' : 'Задать сумму цели'}
    </button>}
    {onPlan && !draft && <Button type="button" variant="secondary" className="w-full text-teal-900"
      onClick={() => onPlan(() => editing.current?.click())}>План накоплений</Button>}
    {draft && <form className="space-y-2" onSubmit={event => { event.preventDefault(); void save(amount) }}>
      <Field label="Сумма цели, ₽" error={draft.value && invalid ? 'Введите положительную сумму с точностью до копейки' : undefined}>
        <Input inputMode="decimal" autoFocus autoComplete="off" value={draft.value} disabled={sending || !!retry}
          onChange={event => setDraft({ ...draft, value: event.target.value })} />
      </Field>
      <p className="text-xs text-stone-600">Изменится только ориентир. Деньги останутся в цели.</p>
      {issue && <ErrorNotice>{issue}</ErrorNotice>}
      {outdated && !retry && <Button type="button" variant="secondary" disabled={sending}
        onClick={() => { setIssue(''); setDraft({ ...draft, sequence: row.sequence }) }}>Использовать мой ввод с учётом изменений</Button>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={sending || (!retry && (!row || !!outdated || invalid))}>
          {sending ? 'Сохраняем…' : retry ? 'Повторить команду' : 'Сохранить сумму'}
        </Button>
        {!retry && row?.target_kopecks && <Button variant="secondary" type="button" disabled={sending || !!outdated}
          onClick={() => void save(null)}>Убрать ориентир</Button>}
        <Button variant="ghost" type="button" disabled={sending}
          onClick={() => { if (retry) void refresh(); close() }}>{retry ? 'Обновить данные' : 'Отмена'}</Button>
      </div>
    </form>}
  </div>
}
