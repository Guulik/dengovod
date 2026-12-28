import { ChevronDown, Trophy } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { useSession } from '../../api/hooks'
import { useSavings } from '../../api/savings'
import { Button, ErrorNotice } from '../../components/ui'
import { useUpdateBlocker } from '../../pwa/updateGuard'
import { useDraftGuard } from '../savings/useSavingsCommand'
import { useGoalProgress } from '../savings/Progress'
import { Boss, ChallengeCard, Collection } from './PlayCards'
import { usePlay, type PlayState, type PlayAction } from './usePlay'

export function PlayPanel() {
  const session = useSession()
  return session.token ? <Panel key={session.sessionId} /> : null
}

function Panel() {
  const [open, setOpen] = useState(false)
  const panelId = useId()
  return (
    <section aria-label="Игровой режим" className="mt-3 min-w-0 rounded-2xl border border-stone-200 bg-[#fcfbf8] text-sm text-stone-800 wrap-anywhere">
      <button type="button" className="flex min-h-12 w-full items-center gap-2 rounded-2xl px-4 py-3 font-semibold text-teal-900 focus-visible:outline-2 focus-visible:outline-teal-700"
        aria-expanded={open} aria-controls={panelId} onClick={() => setOpen(!open)}>
        <Trophy size={17} aria-hidden="true" />Игровой режим
        <ChevronDown className={`ml-auto ${open ? 'rotate-180' : ''}`} size={18} aria-hidden="true" />
      </button>
      <div id={panelId} hidden={!open}>{open && <Settings />}</div>
    </section>
  )
}

function Settings() {
  const { state, loading, refresh, pending, error, repeat, submit } = usePlay()
  const alert = useRef<HTMLDivElement>(null)
  useUpdateBlocker(true)
  useDraftGuard(pending || !!repeat)
  useEffect(() => { if (!pending && (repeat || error)) alert.current?.focus() }, [pending, !!repeat, error])
  return (
    <div className="grid min-w-0 grid-cols-1 gap-3 px-4 pb-4">
      {pending && <p role="status">Сохраняем настройки…</p>}
      {!pending && (repeat || error) && <div ref={alert} tabIndex={-1} className="scroll-mt-24">
        <ErrorNotice>
          {error}
          {repeat && <div className="grid gap-2">
            <p>Ответ не получен. Можно повторить тот же запрос. Если свернёте раздел, сначала сверьте настройки при следующем открытии.</p>
            <Button type="button" onClick={repeat}>Повторить действие</Button>
          </div>}
        </ErrorNotice>
      </div>}
      {loading && !pending && <p role="status">Обновляем настройки…</p>}
      {!state && !loading && <ErrorNotice>Не удалось получить настройки игры. <Button type="button" variant="secondary" onClick={refresh}>Повторить чтение</Button></ErrorNotice>}
      {state && <fieldset disabled={loading || pending || !!repeat} className="grid min-w-0 grid-cols-1 gap-3">
        <Preferences state={state} submit={submit} refresh={refresh} />
      </fieldset>}
    </div>
  )
}

function Preferences({ state, submit, refresh }: {
  state: PlayState; submit: (action: PlayAction) => void; refresh: () => void
}) {
  const { enabled, available, boss_goal_id, challenges } = state
  const offered = Object.values(available).some(Boolean)
  const boss = enabled && available.boss
  const tasks = enabled && available.challenges
  const awards = enabled && available.achievements
  const savings = useSavings(enabled && offered)
  const matched = !savings.error && savings.data?.version === state.financial_version && savings.data.financial_date === state.today
    ? savings.data : undefined
  const progress = useGoalProgress((boss || tasks) && matched ? matched.version : undefined)
  const rows = !progress.error && matched && progress.data?.version === matched.version ? progress.data.goals : undefined
  const incomplete = enabled && offered && (!matched || ((boss || tasks) && !rows))
  const save = challenges.find(item => item.kind === 'save')
  const runway = challenges.find(item => item.kind === 'runway')
  const options = { state, goals: matched?.goals, rows, submit }
  return <>
    <div className="flex flex-wrap items-center justify-between gap-3">
      <p className="max-w-2xl text-stone-600">{!offered ? 'Игровые возможности сейчас недоступны.'
        : enabled ? 'Выключение скроет игру. История и выбранные испытания сохранятся.'
          : 'Режим выключен. Его можно включить для личных целей. Игра не меняет баланс и планы.'}</p>
      {(enabled || offered) && <Button type="button" variant="secondary" onClick={() => submit({ action: enabled ? 'disable' : 'enable' })}>
        {enabled ? 'Выключить игру' : 'Включить игру'}
      </Button>}
    </div>
    {incomplete && (savings.isFetching || progress.isFetching ? <p role="status">Сверяем данные целей…</p> :
      <ErrorNotice>Не удалось сверить все данные целей. <Button variant="secondary" type="button" onClick={refresh}>Обновить данные</Button></ErrorNotice>)}
    {(boss || tasks) && <div className="grid min-w-0 grid-cols-1 gap-3 lg:grid-cols-3">
      {boss && <Boss {...options} />}
      {tasks && <>
        <ChallengeCard {...options} kind="save" current={save} />
        <ChallengeCard {...options} kind="runway" current={runway} />
      </>}
    </div>}
    {awards && <Collection {...options} />}
    {((!boss && boss_goal_id) || (!tasks && (save || runway))) && <div className="grid gap-2 rounded-xl bg-stone-100 p-3">
      <p>Сохранённый выбор можно отменить и при скрытой игре. Деньги в целях останутся на месте.</p>
      <div className="flex flex-wrap gap-2">
        {!boss && boss_goal_id && <Button variant="secondary" type="button" onClick={() => submit({ action: 'stop_boss' })}>Отключить босса</Button>}
        {!tasks && save && <Button variant="secondary" type="button" onClick={() => submit({ action: 'stop_save' })}>Отказаться от испытания на сумму</Button>}
        {!tasks && runway && <Button variant="secondary" type="button" onClick={() => submit({ action: 'stop_runway' })}>Отказаться от испытания на дни</Button>}
      </div>
    </div>}
  </>
}
