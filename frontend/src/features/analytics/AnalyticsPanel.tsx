import { format, parseISO } from 'date-fns'
import { ru } from 'date-fns/locale'
import { ChartNoAxesColumn, ChevronDown, RefreshCw } from 'lucide-react'
import { useId, useState } from 'react'
import { useSession } from '../../api/hooks'
import { Button, ErrorNotice, Field, Input } from '../../components/ui'
import { formatDate, today } from '../../lib/dates'
import { formatKopecks } from '../../lib/money'
import { reportError, useReport, type Report } from './report'

const money = (value: number) => formatKopecks(BigInt(value))
const percent = (value: string) => value.replace(/\.0$/, '').replace('.', ',') + ' %'
const monthName = (value: string) => format(parseISO(value + '-01'), 'LLLL yyyy', { locale: ru })
const box = 'grid min-w-0 content-start gap-2 rounded-2xl border border-stone-200 bg-white p-3 sm:p-4'
const note = 'text-xs leading-relaxed text-stone-600'

export function AnalyticsPanel({ standalone = false }: { standalone?: boolean } = {}) {
  const session = useSession()
  return session.token ? <Panel key={session.sessionId} standalone={standalone} /> : null
}

function Panel({ standalone }: { standalone: boolean }) {
  const id = useId()
  const [open, setOpen] = useState(false)
  return (
    <section aria-label="Аналитика" className="mt-3 min-w-0 rounded-2xl border border-stone-200 bg-[#fcfbf8] text-sm text-stone-800 wrap-anywhere">
      {standalone ? <h2 className="flex items-center gap-2 px-4 py-3 text-lg font-bold text-teal-950">
        <ChartNoAxesColumn size={18} aria-hidden="true" />Аналитика
      </h2> : <button type="button" aria-controls={id} aria-expanded={open} onClick={() => setOpen(!open)}
        className="flex min-h-12 w-full items-center gap-2 rounded-2xl px-4 py-3 font-semibold text-teal-900 focus-visible:outline-2 focus-visible:outline-teal-700">
        <ChartNoAxesColumn size={18} aria-hidden="true" />Аналитика
        <ChevronDown size={18} aria-hidden="true" className={open ? 'ml-auto rotate-180' : 'ml-auto'} />
      </button>}
      <div hidden={!standalone && !open} id={id}>{(standalone || open) && <MonthlyReport />}</div>
    </section>
  )
}

function MonthlyReport() {
  const [selection, setSelection] = useState<string | null>(null)
  const { query, valid, offline } = useReport(selection)
  const current = (query.data?.today ?? today()).slice(0, 7)
  return <div className="grid min-w-0 grid-cols-1 gap-3 px-3 pb-4 tabular-nums sm:px-4">
    <div className="flex flex-wrap items-end gap-2">
      <Field label="Месяц отчёта">
        <Input type="month" className="min-w-0 px-2" min="0001-01" max={current} placeholder="ГГГГ-ММ"
          value={selection ?? current} aria-invalid={!valid} onChange={event => setSelection(event.target.value)} />
      </Field>
      <Button type="button" variant="secondary" className="min-h-11 px-2 text-xs sm:text-sm" onClick={() => setSelection(null)}>Текущий месяц</Button>
      <Button type="button" variant="ghost" aria-label="Обновить отчёт" title="Обновить отчёт"
        className="min-h-11 min-w-11 px-2" disabled={!valid || offline} onClick={() => void query.refetch()}>
        <RefreshCw size={17} aria-hidden="true" /><span className="hidden max-[370px]:inline sm:inline">Обновить отчёт</span>
      </Button>
    </div>
    {!valid ? <ErrorNotice>Укажите месяц и год.</ErrorNotice>
      : offline ? <p role="status">Для отчёта нужно подключение к сети.</p>
      : query.isFetching || query.isPending ? <p role="status">Собираем отчёт…</p>
      : query.isError ? <ErrorNotice>{reportError(query.error)}</ErrorNotice>
      : <Results report={query.data} />}
  </div>
}

