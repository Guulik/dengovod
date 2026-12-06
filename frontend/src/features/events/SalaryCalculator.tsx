import { useId, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { Button, Field, Input, Select } from '../../components/ui'
import { ApiError } from '../../api/client'
import { useProductionCalendar, useProductionCalendarYears } from '../../api/hooks'
import { today } from '../../lib/dates'
import { formatMoney } from '../../lib/money'
import { calculateSalary, calendarDaysInMonth, countWorkedDates, parseSalaryRubles } from '../../lib/salary'

const dayLabels = { WORKING: 'Рабочий', SHORTENED: 'Сокращённый', DAY_OFF: 'Выходной', HOLIDAY: 'Праздник' }

export function SalaryCalculator({ onApply }: { onApply: (kopecks: number) => void }) {
  const regionId = useId()
  const [expanded, setExpanded] = useState(false)
  const [activated, setActivated] = useState(false)
  const [salary, setSalary] = useState('')
  const [month, setMonth] = useState(() => today().slice(0, 7))
  const [mode, setMode] = useState<'count' | 'dates'>('count')
  const [count, setCount] = useState('0')
  const [dates, setDates] = useState<string[]>([])
  const year = Number(month.slice(0, 4))
  const calendar = useProductionCalendar(year, activated)
  const years = useProductionCalendarYears(activated)
  let result: number | null = null
  let error = ''
  let denominator = 0
  let workedDays = 0
  let calendarDays = 0
  const data = !calendar.isError && !calendar.isFetching && calendar.data?.year === year ? calendar.data : undefined
  try {
    calendarDays = calendarDaysInMonth(month)
    if (!data) throw new Error(calendar.error instanceof ApiError && calendar.error.code === 'PRODUCTION_CALENDAR_YEAR_UNAVAILABLE'
      ? `Проверенный календарь на ${year} год недоступен. Введите сумму вручную.`
      : calendar.isFetching ? 'Загружаем производственный календарь…' : 'Производственный календарь недоступен. Введите сумму вручную.')
    denominator = data.months.find((item) => item.month === Number(month.slice(5)))!.working_days
    if (mode === 'count' && !/^\d+$/.test(count)) throw new Error(`Укажите целое число рабочих дней от 0 до ${denominator}`)
    workedDays = mode === 'count' ? Number(count) : countWorkedDates(month, dates, data)
    result = calculateSalary(parseSalaryRubles(salary), workedDays, denominator)
  } catch (cause) {
    error = cause instanceof Error ? cause.message : 'Проверьте параметры расчёта'
  }
  const clearDays = () => { setCount('0'); setDates([]) }
  const byDate = new Map(data?.days.map((day) => [day.date, day]))

  return (
    <section className="min-w-0 rounded-2xl border border-teal-200 bg-teal-50/60 p-4" aria-label="Помощник расчёта зарплаты">
      <Button type="button" variant="ghost" className="w-full justify-between px-0 text-teal-900" aria-expanded={expanded} aria-controls={regionId} onClick={() => { setExpanded((value) => !value); setActivated(true) }}>
        Калькулятор зарплаты<ChevronDown size={18} className={expanded ? 'rotate-180' : ''} aria-hidden="true" />
      </Button>
      <div id={regionId} hidden={!expanded}>
        <fieldset disabled={!expanded} className="mt-3 grid min-w-0 gap-4" aria-label="Калькулятор зарплаты">
          <Field label="Оклад за полный месяц, ₽"><Input inputMode="decimal" value={salary} onChange={(event) => setSalary(event.target.value)} placeholder="100 000" /></Field>
          <Field label="Расчётный месяц"><Input type="month" value={month} onChange={(event) => { setMonth(event.target.value); clearDays() }} /></Field>
          <p className="text-xs text-stone-600">{year || '—'} год · Норма месяца: {data ? denominator : '—'} рабочих дней. Сокращённый день считается одним рабочим днём.</p>
          {years.data && <p className="text-xs text-stone-500">Доступные проверенные годы: {years.data.available_years.join(', ') || 'нет'}.</p>}
          <Field label="Как указать отработанные дни">
            <Select value={mode} onChange={(event) => { setMode(event.target.value as 'count' | 'dates'); clearDays() }}>
              <option value="count">Числом дней</option><option value="dates">Выбрать даты</option>
            </Select>
          </Field>
          {mode === 'count' ? (
            <Field label="Отработано рабочих дней"><Input inputMode="numeric" value={count} onChange={(event) => setCount(event.target.value)} /></Field>
          ) : (
            <>
              <div role="group" aria-label="Отработанные даты" className="grid grid-cols-7 gap-1">
                {Array.from({ length: calendarDays }, (_, index) => {
                  const date = `${month}-${String(index + 1).padStart(2, '0')}`
                  const day = byDate.get(date)
                  const working = day?.type === 'WORKING' || day?.type === 'SHORTENED'
                  const checked = dates.includes(date)
                  const label = day ? dayLabels[day.type] : 'Нет данных'
                  return <label key={date} title={`${date}: ${label}${day?.holiday_title ? ` — ${day.holiday_title}` : ''}`} className={`relative flex min-h-11 min-w-0 flex-col items-center justify-center rounded-lg text-sm ${!working ? 'bg-stone-100 text-stone-400' : checked ? 'bg-teal-800 text-white' : 'cursor-pointer border border-teal-100 bg-white text-stone-700'}`}>
                    <input type="checkbox" className="peer sr-only" aria-label={`${date}: ${label}`} disabled={!working} checked={checked} onChange={(event) => setDates((previous) => event.target.checked ? [...new Set([...previous, date])] : previous.filter((value) => value !== date))} />
                    <span className="peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2">{index + 1}</span>
                    <span aria-hidden="true" className="text-[9px]">{day?.type === 'SHORTENED' ? 'С' : day?.type === 'HOLIDAY' ? 'П' : day?.type === 'DAY_OFF' ? 'В' : day ? 'Р' : '—'}</span>
                  </label>
                })}
              </div>
              <p className="text-xs text-stone-600">Р — рабочий, С — сокращённый, В — выходной, П — праздник. Выходные и праздники выбрать нельзя.</p>
            </>
          )}
          <p className="text-xs leading-5 text-stone-600">Оклад × отработанные рабочие дни / норму рабочих дней месяца ({data ? denominator : '—'}). Федеральная пятидневная неделя РФ.</p>
          <p aria-live="polite" className="text-sm font-semibold">{result === null ? error : `Итого: ${formatMoney({ amount: result, currency: 'RUB' })} (${workedDays} из ${denominator} дн.)`}</p>
          {calendar.isError && <Button type="button" variant="ghost" onClick={() => void calendar.refetch()}>Повторить загрузку календаря</Button>}
          <Button type="button" variant="secondary" disabled={result === null} onClick={() => result !== null && onApply(result)}>Применить к сумме</Button>
          {result === 0 && <p className="text-xs text-stone-600">Расчёт равен нулю. Сохранить операцию можно только с положительной суммой.</p>}
          {data && <p className="text-xs text-stone-500">Источник: <a href={data.source.url} target="_blank" rel="noreferrer" className="underline">{data.source.name}</a>, {data.year} год{data.source.source_date ? ` · Обновлён ${data.source.source_date}` : ''}.</p>}
          <p className="text-xs leading-5 text-stone-500">Сохраняется только итоговая сумма, формула не сохраняется. Сумму можно изменить вручную; дата выплаты остаётся датой операции.</p>
        </fieldset>
      </div>
    </section>
  )
}
