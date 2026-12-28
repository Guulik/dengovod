import { useEffect, useRef, useState, type RefObject } from 'react'
import { useCategories, type OperationCommand } from '../../api/hooks'
import type { CalendarDay, Occurrence } from '../../api/schemas'
import { Button, ErrorNotice } from '../../components/ui'
import { moscowDate, today } from '../../lib/dates'
import { formatMoney } from '../../lib/money'
import { defaultEffectiveTime, effectiveTimeToApi, moscowDateTime } from '../../lib/occurrences'
import { useUIStore } from '../../stores/uiStore'
import { FactFields } from '../events/FactFields'
import { target, useOperationCommand } from '../events/useOperationCommand'
import { eventTitle } from '../../lib/eventTitle'
import { DeleteOperation, type Deletion } from './DeleteOperation'

const statusLabels = { PLANNED: 'План', CONFIRMED: 'Факт', CANCELLED: 'Отменено' }

type CardProps = {
  occurrence: Occurrence
  day?: CalendarDay
  anchor?: string
  interaction?: RefObject<number>
  keepDraft?: (item: Occurrence) => () => void
}

export function OccurrenceCard({ occurrence, day, anchor, keepDraft, interaction }: CardProps) {
  const { send, pending, retry, message, stale, reset } = useOperationCommand()
  const [confirming, setConfirming] = useState<Occurrence>()
  const [submitted, setSubmitted] = useState<Occurrence>()
  const [deletion, setDeletion] = useState<Deletion>()
  const [effectiveTime, setEffectiveTime] = useState('')
  const [budget, setBudget] = useState(false)
  const [validationError, setValidationError] = useState('')
  const card = useRef<HTMLElement>(null)
  const fields = useRef<HTMLFieldSetElement>(null)
  const alert = useRef<HTMLDivElement>(null)
  const draft = confirming ?? deletion?.operation ?? submitted ?? (retry ? occurrence : undefined)
  useEffect(() => {
    if (draft) return keepDraft?.(draft)
  }, [draft, keepDraft])
  const item = draft ?? occurrence
  const categories = useCategories(item.kind === 'INCOME' && !item.comment.trim() && !!item.category_id)
  const title = eventTitle(item, categories.data?.categories)
  const description = `${title}, ${formatMoney(item.amount)}`
  const future = item.scheduled_date > today()
  const unavailable = !item.plan_available
  const error = validationError || message
  useEffect(() => { if (error && !document.querySelector('[aria-modal="true"]')) alert.current?.focus() }, [error])
  useEffect(() => { if (confirming) fields.current?.querySelector('input')?.focus() }, [confirming])

  const change = async (command: OperationCommand) => {
    const action = interaction?.current
    const origin = document.activeElement
    setSubmitted(item)
    const result = await send(command)
    setSubmitted(undefined)
    // DayOperations remounts on navigation, including a return to the same date.
    // A refetch may remove this payment from the day before the receipt arrives.
    if (!result || !card.current?.isConnected) return
    setConfirming(undefined)
    const focus = document.activeElement
    if (action !== interaction?.current || (focus !== origin && focus !== document.body && !card.current.contains(focus))) return
    const ui = useUIStore.getState()
    card.current.focus()
    if (retry || !result.matchesCalendar) {
      ui.setNotice('Исходная команда принята. Проверьте текущее состояние в календаре.')
      return
    }
    if (command.action === 'confirm') ui.setSelectedDate(moscowDate(new Date(command.fact.effective_at)))
    if (command.action === 'unconfirm') {
      if (result.plan_restored) ui.setSelectedDate(item.scheduled_date)
      ui.setNotice(result.plan_restored ? 'Подтверждение снято. План восстановлен.' : 'Подтверждение снято. Исходного плана больше нет.')
    }
  }

  const cancelConfirmation = () => {
    setConfirming(undefined)
    setValidationError('')
    reset()
    card.current?.focus()
  }

  const confirm = () => {
    setValidationError('')
    if (fields.current?.querySelector('input')?.validity.badInput) {
      setValidationError('Завершите ввод даты и времени исполнения')
      return
    }
    try {
      void change({ action: 'confirm', ...target(item), fact: {
        effective_at: effectiveTimeToApi(effectiveTime),
        counts_toward_day_budget: item.kind === 'EXPENSE' && budget,
      } })
    } catch (cause) {
      setValidationError(cause instanceof Error ? cause.message : 'Проверьте время исполнения')
    }
  }

  return (
    <article ref={card} tabIndex={-1} aria-label={description}
      onKeyDown={event => {
        if (event.key === 'Escape' && confirming) {
          event.stopPropagation()
          if (!pending && !retry) cancelConfirmation()
        }
      }}
      className="grid min-w-0 gap-3 rounded-2xl border border-stone-200 bg-white p-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="break-words text-sm font-bold">{title}</p>
          <p className="mt-1 text-xs text-stone-500">{statusLabels[item.status]} · {item.kind === 'INCOME' ? 'Доход' : item.necessity === 'OPTIONAL' ? 'Необязательный расход' : 'Обязательный расход'}</p>
        </div>
        <strong className={item.kind === 'INCOME' ? 'text-emerald-700' : 'text-stone-900'}>{item.kind === 'INCOME' ? '+' : '−'}{formatMoney(item.amount)}</strong>
      </div>
      {item.effective_at && <p className="text-xs text-stone-500">Исполнено: {moscowDateTime(new Date(item.effective_at)).replace('T', ' ')} (Москва).{!unavailable && ` Дата плана: ${item.scheduled_date}.`}{item.counts_toward_day_budget ? ' Из стоимости дня.' : ''}</p>}
      {item.status === 'CANCELLED' && unavailable && <p className="text-xs text-stone-600">Исходного плана нет. Восстановление недоступно.</p>}
      {item.status === 'CONFIRMED' && <p className="text-xs text-stone-600">{unavailable
        ? 'Исходного плана нет. Снятие подтверждения уберёт факт без возврата плана.'
        : 'Чтобы исправить операцию, снимите подтверждение, измените план и подтвердите заново.'}</p>}
      {confirming && <fieldset ref={fields} disabled={pending || Boolean(retry)} className="min-w-0">
        <FactFields effectiveTime={effectiveTime} onTimeChange={setEffectiveTime} expense={item.kind === 'EXPENSE'} countsTowardBudget={budget} onBudgetChange={setBudget} />
      </fieldset>}
      {error && <div tabIndex={-1} ref={alert}><ErrorNotice>{error} {retry && 'Результат неизвестен. Повтор отправит те же данные.'}</ErrorNotice></div>}
      <div className="flex flex-wrap gap-2">
        {retry ? <Button disabled={pending} onClick={() => void change(retry)}>{pending ? 'Отправляем…' : retry.action === 'confirm' ? 'Повторить подтверждение' : 'Повторить действие'}</Button>
          : confirming ? <>
            <Button disabled={pending || stale} onClick={confirm}>{pending ? 'Подтверждаем…' : 'Подтвердить факт'}</Button>
            <Button variant="ghost" disabled={pending} onClick={cancelConfirmation}>Отмена</Button>
          </> : <>
            {item.status === 'PLANNED' && <>
              {!future && <Button variant="secondary" disabled={pending} onClick={() => {
                reset()
                setConfirming(item)
                setEffectiveTime(defaultEffectiveTime(item.scheduled_date))
                setBudget(false)
              }}>Подтвердить исполнение</Button>}
              <Button variant="ghost" disabled={pending} aria-label={`Изменить операцию ${description}`} onClick={() => useUIStore.getState().openEvent(item)}>Изменить операцию</Button>
              <Button variant="ghost" disabled={pending} onClick={() => void change({ action: 'cancel', ...target(item) })}>Отменить план</Button>
            </>}
            {item.status === 'CANCELLED' && !unavailable && <Button variant="secondary" disabled={pending} onClick={() => void change({ action: 'restore', ...target(item) })}>Восстановить план</Button>}
            {item.status === 'CONFIRMED' && <Button variant="secondary" disabled={pending} onClick={() => void change({ action: 'unconfirm', ...target(item) })}>Снять подтверждение</Button>}
            <Button variant="danger" disabled={pending} aria-label={`Удалить операцию ${description}`} onClick={() => setDeletion({ operation: item, title, day, anchor })}>Удалить операцию</Button>
          </>}
      </div>
      {item.status === 'PLANNED' && future && <p className="text-xs text-stone-500">Факт можно подтвердить в день операции или позже.</p>}
      {deletion && <DeleteOperation snapshot={deletion} onClose={() => setDeletion(undefined)} />}
    </article>
  )
}
