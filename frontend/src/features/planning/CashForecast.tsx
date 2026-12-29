import { AlertTriangle, CircleCheck } from 'lucide-react'
import { useState } from 'react'
import { format, parseISO } from 'date-fns'
import { ru } from 'date-fns/locale'
import { Select } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { money, type Budget, type Gap } from './contract'

const kinds = {
  opening: 'Минус с прошлого дня', income: 'Доход', required: 'Обязательный расход',
  optional: 'Необязательный расход', reserve: 'Резерв дня', contribution: 'Взнос в цель', purchase: 'Условная покупка',
}

export function Shortfall({ gap, through, recovery }: { gap: Gap; through: string; recovery?: string }) {
  const [more, setMore] = useState(false)
  const limit = 4
  return <div className="grid min-w-0 gap-2 rounded-2xl bg-amber-50 p-3 text-amber-950">
    <div className="flex items-start gap-2 font-bold">
      <AlertTriangle size={18} aria-hidden className="mt-0.5 shrink-0" />
      <p>Первый кассовый разрыв · {formatDate(gap.date)}<br />Не хватает {money(gap.shortfall_kopecks)}</p>
    </div>
    <ul>
      {gap.causes.slice(0, more ? undefined : limit).map((cause, index) => <li key={index} className="flex flex-wrap justify-between gap-x-3 py-0.5">
        <span>{formatDate(cause.date)} · {cause.name || kinds[cause.kind]}{cause.name && cause.name !== kinds[cause.kind] && ' · ' + kinds[cause.kind]}</span>
        <span className="font-semibold tabular-nums">{cause.kind === 'income' ? '+' : '−'}{money(cause.amount_kopecks)}</span>
      </li>)}
    </ul>
    {gap.causes.length > limit && <button type="button" className="min-h-11 text-left font-semibold underline" aria-expanded={more}
      onClick={() => setMore(!more)}>{more ? 'Свернуть причины' : 'Все причины · ' + gap.causes.length}</button>}
    <p>{gap.recovery_date ? 'Восстановление · ' + formatDate(gap.recovery_date) + (recovery ? ' · ' + money(recovery) : '') :
      'До ' + formatDate(through) + ' включительно остаток останется отрицательным.'}</p>
  </div>
}

type Cash = NonNullable<Budget['cash']>

export function DailyBalances({ days }: { days: Cash['days'] }) {
  const [month, setMonth] = useState('')
  const months = [...new Set(days.map(day => day.date.slice(0, 7)))]
  const current = months.includes(month) ? month : months[0]
  return <div className="mt-2">
    <Select aria-label="Месяц прогноза" value={current} onChange={event => setMonth(event.target.value)}>
      {months.map(item => <option key={item} value={item}>{format(parseISO(item), 'LLLL yyyy', { locale: ru })}</option>)}
    </Select>
    <dl className="mt-2 grid gap-x-5 lg:grid-cols-2">
      {days.filter(day => day.date.startsWith(current)).map(day => <div key={day.date}
        className="flex flex-wrap justify-between gap-x-3 border-b border-stone-200 py-1.5 tabular-nums">
        <dt>{formatDate(day.date)}</dt>
        <dd className={day.balance_kopecks.startsWith('-') ? 'font-bold text-red-800' : 'font-semibold'}>{money(day.balance_kopecks)}</dd>
      </div>)}
    </dl>
  </div>
}

export function CashForecast({ budget }: { budget: Budget }) {
  const { cash, through } = budget
  const [open, setOpen] = useState(false)
  if (!cash) return <p className="rounded-xl bg-amber-50 p-3">Для прогноза свободных денег укажите остаток при сверке.</p>
  return <div className="grid min-w-0 grid-cols-1 gap-3">
    {cash.first_gap ? <Shortfall gap={cash.first_gap} through={through} recovery={cash.days.find(day => day.date === cash.first_gap?.recovery_date)?.balance_kopecks} /> :
      <p className="flex items-center gap-2 font-semibold text-teal-900">
        <CircleCheck size={18} aria-hidden className="shrink-0" />До {formatDate(through)} разрывов нет
      </p>}
    <dl className="grid gap-2 rounded-xl bg-stone-100 p-3 sm:grid-cols-3">
      {[
        ['Минимум · ' + formatDate(cash.minimum.date), cash.minimum.balance_kopecks],
        ['На конец периода', cash.end_kopecks], ['Дополнительно в день', cash.daily_kopecks],
      ].map(([title, value]) => <div key={title} className="flex flex-wrap justify-between gap-x-2 sm:block">
        <dt className="text-stone-600">{title}</dt><dd className="font-bold tabular-nums">{money(value)}</dd>
      </div>)}
    </dl>
    <details open={open} onToggle={event => setOpen(event.currentTarget.open)}>
      <summary className="cursor-pointer py-2 font-semibold text-teal-800">Свободно к вечеру по дням</summary>
      {open && <DailyBalances days={cash.days} />}
    </details>
    <p className="text-xs text-stone-600">Учитываем доходы, расходы из свободных денег и оставшийся резерв дня по правилам календаря. Дополнительно в день — сколько можно тратить сверх этого до конца периода без дефицита.</p>
  </div>
}
