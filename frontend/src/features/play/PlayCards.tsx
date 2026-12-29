import { CalendarCheck, Medal, Shield, Umbrella } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import type { SavingsGoal } from '../../api/savings'
import { Button, Field, Input, Select } from '../../components/ui'
import { formatDate, moscowDate } from '../../lib/dates'
import { formatMoney } from '../../lib/money'
import { daysText, rubles } from '../cushion/format'
import { goalLabel } from '../savings/goalNames'
import type { useGoalProgress } from '../savings/Progress'
import { useDraftGuard } from '../savings/useSavingsCommand'
import type { PlayAction, PlayState, Challenge } from './usePlay'

type Progress = NonNullable<ReturnType<typeof useGoalProgress>['data']>['goals']
type Options = {
  state: PlayState
  goals?: SavingsGoal[]
  rows?: Progress
  submit: (action: PlayAction) => void
}

const card = 'grid min-w-0 grid-cols-1 content-start gap-3 rounded-xl border border-stone-200 bg-white p-4'
const heading = 'flex items-center gap-2 font-bold text-teal-900'
const days = (count: number) => `${count} ${daysText(BigInt(count))}`
const titles = { boss: 'Босс цели', save: 'Накопить к дате', runway: 'Увеличить запас' }
const labels = { boss: 'Цель для босса', save: 'Цель для накопления', runway: 'Цель для подушки' }
const start = { boss: 'Выбрать босса', save: 'Начать испытание на сумму', runway: 'Начать испытание на дни' }

function useGoalDraft() {
  const [selected, setSelected] = useState('')
  const [date, setDate] = useState('')
  const [extra, setExtra] = useState('')
  useDraftGuard(!!(selected || date || extra))
  return { selected, setSelected, date, setDate, extra, setExtra }
}

function ChooseGoal({ kind, state, goals, rows, submit, draft }: Options & {
  kind: keyof typeof start; draft: ReturnType<typeof useGoalDraft>
}) {
  const { selected, setSelected, date, setDate, extra, setExtra } = draft
  const errorId = useId()
  const runway = kind === 'runway'
  const options = goals?.filter(goal => !goal.archived_at && (runway
    ? goal.balance.amount >= 0 : !!rows?.find(row => row.goal_id === goal.id)?.target_kopecks))
  const goal = options?.find(goal => goal.id === selected)
  const progress = rows?.find(row => row.goal_id === selected)
  const badDate = !!date && date < state.today
  const badDays = !!extra && (!/^\d{1,3}$/.test(extra) || Number(extra) < 1 || Number(extra) > 366)
  if (!goals || !options || (!runway && !rows)) return <p>Данные для выбора цели пока недоступны.</p>
  if (!options.length && !selected) return <p>{runway ? 'Нужна активная цель с нулевым или положительным остатком.'
    : 'В разделе «Деньги и цели» задайте сумму хотя бы одной активной цели.'}</p>

  const blocked = !goal || (kind === 'save' && (!date || badDate)) || (runway && (!extra || badDays))
  function begin() {
    if (blocked || !goal) return
    const source = { goal_id: goal.id, expected_financial_version: state.financial_version }
    if (kind === 'runway') return submit({ ...source, action: 'runway', extra_days: Number(extra) })
    if (!progress?.target_kopecks) return
    const target = { ...source, expected_target_sequence: progress.sequence }
    if (kind === 'boss') return submit({ ...target, action: 'boss' })
    submit({ ...target, action: 'save', deadline: date })
  }

  return <form className="grid min-w-0 grid-cols-1 gap-3" autoComplete="off" onSubmit={event => { event.preventDefault(); begin() }}>
    <Field label={labels[kind]}>
      <Select className="min-w-0" value={selected} onChange={event => setSelected(event.target.value)} aria-invalid={!!selected && !goal}>
        <option value="">Выберите цель</option>
        {selected && !goal && <option value={selected} disabled>Цель недоступна</option>}
        {options.map(item => <option key={item.id} value={item.id}>{goalLabel(item, goals)}</option>)}
      </Select>
    </Field>
    {selected && !goal && <p role="alert">Выберите другую активную цель.</p>}
    {goal && <p className="rounded-lg bg-stone-50 p-2">«{goalLabel(goal, goals)}» · сейчас {formatMoney(goal.balance)}
      {!runway && progress?.target_kopecks && <> · цель {rubles(BigInt(progress.target_kopecks))}</>}
    </p>}
    {kind === 'save' && <Field label="Дата включительно (Москва)" error={badDate ? 'Выберите сегодня или позже' : undefined}>
      <Input type="date" min={state.today} max="9999-12-31" value={date} required onChange={event => setDate(event.target.value)} aria-invalid={badDate} />
    </Field>}
    {runway && <>
      <Field label="На сколько дней увеличить запас">
        <Input type="text" inputMode="numeric" value={extra} placeholder="Например, 7" required
          aria-invalid={badDays} aria-describedby={errorId} onChange={event => setExtra(event.target.value)} />
      </Field>
      <p id={errorId} className={badDays ? 'text-red-700' : 'text-xs text-stone-600'}>
        {badDays ? 'Введите целое число от 1 до 366.' : 'Начальный запас вместе с прибавкой должен укладываться в 366 дней.'}
      </p>
    </>}
    <Button type="submit" disabled={blocked}>{start[kind]}</Button>
  </form>
}

