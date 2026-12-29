import { useEffect, useRef } from 'react'
import type { SavingsState } from '../../api/savings'
import { goalLabel } from '../savings/goalNames'
import { SignedAmount } from '../events/Funding'
import type { CalendarDay, Occurrence } from '../../api/schemas'
import { Button, ErrorNotice, Modal } from '../../components/ui'
import { formatDate, moscowDate, today } from '../../lib/dates'
import { planDates, planPrice } from '../../lib/planRange'
import { formatMoney } from '../../lib/money'
import { useUIStore } from '../../stores/uiStore'
import { selectOperationDay, target, useOperationCommand } from '../events/useOperationCommand'

export type Review = {
  action: 'delete' | 'unconfirm' | 'restore'
  operation: Occurrence
  title: string
  day?: CalendarDay
  anchor?: string
  state?: SavingsState
}

// Preview only the automatic part of this day. The server recalculates the balance.
function dayEstimate(day: CalendarDay, operation: Occurrence) {
  let remaining = BigInt(day.day_cost.amount)
  for (const item of day.events) {
    if (item.status === 'CONFIRMED' && item.kind === 'EXPENSE' && item.counts_toward_day_budget && item.operation_id !== operation.operation_id) {
      remaining -= BigInt(item.amount.amount)
    }
  }
  const money = (amount: bigint) => formatMoney({ amount: amount > 0n ? Number(amount) : 0, currency: 'RUB' })
  return `${money(remaining - BigInt(operation.amount.amount))} → ${money(remaining)}`
}

function correctionSources({ operation, state, action }: Review) {
  const payment = operation.status === 'CONFIRMED'
    ? state?.goals.find(goal => goal.id === operation.funded_goal_id) : undefined
  const plan = operation.plan_available
    ? state?.goals.find(goal => goal.id === operation.planned_goal_id) : undefined
  const archives = new Set<string>()
  if (payment?.archived_at) archives.add(payment.id)
  if (action !== 'delete' && plan?.archived_at) archives.add(plan.id)
  const paymentName = payment && state ? goalLabel(payment, state.goals) : null
  const planName = plan && state ? goalLabel(plan, state.goals) : null
  return { payment, plan, paymentName, planName, archives: Array.from(archives) }
}

function CorrectionEffects({ snapshot }: { snapshot: Review }) {
  const { action, operation, state } = snapshot
  const { plan, planName, payment, paymentName } = correctionSources(snapshot)
  const amount = formatMoney(operation.amount)
  const returned = payment?.id === plan?.id && payment ? operation.amount.amount : 0
  const planned = operation.necessity === 'REQUIRED' ? (operation.planned_amount ?? operation.amount).amount : 0
  return <>
    {payment && <>
      {payment.archived_at && <p>Цель «{paymentName}» снова станет активной.</p>}
      <p>В «{paymentName}» вернутся {amount}. Остаток <SignedAmount value={payment.balance} /> → <SignedAmount value={payment.balance} delta={operation.amount.amount} />.</p>
      <p>История цели изменится со дня покупки. Свободные деньги, сверка и бюджет дня сохранятся.</p>
      {state && <p>В целях <SignedAmount value={state.in_goals} delta={operation.amount.amount} /> · Всего денег <SignedAmount value={state.total} delta={operation.amount.amount} /></p>}
    </>}
    {action === 'delete' ? <>
      {plan && plan.id !== payment?.id && <p>Цель плана «{planName}» {plan.archived_at ? 'останется в архиве' : 'не изменится'}. Остаток <SignedAmount value={plan.balance} />.</p>}
    </> : operation.plan_available ? <>
      {plan?.archived_at && plan.id !== payment?.id && <p>Цель «{planName}» снова станет активной.</p>}
      <p>Вернётся план на {planDates(operation)} · {planPrice(operation)} · {operation.necessity === 'OPTIONAL' ? 'необязательный' : 'обязательный'} · {plan ? `из цели «${planName}»` : 'из свободных денег'}.</p>
      {plan && plan.id !== payment?.id && <p>В цели «{planName}» останется <SignedAmount value={plan.balance} />.</p>}
      {/* Archived goals have no open plans. This will be the only one. */}
      {plan?.archived_at && <p>Прогноз на {formatDate(operation.scheduled_date)} · <SignedAmount value={plan.balance} delta={returned - planned} /></p>}
    </> : <p>Исходного плана нет. Снятие подтверждения уберёт факт без возврата плана.</p>}
  </>
}

const reviewTitles = { delete: 'Удалить операцию?', restore: 'Восстановить план?', unconfirm: 'Снять подтверждение?' }

