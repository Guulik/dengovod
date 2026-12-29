import { Plus, RotateCcw, Trash2 } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { apiRequest } from '../../api/client'
import { useSession } from '../../api/hooks'
import { isCurrentSession } from '../../api/session'
import { Button, ErrorNotice, Field, Input, Select } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { parseAmount } from '../cushion/format'
import { useDraftGuard } from '../savings/useSavingsCommand'
import { comparisonSchema, planningError, type Budget, type Comparison, type Purchase } from './contract'
import { PurchaseResult } from './PurchaseResult'

const empty = (id: number, date: string) => ({ id, date, amount: '', goal: '' })
type Row = ReturnType<typeof empty>
type Outcome = { result: Comparison; purchases: Purchase[] }

function check(row: Row, budget: Budget) {
  const amount = parseAmount(row.amount, 1)
  const dateError = row.date < budget.today || row.date > budget.through || row.date.length !== 10
  const missing = !!row.goal && !budget.goals.items.some(goal => goal.goal_id === row.goal)
  return { amount, dateError, missing }
}

export function PurchaseForm({ budget, blocked, reset }: { budget: Budget; blocked: boolean; reset: () => void }) {
  const session = useSession()
  const [draft, setDraft] = useState<Row[]>()
  const rows = draft ?? [empty(0, budget.today)]
  const id = useRef(0)
  const request = useRef<AbortController | null>(null)
  const [pending, setPending] = useState(false)
  const [outcome, setOutcome] = useState<Outcome>()
  const [error, setError] = useState('')
  const [attempted, setAttempted] = useState(false)
  const form = useRef<HTMLFormElement>(null)
  const feedback = useRef<HTMLDivElement>(null)
  const focusRow = useRef<number | null>(null)
  useDraftGuard(!!draft)
  const checks = rows.map(row => check(row, budget))

  function clear() {
    request.current?.abort()
    request.current = null
    setPending(false)
    setError('')
    setOutcome(undefined)
  }

  useLayoutEffect(() => {
    clear()
    return () => request.current?.abort()
  }, [budget, blocked])

  useLayoutEffect(() => {
    if (focusRow.current === null) return
    form.current?.querySelectorAll<HTMLInputElement>('input[inputmode="decimal"]')[focusRow.current]?.focus()
    focusRow.current = null
  })

  useLayoutEffect(() => {
    if ((error || outcome) && form.current?.contains(document.activeElement)) feedback.current?.focus()
  }, [error, outcome])

  useLayoutEffect(() => {
    if (attempted) form.current?.querySelector<HTMLElement>('[aria-invalid=true]')?.focus()
  }, [attempted])

  function edit(next: Row[], focus: number | null = null) {
    clear()
    focusRow.current = focus
    const first = next[0]
    setDraft(next.length === 1 && !first.amount && !first.goal && first.date === budget.today ? undefined : next)
  }

  async function calculate(event: FormEvent) {
    event.preventDefault()
    if (blocked || request.current || !isCurrentSession(session)) return
    setAttempted(true)
    if (checks.some(item => item.amount.error || item.dateError || item.missing)) {
      if (attempted) form.current?.querySelector<HTMLElement>('[aria-invalid=true]')?.focus()
      return
    }
    const purchases = rows.map((row, i) => ({
      date: row.date, amount_kopecks: checks[i].amount.amount!, goal_id: row.goal || null,
    }))
    const controller = new AbortController()
    request.current = controller
    setPending(true)
    setError('')
    setOutcome(undefined)
    try {
      const result = await apiRequest('/planning', comparisonSchema, {
        session, method: 'POST', signal: controller.signal, body: { purchases },
      })
      if (controller.signal.aborted || !isCurrentSession(session)) return
      if (result.today !== budget.today || result.through !== budget.through) throw new Error('Period changed')
      setOutcome({ result, purchases })
    } catch (cause) {
      if (!controller.signal.aborted && isCurrentSession(session)) setError(planningError(cause))
    } finally {
      if (request.current === controller) {
        request.current = null
        setPending(false)
      }
    }
  }

  return <form ref={form} noValidate autoComplete="off" onSubmit={calculate} className="grid min-w-0 grid-cols-1 gap-3">
    <p>Проверьте до 20 покупок. Учитываем каждую строку один раз. Деньги не списываются, записи в календаре не появятся.</p>
    {rows.map((row, index) => {
      const update = (patch: Partial<Row>) => edit(rows.map(item => item === row ? { ...row, ...patch } : item))
      const { amount, dateError, missing } = checks[index]
      const invalid = (attempted || row.amount !== '') && !!amount.error
      return <fieldset key={row.id} className="grid min-w-0 grid-cols-1 gap-3 rounded-2xl border border-stone-200 bg-white p-3 md:grid-cols-3">
        <legend className="px-1 font-semibold">Покупка №{index + 1}</legend>
        <Field label="Сумма, ₽" error={invalid ? amount.error : undefined}>
          <Input inputMode="decimal" required aria-invalid={invalid} value={row.amount} placeholder="0,00"
            onChange={event => update({ amount: event.target.value })} />
        </Field>
        <Field label="Дата покупки" error={dateError ? 'Выберите дату с ' + formatDate(budget.today) + ' по ' + formatDate(budget.through) : undefined}>
          <Input type="date" className="min-w-0" min={budget.today} max={budget.through} required aria-invalid={dateError} value={row.date}
            onChange={event => update({ date: event.target.value })} />
        </Field>
        <Field label="Источник оплаты" error={missing ? 'Выберите доступный источник' : undefined}>
          <Select value={row.goal} aria-invalid={missing} onChange={event => update({ goal: event.target.value })}>
            <option value="">Свободные деньги</option>
            {missing && <option disabled value={row.goal}>Цель недоступна</option>}
            {budget.goals.items.map(item => <option key={item.goal_id} value={item.goal_id}>{item.name}</option>)}
          </Select>
        </Field>
        {rows.length > 1 && <Button type="button" variant="ghost" className="justify-self-start px-1 text-red-800 md:col-span-3"
          onClick={() => edit(rows.filter(item => item !== row), Math.min(index, rows.length - 2))}>
          <Trash2 size={16} aria-hidden />Удалить покупку №{index + 1}
        </Button>}
      </fieldset>
    })}
    <div className="flex flex-wrap gap-2">
      <Button variant="secondary" type="button" disabled={rows.length >= 20}
        onClick={() => edit([...rows, empty(++id.current, budget.today)], rows.length)}><Plus size={16} aria-hidden />Добавить покупку</Button>
      <Button type="submit" disabled={blocked} aria-disabled={pending}>{pending ? 'Считаем…' : 'Сравнить'}</Button>
      <Button type="button" variant="ghost" onClick={() => {
        edit([empty(0, budget.today)], 0)
        setAttempted(false)
        if (!blocked) reset()
      }}><RotateCcw size={16} aria-hidden />Сбросить</Button>
    </div>
    {(error || outcome) && <div ref={feedback} tabIndex={-1} className="rounded-xl focus-visible:outline-teal-700">
      {error && <ErrorNotice>{error}</ErrorNotice>}
      {outcome && <PurchaseResult {...outcome} />}
    </div>}
  </form>
}
