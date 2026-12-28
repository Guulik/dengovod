import { useState } from 'react'
import { Button } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import type { CalendarEstimate } from './calculateCushion'
import { Runway } from './Runway'
import { daysText, rubles } from './format'

type Coverage = CalendarEstimate['base']

function Comparison({ base, scenario }: { base: Coverage; scenario: Coverage }) {
  const change = scenario.full_days - base.full_days
  const diff = change < 0n ? -change : change
  const bounded = base.lower_bound || scenario.lower_bound
  return (
    <div className="mt-4 rounded-xl bg-teal-50 p-3 text-sm text-teal-950">
      <p className="font-bold">Что если · {diff === 0n
        ? bounded ? 'Оба варианта покрывают 366 дней' : 'Срок не изменился'
        : `${bounded ? 'минимум ' : ''}на ${diff} ${daysText(diff)} ${change > 0n ? 'больше' : 'меньше'}`}</p>
      <p>Исходно — {base.lower_bound && 'не менее '}{String(base.full_days)} {daysText(base.full_days)}</p>
      {(base.shortfall_date || scenario.shortfall_date) && <p>Первая нехватка — {base.shortfall_date ? formatDate(base.shortfall_date) : 'за пределами расчёта'} → {scenario.shortfall_date ? formatDate(scenario.shortfall_date) : 'за пределами расчёта'}</p>}
      {!bounded && change !== 0n && <p>На {String(diff)} {daysText(diff)} {change > 0n ? 'позже' : 'раньше'}</p>}
    </div>
  )
}

function Cost({ name, amount }: { name: string; amount: bigint }) {
  return (
    <li className="flex flex-wrap justify-between gap-x-2">
      <span>{name}</span><strong className="tabular-nums">{rubles(amount)}</strong>
    </li>
  )
}

function Details({ item, estimate }: { item: Coverage; estimate: CalendarEstimate }) {
  const { shortfall_date, deficit_kopecks, payments } = item
  return (
    <div className="grid gap-3">
      {shortfall_date && deficit_kopecks !== null && (
        <div className="rounded-xl bg-amber-50 p-3 text-amber-950">
          <p className="font-bold">Первая нехватка — {formatDate(shortfall_date)}</p>
          <p>Не хватает {rubles(deficit_kopecks)}</p>
          {payments.length > 0 && <>
            <p className="mt-2 text-xs">Обязательные платежи в этот день</p>
            <ul>{payments.map((payment, i) => <Cost key={i} name={payment.name} amount={payment.amount_kopecks} />)}</ul>
          </>}
        </div>
      )}
      {item.no_expenses && <p>За 366 дней расходов нет. За пределами этого периода срок неизвестен.</p>}
      <div>
        <p className="mb-1 font-semibold">Расходы с {formatDate(estimate.today)} по {formatDate(shortfall_date ?? estimate.through)} включительно</p>
        <ul className="space-y-1 text-stone-600">
          <Cost name="Повседневные" amount={item.daily_kopecks} />
          <Cost name="Обязательные" amount={item.required_kopecks} />
          {item.purchase_kopecks > 0n && <Cost name="Покупка" amount={item.purchase_kopecks} />}
        </ul>
      </div>
      <div className="border-t border-stone-200 pt-3">
        <p>На {estimate.target_days} {daysText(BigInt(estimate.target_days))} нужно <strong>{rubles(item.target_kopecks)}</strong></p>
        <p className="font-semibold text-teal-800">{item.target_remaining_kopecks > 0n
          ? `Осталось накопить ${rubles(item.target_remaining_kopecks)}` : 'На выбранный срок хватает'}</p>
      </div>
    </div>
  )
}

export function CalendarResult({ estimate }: { estimate: CalendarEstimate }) {
  const { base, scenario } = estimate
  const main = scenario ?? base
  const [showBase, setShowBase] = useState(false)
  return (
    <div className="space-y-3 text-sm wrap-anywhere">
      {estimate.reserve_kopecks !== undefined && <p className="mt-3">На момент расчёта в цели <strong>{rubles(estimate.reserve_kopecks)}</strong></p>}
      {scenario && <Comparison base={base} scenario={scenario} />}
      <Runway estimate={main} lowerBound={main.lower_bound} />
      <Details item={main} estimate={estimate} />
      {scenario && <>
        <Button type="button" variant="secondary" className="w-full" aria-expanded={showBase} onClick={() => setShowBase(!showBase)}>
          {showBase ? 'Скрыть исходный расчёт' : 'Показать исходный расчёт'}
        </Button>
        {showBase && <>
          <Runway estimate={base} lowerBound={base.lower_bound} />
          <Details item={base} estimate={estimate} />
        </>}
      </>}
    </div>
  )
}
