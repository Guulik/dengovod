import type { Occurrence } from '../api/schemas'
import { formatDate } from './dates'
import { formatMoney } from './money'

type Dates = Pick<Occurrence, 'scheduled_date' | 'date_to'>
type Price = Pick<Occurrence, 'amount' | 'amount_min' | 'planned_amount'>

export function planDates({ scheduled_date, date_to }: Dates) {
  const start = formatDate(scheduled_date)
  return date_to ? `${start} – ${formatDate(date_to)}` : start
}

export function planPrice({ amount, amount_min, planned_amount }: Price) {
  const maximum = formatMoney(planned_amount ?? amount)
  return amount_min ? `${formatMoney(amount_min).replace(/\s*₽$/, '')}–${maximum}` : maximum
}

export function isOverdue(plan: Dates, date: string) {
  return (plan.date_to ?? plan.scheduled_date) < date
}
