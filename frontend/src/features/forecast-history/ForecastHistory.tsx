import { ChevronDown, History as HistoryIcon } from 'lucide-react'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { Forecast } from '../../api/schemas'
import { onlineSnapshot } from '../../api/snapshots'
import { Button, ErrorNotice, Select } from '../../components/ui'
import { formatDate, moscowDateTime } from '../../lib/dates'
import { horizonPolicyLabels } from '../../lib/horizon'
import { formatKopecks } from '../../lib/money'
import { useBudgetStatus } from '../../pwa/budgetIdentity'
import { usePwaState } from '../../pwa/state'
import { useAuthStore } from '../../stores/authStore'
import { changeHistory, historyKey, readHistory, valuesOf, type Action, type History, type Observation } from './history'

function viewedAt(at: number) {
  const [day, time] = moscowDateTime(new Date(at)).split('T')
  return day.split('-').reverse().join('.') + ' · ' + time
}

const fields = [
  ['life', 'На жизнь'], ['free', 'Свободно'], ['required', 'Обязательные расходы'], ['days', 'Стоимость дней'],
] as const

function Comparison({ entries }: { entries: Observation[] }) {
  const [selected, setSelected] = useState<number>()
  const index = Math.max(0, entries.findIndex(entry => entry.at === selected))
  const current = entries[index]
  const previous = entries[index + 1]
  const pair = previous ? [previous, current] : [current]
  const columns = previous ? 'grid-cols-2' : 'grid-cols-1'
  return <div className="mt-4 min-w-0">
    {entries.length > 1 && <label className="grid gap-1.5 font-semibold">
      Просмотр по Москве
      <Select className="w-full min-w-0" value={index} onChange={e => {
        const n = Number(e.target.value)
        setSelected(n ? entries[n].at : undefined)
      }}>
        {entries.map((entry, n) => <option value={n} key={n}>{viewedAt(entry.at)}</option>)}
      </Select>
    </label>}
    {entries.length > 1 && index === 0 && <p className="mt-1 text-xs text-stone-600">Выбран последний просмотр</p>}
    <div className="mt-3 rounded-2xl border border-stone-200 bg-white p-3 tabular-nums wrap-anywhere">
      <div className={`grid gap-3 ${columns}`}>
        {pair.map((entry, i) => <div key={i} className="min-w-0">
          <p className="font-bold text-teal-800">{previous && i === 0 ? 'Предыдущий' : 'Выбранный'}</p>
          <p className="text-xs text-stone-600">{viewedAt(entry.at)} МСК</p>
          <p className="mt-2 text-xs text-stone-600">{horizonPolicyLabels[entry.values.policy]}</p>
          <p className="font-semibold">{formatDate(entry.values.horizon)}</p>
        </div>)}
      </div>
      <dl className="mt-3 grid gap-2">
        {fields.map(([field, label]) => <div key={field} className="border-t border-stone-100 pt-2">
          <dt className="text-xs text-stone-600">{label}</dt>
          <dd className={`grid gap-3 font-semibold ${columns}`}>
            {pair.map((entry, i) => <span key={i} className={previous && i === 1 && entry.values[field] !== previous.values[field] ? 'font-black text-teal-800' : ''}>
              <span className="sr-only">{previous && i === 0 ? 'Предыдущий просмотр ' : 'Выбранный просмотр '}</span>
              {formatKopecks(BigInt(entry.values[field]))}
            </span>)}
          </dd>
        </div>)}
      </dl>
    </div>
    {!previous && <p className="mt-2 text-xs text-stone-600">Это первое сохранённое наблюдение. Более ранних просмотров нет.</p>}
  </div>
}

type Source = NonNullable<ReturnType<typeof onlineSnapshot>> & { forecast: Forecast }

function current(source: Source, action: Action) {
  const auth = useAuthStore.getState()
  return !!auth.token && auth.sessionId === source.sessionId && auth.user?.id === source.owner &&
    auth.dataset === source.dataset && navigator.onLine && !usePwaState.getState().offline &&
    !useBudgetStatus.getState().identityError && (action === 'disable' || action === 'erase' || !document.hidden)
}

