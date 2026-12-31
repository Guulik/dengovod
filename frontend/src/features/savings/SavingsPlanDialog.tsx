import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useLayoutEffect, useRef, useState } from 'react'
import { z } from 'zod'
import { ApiError } from '../../api/client'
import { readGoalPlan, saveGoalPlan, type GoalPlan, type PlanChange } from '../../api/goalPlan'
import { queryKeys, useSession } from '../../api/hooks'
import { isCurrentSession } from '../../api/session'
import type { SavingsState } from '../../api/savings'
import { Button, ErrorNotice, Field, Input, Modal } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { formatKopecks, kopecksToInput, parseRubles } from '../../lib/money'
import { commandId } from '../events/useOperationCommand'
import { goalLabel } from './goalNames'
import { PlanEstimates } from './PlanEstimates'
import { useGoalProgress } from './Progress'
import { useDraftGuard } from './useSavingsCommand'

type Props = {
  id: string
  state: SavingsState
  financialDate: string
  readingState: boolean
  readFailed: boolean
  close: () => void
  editTarget: () => void
}
type Draft = { sequence: string; monthly: string; deadline: string }

function fields(plan: GoalPlan): Draft {
  return {
    sequence: plan.sequence, deadline: plan.deadline ?? '',
    monthly: plan.monthly_kopecks ? kopecksToInput(BigInt(plan.monthly_kopecks)) : '',
  }
}

