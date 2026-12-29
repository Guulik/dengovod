import { useQueryClient } from '@tanstack/react-query'
import { useSyncExternalStore } from 'react'
import { z } from 'zod'
import { ApiError } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { activeSource, type SavingsGoal, type SavingsState } from '../../api/savings'
import type { balanceSchema, Occurrence } from '../../api/schemas'
import { snapshotTime } from '../../api/snapshots'
import { moscowDateTime } from '../../lib/dates'
import { formatKopecks } from '../../lib/money'
import { effectiveTimeToApi } from '../../lib/occurrences'
import { usePwaState } from '../../pwa/state'
import { goalLabel } from '../savings/goalNames'
import { PurchaseSummary } from './Funding'

// The dashboard already observes this query. Read its state without a
// separate fetch that might return a different revision from the dashboard.
function useLastAnchor(fallback?: string) {
  const client = useQueryClient()
  const offline = usePwaState(s => s.offline)
  const { sessionId } = useSession()
  const key = queryKeys.balance(sessionId)
  const balance = useSyncExternalStore(client.getQueryCache().subscribe,
    () => client.getQueryState<z.infer<typeof balanceSchema>>(key))
  if (offline || snapshotTime(balance?.data, offline) !== undefined) return 'offline'
  if (!balance) return fallback ? instant(fallback) : undefined
  if (balance.fetchStatus !== 'idle') return undefined
  if (balance.error instanceof ApiError && balance.error.code === 'ANCHOR_REQUIRED') return 'missing'
  if (balance.error || balance.isInvalidated || balance.data?.needs_balance_review) return undefined
  const at = balance.data?.anchor?.anchored_at
  return at ? instant(at) : undefined
}

// The server may send nanoseconds, while JS Date only keeps milliseconds.
// Convert whole seconds to Moscow time and compare all nine fractional digits.
function instant(value: string) {
  const parts = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(Z|[+-]\d\d:\d\d)$/.exec(value)
  if (!parts || !z.iso.datetime({ offset: true }).safeParse(value).success) return
  const time = new Date(parts[1] + parts[3])
  if (!Number.isFinite(time.getTime())) return
  const local = moscowDateTime(time)
  const fraction = parts[2] ?? ''
  return {
    day: local.slice(0, 10),
    key: local + '.' + fraction.padEnd(9, '0'),
    label: local.replace('T', ' ') + (fraction ? ',' + fraction : ''),
  }
}

function freeImpact(boundary: ReturnType<typeof useLastAnchor>, fact: ReturnType<typeof instant>, expense: boolean, marked: boolean) {
  if (boundary === 'offline') return 'Нет актуальных данных о сверке. Влияние на остаток можно проверить после подключения.'
  if (boundary === 'missing') return 'Сверок ещё нет. Факт попадёт в историю и аналитику. Свободный остаток неизвестен до первой сверки.'
  if (!boundary || !fact) return 'Время последней сверки недоступно. Влияние на свободные деньги пока неизвестно.'
  const earlier = fact.key < boundary.key
  const adjustsDay = marked && fact.day >= boundary.day
  const impact = !expense ? 'Доход увеличит свободные деньги.' : adjustsDay
    ? 'Расход войдёт в расчёт свободных денег.' : 'Расход уменьшит свободные деньги.'
  return <>
    <p>Последняя сверка · {boundary.label} (Москва)</p>
    {earlier ? <p>До сверки. Сумма уже учтена в сверке. {expense ? 'Повторного списания' : 'Повторного зачисления'} не будет.
      {!adjustsDay && ' Текущий свободный остаток не изменится.'}</p>
      : <p>{fact.key === boundary.key ? 'Время совпадает. Новую запись учтём после сверки.' : 'После сверки.'}
        {' '}{impact}</p>}
    {adjustsDay && <p>Пересчитаем остаток стоимости дня. Если день уже завершён, это может изменить свободный остаток.</p>}
  </>
}

type Props = {
  kind: Occurrence['kind']
  amount: number
  effectiveTime: string | null
  goalId: string | null
  countsTowardBudget: boolean
  state?: SavingsState
  anchor?: string
  planned?: SavingsGoal
  confirming?: boolean
}

export function FactConsequences({ kind, amount, effectiveTime, goalId, countsTowardBudget, state, anchor, planned, confirming }: Props) {
  const last = useLastAnchor(anchor)
  if (effectiveTime === null) return null
  let fact: ReturnType<typeof instant>
  try {
    fact = instant(effectiveTimeToApi(effectiveTime))
  } catch {
    return null
  }
  const expense = kind === 'EXPENSE'
  const source = activeSource(state, goalId)
  const account = !goalId ? 'Свободные деньги' : source && state
    ? 'Цель «' + goalLabel(source, state.goals) + '»' : 'Выбранная цель'
  const valid = Number.isSafeInteger(amount) && amount > 0
  // A historical payment from free funds does not imply a direct debit
  // against the displayed balance. Show amounts only for known direct changes.
  const direct = source || (!goalId && !effectiveTime && typeof last === 'object' && fact && fact.key >= last.key)
  return <>
    <div aria-live="polite" className="grid gap-1 rounded-xl bg-stone-100 p-3 text-sm text-stone-800 wrap-anywhere">
      <p className="font-semibold">{expense ? 'Расход' : 'Доход'}{valid && ' · ' + formatKopecks(BigInt(amount))}
        {' · '}{account}</p>
      {goalId ? <p>Расход уменьшит остаток цели независимо от сверки свободных денег. Дневной бюджет не изменится.</p>
        : freeImpact(last, fact, expense, expense && countsTowardBudget)}
      {!goalId && planned && state && effectiveTime && <p>В цели «{goalLabel(planned, state.goals)}» деньги останутся.</p>}
      {confirming && <p>Подтверждение заменит план одним фактом. В прогнозе план больше не учитывается.</p>}
    </div>
    {valid && expense && state && last !== 'offline' && direct &&
      <PurchaseSummary state={state} source={source} planned={planned} amount={amount} effectiveTime={effectiveTime} />}
  </>
}
