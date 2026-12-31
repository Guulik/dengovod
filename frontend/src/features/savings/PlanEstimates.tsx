import type { GoalPlan } from '../../api/goalPlan'
import { Button } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { formatKopecks } from '../../lib/money'

const money = (value: string) => formatKopecks(BigInt(value))
type Estimate = NonNullable<GoalPlan['from_today']>

function opportunities(count: number) {
  if (!count) return 'До срока нет дат для ежемесячных взносов'
  const form = new Intl.PluralRules('ru-RU').select(count)
  return `Можно сделать ${count} ${form === 'one' ? 'взнос' : form === 'few' ? 'взноса' : 'взносов'}`
}

function Guideline({ estimate, balance }: { estimate: Estimate; balance?: string }) {
  const current = balance !== undefined
  const needed = money(estimate.remaining_kopecks)
  const label = {
    monthly: estimate.monthly_kopecks && money(estimate.monthly_kopecks) + ' в месяц',
    reached: 'Цель достигнута · осталось 0 ₽',
    overdue: 'Срок прошёл · сейчас не хватает ' + needed,
    due_today: (current ? 'Нужно сегодня · ' : 'В день создания · ') + needed,
    lump_sum: 'Одной суммой к сроку · ' + needed,
  }[estimate.status]
  return (
    <section className={`grid min-w-0 gap-1 rounded-2xl p-3 ${current ? 'bg-teal-50 text-teal-950' : 'bg-stone-100'}`}>
      <h4 className="font-semibold">{current ? 'С сегодняшнего дня' : 'С даты создания'} · {formatDate(estimate.start_date)}</h4>
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <p>На старте {money(balance ?? '0')}</p>
        <p className="font-semibold">{opportunities(estimate.contributions)}</p>
      </div>
      <strong className="text-base tabular-nums">{label}</strong>
      {current && estimate.status === 'monthly' && <p>Осталось накопить {needed}</p>}
    </section>
  )
}

export function PlanEstimates({ plan, editTarget }: { plan: GoalPlan; editTarget: () => void }) {
  return <div className="grid min-w-0 grid-cols-1 gap-4">
    <section className="grid gap-2">
      <h3 className="font-bold">Сколько накопится</h3>
      {plan.monthly_kopecks ? <dl className="divide-y divide-teal-800/10 rounded-2xl bg-teal-50 px-3 text-teal-950">
        {plan.projections.toSorted((a, b) => a.months - b.months).map(row =>
          <div key={row.months} className="flex flex-wrap items-baseline justify-between gap-x-3 py-2">
            <dt>Через {row.months} {row.months === 24 ? 'месяца' : 'месяцев'}</dt>
            <dd className="font-bold tabular-nums">{money(row.amount_kopecks)}</dd>
          </div>)}
      </dl> : <p>Укажите взнос в месяц, чтобы увидеть сумму через 6, 12 и 24 месяца.</p>}
    </section>
    <section className="grid min-w-0 grid-cols-1 gap-2">
      <h3 className="font-bold">Сколько откладывать{plan.deadline && ' к ' + formatDate(plan.deadline)}</h3>
      {plan.from_today && plan.from_creation ? <>
        <Guideline estimate={plan.from_today} balance={plan.balance_kopecks} />
        <Guideline estimate={plan.from_creation} />
        <p className="text-xs text-stone-600">Первый взнос через месяц, затем в то же число или в последний день короткого месяца. Дата цели включена. Каждый день мы сдвигаем начало расчёта на сегодня, поэтому времени на взносы остаётся меньше. Можно закончить раньше, а последний взнос может быть меньше.</p>
      </> : <>
        <p>Для расчёта укажите {!plan.target_kopecks && !plan.deadline ? 'сумму цели и срок' : plan.deadline ? 'сумму цели' : 'срок'}.</p>
        {!plan.target_kopecks && <Button type="button" variant="secondary" onClick={editTarget}>Задать сумму цели</Button>}
      </>}
    </section>
  </div>
}