export function SavingsPlanDialog({ id, state, financialDate, readingState, readFailed, close, editTarget }: Props) {
  const session = useSession()
  const client = useQueryClient()
  const goal = state.goals.find(item => item.id === id && !item.archived_at)
  const progress = useGoalProgress(state.version)
  const target = !progress.error && progress.data?.version === state.version
    ? progress.data.goals.find(row => row.goal_id === id) : undefined
  const [saved, setSaved] = useState('0')
  const [draft, setDraft] = useState<Draft>()
  const [issue, setIssue] = useState('')
  const [retry, setRetry] = useState<PlanChange>()
  const [pending, setPending] = useState(false)
  const lock = useRef(false)
  const content = useRef<HTMLDivElement>(null)
  const focusedControl = useRef<HTMLElement | null>(null)
  const restoreAfterRead = useRef(false)
  const result = useRef<HTMLParagraphElement>(null)
  const panel = () => content.current?.closest<HTMLElement>('[role="dialog"]')
  useDraftGuard(!!draft)

  const currentDay = state.financial_date === financialDate
  const scope = queryKeys.session(session.sessionId)
  const query = useQuery({
    queryKey: [...scope, 'goal-plan', id, state.version, financialDate, target?.sequence, saved],
    enabled: currentDay && !!goal && !!target && !readFailed && !!session.token,
    queryFn: ({ signal }) => readGoalPlan(id, session, signal),
    gcTime: 0, refetchOnMount: 'always', networkMode: 'always', retry: false,
  })
  const row = query.data
  const plan = currentDay && !readFailed && !query.error && row && row.goal_id === id && row.version === state.version &&
    row.today === state.financial_date && row.balance_kopecks === String(goal?.balance.amount) &&
    row.target_sequence === target?.sequence && row.target_kopecks === target.target_kopecks &&
    BigInt(row.sequence) >= BigInt(saved) ? row : undefined
  const form = draft ?? (plan && fields(plan))
  const changed = draft && plan && draft.sequence !== plan.sequence
  const monthly = form?.monthly.trim() ? parseRubles(form.monthly) : null
  const badAmount = monthly !== null && (!Number.isSafeInteger(monthly) || monthly <= 0)
  const deadline = form?.deadline || null
  const badDate = deadline && (!z.iso.date().safeParse(deadline).success || (plan && deadline < plan.created_date))
  const disabled = !draft || !plan || changed || badAmount || badDate || query.isFetching
  const loading = readingState || query.isFetching || progress.isFetching
  useLayoutEffect(() => {
    // A background refresh can remove or disable a control without firing blur.
    const previous = focusedControl.current
    if (!previous || (previous.isConnected && !previous.matches(':disabled'))) return
    focusedControl.current = null
    if (document.activeElement === document.body || document.activeElement === previous) {
      panel()?.focus({ preventScroll: true })
    }
  })
  useLayoutEffect(() => {
    if (restoreAfterRead.current && !loading) {
      restoreAfterRead.current = false
      if (document.activeElement === panel()) {
        content.current?.querySelector<HTMLElement>(plan ? 'input:enabled' : 'button:enabled')?.focus()
      }
    } else if (document.activeElement === panel()) result.current?.focus()
  }, [loading, saved, plan, query.error])

  const refresh = () => client.invalidateQueries({ queryKey: scope })
  function retryRead() {
    restoreAfterRead.current = true
    panel()?.focus()
    void refresh()
  }

  function dismiss() {
    if (pending) return
    if (draft && !window.confirm(retry
      ? 'Результат неизвестен. Закрыть без повтора и проверить план при следующем открытии?'
      : 'Закрыть план без сохранения изменений?')) return
    close()
  }

  async function save() {
    if (lock.current || !draft || !isCurrentSession(session) || (!retry && disabled)) return
    const body = retry ?? {
      goal_id: id, expected_sequence: draft.sequence, command_id: commandId(), monthly_kopecks: monthly, deadline,
    }
    lock.current = true
    // Modal traps both Tab directions from the panel even when all controls are disabled.
    panel()?.focus({ preventScroll: true })
    setPending(true)
    setIssue('')
    try {
      const sequence = await saveGoalPlan(body, session)
      if (!isCurrentSession(session)) return
      setRetry(undefined)
      setDraft(undefined)
      // Read the current settings even on replay. A receipt can predate another edit.
      setSaved(sequence)
    } catch (cause) {
      if (!isCurrentSession(session)) return
      if (cause instanceof ApiError && cause.status >= 400 && cause.status < 500) {
        setRetry(undefined)
        setIssue(cause.status === 400 ? 'Проверьте сумму и дату цели.' : 'План изменился или цель недоступна. Проверьте данные.')
        await refresh()
      } else if (cause instanceof ApiError && cause.code === 'OFFLINE' && !retry) {
        setIssue('Нет сети. Сохраните план после подключения.')
      } else {
        setRetry(body)
        setIssue('Результат неизвестен. Повтор отправит те же настройки.')
      }
    } finally {
      lock.current = false
      setPending(false)
    }
  }

  return <Modal open title="План накоплений" onClose={pending ? undefined : dismiss}>
    <div ref={content} onFocusCapture={event => { focusedControl.current = event.target }}
      className="grid min-w-0 grid-cols-1 gap-4 text-sm text-stone-800 wrap-anywhere">
      {goal && <div>
        <h3 className="text-lg font-bold text-teal-900">{goalLabel(goal, state.goals)}</h3>
        {plan && <p>Сейчас {formatKopecks(BigInt(plan.balance_kopecks))}
          {plan.target_kopecks && ' · Цель ' + formatKopecks(BigInt(plan.target_kopecks))}</p>}
      </div>}
      {!plan && (loading ? <p role="status">Обновляем план…</p> :
        <ErrorNotice>{!goal ? 'Цель недоступна.' : 'Не удалось сверить данные плана.'}
          <Button variant="ghost" onClick={retryRead}>Обновить данные</Button>
        </ErrorNotice>)}
      {form && <form className="grid min-w-0 grid-cols-1 gap-3" onSubmit={event => { event.preventDefault(); void save() }}>
        <fieldset disabled={pending || !!retry} className="grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="Взнос в месяц, ₽" error={badAmount ? 'Введите положительную сумму до 90 071 992 547 409,91 ₽ с точностью до копейки.' : undefined}>
            <Input autoComplete="off" inputMode="decimal" placeholder="Не задан" value={form.monthly} aria-invalid={badAmount}
              onChange={event => { setDraft({ ...form, monthly: event.target.value }); setIssue('') }} />
          </Field>
          <Field label="Дата цели" error={badDate ? 'Укажите дату не раньше создания цели' + (plan ? ' · ' + formatDate(plan.created_date) : '') : undefined}>
            <Input type="date" min={plan?.created_date} max="9999-12-31" value={form.deadline} aria-invalid={!!badDate}
              className="min-w-0" onChange={event => { setDraft({ ...form, deadline: event.target.value }); setIssue('') }} />
          </Field>
        </fieldset>
        <p className="text-xs text-stone-600">Оба поля необязательны. Для сброса очистите поле и сохраните план. Считаем равные пополнения без процентов и будущих операций. Автоматических списаний нет.</p>
        {issue && <ErrorNotice>{issue}</ErrorNotice>}
        {changed && !retry && <ErrorNotice>С другой страницы сохранён новый план. Сбросьте ввод, чтобы увидеть актуальные настройки.</ErrorNotice>}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={pending || (!retry && !!disabled)}>
            {pending ? 'Сохраняем…' : retry ? 'Повторить команду' : 'Сохранить план'}
          </Button>
          {draft && !retry && <Button type="button" variant="ghost" disabled={pending || !plan}
            onClick={() => { content.current?.querySelector('input')?.focus(); setDraft(undefined); setIssue('') }}>Сбросить ввод</Button>}
        </div>
      </form>}
      {plan && !draft && <>
        {saved !== '0' && <p ref={result} tabIndex={0} role="status" className="rounded-lg font-medium text-teal-800 focus-visible:outline-teal-700">
          {saved === plan.sequence ? 'План сохранён.' : 'Показана более новая версия плана.'}
        </p>}
        <PlanEstimates plan={plan} editTarget={() => { close(); editTarget() }} />
      </>}
    </div>
  </Modal>
}
