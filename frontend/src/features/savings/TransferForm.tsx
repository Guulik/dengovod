import { useState } from 'react'
import type { SavingsGoal, SavingsState } from '../../api/savings'
import { Button, ErrorNotice, Field, Input, Select } from '../../components/ui'
import { formatMoney, parseRubles } from '../../lib/money'
import { SignedAmount } from '../events/Funding'
import { goalLabel } from './goalNames'
import type { Receipt, SavingsCommand } from './useSavingsCommand'

type Props = {
  state: SavingsState
  goal: SavingsGoal
  move: boolean
  command: SavingsCommand
  done: (receipt: Receipt) => void
}

const money = (amount: number) => formatMoney({ amount, currency: 'RUB' })

function Change({ label, before, delta }: { label: string; before?: number; delta: number }) {
  const value = before === undefined ? null : { amount: before, currency: 'RUB' as const }
  return (
    <div className="border-b border-stone-200 py-2">
      <dt className="font-medium">{label}</dt>
      <dd className="tabular-nums">{before === undefined ? 'Неизвестно' : <><SignedAmount value={value} /> → <strong><SignedAmount value={value} delta={delta} /></strong></>}</dd>
    </div>
  )
}

export function TransferForm({ state, move, goal, command, done }: Props) {
  const [destination, setDestination] = useState('')
  const [value, setValue] = useState('')
  const targets = state.goals.filter(item => !item.archived_at && item.id !== goal.id)
  const target = targets.find(item => item.id === destination)
  const amount = parseRubles(value)
  const available = goal.balance.amount
  const free = state.free?.amount
  const saved = state.in_goals.amount
  const error = !Number.isSafeInteger(amount) || amount <= 0 ? 'Введите положительную сумму с точностью до копейки'
    : !move && amount > available ? `Можно вернуть не больше ${money(available)}`
    : !Number.isSafeInteger(available - amount) || (move ? target && !Number.isSafeInteger(target.balance.amount + amount)
      : !Number.isSafeInteger(saved - amount) || (free !== undefined && !Number.isSafeInteger(free + amount)))
      ? 'Сумма выходит за допустимый диапазон' : undefined
  const valid = !error && (!move || !!target)
  const source = goalLabel(goal, state.goals)

  return (
    <form autoComplete="off" className="grid min-w-0 grid-cols-1 gap-3" onSubmit={event => {
      event.preventDefault()
      if (!valid) return
      if (move && target) void command.send(state.version, { action: 'move', from_goal_id: goal.id, to_goal_id: target.id, amount }, done)
      if (!move) void command.send(state.version, { action: 'return', goal_id: goal.id, amount }, done)
    }}>
      <p>Из цели «{source}» · <SignedAmount value={goal.balance} /></p>
      <p className="text-sm text-stone-600">Перемещение внутри Деньговода. Деньги в банке останутся на месте.</p>
      {move && <Field label="В какую цель">
        <Select autoFocus required className="min-w-0" value={target?.id ?? ''} onChange={event => setDestination(event.target.value)}>
          <option value="">Выберите цель</option>
          {targets.map(item => <option key={item.id} value={item.id}>{goalLabel(item, state.goals)} · {money(item.balance.amount)}</option>)}
        </Select>
      </Field>}
      {move && destination && !target && <ErrorNotice>Цель недоступна. Выберите другую.</ErrorNotice>}
      <Field label="Сумма, ₽" error={value && error}>
        <Input autoFocus={!move} required inputMode="decimal" value={value} aria-invalid={!!value && !!error}
          onChange={event => setValue(event.target.value)} />
      </Field>
      {valid && <dl className="text-sm" aria-live="polite">
        <Change label={source} before={available} delta={-amount} />
        {move && target && <Change label={goalLabel(target, state.goals)} before={target.balance.amount} delta={amount} />}
        <Change label="Свободно сейчас" before={free} delta={move ? 0 : amount} />
        <Change label="В целях" before={saved} delta={move ? 0 : -amount} />
        <Change label="Всего денег" before={state.total?.amount} delta={0} />
      </dl>}
      <Button type="submit" disabled={!valid}>{move ? 'Переместить' : 'Вернуть в свободные'}{valid && ' ' + money(amount)}</Button>
    </form>
  )
}
