import { formatDate } from '../../lib/dates'
import { Shortfall } from './CashForecast'
import { money, type Budget, type Goal } from './contract'

function requirement(item: Goal) {
  const remaining = money(item.remaining_kopecks)
  switch (item.status) {
    case 'monthly': return money(item.required_kopecks) + ' в месяц'
    case 'due_today': return 'Нужно сегодня · ' + remaining
    case 'lump_sum': return 'Одной суммой к сроку · ' + remaining
    case 'overdue': return 'Срок прошёл · не хватает ' + remaining
    case 'reached': return 'Цель достигнута · осталось 0 ₽'
    case 'missing_target': return item.deadline ? 'Задайте сумму цели' : 'Задайте сумму и дату цели'
    case 'missing_deadline': return 'Укажите дату цели'
  }
}

type Props = {
  goals: Budget['goals']
  through: string
  known: boolean
  before?: Budget['goals']
}

export function JointGoals({ goals, through, known, before }: Props) {
  if (!goals.items.length) return <p>Нет активных целей. Создайте цель и задайте сумму и срок накопления.</p>
  const gap = goals.first_gap
  const originals = new Map(before?.items.map(goal => [goal.goal_id, goal]))
  return <div className="grid min-w-0 grid-cols-1 gap-3">
    {goals.items.some(item => item.required_kopecks !== null)
      ? <p className="text-base font-semibold">По известным срокам в месяц · {before && money(before.required_kopecks) + ' → '}
        <strong>{money(goals.required_kopecks)}</strong></p>
      : <p>Ежемесячных ориентиров пока нет.</p>}
    {!known ? <p>Сверьте свободный остаток, чтобы проверить все взносы вместе.</p> :
      gap ? <>
        <Shortfall gap={gap} through={through} />
        <p>Попробуйте уменьшить сумму цели или продлить срок
          {gap.recovery_date ? ', чтобы внести часть после восстановления остатка.' : '.'}</p>
      </> : <p>Для учтённых взносов разрывов по {formatDate(through)} нет.</p>}
    {!goals.complete && <p className="font-semibold text-amber-900">Оценка неполная. Проверьте данные целей и сроки за пределами расчёта.</p>}
    <ul className="grid grid-cols-1 gap-2 lg:grid-cols-2">
      {goals.items.map(item => {
        const original = originals.get(item.goal_id)
        return <li key={item.goal_id} className="grid content-start gap-1 rounded-2xl border border-stone-200 bg-white p-3">
          <h4 className="font-bold">{item.name}{item.deadline && ' · ' + formatDate(item.deadline)}</h4>
          <p>{before ? 'В модели' : 'Сейчас'} {money(item.balance_kopecks)}
            {item.target_kopecks && ' из ' + money(item.target_kopecks)}</p>
          {original && <p>Было · {requirement(original)}</p>}
          <p className="font-semibold text-teal-900">{before && 'Станет · '}{requirement(item)}</p>
          {item.status === 'monthly' && <p>Осталось {money(item.remaining_kopecks)} · Дат для взноса {item.contributions}</p>}
          {item.monthly_kopecks && <p>Выбранный взнос · {money(item.monthly_kopecks)} в месяц</p>}
          {item.deadline && item.deadline > through && <p className="font-medium text-amber-900">Срок за пределами расчёта</p>}
        </li>
      })}
    </ul>
    <p className="text-xs text-stone-600">Сравниваем необходимые взносы со свободными деньгами после расходов и резервов дня. Разовые суммы не входят в месячный итог. Взносы условные, деньги остаются на месте.</p>
  </div>
}