export function Boss(props: Options & { visible: boolean }) {
  const draft = useGoalDraft()
  if (!props.visible) return null
  const { state, goals, rows, submit } = props
  const goal = goals?.find(goal => goal.id === state.boss_goal_id)
  const row = rows?.find(item => item.goal_id === state.boss_goal_id)
  const known = goal && !goal.archived_at && row?.target_kopecks && row.remaining_kopecks !== null && row.percent !== null
  const won = known && row.reached && row.remaining_kopecks === '0' && row.percent === 100
  return <article className={card} data-play-focus="boss">
    <h3 className={heading}><Shield size={18} aria-hidden="true" />{titles.boss}</h3>
    <p>HP показывают, сколько осталось накопить. Победа действует, пока цель достигнута.</p>
    {state.boss_goal_id ? <>
      {goal && goals && <strong>{goalLabel(goal, goals)}</strong>}
      {known ? <div className="grid gap-2 rounded-xl bg-teal-50 p-3">
        <p className="text-lg font-bold text-teal-900">{won && 'Победа! '}HP · {rubles(BigInt(row.remaining_kopecks!))}</p>
        <div className="h-2 overflow-hidden rounded-full bg-teal-100" aria-hidden="true">
          <div className="h-full rounded-full bg-teal-700" style={{ width: `${100 - row.percent!}%` }} />
        </div>
        <p>Собрано {row.percent}% от {rubles(BigInt(row.target_kopecks!))}</p>
      </div> : <p>Нет актуального прогресса. Проверьте цель и её сумму или отключите босса и выберите другую цель.</p>}
      <Button type="button" variant="secondary" onClick={() => submit({ action: 'stop_boss' })}>Отключить босса</Button>
    </> : <ChooseGoal {...props} draft={draft} kind="boss" />}
  </article>
}

function SaveResult({ current, today, goal }: { current: Challenge; today: string; goal?: SavingsGoal }) {
  const { deadline, target_kopecks: target, status } = current
  if (!deadline || !target) return <p>Условия испытания недоступны.</p>
  const expired = today > deadline || status === 'expired'
  return <div className="grid gap-1 rounded-xl bg-stone-50 p-3">
    <p>Накопить {rubles(BigInt(target))} по {formatDate(deadline)} включительно (Москва).</p>
    {expired ? <strong>Срок истёк, результат не подтверждён.</strong> :
      !goal || goal.archived_at || (status !== 'active' && status !== 'success') ? <p>Результат пока неизвестен.</p> : <>
        <p>Сейчас в цели {formatMoney(goal.balance)}</p>
        <strong>{status === 'success' ? 'Сумма достигнута' : 'Испытание продолжается'}</strong>
      </>}
  </div>
}

