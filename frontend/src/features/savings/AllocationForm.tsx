import { type ReactNode, useId, useLayoutEffect, useRef, useState } from 'react'
import { Button, ErrorNotice, Field, Input, Select } from '../../components/ui'
import { SignedAmount } from '../events/Funding'
import { formatMoney, kopecksToInput, parseRubles } from '../../lib/money'

export type AllocationLine = { goal_id: string; amount: number }
export type AllocationSnapshot = {
  version?: string
  free: number | null
  goals: readonly { id: string; name: string; balance: number; archived?: boolean }[]
}
export type AllocationFormProps = {
  snapshot: AllocationSnapshot
  onConfirm: (lines: AllocationLine[]) => Promise<void | boolean>
  renderTemplate?: (fill: (lines: AllocationLine[]) => void) => ReactNode
  renderCreate?: (finish: (id?: string) => void) => ReactNode
}

const money = (amount: number) => formatMoney({ amount, currency: 'RUB' })
const emptyRow = (key: number) => ({ key, goal: '', value: '', amountTouched: false, goalTouched: false })
const focusHeading = (node: HTMLHeadingElement | null) => node?.focus()

function Change({ label, before, delta }: { label: string; before: number; delta: number }) {
  const value = { amount: before, currency: 'RUB' as const }
  return (
    <div className="border-b border-stone-200 py-2">
      <dt className="font-medium">{label}</dt>
      <dd className="tabular-nums"><SignedAmount value={value} /> → <strong><SignedAmount value={value} delta={delta} /></strong></dd>
    </div>
  )
}

