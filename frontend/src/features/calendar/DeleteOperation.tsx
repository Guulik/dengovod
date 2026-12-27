import { useEffect, useRef } from 'react'
import type { CalendarDay, Occurrence } from '../../api/schemas'
import { Button, ErrorNotice, Modal } from '../../components/ui'
import { formatDate, moscowDate, today } from '../../lib/dates'
import { formatMoney } from '../../lib/money'
import { useUIStore } from '../../stores/uiStore'
import { target, useOperationCommand } from '../events/useOperationCommand'

export type Deletion = { operation: Occurrence; title: string; day?: CalendarDay; anchor?: string }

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

export function DeleteOperation({ snapshot, onClose }: { snapshot: Deletion; onClose: () => void }) {
  const { operation, title, day, anchor } = snapshot
  const { send, pending, retry, message, stale } = useOperationCommand()
  const alert = useRef<HTMLDivElement>(null)
  useEffect(() => { if (message) alert.current?.focus() }, [message])
  const fact = operation.status === 'CONFIRMED'
  const date = operation.effective_at ? moscowDate(new Date(operation.effective_at)) : operation.scheduled_date
  const amount = formatMoney(operation.amount)
  const beforeAnchor = operation.effective_at && anchor && Date.parse(operation.effective_at) < Date.parse(anchor)
  const estimate = fact && operation.counts_toward_day_budget && day ? dayEstimate(day, operation) : null
  const remove = async () => {
    const result = await send(retry ?? { action: 'delete', ...target(operation) })
    if (!result) return
    onClose()
    useUIStore.getState().setNotice(`Операция за ${formatDate(date)} удалена. ${beforeAnchor ? 'Операция была до сверки. Сумма сверки сохранена. ' : ''}${estimate ? 'Автоматическая оценка за день ' + estimate + '. Нового расхода нет.' : ''}`)
  }

  return (
    <Modal open title="Удалить операцию?" onClose={pending ? undefined : onClose}>
      <div className="grid min-w-0 gap-3 text-sm text-stone-700">
        <p className="break-words font-bold">{title} · {operation.kind === 'EXPENSE' ? 'Расход' : 'Доход'} {amount} · {formatDate(date)}</p>
        {fact ? <>
          <p>Факт будет удалён без возврата плана. Баланс и прогноз пересчитаются.</p>
          <p>{beforeAnchor ? 'Операция была до последней сверки. Изменится история, сумма сверки сохранится.' : 'Сумма ручной сверки сохранится. Сама операция влияет на текущий баланс, только если была после сверки.'}</p>
          {operation.counts_toward_day_budget && <p>Автоматическая оценка за день{estimate && <strong> {estimate}</strong>}. Неиспользованная часть стоимости дня {date === today() ? 'учитывается в прогнозе на вечер' : 'учитывается в балансе за завершённый день'}. Новый расход не создаётся.</p>}
        </> : operation.status === 'CANCELLED'
          ? <p>Отменённый план исчезнет без возможности восстановления. Баланс и прогноз не изменятся.</p>
          : <p>План исчезнет из календаря и прогноза. Текущий баланс не изменится.</p>}
        <p>Остальные операции сохранятся.</p>
        {message && <div ref={alert} tabIndex={-1}><ErrorNotice>{message} {retry && 'Результат удаления неизвестен. Повтор безопасен.'}</ErrorNotice></div>}
        <div className="flex flex-wrap justify-end gap-2">
          <Button autoFocus variant="secondary" onClick={onClose} disabled={pending}>{retry ? 'Закрыть' : 'Отмена'}</Button>
          <Button variant="danger" onClick={() => void remove()} disabled={pending || stale}>{pending ? 'Удаляем…' : retry ? 'Повторить удаление' : 'Удалить'}</Button>
        </div>
      </div>
    </Modal>
  )
}