function RunwayResult({ current, goal }: { current: Challenge; goal?: SavingsGoal }) {
  const { initial_days: initial, current_days: now, extra_days: extra, status } = current
  if (initial == null || initial >= 366 || extra == null || initial + extra > 366) return <p>Не хватает данных для сравнения запаса.</p>
  const target = initial + extra
  return <div className="grid gap-1 rounded-xl bg-stone-50 p-3">
    <p>На старте {days(initial)}. Нужно добавить {days(extra)}.</p>
    {!goal || goal.archived_at || now == null || (status !== 'active' && status !== 'success') ?
      <p>Текущий запас неизвестен. Проверьте цель и расходы в календаре.</p> : <>
        <p>Сейчас {now === 366 ? 'не менее 366 дней' : days(now)}.</p>
        {status === 'success' && now >= target ? <strong>Условие выполнено</strong>
          : now < target ? <strong>Осталось добавить {days(target - now)}</strong> : <p>Результат пока неизвестен.</p>}
      </>}
  </div>
}

export function ChallengeCard(props: Options & { visible: boolean; kind: Challenge['kind']; current?: Challenge }) {
  const draft = useGoalDraft()
  if (!props.visible) return null
  const { kind, current, goals, submit, state } = props
  const save = kind === 'save'
  const Icon = save ? CalendarCheck : Umbrella
  const goal = goals?.find(item => item.id === current?.goal_id)
  return <article className={card} data-play-focus={kind}>
    <h3 className={heading}><Icon size={18} aria-hidden="true" />{titles[kind]}</h3>
    <p>{save ? 'Сумма фиксируется на старте. Изменение суммы цели не изменит испытание.'
      : 'Сравним запас одной цели по календарю. Изменения расходов тоже влияют на результат.'}</p>
    {current ? <>
      {goal && goals && <strong>{goalLabel(goal, goals)}</strong>}
      {save ? <SaveResult current={current} today={state.today} goal={goal} /> : <RunwayResult current={current} goal={goal} />}
      <Button variant="secondary" type="button" onClick={() => submit({ action: save ? 'stop_save' : 'stop_runway' })}>
        {save ? 'Отказаться от испытания на сумму' : 'Отказаться от испытания на дни'}
      </Button>
    </> : <ChooseGoal {...props} draft={draft} kind={kind} />}
  </article>
}

const awards = {
  quarter: '25 % цели', half: '50 % цели', complete: '100 % цели',
  first: 'Первая собранная цель', five: 'Пять разных целей',
}

export function Collection({ state, goals }: Options) {
  const count = !state.badge_error ? state.badges?.length : undefined
  const lastCount = useRef(count)
  const [added, setAdded] = useState(0)
  useEffect(() => {
    const previous = lastCount.current
    lastCount.current = count
    if (count === undefined || previous === undefined || count <= previous) {
      setAdded(0)
      return
    }
    setAdded(count - previous)
    const timer = window.setTimeout(() => setAdded(0), 6000)
    return () => window.clearTimeout(timer)
  }, [count])
  return <div className={card}>
    <h3 className={heading}><Medal size={18} aria-hidden="true" />Достижения за пополнения</h3>
    <div role="status">{!!added && count !== undefined && <p className="font-semibold text-teal-800">
      {added === 1 ? 'Получено новое достижение' : `Новые достижения · ${added}`}
    </p>}</div>
    <p>Каждый рубеж засчитывается один раз при пополнении из свободных денег. Последующие расходы и изменение суммы цели сохраняют награду.</p>
    {state.badge_error || !state.badges ? <p role="status">Историю достижений пока не удалось проверить.</p> :
      !state.badges.length ? <p>Здесь появятся первые рубежи 25, 50 и 100 % и отметки за первую и пятую собранные цели.</p> :
        <ul className="grid min-w-0 grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4">
          {state.badges.map(badge => {
            const goal = goals?.find(item => item.id === badge.goal_id)
            const date = badge.earned_at.includes('T') ? moscowDate(new Date(badge.earned_at)) : badge.earned_at
            return <li key={badge.goal_id + badge.kind} className="grid content-start gap-1 rounded-xl bg-amber-50 p-3">
              <strong className="text-amber-950">{awards[badge.kind]}</strong>
              <span>{goal && goals ? goalLabel(goal, goals) : 'Название цели недоступно'}</span>
              <time className="text-xs text-stone-600" dateTime={date}>{formatDate(date)}</time>
            </li>
          })}
        </ul>}
  </div>
}
