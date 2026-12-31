import { ArrowRight, ChartSpline, ShoppingBag, Target } from 'lucide-react'
import { Button, ErrorNotice } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { money } from './contract'
import { CashForecast } from './CashForecast'
import { JointGoals } from './JointGoals'
import { PurchaseForm } from './PurchaseForm'
import type { usePlanning } from './usePlanning'

type Planning = ReturnType<typeof usePlanning>

export function GapNotice({ planning, open }: { planning: Planning; open: () => void }) {
  const gap = planning.budget?.cash?.first_gap
  if (!gap) return null
  return <button type="button" onClick={open}
    className="mb-4 flex w-full flex-wrap items-center gap-x-3 gap-y-1 rounded-2xl border border-amber-200 bg-amber-50 px-4 py-3 text-left text-sm text-amber-950 wrap-anywhere focus-visible:outline-teal-700">
    <strong>Кассовый разрыв · {formatDate(gap.date)}</strong>
    <span>Не хватает {money(gap.shortfall_kopecks)}</span>
    <span className="ml-auto flex items-center gap-1 font-semibold">Посмотреть причины <ArrowRight size={16} aria-hidden /></span>
  </button>
}

const box = 'min-w-0 rounded-2xl border border-stone-200 bg-[#fcfbf8] p-4'
const title = 'flex items-center gap-2 text-base font-bold text-teal-950'

export function PlanningPanel({ planning }: { planning: Planning }) {
  const { budget, draftBase, error, loading, offline, refresh } = planning
  return <section aria-label="Планирование" className="mt-5 grid min-w-0 grid-cols-1 gap-3 text-sm wrap-anywhere">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h2 className="text-xl font-black tracking-tight">Прогноз на 366 дней</h2>
        {budget && <p className="text-stone-600">{formatDate(budget.today)} — {formatDate(budget.through)} включительно</p>}
      </div>
      <Button type="button" variant="secondary" aria-disabled={offline || loading}
        onClick={() => !offline && !loading && refresh()}>Обновить прогноз</Button>
    </div>
    {loading && <p role="status">Обновляем прогноз…</p>}
    {error && <ErrorNotice>{error}</ErrorNotice>}
    {budget && <>
      <div className={box}>
        <h3 className={title + ' mb-3'}><ChartSpline size={19} aria-hidden />Свободные деньги</h3>
        {budget.free_kopecks !== null && <p className="mb-2">Сейчас · <strong>{money(budget.free_kopecks)}</strong></p>}
        <CashForecast budget={budget} />
      </div>
      <details className={box}>
        <summary className="cursor-pointer py-1 text-base font-bold text-teal-950">
          <Target size={19} aria-hidden className="mr-2 inline" />Цели вместе
        </summary>
        <div className="pt-3"><JointGoals goals={budget.goals} through={budget.through} known={!!budget.cash} /></div>
      </details>
    </>}
    {draftBase && <details className={box} key={planning.sessionId}>
      <summary className="cursor-pointer py-1 text-base font-bold text-teal-950">
        <ShoppingBag size={19} aria-hidden className="mr-2 inline" />Могу ли я себе это позволить?
      </summary>
      <div className="pt-3">
        <PurchaseForm budget={draftBase} blocked={!budget} reset={refresh} />
      </div>
    </details>}
  </section>
}
