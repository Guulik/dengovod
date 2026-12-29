import { ArrowDownToLine, Plus, WalletCards } from 'lucide-react'
import { useState } from 'react'
import { useSavings, type SavingsGoal, type SavingsState } from '../../api/savings'
import { Button, ErrorNotice } from '../../components/ui'
import { isOverdue } from '../../lib/planRange'
import { formatDate } from '../../lib/dates'
import { moscowDateTime } from '../../lib/occurrences'
import { useAuthStore } from '../../stores/authStore'
import { useUIStore } from '../../stores/uiStore'
import { SignedAmount } from '../events/Funding'
import { GoalDialog, type GoalAction } from './GoalDialog'
import { goalLabel } from './goalNames'
import { SavingsPlanDialog } from './SavingsPlanDialog'
import { Progress } from './Progress'

type PlanSelection = { id: string; editTarget: () => void }

function GoalCard({ goal, state, open, openPlan }: {
  openPlan: (selection: PlanSelection) => void
  goal: SavingsGoal; state: SavingsState; open: (selection: GoalAction) => void
}) {
  const name = goalLabel(goal, state.goals)
  const plans = state.plans.filter(p => p.goal_id === goal.id && p.necessity === 'REQUIRED' && p.scheduled_date <= state.horizon_date)
  const overdue = plans.filter(plan => isOverdue(plan, state.financial_date))
  const move = state.goals.some(other => !other.archived_at && other.id !== goal.id)
  const positive = goal.balance.amount > 0
  const select = (action: GoalAction['action']) => open({ action, id: goal.id })

  return (
    <article aria-label={name} className="grid min-w-0 grid-cols-1 content-start gap-2 rounded-2xl border border-stone-200 bg-white p-4">
      <div className="flex flex-wrap items-center justify-between gap-x-3 font-bold">
        <h3>{name}</h3>
        <p className="text-lg tabular-nums"><span className="sr-only">Сейчас </span><SignedAmount value={goal.balance} /></p>
      </div>
      <Progress goal={goal} version={state.version} onPlan={editTarget => openPlan({ id: goal.id, editTarget })} />
      <p className="text-sm text-stone-600">Прогноз на {formatDate(state.horizon_date)} · <strong><SignedAmount value={goal.forecast} /></strong></p>
      {goal.forecast && goal.forecast.amount < 0 && <p className="text-sm font-semibold text-amber-900">
        Не хватает <SignedAmount value={{ ...goal.forecast, amount: -goal.forecast.amount }} />
      </p>}
      {!!plans.length && <Button variant="ghost" className="justify-start px-0 text-teal-800" onClick={() => select('forecast')}>
        Какие платежи учтены{overdue.length > 0 && ` · Просрочено ${overdue.length}`}
      </Button>}
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" onClick={() => select('spend')}>Потратить</Button>
        <Button variant="secondary" disabled={!positive} onClick={() => select('return')}>Вернуть</Button>
        {move && <Button variant="secondary" onClick={() => select('move')}>Переместить</Button>}
      </div>
      {!positive && <p className="text-xs text-stone-600">Для возврата нужен положительный остаток.</p>}
      <div className="flex flex-wrap gap-x-3">
        <Button variant="ghost" className="px-0" onClick={() => select('rename')}>Переименовать</Button>
        <Button variant="ghost" className="px-0" onClick={() => select('archive')}>Архивировать</Button>
      </div>
    </article>
  )
}

export function GoalsPanel({ financialDate }: { financialDate: string }) {
  const session = useAuthStore(store => store.sessionId)
  return <SavingsContent key={session} financialDate={financialDate} />
}

