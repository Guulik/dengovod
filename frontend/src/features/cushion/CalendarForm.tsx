import { addDays, parseISO } from 'date-fns'
import { Plus, RotateCcw } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { Button, Field, Input, Select } from '../../components/ui'
import { today, toApiDate } from '../../lib/dates'
import { AmountField } from './AmountField'
import { parseAmount } from './format'
import { calculateCalendar, type CalendarEstimate, type Scenario } from './calculateCushion'
import { CalendarResult } from './CalendarResult'
import { CalculationOutput } from './CalculationOutput'
import { useCalculation } from './useCalculation'

import type { CushionProps } from './CushionCalculator'
import { goalLabel } from '../savings/goalNames'
import { formatMoney } from '../../lib/money'

const emptyScenario = { reserve: '', purchase: '', date: '' }

export function CalendarForm({ financialDate, calendarVersion, dayCost, goals = [] }: CushionProps) {
  const [goalId, setGoalId] = useState('')
  const active = goals.filter(goal => !goal.archived_at)
  const selected = active.find(goal => goal.id === goalId)
  const sourceError = goalId && (!selected ? 'Цель недоступна. Выберите другой источник.' :
    selected.balance.amount < 0 ? 'В этой цели отрицательный остаток. Выберите другой источник.' : '')
  const [reserve, setReserve] = useState('')
  const [target, setTarget] = useState('90')
  const [draft, setDraft] = useState<typeof emptyScenario | null>(null)
  const { pending, result, error, run, reset } = useCalculation<CalendarEstimate>()
  const form = useRef<HTMLFormElement>(null)
  const original = useRef<CalendarEstimate | undefined>(undefined)
  // Once the server rejects a source, further edits must not revive the old baseline.
  useLayoutEffect(() => { if (error) original.current = undefined }, [error])
  const start = financialDate ?? today()
  const previousDate = useRef({ start, calendarVersion })
  const [notice, setNotice] = useState('')
  useLayoutEffect(() => {
    const previous = previousDate.current
    if (previous.start === start && previous.calendarVersion === calendarVersion) return
    previousDate.current = { start, calendarVersion }
    if (!original.current && !pending && !result) return
    if (form.current?.querySelector('[role="region"]')?.contains(document.activeElement)) {
      form.current.querySelector<HTMLElement>('input:enabled, select:enabled')?.focus()
    }
    original.current = undefined
    reset()
    setNotice(previous.start === start ? 'Изменился календарь.' : 'Начался новый день.')
  }, [start, calendarVersion, reset, pending, result])
  const end = toApiDate(addDays(parseISO(start), 365))
  const cushion = parseAmount(reserve, 0)
  const days = target ? Number(target) : 90
  const invalidTarget = !/^\d*$/.test(target) || days < 1 || days > 366
  const replacement = draft?.reserve ? parseAmount(draft.reserve, 0) : undefined
  const purchase = draft?.purchase || draft?.date ? parseAmount(draft.purchase, 1) : undefined
  const dateError = purchase && draft && (draft.date < start || draft.date > end)
    ? 'Выберите дату в пределах 366 дней с сегодняшнего дня' : undefined
  const invalidScenario = draft && ((!replacement && !purchase) || replacement?.error || purchase?.error || dateError)
  const disabled = (goalId ? !!sourceError : !!cushion.error) || invalidTarget || !!invalidScenario

  function editBase() {
    original.current = undefined
    reset()
  }

  function toggleScenario() {
    if (draft) {
      setDraft(null)
      reset(original.current)
    } else {
      setDraft(emptyScenario)
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const amount = goalId || cushion.amount
    if (disabled || amount === undefined) return
    setNotice('')
    let scenario: Scenario | undefined
    if (draft) {
      scenario = {}
      if (replacement) scenario.reserve_kopecks = replacement.amount
      if (purchase && purchase.amount !== undefined) scenario.purchase = { date: draft.date, amount_kopecks: purchase.amount }
    }
    if (!draft) original.current = undefined
    const snapshot = await run(signal => calculateCalendar(amount, days, scenario, signal))
    if (snapshot) original.current = { ...snapshot, scenario: null }
  }

  return (
    <form ref={form} autoComplete="off" noValidate onSubmit={submit}>
      <p className="text-sm text-stone-600">С сегодняшнего дня учитываем остаток стоимости каждого дня и неоплаченные обязательные расходы. Доходы и текущий баланс не прибавляем.</p>
      {dayCost && <p className="mt-2 text-sm text-stone-700">Стоимость дня сегодня — {formatMoney(dayCost)} до вычета покупок.</p>}
      {notice && <p role="status" className="mt-2 text-sm text-amber-800">{notice} Повторите расчёт.</p>}
      <div className="my-4 grid grid-cols-1 gap-3" onChange={editBase}>
        {(active.length > 0 || !!goalId) && <Field label="Источник подушки" error={sourceError}>
          <Select aria-invalid={!!sourceError} value={goalId} onChange={event => setGoalId(event.target.value)}>
            <option value="">Ввести сумму вручную</option>
            {goalId && !selected && <option disabled value={goalId}>Цель недоступна</option>}
            {active.map(goal => <option key={goal.id} value={goal.id}>{goalLabel(goal, goals)} · {formatMoney(goal.balance)}</option>)}
          </Select>
        </Field>}
        {goalId ? <p className="text-sm text-teal-900">Учитываем расходы из свободных денег и выбранной цели. Остальные цели остаются отдельно.</p>
          : <AmountField label="Сумма подушки, ₽" value={reserve} onChange={setReserve} error={reserve && cushion.error} autoFocus />}
        <Field label="Срок, дней" error={invalidTarget ? 'Укажите от 1 до 366 дней' : undefined}>
          <Input inputMode="numeric" className="min-w-0 text-base" autoComplete="off" value={target} placeholder="90 по умолчанию"
            onChange={event => setTarget(event.target.value)} aria-invalid={invalidTarget} />
        </Field>
      </div>
      <Button type="button" variant="secondary" aria-expanded={!!draft} onClick={toggleScenario}
        className="mb-3 w-full text-teal-800">
        {draft ? <><RotateCcw size={16} />Сбросить сценарий</> : <><Plus size={16} />Что если</>}
      </Button>
      {draft && <div className="mb-4 grid grid-cols-1 gap-3 rounded-2xl bg-stone-100 p-3" onChange={() => reset()}>
        <p className="text-sm text-stone-600">Измените сумму подушки или добавьте разовую покупку. Можно указать и то и другое.</p>
        <AmountField label="Другая сумма подушки, ₽" value={draft.reserve} error={replacement?.error}
          onChange={reserve => setDraft({ ...draft, reserve })} />
        <AmountField label="Сумма покупки, ₽" value={draft.purchase} error={purchase?.error}
          onChange={purchase => setDraft({ ...draft, purchase })} />
        <Field label="Дата покупки" error={dateError}>
          <Input type="date" className="min-w-0 text-base" min={start} max={end} value={draft.date}
            aria-invalid={!!dateError} onChange={event => setDraft({ ...draft, date: event.target.value })} />
        </Field>
      </div>}
      <p className="mb-3 text-xs leading-relaxed text-stone-600">По нажатию «Рассчитать» ваш сервер сверит ввод с вашим календарём за 366 дней. Ввод и результат не сохраняются. Бюджет и календарь не изменятся.</p>
      <CalculationOutput disabled={disabled} pending={pending} error={error}>
        {result && <CalendarResult estimate={result} />}
      </CalculationOutput>
    </form>
  )
}
