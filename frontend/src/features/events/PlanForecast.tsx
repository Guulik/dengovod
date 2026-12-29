import { useQueryClient } from '@tanstack/react-query'
import { queryKeys, useCategories, useSession } from '../../api/hooks'
import { isPlanForecastOverflow, type useForecastForPlan, type SavingsGoal, type SavingsPlan } from '../../api/savings'
import { Button } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { isOverdue, planDates, planPrice } from '../../lib/planRange'
import { formatMoney } from '../../lib/money'
import { SignedAmount } from './Funding'

type Draft = Pick<SavingsPlan, 'date_to' | 'amount_min' | 'scheduled_date' | 'necessity' | 'category_id' | 'comment' | 'amount'> & { operation_id?: string }

export function PlanForecast({ forecast, goal, draft, date }: {
  forecast: ReturnType<typeof useForecastForPlan>
  goal: SavingsGoal
  draft: Draft
  date: string
}) {
  const client = useQueryClient()
  const session = useSession()
  const data = forecast.error ? undefined : forecast.data
  const required = draft.necessity === 'REQUIRED'
  const deficit = required && data && data.forecast.amount < 0
  const items = deficit ? [...data.plans, draft] : []
  const categories = useCategories(items.some(item => !item.comment.trim() && !!item.category_id))
  return (
    <div className="grid min-w-0 gap-1 rounded-xl bg-stone-50 p-3 text-sm wrap-anywhere">
      <div role="status">
        <p>Сейчас <SignedAmount value={goal.balance} /></p>
        {(draft.date_to || draft.amount_min) && <p>План · {planDates(draft)} · {planPrice(draft)}</p>}
        {data && <p>Прогноз на {formatDate(draft.scheduled_date)} · <strong><SignedAmount value={data.forecast} /></strong></p>}
        {!required && <p>Необязательный расход изменит остаток только после оплаты.</p>}
        {deficit && <p className="font-semibold text-amber-900">К дате платежа не хватает {formatMoney({ ...data.forecast, amount: -data.forecast.amount })} в цели «{goal.name}». Свободные деньги автоматически не спишутся.</p>}
        {forecast.isLoading && <p>Получаем прогноз…</p>}
        {forecast.error && <p>Прогноз недоступен. {isPlanForecastOverflow(forecast.error) && 'Сумма выходит за пределы расчёта. '}<Button type="button" variant="secondary" onClick={() => void client.invalidateQueries({ queryKey: queryKeys.session(session.sessionId) })}>Обновить данные</Button></p>}
      </div>
      {deficit && <details>
        <summary className="cursor-pointer py-2 font-semibold text-teal-800">Какие платежи учтены</summary>
        <ul className="grid gap-2">
          {items.map(item => <li key={item.operation_id ?? 'new'}>
            {item.comment.trim() || categories.data?.categories.find(category => category.id === item.category_id)?.name || 'Расход без описания'}
            {' · '}{planDates(item)} · {planPrice(item)}
            {isOverdue(item, date) && ' · Просрочено'}
          </li>)}
        </ul>
      </details>}
    </div>
  )
}
