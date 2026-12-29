import { useEffect, useRef, useState, type RefObject } from 'react'
import { useCategories, type OperationCommand } from '../../api/hooks'
import { useSavings, activeSource, useForecastForPlan } from '../../api/savings'
import { useUpdateBlocker } from '../../pwa/updateGuard'
import { goalLabel } from '../savings/goalNames'
import { useDraftGuard } from '../savings/useSavingsCommand'
import { FundingSelect } from '../events/Funding'
import { FactConsequences } from '../events/FactConsequences'
import { PlanForecast } from '../events/PlanForecast'
import type { CalendarDay, Occurrence } from '../../api/schemas'
import { Button, ErrorNotice, Field, Input } from '../../components/ui'
import { formatDate, moscowDate, today } from '../../lib/dates'
import { formatMoney, parseRubles } from '../../lib/money'
import { isOverdue, planDates, planPrice } from '../../lib/planRange'
import { defaultEffectiveTime, moscowDateTime } from '../../lib/occurrences'
import { calendarEffectiveTime } from '../events/calendarTime'
import { useUIStore } from '../../stores/uiStore'
import { FactFields } from '../events/FactFields'
import { selectOperationDay, target, useOperationCommand } from '../events/useOperationCommand'
import { eventTitle } from '../../lib/eventTitle'
import { OperationReview, type Review } from './OperationReview'

const statusLabels = { PLANNED: 'План', CONFIRMED: 'Факт', CANCELLED: 'Отменено' }

// A period has no single planned instant. An empty field captures now on confirmation.
function initialTime(item: Occurrence) {
  return item.date_to ? '' : defaultEffectiveTime(item.scheduled_date)
}

export type PaymentStatus = 'draft' | 'pending' | 'unknown'
export type KeepPayment = (item: Occurrence, status: PaymentStatus) => () => void

type CardProps = {
  occurrence: Occurrence
  confirmInitially?: boolean
  onResolved?: (abandonedRequest?: boolean) => void
  day?: CalendarDay
  anchor?: string
  interaction?: RefObject<number>
  keepDraft?: KeepPayment
}