function Results({ report: r }: { report: Report }) {
  const stats = [
    ['Расходы', money(r.expenses_kopecks)],
    ['Доходы', money(r.income_kopecks)],
    ['В среднем за день', r.daily_kopecks === null ? 'Нет расходов' : money(r.daily_kopecks)],
    ['Доля сбережений', r.savings_percent === null ? 'Нет доходов' : percent(r.savings_percent)],
  ]
  return <>
    <div>
      <h3 className="font-semibold" aria-live="polite">{r.days === 1 ? '' : '1–'}{formatDate(r.through)} · Москва</h3>
      <p className={note}>Учитываем подтверждённые операции, включая покупки из целей. Исключаем переводы, сверки и плановую стоимость дня.</p>
    </div>
    <dl className="grid grid-cols-2 gap-2 lg:grid-cols-4">
      {stats.map(([label, value], index) => <div key={label} className={'rounded-2xl p-3 ' + (index ? 'bg-teal-50 text-teal-950' : 'bg-teal-800 text-white')}>
        <dt>{label}</dt><dd className="mt-1 text-lg font-bold">{value}</dd>
      </div>)}
    </dl>
    <p className={note}>
      В среднем учтены все дни с начала месяца. Доходы за вычетом расходов — {money(r.surplus_kopecks)}.
      {' '}Доля сбережений показывает, какая часть доходов осталась по записям. Минус означает перерасход. Пропуски влияют на результат.
    </p>
    {r.categories.length === 0 ? <p className={box}>Пока нет подтверждённых расходов за этот месяц.</p> :
    <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
      <section className={box}>
        <h3 className="font-bold">Расходы по категориям</h3>
        <ol className="grid gap-3">
          {r.categories.map(c => <li key={c.name}>
            <div className="flex flex-wrap justify-between gap-x-3">
              <span>{c.name} · {percent(c.percent)}</span><strong>{money(c.amount_kopecks)}</strong>
            </div>
            <div aria-hidden="true" className="mt-1 h-1.5 overflow-hidden rounded-full bg-stone-100">
              <div className="h-full rounded-full bg-teal-700" style={{ width: c.percent + '%' }} />
            </div>
          </li>)}
        </ol>
      </section>
      <section className={box}>
        <h3 className="font-bold">Самые дорогие покупки</h3>
        <ol className="divide-y divide-stone-100">
          {r.largest.map((p, index) => <li key={index} className="flex flex-wrap items-baseline justify-between gap-x-3 py-2 first:pt-0">
            <div className="min-w-0">
              <p>{p.comment.trim() || p.category}</p>
              <p className={note}>{formatDate(p.date)}{p.comment.trim() && ' · ' + p.category}</p>
            </div>
            <strong>{money(p.amount_kopecks)}</strong>
          </li>)}
        </ol>
      </section>
    </div>}
    <Plan report={r} />
    <Trend report={r} />
  </>
}

function Plan({ report: r }: { report: Report }) {
  const plan = r.plan
  return <section className={box}>
    <h3 className="font-bold">План и факт</h3>
    <table className="w-full table-fixed text-right">
      <thead><tr><th scope="col" className="text-left font-normal">За месяц</th><th scope="col">План</th><th scope="col">Факт</th></tr></thead>
      <tbody>
        <tr><th scope="row" className="py-1 text-left font-normal">Расходы</th><td>{money(plan.expenses_kopecks)}</td><td>{money(r.expenses_kopecks)}</td></tr>
        <tr><th scope="row" className="text-left font-normal">Доходы</th><td>{money(plan.income_kopecks)}</td><td>{money(r.income_kopecks)}</td></tr>
      </tbody>
    </table>
    <p className={note}>В плане весь месяц по дате начала и верхней цене, включая оплаченные операции. Отменённые планы исключены. Факт отнесён к дате исполнения.</p>
    <p className="font-semibold text-teal-900">Точность плана расходов · {plan.accuracy_percent === null ? 'Нет покупок с планом' :
      percent(plan.accuracy_percent) + ' (' + plan.matched + ' из ' + plan.compared + ')'}</p>
    <p className={note}>Сравниваем дату и сумму покупки с планом. Попадание в диапазон считаем совпадением.
      {' '}Покупок без плана — {plan.without_plan}. Если занести план вместе с оплатой, точность может оказаться завышенной.</p>
  </section>
}

function Trend({ report: r }: { report: Report }) {
  return <section className={box}>
    <h3 className="font-bold">Динамика по месяцам</h3>
    <ol className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
      {r.trend.map(row => <li key={row.month} className={'rounded-xl p-3 ' + (row.month === r.month ? 'bg-teal-50' : 'bg-stone-50')}>
        <h4 className="mb-1 font-semibold first-letter:uppercase">{monthName(row.month)}</h4>
        <dl>
          <div className="flex flex-wrap justify-between gap-x-2"><dt>Расходы</dt><dd>{row.expenses_kopecks ? money(row.expenses_kopecks) : 'Нет записей'}</dd></div>
          <div className="flex flex-wrap justify-between gap-x-2"><dt>Капитал</dt><dd>{row.capital_kopecks === null ? 'Нет сверки' : money(row.capital_kopecks)}</dd></div>
          <div className="flex flex-wrap justify-between gap-x-2"><dt>В целях</dt><dd>{money(row.in_goals_kopecks)}</dd></div>
        </dl>
      </li>)}
    </ol>
    <p className={note}>Капитал на конец месяца, за текущий месяц — на момент отчёта. Это свободные деньги с учётом сверок и стоимости завершённых дней плюс остатки в целях. В истории сохранены движения по архивным целям.</p>
  </section>
}
