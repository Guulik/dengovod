import { formatDate } from '../../lib/dates'
import { daysText } from '../cushion/format'
import { DailyBalances, Shortfall } from './CashForecast'
import { JointGoals } from './JointGoals'
import { money, type Comparison, type Purchase } from './contract'

function duration(days: number | null) {
  if (days === null) return 'Нет данных'
  return days === 366 ? 'не менее 366 дней' : days + ' ' + daysText(BigInt(days))
}

function ComparisonRow({ title, before, after }: { title: string; before: string; after: string | null }) {
  return <div className="flex flex-wrap items-baseline justify-between gap-x-4 py-2">
    <dt>{title}</dt>
    <dd className="tabular-nums">{money(before)} → <strong>{money(after)}</strong></dd>
  </div>
}

export function PurchaseResult({ result, purchases }: { result: Comparison; purchases: Purchase[] }) {
  const { cash, through, simulation: next } = result
  const dates = new Set(purchases.map(item => item.date))
  const balances = new Map(next.days.map(day => [day.date, day.balance_kopecks]))
  const names = new Map(result.goals.items.map(goal => [goal.goal_id, goal.name]))
  return <div className="grid min-w-0 grid-cols-1 gap-3">
    <h4 className="font-bold">Без покупок → с покупками</h4>
    {!cash ? <p>До сверки нельзя оценить свободный остаток, дневной бюджет и дату покупки.</p> : <>
      <dl className="divide-y divide-stone-200">
        {cash.days.filter(day => dates.has(day.date)).map(day =>
          <ComparisonRow key={day.date} title={'К вечеру · ' + formatDate(day.date)} before={day.balance_kopecks} after={balances.get(day.date) ?? null} />)}
        <ComparisonRow title={'На конец периода · ' + formatDate(through)} before={cash.end_kopecks} after={next.end_kopecks} />
        <ComparisonRow title="Дополнительно в день" before={cash.daily_kopecks} after={next.daily_kopecks} />
      </dl>
      <details>
        <summary className="cursor-pointer py-2 font-semibold text-teal-800">Остатки по дням с покупками</summary>
        <DailyBalances days={next.days} />
      </details>
      <p>Без покупок · {cash.first_gap ? 'не хватает ' + money(cash.first_gap.shortfall_kopecks) + ' с ' + formatDate(cash.first_gap.date) : 'разрывов нет'}</p>
      {next.first_gap ? <>
        <Shortfall through={through} gap={next.first_gap} recovery={balances.get(next.first_gap.recovery_date ?? '')} />
        {purchases.some(row => !row.goal_id) && <p className="font-semibold">
          {next.safe_date && next.safe_purchase_index !== null
            ? `Перенесите покупку №${next.safe_purchase_index + 1} на ${formatDate(next.safe_date)}. Это первая дата без разрыва свободных денег, если оставить остальные покупки на месте.`
            : 'Переноса одной покупки недостаточно. До конца периода нет даты без разрыва свободных денег.'}
        </p>}
      </> : <p className="font-semibold text-teal-900">С покупками свободных денег хватает по {formatDate(through)} включительно.</p>}
    </>}
    {!!next.runways.length && <section className="grid gap-1 rounded-xl bg-teal-50 p-3">
      <h4 className="font-bold">Подушка из цели · полные дни</h4>
      {next.runways.map(row => <p key={row.goal_id}>{names.get(row.goal_id)} · {duration(row.before_days)} → <strong>{duration(row.after_days)}</strong></p>)}
      <p className="text-xs">Учитываем резерв дня и обязательные платежи из свободных денег и этой цели, без будущих доходов и взносов.</p>
    </section>}
    {!!next.goals.items.length && <>
      <h4 className="font-bold">Влияние на сроки целей</h4>
      <JointGoals goals={next.goals} before={result.goals} known={!!cash} through={through} />
    </>}
  </div>
}