export function OperationReview({ snapshot, onClose, onResolved }: {
  snapshot: Review
  onClose: () => void
  onResolved?: () => void
}) {
  const { action, operation, title, day, anchor } = snapshot
  const { payment, paymentName, planName, archives } = correctionSources(snapshot)
  const { send, pending, retry, message, stale } = useOperationCommand()
  const alert = useRef<HTMLDivElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  useEffect(() => { if (message) alert.current?.focus() }, [message])
  const fact = operation.status === 'CONFIRMED'
  const date = operation.effective_at ? moscowDate(new Date(operation.effective_at)) : operation.scheduled_date
  const amount = fact ? formatMoney(operation.amount) : planPrice(operation)
  const beforeAnchor = operation.effective_at && anchor && Date.parse(operation.effective_at) < Date.parse(anchor)
  const estimate = fact && operation.counts_toward_day_budget && day ? dayEstimate(day, operation) : null
  const confirmLabel = action === 'delete'
    ? payment?.archived_at ? `Восстановить «${paymentName}» и удалить операцию` : 'Удалить'
    : action === 'restore' ? 'Восстановить цель и план'
      : archives.length === 2 ? 'Восстановить обе цели и снять подтверждение'
        : archives.length === 1 ? 'Восстановить цель и снять подтверждение' : 'Снять подтверждение'

  const submit = async () => {
    const result = await send(retry ?? {
      action, ...target(operation),
      ...(archives.length ? { restore_archived_goal_ids: archives } : {}),
    })
    if (!result || !panel.current?.isConnected) return
    onClose()
    if (onResolved) return onResolved()
    const ui = useUIStore.getState()
    if (retry || !result.matchesCalendar) {
      ui.setNotice('Исходная команда принята. Проверьте текущее состояние в календаре.')
      return
    }
    const returned = paymentName ? `${amount} вернулись в цель «${paymentName}». ` : ''
    if (action === 'unconfirm') {
      if (result.plan_restored) selectOperationDay(operation.scheduled_date, panel.current)
      ui.setNotice(returned + (result.plan_restored ? 'Подтверждение снято. План восстановлен.' : 'Подтверждение снято. Исходного плана больше нет.'))
    } else if (action === 'restore') {
      ui.setNotice(`Цель «${planName}» снова активна. План восстановлен.`)
    } else {
      ui.setNotice(`Операция за ${formatDate(date)} удалена. ${returned}${beforeAnchor ? 'Операция была до сверки. Сумма сверки сохранена. ' : ''}${estimate ? 'Автоматическая оценка за день ' + estimate + '. Нового расхода нет.' : ''}`)
    }
  }

  return (
    <Modal open title={reviewTitles[action]} onClose={pending ? undefined : onClose}>
      <div ref={panel} data-day-draft={pending || retry ? '' : undefined} className="grid min-w-0 grid-cols-1 gap-3 text-sm wrap-anywhere text-stone-700">
        <p className="font-bold">{title} · {operation.kind === 'EXPENSE' ? 'Расход' : 'Доход'} {amount} · {fact ? formatDate(date) : planDates(operation)}</p>
        {operation.kind === 'EXPENSE' && <p>Источник {fact ? 'оплаты' : 'плана'} · {(fact ? paymentName : planName) ?? 'Свободные деньги'}</p>}
        {fact ? <>
          {action === 'delete' && <p>Факт будет удалён без возврата плана. Баланс и прогноз пересчитаются.</p>}
          {!payment && <p>{beforeAnchor ? 'Операция была до последней сверки. Изменится история, сумма сверки сохранится.' : 'Сумма ручной сверки сохранится. Сама операция влияет на текущий баланс, только если была после сверки.'}</p>}
          {operation.counts_toward_day_budget && <p>Автоматическая оценка за день{estimate && <strong> {estimate}</strong>}. Неиспользованная часть стоимости дня {date === today() ? 'учитывается в прогнозе на вечер' : 'учитывается в балансе за завершённый день'}. Новый расход не создаётся.</p>}
        </> : action === 'delete' && (operation.status === 'CANCELLED'
          ? <p>Отменённый план исчезнет без возможности восстановления. Баланс и прогноз не изменятся.</p>
          : <p>План исчезнет из календаря и прогноза. Текущий баланс не изменится.</p>)}
        <CorrectionEffects snapshot={snapshot} />
        <p>Остальные операции сохранятся.</p>
        {message && <div ref={alert} tabIndex={-1}><ErrorNotice>{message} {retry && <>{action === 'delete' ? 'Результат удаления неизвестен.' : 'Результат неизвестен.'} Повтор безопасен. Закрытие не отменяет отправленную операцию.</>}</ErrorNotice></div>}
        <div className="flex flex-wrap justify-end gap-2">
          <Button autoFocus variant="secondary" onClick={onClose} disabled={pending}>{retry ? 'Закрыть' : 'Отмена'}</Button>
          <Button variant={action === 'delete' ? 'danger' : 'primary'} onClick={() => void submit()} disabled={pending || stale}>
            {pending ? 'Сохраняем…' : retry ? action === 'delete' ? 'Повторить удаление' : 'Повторить действие' : confirmLabel}
          </Button>
        </div>
      </div>
    </Modal>
  )
}