export function OccurrenceCard({ occurrence, day, anchor, keepDraft, interaction, confirmInitially, onResolved }: CardProps) {
  const { send, pending, retry, message, stale, reset } = useOperationCommand()
  const start = confirmInitially && occurrence.status === 'PLANNED' && occurrence.scheduled_date <= today()
  const [confirming, setConfirming] = useState(start ? occurrence : undefined)
  const [goalId, setGoalId] = useState(occurrence.planned_goal_id)
  const [discard, setDiscard] = useState(false)
  const [submitted, setSubmitted] = useState<{ item: Occurrence; command: OperationCommand }>()
  const [review, setReview] = useState<Review>()
  const [effectiveTime, setEffectiveTime] = useState<string | null>(() => initialTime(occurrence))
  const [price, setPrice] = useState('')
  const [budget, setBudget] = useState(false)
  const [validationError, setValidationError] = useState('')
  const card = useRef<HTMLElement>(null)
  const fields = useRef<HTMLFieldSetElement>(null)
  const alert = useRef<HTMLDivElement>(null)
  const draft = confirming ?? review?.operation ?? submitted?.item ?? (retry ? occurrence : undefined)
  const paymentStatus = pending ? 'pending' : retry ? 'unknown' : 'draft'
  useEffect(() => {
    if (draft) return keepDraft?.(draft, paymentStatus)
  }, [draft, keepDraft, paymentStatus])
  const item = draft ?? occurrence
  useUpdateBlocker(Boolean(draft))
  useDraftGuard(Boolean(draft))
  const expense = item.kind === 'EXPENSE'
  const linked = !!item.funded_goal_id || (item.plan_available && !!item.planned_goal_id)
  const savings = useSavings(expense && (linked || !!confirming))
  const state = savings.error ? undefined : savings.data
  const planned = item.plan_available ? state?.goals.find(goal => goal.id === item.planned_goal_id) : undefined
  const funded = state?.goals.find(goal => goal.id === item.funded_goal_id)
  const goal = item.status === 'CONFIRMED' ? funded : planned
  const missing = !!((item.plan_available && item.planned_goal_id && !planned) || (item.funded_goal_id && !funded))
  const source = activeSource(state, goalId)
  const showForecast = item.status === 'PLANNED' && !draft && !!planned && state?.revision === item.version
  const forecast = useForecastForPlan(state, planned, showForecast ? item : null)
  const categories = useCategories(!!item.category_id && (linked || !item.comment.trim()))
  const category = categories.data?.categories.find(category => category.id === item.category_id)
  const title = expense ? item.comment.trim() || category?.name || 'Расход без описания' : eventTitle(item, categories.data?.categories)
  const ranged = !!(item.amount_min || item.date_to)
  const displayedAmount = item.status === 'CONFIRMED' ? formatMoney(item.amount) : planPrice(item)
  const description = `${title}, ${displayedAmount}`
  const actual = item.amount_min ? parseRubles(price) : item.amount.amount
  const validPrice = Number.isSafeInteger(actual) && actual > 0
  const outsidePrice = item.amount_min && validPrice && (actual < item.amount_min.amount || actual > item.amount.amount)
  const attempt = retry ?? submitted?.command
  const displayTime = attempt?.action === 'confirm' ? moscowDateTime(new Date(attempt.fact.effective_at)) : effectiveTime
  const actualDate = displayTime?.slice(0, 10) || today()
  const outsidePeriod = displayTime !== null && item.date_to && actualDate <= today() && (actualDate < item.scheduled_date || actualDate > item.date_to)
  const future = item.scheduled_date > today()
  const unavailable = !item.plan_available
  const error = validationError || message
  useEffect(() => { if (error && !document.querySelector('[aria-modal="true"]')) alert.current?.focus() }, [error])
  useEffect(() => { if (confirming && !discard) fields.current?.querySelector('input')?.focus() }, [confirming, discard])

  const change = async (command: OperationCommand) => {
    const action = interaction?.current
    const origin = document.activeElement
    setSubmitted({ item, command })
    const result = await send(command)
    setSubmitted(undefined)
    // DayOperations remounts on navigation, including a return to the same date.
    // A refetch may remove this payment from the day before the receipt arrives.
    if (!result || !card.current?.isConnected) return
    setConfirming(undefined)
    if (onResolved) return onResolved()
    const focus = document.activeElement
    if (action !== interaction?.current || (focus !== origin && focus !== document.body && !card.current.contains(focus))) return
    const ui = useUIStore.getState()
    card.current.focus()
    if (result.matchesCalendar && command.action === 'cancel' && item.date_to && ui.selectedDate !== item.scheduled_date) {
      selectOperationDay(item.scheduled_date, card.current)
      ui.setNotice(`План отменён. Восстановить его можно в записях за ${formatDate(item.scheduled_date)}.`)
      return
    }
    if (retry || !result.matchesCalendar) {
      ui.setNotice('Исходная команда принята. Проверьте текущее состояние в календаре.')
      return
    }
    if (command.action === 'confirm') selectOperationDay(moscowDate(new Date(command.fact.effective_at)), card.current)
    if (command.action === 'restore' && item.date_to) ui.setNotice('План восстановлен.')
    if (command.action === 'unconfirm') {
      if (result.plan_restored) selectOperationDay(item.scheduled_date, card.current)
      ui.setNotice(result.plan_restored ? 'Подтверждение снято. План восстановлен.' : 'Подтверждение снято. Исходного плана больше нет.')
    }
  }

  const reviewAction = (action: Review['action']) => {
    setReview({ action, operation: item, title, day, anchor, state })
  }

  const cancelConfirmation = () => {
    if (discard) return setDiscard(false)
    if (retry || (confirming && (goalId !== item.planned_goal_id || price || (ranged && budget) ||
      ((linked || goalId || ranged) && effectiveTime !== initialTime(item))))) return setDiscard(true)
    closeDraft()
  }

  const closeDraft = () => {
    setDiscard(false)
    setConfirming(undefined)
    setValidationError('')
    reset()
    if (onResolved) return onResolved(!!retry)
    card.current?.focus()
  }

  const confirm = () => {
    setValidationError('')
    if (!validPrice) return
    if (effectiveTime === null || fields.current?.querySelector<HTMLInputElement>('input[type="datetime-local"]')?.validity.badInput) {
      setValidationError('Завершите ввод даты и времени исполнения')
      return
    }
    try {
      void change({ action: 'confirm', ...target(item), fact: {
        effective_at: calendarEffectiveTime(effectiveTime),
        ...(item.amount_min && { amount: { amount: actual, currency: 'RUB' } }),
        goal_id: expense ? goalId : null,
        counts_toward_day_budget: expense && !goalId && budget,
      } })
    } catch (cause) {
      setValidationError(cause instanceof Error ? cause.message : 'Проверьте время исполнения')
    }
  }

  return (
    <article ref={card} tabIndex={-1} aria-label={description} data-day-draft={pending || retry ? '' : undefined}
      onKeyDown={event => {
        if (event.key === 'Escape' && (confirming || retry)) {
          event.stopPropagation()
          if (!pending) cancelConfirmation()
        }
      }}
      className="grid min-w-0 grid-cols-1 gap-3 wrap-anywhere rounded-2xl border border-stone-200 bg-white p-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="break-words text-sm font-bold">{title}</p>
          <p className="mt-1 text-xs text-stone-500">{statusLabels[item.status]} · {item.kind === 'INCOME' ? 'Доход' : item.necessity === 'OPTIONAL' ? 'Необязательный расход' : 'Обязательный расход'}</p>
        </div>
        <strong className={item.kind === 'INCOME' ? 'text-emerald-700' : 'text-stone-900'}>{item.kind === 'INCOME' ? '+' : '−'}{displayedAmount}</strong>
      </div>
      {ranged && <p className="text-sm text-stone-600">
        {item.status === 'CONFIRMED' ? 'По плану' : 'Срок'} · {planDates(item)}
        {item.status === 'CONFIRMED' && ` · ${planPrice(item)}`}
      </p>}
      {expense && <p className="text-sm">
        {goal && state ? `Из цели «${goalLabel(goal, state.goals)}»` :
          (item.status === 'CONFIRMED' ? item.funded_goal_id : item.planned_goal_id) ? 'Источник — цель' : 'Свободные деньги'}
        {category && category.name !== title && ` · ${category.name}`}
      </p>}
      {missing && (savings.isLoading ? <p role="status">Получаем цели…</p> :
        <ErrorNotice>Не удалось проверить источники. <Button variant="secondary" onClick={() => void savings.refetch()}>Обновить цели</Button></ErrorNotice>)}
      {expense && item.status === 'PLANNED' && isOverdue(item, state?.financial_date ?? today()) && <p className="text-sm font-semibold text-amber-900">Просрочено</p>}
      {showForecast && <PlanForecast forecast={forecast} goal={planned} draft={item} date={state.financial_date} />}
      {item.effective_at && <p className="text-xs text-stone-500">Исполнено: {moscowDateTime(new Date(item.effective_at)).replace('T', ' ')} (Москва).{!unavailable && !ranged && ` Дата плана: ${item.scheduled_date}.`}{item.counts_toward_day_budget ? ' Из стоимости дня.' : ''}</p>}
      {item.status === 'CANCELLED' && unavailable && <p className="text-xs text-stone-600">Исходного плана нет. Восстановление недоступно.</p>}
      {item.status === 'CONFIRMED' && <p className="text-xs text-stone-600">{unavailable
        ? 'Исходного плана нет. Снятие подтверждения уберёт факт без возврата плана.'
        : 'Чтобы исправить операцию, снимите подтверждение, измените план и подтвердите заново.'}</p>}
      {confirming && <fieldset ref={fields} disabled={pending || Boolean(retry) || discard} className="grid min-w-0 grid-cols-1 gap-3">
        {expense && <>
          <p className="text-sm font-semibold">Только этот платёж</p>
          {item.amount_min && <Field label="Фактическая сумма, ₽" hint="Укажите, сколько заплатили"
            error={price && !validPrice ? 'Введите положительную сумму с точностью до копейки' : undefined}>
            <Input inputMode="decimal" autoComplete="off" required value={price} aria-invalid={!!price && !validPrice}
              onChange={event => setPrice(event.target.value)} />
          </Field>}
          <FundingSelect label="Откуда оплатить" savings={savings} value={goalId} onChange={id => {
            setGoalId(id)
            setBudget(false)
          }} />
        </>}
        <FactFields scheduledDate={item.scheduled_date} effectiveTime={displayTime} onTimeChange={value => { setEffectiveTime(value); setValidationError('') }} expense={expense && !goalId} countsTowardBudget={budget} onBudgetChange={setBudget} />
        {(outsidePrice || outsidePeriod) && <div role="status" className="rounded-xl bg-amber-50 p-3 text-sm text-amber-900">
          {outsidePrice && <p>Сумма вне диапазона {planPrice(item)}. Учтём фактическую цену.</p>}
          {outsidePeriod && <p>Дата вне запланированного периода. Покупку можно подтвердить за фактическую дату.</p>}
        </div>}
        {!pending && !retry && <FactConsequences kind={item.kind} amount={actual} goalId={expense ? goalId : null}
          effectiveTime={effectiveTime} countsTowardBudget={budget} state={savings.isFetching ? undefined : state}
          anchor={anchor} planned={planned} confirming />}
      </fieldset>}
      {error && <div tabIndex={-1} ref={alert}><ErrorNotice>
        {error} {retry && 'Результат неизвестен. Повтор отправит те же данные.'}
        {retry?.action === 'confirm' && ` Время исполнения: ${displayTime?.replace('T', ' ')} (Москва).`}
      </ErrorNotice></div>}
      <div className="flex flex-wrap gap-2">
        {discard ? <div role="alert" className="grid gap-2">
          <p>Отказаться от ввода?{retry && ' Выход не отменяет отправленную операцию. Сначала сверьте календарь.'}</p>
          <Button autoFocus onClick={() => setDiscard(false)}>Продолжить ввод</Button>
          <Button variant="danger" onClick={closeDraft}>Отказаться от ввода</Button>
        </div> : retry ? <><Button disabled={pending} onClick={() => void change(retry)}>{pending ? 'Отправляем…' : retry.action === 'confirm' ? 'Повторить подтверждение' : 'Повторить действие'}</Button><Button disabled={pending} variant="ghost" onClick={cancelConfirmation}>Закрыть форму</Button></>
          : confirming ? <>
            <Button disabled={pending || !validPrice || stale || missing || Boolean(goalId && (!source || savings.isFetching))} onClick={confirm}>{pending ? 'Подтверждаем…' : 'Подтвердить факт'}</Button>
            <Button variant="ghost" disabled={pending} onClick={cancelConfirmation}>Отмена</Button>
          </> : <>
            {item.status === 'PLANNED' && <>
              {!future && <Button variant="secondary" aria-label={linked ? `Подтвердить исполнение ${description}` : undefined} disabled={pending || missing} onClick={() => {
                reset()
                setGoalId(item.planned_goal_id)
                setConfirming(item)
                setEffectiveTime(initialTime(item))
                setPrice('')
                setBudget(false)
              }}>Подтвердить исполнение</Button>}
              <Button variant="ghost" disabled={pending} aria-label={`Изменить операцию ${description}`} onClick={() => useUIStore.getState().openEvent(item)}>Изменить операцию</Button>
              <Button variant="ghost" aria-label={linked ? `Отменить план ${description}` : undefined} disabled={pending || missing} onClick={() => void change({ action: 'cancel', ...target(item) })}>Отменить план</Button>
            </>}
            {item.status === 'CANCELLED' && !unavailable && <Button variant="secondary" disabled={pending || missing} aria-label={linked ? `Восстановить план ${description}` : undefined} onClick={() => planned?.archived_at ? reviewAction('restore') : void change({ action: 'restore', ...target(item) })}>Восстановить план</Button>}
            {item.status === 'CONFIRMED' && <Button variant="secondary" disabled={pending || missing} aria-label={linked ? `Снять подтверждение ${description}` : undefined} onClick={() => linked ? reviewAction('unconfirm') : void change({ action: 'unconfirm', ...target(item) })}>Снять подтверждение</Button>}
            <Button variant="danger" disabled={pending || missing} aria-label={`Удалить операцию ${description}`} onClick={() => reviewAction('delete')}>Удалить операцию</Button>
          </>}
      </div>
      {item.status === 'PLANNED' && future && <p className="text-xs text-stone-500">Факт можно подтвердить в день операции или позже.</p>}
      {review && <OperationReview snapshot={review} onClose={() => setReview(undefined)} onResolved={onResolved} />}
    </article>
  )
}
