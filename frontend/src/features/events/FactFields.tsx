import { useRef } from 'react'
import { Button, Field, Input } from '../../components/ui'
import { firstCalendarDate } from './calendarTime'
import { moscowDateTime } from '../../lib/occurrences'

// Empty string represents the explicit "now" mode used by effectiveTimeToApi.
// null is an incomplete manual edit. It must never be sent as "now".
export function FactFields({ effectiveTime, onTimeChange, expense, countsTowardBudget, onBudgetChange, scheduledDate }: {
  effectiveTime: string | null
  onTimeChange: (value: string | null) => void
  expense: boolean
  countsTowardBudget: boolean
  onBudgetChange: (value: boolean) => void
  scheduledDate: string
}) {
  const previous = useRef<string | null>(null)
  const group = useRef<HTMLDivElement>(null)
  const field = () => group.current?.querySelector<HTMLInputElement>('input[type="datetime-local"]')
  const now = effectiveTime === ''
  return (
    <div ref={group} className="grid min-w-0 grid-cols-1 gap-3 rounded-xl bg-stone-100 p-3">
      <p className="text-sm font-medium">Дата плана · {scheduledDate}</p>
      <div role="group" aria-label="Когда исполнено" className="flex flex-wrap gap-1">
        <Button type="button" className="min-h-11 px-3" aria-pressed={now} variant={now ? 'primary' : 'secondary'}
          onClick={() => {
            if (effectiveTime) previous.current = effectiveTime
            const input = field()
            if (input) input.value = ''
            onTimeChange('')
          }}>Сейчас</Button>
        <Button type="button" className="min-h-11 flex-1 px-2" aria-pressed={!now} variant={now ? 'secondary' : 'primary'}
          onClick={() => {
            if (now) onTimeChange(previous.current)
            field()?.focus()
          }}>Указать дату и время</Button>
      </div>
      <Field label="Фактические дата и время (Москва)" hint={now
        ? 'Без времени — исполнить сейчас, в момент нажатия.'
        : 'Дата исполнения определит день в календаре и месяц в аналитике.'}>
        <Input className="min-w-0 px-2" type="datetime-local" min={firstCalendarDate + 'T00:00'} max={moscowDateTime()}
          step="1" value={effectiveTime ?? ''} onChange={event => onTimeChange(event.target.value || null)} />
      </Field>
      {expense && (
        <label className="flex items-start gap-2 text-sm text-stone-700">
          <input type="checkbox" className="mt-1 size-4 shrink-0 accent-teal-800" checked={countsTowardBudget} onChange={(event) => onBudgetChange(event.target.checked)} />
          Повседневная трата — из стоимости дня
        </label>
      )}
    </div>
  )
}