function HistoryPanel({ source, owner, dataset }: { source?: Source; owner: string; dataset: string }) {
  const id = useId()
  const panel = useRef<HTMLElement>(null)
  const disclosure = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  const [key, setKey] = useState<string>()
  const [saved, setSaved] = useState<History | null>(null)
  const [failed, setFailed] = useState(false)
  const enabled = !!saved?.enabled

  useEffect(() => {
    let stopped = false
    historyKey({ owner, dataset }).then(value => {
      if (!stopped) setKey(value)
    }).catch(() => { if (!stopped) setFailed(true) })
    return () => { stopped = true }
  }, [owner, dataset])

  const load = useCallback(() => {
    if (!key) return
    try {
      setSaved(readHistory(key))
      setFailed(false)
    } catch { setFailed(true) }
  }, [key])

  useEffect(() => {
    if (!key) return
    load()
    const refresh = (event: StorageEvent) => { if (event.key === key || event.key === null) load() }
    window.addEventListener('storage', refresh)
    return () => window.removeEventListener('storage', refresh)
  }, [key, load])

  const change = useCallback((action: Action, active: () => boolean = () => true) => {
    if (!key || !source) return
    void changeHistory(key, action, valuesOf(source.forecast), source.at, () => active() && current(source, action))
      .then(() => {
        load()
        if (action === 'erase' && panel.current?.contains(document.activeElement)) disclosure.current?.focus()
      }).catch(() => setFailed(true))
  }, [key, source, load])

  useEffect(() => {
    if (!enabled || failed || !source || typeof IntersectionObserver === 'undefined') return
    // An observation can wait behind a write in another tab. Check that
    // the same response is still visible when the lock becomes available.
    let stopped = false
    const visible = new Set<Element>()
    const observer = new IntersectionObserver(entries => {
      for (const item of entries) {
        if (item.isIntersecting && item.intersectionRatio >= 0.2) visible.add(item.target)
        else visible.delete(item.target)
      }
      if (visible.size > 0) change('record', () => !stopped && visible.size > 0)
    }, { threshold: 0.2 })
    const summary = document.getElementById('forecast-summary')
    if (summary) observer.observe(summary)
    if (open && panel.current) observer.observe(panel.current)
    return () => { stopped = true; observer.disconnect() }
  }, [change, enabled, failed, open, source])

  if (!source) return null
  function erase() {
    if (window.confirm('Удалить историю прогнозов этого профиля на устройстве и выключить запись? Операции и бюджет сохранятся.')) change('erase')
  }
  return <section ref={panel} aria-label="История прогноза" className="mt-5 rounded-3xl border border-stone-200 bg-[#fcfbf8] px-4 text-sm text-stone-800 sm:px-5">
    <h2><button ref={disclosure} type="button" className="flex min-h-14 w-full items-center gap-3 rounded-lg text-left font-bold focus-visible:outline-2 focus-visible:outline-teal-700"
      aria-controls={id} aria-expanded={open} onClick={() => setOpen(!open)}>
      <HistoryIcon aria-hidden size={18} className="shrink-0 text-teal-800" />
      <span className="grow">История прогноза</span>
      {failed && <span className="text-xs text-red-700">Ошибка записи</span>}
      {enabled && !failed && <span aria-hidden className="rounded-full bg-teal-100 px-2 py-1 text-xs text-teal-900">{saved?.entries.length}</span>}
      <ChevronDown aria-hidden size={18} className={open ? 'rotate-180' : ''} />
    </button></h2>
    <div id={id} hidden={!open} className="pb-4">
      <p className="text-stone-600">Здесь видны изменения прогноза при просмотре онлайн. Между просмотрами могло пройти несколько операций.</p>
      <p className="mt-2 text-stone-600">Браузер хранит 30 последних изменений даже после выхода. На общем устройстве их могут увидеть другие люди с доступом к профилю.</p>
      {failed ? <div className="mt-3 grid gap-2">
        <ErrorNotice>История недоступна. Проверьте разрешения браузера и свободное место. Бюджет не изменился.</ErrorNotice>
        {key && <div className="flex flex-wrap gap-2"><Button variant="secondary" onClick={load}>Повторить</Button><Button variant="danger" onClick={erase}>Удалить историю</Button></div>}
      </div> : <>
        <div className="mt-3 flex flex-wrap gap-2">
          <Button type="button" disabled={!key} variant={enabled ? 'secondary' : 'primary'} onClick={() => change(enabled ? 'disable' : 'enable')}>
            {enabled ? 'Выключить запись' : 'Включить историю'}
          </Button>
          {saved && <Button variant="danger" type="button" onClick={erase}>Удалить историю</Button>}
        </div>
        {saved && !enabled && <p role="status" className="mt-3">Запись выключена. Сохранённые просмотры доступны ниже.</p>}
        {saved && <Comparison entries={saved.entries} />}
      </>}
    </div>
  </section>
}

export function ForecastHistory({ forecast }: { forecast?: Forecast }) {
  const { token, user, dataset, sessionId } = useAuthStore()
  const offline = usePwaState(state => state.offline)
  const identityError = useBudgetStatus(state => state.identityError)
  const [after, setAfter] = useState(0)
  useEffect(() => {
    const reconnect = () => setAfter(Date.now())
    if (offline || identityError) reconnect()
    window.addEventListener('online', reconnect)
    return () => window.removeEventListener('online', reconnect)
  }, [offline, identityError])
  const source = useMemo(() => {
    const stamp = onlineSnapshot(forecast)
    if (!forecast || !stamp || stamp.at <= after || stamp.owner !== user?.id || stamp.dataset !== dataset ||
      stamp.sessionId !== sessionId || offline || identityError || !navigator.onLine) return
    return { ...stamp, forecast }
  }, [forecast, after, user?.id, dataset, sessionId, offline, identityError])
  if (!token || !user || !dataset) return null
  return <HistoryPanel key={[sessionId, user.id, dataset].join("/")} owner={user.id} dataset={dataset} source={source} />
}
