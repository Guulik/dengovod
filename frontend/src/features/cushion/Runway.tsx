import { Check } from 'lucide-react'
import { milestones, type Estimate } from './calculateCushion'
import { daysText, integer, rubles } from './format'

export function Runway({ estimate, lowerBound }: { estimate: Estimate; lowerBound?: boolean }) {
  const { full_days, current_milestone, next_milestone, remaining_kopecks } = estimate
  return (
    <div className="mt-4 rounded-2xl bg-teal-900 p-4 text-white tabular-nums wrap-anywhere">
      <p className="text-sm text-teal-50">
        {lowerBound && 'Не менее '}<strong className={full_days > 999999n ? 'text-xl text-white' : 'text-4xl font-black text-white'}>{integer.format(full_days)}</strong>
        {' '}{daysText(full_days, !lowerBound)}
      </p>
      <p className="mt-1 text-xs text-teal-100">{current_milestone ? `Текущий рубеж — ${current_milestone} дней` : 'Первый рубеж впереди'}</p>
      <ol aria-label="Рубежи в днях" className="my-4 grid grid-cols-4 gap-1.5">
        {milestones.map(mark => {
          const reached = current_milestone !== null && mark <= current_milestone
          const current = current_milestone === mark
          return (
            <li key={mark} aria-current={current ? 'step' : undefined}
              className={`flex flex-wrap items-center justify-center gap-1 rounded-lg border py-1.5 text-sm font-bold ${
                current ? 'border-amber-300 bg-amber-300 text-teal-950'
                  : reached ? 'border-teal-700 bg-teal-700' : 'border-teal-600 text-teal-100'
              }`}>
              {reached && <Check size={14} aria-hidden="true" />}
              {mark}<span className="sr-only"> дней, {current ? 'текущий' : reached ? 'пройден' : mark === next_milestone ? 'следующий' : 'впереди'}</span>
            </li>
          )
        })}
      </ol>
      {next_milestone !== null && remaining_kopecks !== null
        ? <p className="text-sm text-teal-50">Следующий рубеж — {next_milestone} дней
            <span className="block">Не хватает <strong className="text-lg text-amber-200">{rubles(remaining_kopecks)}</strong></span>
          </p>
        : <p className="text-sm text-teal-50">Все четыре рубежа пройдены</p>}
    </div>
  )
}
