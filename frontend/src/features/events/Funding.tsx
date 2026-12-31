import { useId } from 'react'
import type { Money } from '../../api/schemas'
import { activeSource, type SavingsGoal, type SavingsState, type useSavings } from '../../api/savings'
import { Button, ErrorNotice, Field, Select } from '../../components/ui'
import { formatMoney } from '../../lib/money'
import { goalLabel } from '../savings/goalNames'

export function FundingSelect({ label, savings, value, onChange }: {
  label: string
  savings: ReturnType<typeof useSavings>
  value: string | null
  onChange: (id: string | null) => void
}) {
  const errorId = useId()
  const state = savings.error ? undefined : savings.data
  const unavailable = !!value && !activeSource(state, value)
  const current = state?.goals.find(goal => goal.id === value)
  return (
    <div className="grid min-w-0 gap-2 wrap-anywhere">
      <Field label={label}>
        <Select className="min-w-0" value={value ?? ''} onChange={event => onChange(event.target.value || null)}
          aria-invalid={unavailable} aria-describedby={unavailable ? errorId : undefined}>
          <option value="">Свободные деньги</option>
          {unavailable && <option value={value ?? ''} disabled>{current?.name ?? 'Выбранная цель'}</option>}
          {state?.goals.filter(goal => !goal.archived_at).map(goal =>
            <option key={goal.id} value={goal.id}>{goalLabel(goal, state.goals)} · {formatMoney(goal.balance)}</option>)}
        </Select>
      </Field>
      <div id={errorId} className="text-sm">
        {savings.isLoading && <p role="status">Загружаем цели…</p>}
        {savings.error && <ErrorNotice>Не удалось получить цели. <Button type="button" variant="secondary" onClick={() => void savings.refetch()}>Обновить цели</Button></ErrorNotice>}
        {state && unavailable && <ErrorNotice>Цель недоступна. Выберите другой источник оплаты.</ErrorNotice>}
        {current && state && !unavailable && <p>Из цели «{goalLabel(current, state.goals)}»</p>}
      </div>
    </div>
  )
}

// A direct change to a displayed amount only. Date projections come from the server.
export function SignedAmount({ value, delta = 0 }: { value: Money | null; delta?: number }) {
  if (!value) return <>—</>
  const amount = Number(BigInt(value.amount) + BigInt(delta))
  if (!Number.isSafeInteger(amount)) return <>Сумма вне диапазона</>
  return <>{amount < 0 && <><span className="sr-only">минус </span><span aria-hidden="true">−</span></>}{formatMoney({ ...value, amount: Math.abs(amount) })}</>
}

function Change({ label, value, delta }: { label: string; value: Money | null; delta: number }) {
  return <p>{label} <SignedAmount value={value} /> → <strong><SignedAmount value={value} delta={delta} /></strong></p>
}

export function PurchaseSummary({ state, amount, source, planned, effectiveTime }: {
  state: SavingsState
  amount: number
  source?: SavingsGoal
  planned?: SavingsGoal
  effectiveTime: string
}) {
  // A backdated free-money fact can precede an anchor or change a completed day's estimate.
  const exact = !!source || !effectiveTime
  return (
    <div role="status" className="grid min-w-0 gap-1 rounded-xl bg-teal-50 p-3 text-sm wrap-anywhere">
      <p className="font-semibold">После покупки на {formatMoney({ amount, currency: 'RUB' })}</p>
      {source && <Change label={`В цели «${goalLabel(source, state.goals)}»`} value={source.balance} delta={-amount} />}
      {planned && planned.id !== source?.id && <Change label={`В цели «${goalLabel(planned, state.goals)}»`} value={planned.balance} delta={0} />}
      {exact && <Change label="Свободно" value={state.free} delta={source ? 0 : -amount} />}
      <Change label="В целях" value={state.in_goals} delta={source ? -amount : 0} />
      {exact ? <Change label="Всего денег" value={state.total} delta={-amount} />
        : <p>Свободные деньги и общая сумма пересчитаются с учётом времени сверки и стоимости завершённых дней.</p>}
      {source && <p>Бюджет дня и свободные деньги не изменятся.</p>}
    </div>
  )
}