function SavingsContent({ financialDate }: { financialDate: string }) {
  const { data, error, refetch, isFetching } = useSavings()
  const [plan, setPlan] = useState<PlanSelection>()
  const [selection, setSelection] = useState<GoalAction>()
  const [uncertain, setUncertain] = useState(false)
  const [notice, setNotice] = useState('')
  const [showArchive, setShowArchive] = useState(false)
  const active = data?.goals.filter(goal => !goal.archived_at) ?? []
  const archived = data?.goals.filter(goal => goal.archived_at) ?? []
  const open = (next: GoalAction) => {
    setNotice('')
    setSelection(next)
  }

  return (
    <section aria-label="Деньги и цели" className="mt-5 grid min-w-0 grid-cols-1 gap-3 rounded-3xl bg-[#fcfbf8] p-4 shadow-sm wrap-anywhere sm:p-5">
      {notice && <p role="status" className="rounded-xl bg-teal-50 p-3 text-sm text-teal-900">{notice}</p>}
      {uncertain && <div role="alert" className="grid gap-2 rounded-xl bg-amber-50 p-3 text-sm">
        <p>Результат пока неизвестен. Сверьте обновлённые суммы перед новой отправкой.</p>
        <Button variant="secondary" disabled={!!error || isFetching} onClick={() => setUncertain(false)}>Суммы проверены</Button>
      </div>}
      {error && <ErrorNotice>Не удалось получить остатки по целям. Показанные суммы могли измениться. <Button variant="secondary" onClick={() => void refetch()}>Повторить чтение</Button></ErrorNotice>}
      {!data && !error && <p role="status">Получаем баланс…</p>}
      {data && <fieldset disabled={!!error || uncertain} className="min-w-0 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="flex items-center gap-2 text-lg font-bold"><WalletCards className="text-teal-800" size={20} />Деньги и цели</h2>
          <div className="flex flex-wrap gap-2">
            {data.free && <Button variant="ghost" onClick={() => useUIStore.getState().setBalanceOpen(true)}>Сверить свободные</Button>}
            <Button variant="secondary" onClick={() => open({ action: 'create' })}><Plus size={16} />Создать цель</Button>
            <Button onClick={() => open({ action: 'allocate' })} disabled={!data.free || data.free.amount <= 0}>
              <ArrowDownToLine size={16} />Распределить деньги
            </Button>
          </div>
        </div>
        <dl className="grid gap-2 rounded-2xl bg-teal-50 px-4 py-3 text-sm text-teal-950 sm:grid-cols-3">
          {([['Свободно сейчас', data.free], ['В целях', data.in_goals], ['Всего денег', data.total]] as const).map(([title, value]) =>
            <div key={title} className="flex flex-wrap items-baseline justify-between gap-x-2 sm:block">
              <dt>{title}</dt><dd className="text-lg font-bold tabular-nums"><SignedAmount value={value} /></dd>
            </div>)}
        </dl>
        <p className="text-sm text-stone-600">{!data.free ? 'Для распределения сначала укажите свободный остаток.'
          : data.free.amount <= 0 ? 'Для распределения нужен положительный свободный остаток.' : 'Будущая зарплата сюда не входит.'}</p>
        {!!active.length && <div className="grid min-w-0 grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
          {active.map(goal => <GoalCard key={goal.id} state={data} goal={goal} open={open} openPlan={setPlan} />)}
        </div>}
        {!!archived.length && <>
          <Button variant="ghost" aria-expanded={showArchive} className="justify-self-start" onClick={() => setShowArchive(!showArchive)}>Архив целей · {archived.length}</Button>
          {showArchive && archived.map(goal => <div key={goal.id} className="flex flex-wrap items-center justify-between gap-2">
            <span>{goalLabel(goal, data.goals)}</span>
            <Button variant="secondary" onClick={() => open({ action: 'restore', id: goal.id })}>Восстановить цель</Button>
          </div>)}
        </>}
      </fieldset>}
      {plan && data && <SavingsPlanDialog key={plan.id} id={plan.id} state={data} financialDate={financialDate}
        readFailed={!!error} readingState={isFetching}
        close={() => setPlan(undefined)} editTarget={plan.editTarget} />}
      {selection && data && <GoalDialog selection={selection} state={data} readFailed={!!error}
        onUncertain={() => setUncertain(true)}
        close={receipt => {
          setSelection(undefined)
          if (receipt) setNotice(`Действие принято · ${moscowDateTime(new Date(receipt.executed_at)).replace('T', ' ')} (Москва). Сверьте текущие суммы.`)
        }} />}
    </section>
  )
}
