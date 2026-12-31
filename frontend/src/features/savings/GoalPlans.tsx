import { useLayoutEffect, useRef, useState } from 'react'
import { useCalendar, useCategories } from '../../api/hooks'
import type { Occurrence } from '../../api/schemas'
import type { SavingsPlan, SavingsState } from '../../api/savings'
import { Button, ErrorNotice } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { formatMoney } from '../../lib/money'
import { OccurrenceCard, type KeepPayment } from '../calendar/OccurrenceCard'

type Draft = { pinned?: Occurrence; keepDraft: KeepPayment }

function SelectedPlan({ plan, revision, confirm, resolved, pinned, keepDraft }: Draft & {
  plan: SavingsPlan; revision: string; confirm: boolean; resolved: (abandonedRequest?: boolean) => void
}) {
  const calendar = useCalendar(plan.scheduled_date, plan.scheduled_date)
  const day = calendar.data?.days.find(day => day.date === plan.scheduled_date)
  const item = pinned ?? day?.events.find(item => item.operation_id === plan.operation_id)
  if (!pinned && calendar.error) return <ErrorNotice>Не удалось загрузить платёж. Обновите данные.</ErrorNotice>
  if (!pinned && !calendar.data) return <p role="status">Получаем платёж…</p>
  if (!item || item.status !== 'PLANNED' || (!pinned && item.version !== revision) || item.planned_goal_id !== plan.goal_id) {
    return <ErrorNotice>Платёж изменился. Обновите данные и выберите его заново.</ErrorNotice>
  }
  return <OccurrenceCard occurrence={item} day={day} keepDraft={keepDraft} confirmInitially={confirm} onResolved={resolved} />
}

export function GoalPlans({ plans, state, refresh, confirm, finish, pinned, keepDraft }: Draft & {
  plans: SavingsPlan[]; state: SavingsState; refresh: () => void; confirm: boolean; finish: (unknown?: boolean) => void
}) {
  const [selected, setSelected] = useState<SavingsPlan>()
  const categories = useCategories(plans.some(item => item.category_id))
  const list = useRef<HTMLDivElement>(null)
  // A successful payment can disappear from both reads before its response arrives.
  const rows = pinned && selected ? [selected] : plans
  const active = rows.find(plan => plan.operation_id === selected?.operation_id)
  useLayoutEffect(() => {
    if (selected && !active) {
      setSelected(undefined)
      list.current?.focus()
    }
  }, [selected, active])
  return (
    <div ref={list} tabIndex={-1} className="grid min-w-0 scroll-mt-24 gap-2">
      {rows.map(plan => {
        const category = categories.data?.categories.find(item => item.id === plan.category_id)?.name
        const title = plan.comment.trim() || category || 'Расход без описания'
        const expanded = selected?.operation_id === plan.operation_id
        return (
          <div key={plan.operation_id} className="grid min-w-0 gap-2">
            <button type="button" aria-expanded={expanded} disabled={!!pinned} onClick={() => setSelected(expanded ? undefined : plan)}
              className="grid min-w-0 gap-1 rounded-xl border border-stone-200 bg-white p-3 text-left text-sm hover:border-teal-600 focus-visible:outline-teal-700">
              <span className="flex flex-wrap justify-between gap-x-2 font-semibold text-teal-900">
                <span>{title}</span><span>{formatMoney(plan.amount)}</span>
              </span>
              {plan.comment.trim() && category && <span>{category}</span>}
              <span>{formatDate(plan.scheduled_date)} · {plan.necessity === 'REQUIRED' ? 'Обязательный' : 'Необязательный'}</span>
              {plan.scheduled_date < state.financial_date && <strong className="text-amber-900">Просрочено</strong>}
            </button>
            {expanded && <SelectedPlan plan={plan} pinned={pinned} keepDraft={keepDraft} revision={state.revision} confirm={confirm} resolved={abandoned => {
              if (confirm || abandoned) return finish(abandoned)
              setSelected(undefined)
              list.current?.focus()
            }} />}
          </div>
        )
      })}
      {(active || categories.error) && <Button type="button" variant="ghost" onClick={refresh}>Обновить данные</Button>}
    </div>
  )
}