export function AllocationForm({ snapshot, onConfirm, renderCreate, renderTemplate }: AllocationFormProps) {
  const { free, goals } = snapshot
  const active = goals.filter(goal => !goal.archived)
  const [rows, setRows] = useState([emptyRow(0)])
  const [creating, setCreating] = useState<number>()
  const firstRowKey = rows[0]?.key
  const nextKey = useRef(1)
  const [review, setReview] = useState<string | null>(null)
  const [notice, setNotice] = useState<'stale' | 'rejected' | null>(null)
  const feedbackRef = useRef<HTMLSpanElement>(null)
  const formId = useId()
  const [pending, setPending] = useState(false)
  const reviewSent = useRef(false)
  const form = useRef<HTMLFormElement>(null)
  const version = JSON.stringify([snapshot.version, free, goals.map(g => [g.id, g.name, g.balance, !!g.archived])])

  useLayoutEffect(() => {
    if (notice === 'rejected') {
      feedbackRef.current?.focus()
      return
    }
    const editor = form.current
    if (!editor) return
    const invalid = editor.querySelector<HTMLElement>('[aria-invalid="true"]')
    if (invalid) invalid.focus()
    else if (!editor.contains(document.activeElement)) editor.querySelector<HTMLElement>('[data-template-action], select')?.focus()
  }, [review, version, notice, creating, firstRowKey])

  if (review !== null && review !== version) {
    if (pending) return <p role="status">Отправляем…</p>
    setReview(null)
    setNotice('stale')
  }

  const selected = new Set(rows.map(row => row.goal))
  const unavailableGoal = active.some(goal => !selected.has(goal.id))
    ? 'Цель недоступна. Выберите другую.'
    : 'Цель недоступна. Нажмите «Удалить строку».'
  const lines = rows.map(row => {
    const goal = active.find(g => g.id === row.goal)
    const amount = parseRubles(row.value)
    let error = ''
    if (!row.value.trim()) error = 'Введите сумму'
    else if (Number.isNaN(amount) && /^\d+([.,]\d{1,2})?$/.test(row.value.replace(/\s/g, ''))) {
      error = `Сумма вне допустимого диапазона. Максимум ${money(Number.MAX_SAFE_INTEGER)}`
    } else if (!Number.isSafeInteger(amount) || amount <= 0) error = 'Введите положительную сумму с точностью до копейки'
    else if (goal && !Number.isSafeInteger(goal.balance + amount)) error = 'Остаток цели слишком велик'
    return { goal, amount, error }
  })

  if (renderCreate && creating !== undefined) return renderCreate(id => {
    if (id) setRows(current => current.map(row => row.key === creating ? { ...row, goal: id } : row))
    setCreating(undefined)
  })

  const feedback = notice && (
    <ErrorNotice>
      <span ref={feedbackRef} tabIndex={-1} className="block scroll-mt-20">
        {notice === 'rejected'
          ? 'Не удалось подтвердить распределение. Введённые суммы сохранены в форме.'
          : 'Данные изменились. Проверьте распределение ещё раз.'}
      </span>
    </ErrorNotice>
  )
  const blocked = (reason: ReactNode) => <>{feedback}{reason}</>
  if (free === null) return blocked(<p>Свободный остаток неизвестен. Сначала сверьте остаток.</p>)
  if (!Number.isSafeInteger(free) || active.some(g => !Number.isSafeInteger(g.balance))) {
    return blocked(<ErrorNotice>Проверьте данные об остатках</ErrorNotice>)
  }
  if (free <= 0) return blocked(<p>Свободно сейчас {money(free)}. Для распределения нужен положительный остаток.</p>)
  if (!active.length && !renderCreate) return blocked(<p>Сначала создайте активную цель.</p>)

  // Взаимно погашающиеся остатки могут временно выйти за безопасный диапазон number.
  const saved = Number(active.reduce((sum, g) => sum + BigInt(g.balance), 0n))
  const total = saved + free
  if (!Number.isSafeInteger(saved) || !Number.isSafeInteger(total)) {
    return blocked(<ErrorNotice>Итоговая сумма вне допустимого диапазона</ErrorNotice>)
  }

  const sum = lines.reduce((value, line) => value + line.amount, 0)
  const validAmounts = lines.every(line => !line.error)
  const complete = selected.size === rows.length && lines.every(line => line.goal) && validAmounts
  const overflow = validAmounts && !Number.isSafeInteger(sum)
  const remaining = free - sum
  const savedOverflow = validAmounts && !overflow && !Number.isSafeInteger(saved + sum)
  const canReview = complete && !overflow && !savedOverflow && remaining >= 0

  function edit(next: typeof rows) {
    setRows(next)
    setNotice(null)
  }

  async function confirm() {
    if (reviewSent.current || !canReview || review !== version) return
    // Повторный клик возможен до того, как React отключит кнопку.
    reviewSent.current = true
    setPending(true)
    try {
      const accepted = await onConfirm(lines.map(({ goal, amount }) => ({ goal_id: goal!.id, amount })))
      if (accepted === false) return
      setRows([emptyRow(nextKey.current++)])
      setNotice(null)
    } catch {
      setNotice('rejected')
    } finally {
      setReview(null)
      setPending(false)
    }
  }

  if (review === version && canReview) {
    return (
      <section className="grid min-w-0 grid-cols-1 gap-3 wrap-anywhere">
        <h3 tabIndex={-1} ref={focusHeading} className="font-bold">До и после распределения</h3>
        <p className="text-sm text-stone-600">Перемещение внутри Деньговода. Деньги в банке останутся на месте.</p>
        <dl>
          {lines.map(({ goal, amount }) => (
            <Change key={goal!.id} label={goal!.name} before={goal!.balance} delta={amount} />
          ))}
          <Change label="Свободно сейчас" before={free} delta={-sum} />
          <Change label="В целях" before={saved} delta={sum} />
          <Change label="Всего денег" before={total} delta={0} />
        </dl>
        <Button type="button" disabled={pending} onClick={confirm} aria-live="polite">
          {pending ? 'Отправляем…' : `Распределить ${money(sum)}`}
        </Button>
        <Button type="button" variant="secondary" disabled={pending} onClick={() => setReview(null)}>Исправить</Button>
      </section>
    )
  }

  return (
    <form autoComplete="off" ref={form} className="grid min-w-0 grid-cols-1 gap-4 wrap-anywhere" onSubmit={event => {
      event.preventDefault()
      if (!canReview || pending) return
      reviewSent.current = false
      setNotice(null)
      setReview(version)
    }}>
      <p className="font-semibold">Свободно сейчас {money(free)}</p>
      {feedback}
      {rows.length === 1 && !rows[0].goal && !rows[0].value && renderTemplate?.(items => {
        if (items.length) edit(items.map(line => ({
          ...emptyRow(nextKey.current++), goal: line.goal_id, value: kopecksToInput(line.amount), goalTouched: true,
        })))
      })}
      {rows.map((row, index) => {
        const { goal, error } = lines[index]
        const label = goal?.name ?? String(index + 1)
        const goalError = row.goal && !goal ? unavailableGoal
          : !row.goal && row.goalTouched ? 'Выберите цель' : undefined
        const errorId = `${formId}-goal-${row.key}`
        const amountError = row.amountTouched || row.value ? error : undefined
        const update = (patch: Partial<typeof row>) => edit(rows.map(r => r === row ? { ...r, ...patch } : r))
        return (
          <fieldset key={row.key} className="grid min-w-0 grid-cols-1 gap-3 rounded-2xl bg-stone-100 p-3">
            <Field label={`Цель ${index + 1}`}>
              <Select className="min-w-0" autoFocus={!(renderTemplate && rows.length === 1 && !row.value) && !row.goal && !row.goalTouched} value={goal?.id ?? ''} required
                aria-invalid={!!goalError} aria-describedby={goalError ? errorId : undefined}
                onBlur={() => { if (!row.goal && (!renderTemplate || row.value || rows.length > 1)) update({ goalTouched: true }) }}
                onChange={e => update({ goal: e.target.value })}>
                <option value="">Выберите цель</option>
                {active.map(g => (
                  <option key={g.id} value={g.id} disabled={g.id !== row.goal && selected.has(g.id)}>
                    {g.name} · {money(g.balance)}
                  </option>
                ))}
              </Select>
            </Field>
            {renderCreate && <Button type="button" variant="secondary" aria-label={`Создать цель · строка ${index + 1}`}
              onClick={() => setCreating(row.key)}>Создать цель</Button>}
            {goalError && <span id={errorId} className="-mt-1.5 text-xs text-red-600">{goalError}</span>}
            <Field label={`Сумма, ₽ · ${label}`} error={amountError}>
              <Input inputMode="decimal" required placeholder="0,00" value={row.value}
                aria-invalid={!!amountError} onBlur={() => { if (!row.value) update({ amountTouched: true }) }}
                onChange={e => update({ value: e.target.value })} />
            </Field>
            {rows.length > 1 && (
              <Button type="button" variant="ghost" aria-label={`Удалить строку · ${label}`} onClick={() => {
                edit(rows.filter(r => r !== row))
                form.current?.querySelectorAll('select')[index === 0 ? 1 : index - 1]?.focus()
              }}>Удалить строку</Button>
            )}
          </fieldset>
        )
      })}
      {(rows.length < active.length || (renderCreate && rows.every(row => row.goal))) && (
        <Button type="button" variant="secondary" onClick={() => edit([...rows, emptyRow(nextKey.current++)])}>
          Ещё цель
        </Button>
      )}
      <div aria-live="polite" className="text-sm">
        {overflow ? <ErrorNotice>Сумма распределения слишком велика</ErrorNotice>
          : savedOverflow ? <ErrorNotice>Итог в целях выходит за допустимый диапазон</ErrorNotice>
          : validAmounts && remaining < 0 ? <ErrorNotice>Не хватает {money(-remaining)}</ErrorNotice>
          : validAmounts && <p>Распределить {money(sum)} · Останется свободно {money(remaining)}</p>}
      </div>
      <Button type="submit" disabled={!canReview || pending}>Проверить</Button>
    </form>
  )
}
