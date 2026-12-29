import FullCalendar from '@fullcalendar/react'
import dayGridPlugin from '@fullcalendar/daygrid'
import type { DayCellContentArg, DatesSetArg } from '@fullcalendar/core'
import { endOfMonth, format, parseISO, startOfMonth, subDays } from 'date-fns'
import { ru } from 'date-fns/locale'
import { CalendarDays, Clock3, Coins, Plus, TrendingUp, X } from 'lucide-react'
import { memo, useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { ApiError, errorMessage } from '../../api/client'
import { useBalance, useCalendar, useForecast } from '../../api/hooks'
import type { CalendarDay, Money, Occurrence } from '../../api/schemas'
import { containTab } from '../../lib/focus'
import { Button, ErrorNotice, LoadingBlock } from '../../components/ui'
import { formatDate, toApiDate, today } from '../../lib/dates'
import { horizonPolicyLabels } from '../../lib/horizon'
import { formatMoney } from '../../lib/money'
import { moscowDateTime } from '../../lib/occurrences'
import { useUIStore } from '../../stores/uiStore'
import { useSavings } from '../../api/savings'
import { CushionCalculator } from '../cushion/CushionCalculator'
import { ForecastHistory } from '../forecast-history/ForecastHistory'
import { StatementImport } from '../statement/StatementImport'
import { AnalyticsPanel } from '../analytics/AnalyticsPanel'
import { useNavigation } from '../navigation/useNavigation'
import { Navigation } from '../navigation/Navigation'
import { GapNotice, PlanningPanel } from '../planning/PlanningPanel'
import { usePlanning } from '../planning/usePlanning'
import { PlayPanel } from '../play/PlayPanel'
import { EventModal } from '../events/EventModal'
import { OnboardingModal } from '../balance/OnboardingModal'
import { hasOpenDraft, selectDay } from '../savings/useSavingsCommand'
import { GoalsPanel } from '../savings/GoalsPanel'
import { BalanceModal } from '../balance/BalanceModal'
import { HorizonModal } from '../settings/HorizonModal'
import { SettingsModal } from '../settings/SettingsModal'
import { continuesOn, openRanges, withOngoing } from './ongoing'
import { OccurrenceCard } from './OccurrenceCard'
import { DayCostEditor } from './DayCostEditor'
import { useFinancialDateRefresh } from '../../api/useFinancialDateRefresh'

function StatCard({
  label,
  value,
  icon,
  tone = 'plain',
  onClick,
  hint,
}: {
  label: string
  value: string
  icon: React.ReactNode
  tone?: 'plain' | 'accent'
  onClick?: () => void
  hint?: string
}) {
  const Tag = onClick ? 'button' : 'article'
  return (
    <Tag
      type={onClick ? 'button' : undefined}
      onClick={onClick}
      className={`text-left ${tone === 'accent' ? 'rounded-3xl bg-teal-800 p-5 text-white shadow-sm' : 'rounded-3xl border border-white/80 bg-[#fcfbf8] p-5 shadow-sm'} ${onClick ? 'cursor-pointer transition hover:ring-2 hover:ring-teal-600/25 focus-visible:outline-2 focus-visible:outline-teal-700' : ''}`}
    >
      <div className={tone === 'accent' ? 'mb-5 flex size-9 items-center justify-center rounded-xl bg-white/12 text-amber-300' : 'mb-5 flex size-9 items-center justify-center rounded-xl bg-stone-100 text-stone-600'}>{icon}</div>
      <p className={tone === 'accent' ? 'text-sm text-teal-100' : 'text-sm text-stone-500'}>{label}</p>
      <p className="mt-1 text-2xl font-black tracking-tight">{value}</p>
      {hint ? <p className={`mt-1 text-xs ${tone === 'accent' ? 'text-teal-100/90' : 'text-stone-400'}`}>{hint}</p> : null}
      {onClick ? <p className="mt-1 text-xs text-stone-400">Нажмите, чтобы изменить</p> : null}
    </Tag>
  )
}

const compactRubles = new Intl.NumberFormat('ru-RU', { notation: 'compact', maximumFractionDigits: 2 })

function cellBalance(balance: Money) {
  const rubles = balance.amount / 100
  if (Math.abs(rubles) >= 100_000) return compactRubles.format(rubles).replace('\u00a0', ' ')
  const [whole, fraction] = rubles.toLocaleString('ru-RU').split(',')
  return fraction ? <>{whole}<wbr />,{fraction}</> : whole
}

function DayCell({ arg, day, currentDate, ranges }: { ranges: Occurrence[]; arg: DayCellContentArg; day?: CalendarDay; currentDate: string }) {
  if (arg.date.getFullYear() > 9999) return null
  const date = toApiDate(arg.date)
  const isToday = date === currentDate
  const balance = day && 'expected_balance' in day ? day.expected_balance : null
  const exactBalance = balance ? formatMoney(balance) : undefined
  const ongoing = day && ranges.some(item => continuesOn(item, date))
  const description = [
    ongoing && 'Продолжается период расхода',
    exactBalance && `Баланс на конец дня ${exactBalance}`,
  ].filter(Boolean).join('. ') || undefined
  return (
    <button type="button" aria-label={`Открыть ${formatDate(date)}`} aria-description={description} onClick={() => selectDay(date)} className="flex min-h-[4.5rem] w-full flex-col px-0.5 py-1 text-left sm:px-1 focus-visible:outline-2 focus-visible:outline-teal-700 sm:min-h-[5.25rem]">
      <span className={isToday ? 'grid size-6 place-items-center rounded-full bg-teal-800 text-xs font-bold text-white' : 'text-xs font-bold text-stone-500'}>{arg.dayNumberText}</span>
      {day ? (
        <span className="mt-1 grid w-full flex-1 gap-0.5">
          <span className="flex items-baseline gap-1 text-[10px] leading-tight max-[380px]:text-[9px] max-[380px]:tracking-tighter sm:text-[11px]">
            <span className="hidden font-bold uppercase tracking-wide text-stone-400 sm:inline">Б</span>
            <span className="whitespace-normal font-semibold text-stone-700" title={exactBalance}>
              {balance ? <>{cellBalance(balance)}<span className="hidden sm:inline"> ₽</span></> : '—'}
            </span>
          </span>
          <span className="mt-auto flex min-h-[10px] items-center gap-1">
            {ongoing && <i className="h-1 w-2 shrink-0 rounded-full bg-teal-700" />}
            {day.events.slice(0, ongoing ? 4 : 5).map((event) => (
              <i key={event.operation_id} className={`size-1.5 shrink-0 rounded-full ${event.kind === 'INCOME' ? 'bg-emerald-500' : event.necessity === 'REQUIRED' ? 'bg-red-400' : 'bg-stone-400'}`} />
            ))}
            {day.day_cost.amount > 0 && (
              <span className="ml-auto truncate text-[9px] font-medium text-stone-400 sm:text-[10px]">{formatMoney(day.day_cost, true)}/д</span>
            )}
          </span>
        </span>
      ) : (
        <span className="mt-auto text-[10px] text-stone-300">—</span>
      )}
    </button>
  )
}

// FullCalendar takes an exclusive upper bound and includes trailing days of the next month.
const calendarLimit = { end: new Date(10000, 0, 1) }

// Section changes and planning reads do not change calendar cells.
const emptyDays: CalendarDay[] = []
const CalendarView = memo(function CalendarView({ days, onRange, currentDate, ranges }: { ranges: Occurrence[]; days: CalendarDay[]; onRange: (from: string, to: string) => void; currentDate: string }) {
  const calendar = useRef<FullCalendar>(null)
  const visibleMonth = useRef(useUIStore.getState().visibleMonth ?? currentDate)
  const selectedDate = useUIStore(state => state.selectedDate)
  useEffect(() => {
    if (selectedDate && selectedDate.slice(0, 7) !== visibleMonth.current.slice(0, 7)) calendar.current?.getApi().gotoDate(selectedDate)
  }, [selectedDate])
  const byDate = useMemo(() => new Map(days.map((day) => [day.date, day])), [days])
  const datesSet = useCallback((info: DatesSetArg) => {
    visibleMonth.current = toApiDate(info.view.currentStart)
    useUIStore.getState().setVisibleMonth(visibleMonth.current)
    onRange(toApiDate(info.start), toApiDate(subDays(info.end, 1)))
  }, [onRange])
  return (
    <div className="money-calendar max-sm:[&_.fc-daygrid-day-number]:px-0! overflow-hidden rounded-3xl border border-white/80 bg-[#fcfbf8] p-2 shadow-sm sm:p-4">
      <FullCalendar
        ref={calendar}
        key={currentDate}
        plugins={[dayGridPlugin]}
        validRange={calendarLimit}
        initialView="dayGridMonth"
        initialDate={visibleMonth.current}
        now={moscowDateTime}
        firstDay={1}
        fixedWeekCount={false}
        height="auto"
        headerToolbar={{ left: 'title', center: '', right: 'prev,next today' }}
        buttonText={{ today: 'Сегодня' }}
        titleFormat={(arg) => format(parseISO(`${String(arg.date.year).padStart(4, '0')}-${String(arg.date.month + 1).padStart(2, '0')}-01`), 'LLLL yyyy', { locale: ru })}
        datesSet={datesSet}
        dayCellContent={(arg) => <DayCell ranges={ranges} arg={arg} day={byDate.get(toApiDate(arg.date))} currentDate={currentDate} />}
      />
      <div className="flex flex-wrap gap-x-5 gap-y-2 border-t border-stone-100 px-2 pt-3 text-[11px] text-stone-500">
        <span><strong className="hidden text-stone-400 sm:inline">Б — </strong>Баланс на конец дня, ₽</span>
        <span>₽/д — стоимость дня</span>
        <span><i className="mr-1.5 inline-block size-2 rounded-full bg-emerald-500" />Доход</span>
        <span><i className="mr-1.5 inline-block size-2 rounded-full bg-red-400" />Обязательный расход</span>
        <span><i className="mr-1.5 inline-block size-2 rounded-full bg-stone-400" />Необязательный</span>
        {!!ranges.length && <span><i className="mr-1 inline-block h-1 w-2 rounded-full bg-teal-700" />Продолжается период расхода</span>}
      </div>
    </div>
  )
})

function DayOperations({ day, anchor, interaction }: { day?: CalendarDay; anchor?: string; interaction: RefObject<number> }) {
  // A background refresh may move a plan off this day while the user is still
  // entering a time, or remove an operation whose response was lost.
  const [drafts, setDrafts] = useState<Occurrence[]>([])
  const keepDraft = useCallback((item: Occurrence) => {
    setDrafts(current => [...current, item])
    return () => setDrafts(current => current.filter(draft => draft !== item))
  }, [])
  const items = day?.events ?? []
  const missing = drafts.filter(draft => !items.some(item => item.operation_id === draft.operation_id))
  if (!items.length && !missing.length) {
    return <p className="rounded-2xl border border-dashed border-stone-300 p-5 text-center text-sm text-stone-500">
      {day ? 'На этот день операций нет' : 'Нет расчёта для этой даты — операцию всё равно можно добавить'}
    </p>
  }
  return [...items, ...missing].map(occurrence =>
    <OccurrenceCard key={occurrence.operation_id} occurrence={occurrence} day={day} anchor={anchor} keepDraft={keepDraft} interaction={interaction} />)
}

function DayDetail({ day, anchor, explanation }: { day?: CalendarDay; anchor?: string; explanation?: string }) {
  const selectedDate = useUIStore((state) => state.selectedDate)
  const openEvent = useUIStore((state) => state.openEvent)
  const notice = useUIStore((state) => state.notice)
  const setNotice = useUIStore((state) => state.setNotice)
  const panel = useRef<HTMLElement>(null)
  // Focus can return to the body after blur. Remember later actions in this
  // day even when there is no longer a focused field.
  const interaction = useRef(0)
  const markInteraction = () => { interaction.current++ }
  const previousDate = useRef<string | null>(null)
  useEffect(() => {
    if (selectedDate) panel.current?.querySelector('button')?.focus()
    else if (previousDate.current) {
      document.querySelector<HTMLButtonElement>(`.money-calendar td[data-date="${previousDate.current}"] button`)?.focus()
    }
    previousDate.current = selectedDate
  }, [selectedDate])
  const feedback = useRef<HTMLDivElement>(null)
  useEffect(() => { if (notice) feedback.current?.focus() }, [notice])
  if (!selectedDate) return null

  return (
    <aside ref={panel} onClickCapture={markInteraction} onChangeCapture={event => {
      markInteraction()
      if (event.target instanceof HTMLElement) event.target.dataset.dayDraft = ''
    }} aria-label={`Детали дня, ${formatDate(selectedDate)}`}
      onKeyDown={event => {
        if (event.key === 'Escape') selectDay(null)
        if (event.key === 'Tab' && window.matchMedia?.('(width < 64rem)').matches) containTab(event)
      }}
      className="fixed inset-x-0 bottom-0 z-40 max-h-[76svh] overflow-y-auto rounded-t-3xl border border-stone-200 bg-[#fcfbf8] p-5 shadow-2xl lg:sticky lg:top-20 lg:max-h-[calc(100svh-6rem)] lg:rounded-3xl lg:shadow-sm">
      <div className="flex items-start justify-between">
        <div>
          <p className="text-xs font-bold uppercase tracking-wider text-teal-700">Детали дня</p>
          <h2 className="mt-1 text-xl font-black">{formatDate(selectedDate)}</h2>
        </div>
        <Button variant="ghost" className="size-9 p-0" aria-label="Закрыть" onClick={() => selectDay(null)}><X size={18} /></Button>
      </div>
      <div className="mt-5 grid grid-cols-2 gap-2">
        <div className="rounded-2xl bg-stone-100 p-3"><p className="text-xs text-stone-500">Баланс вечером</p><p className="mt-1 font-black">{day && 'expected_balance' in day && day.expected_balance ? formatMoney(day.expected_balance) : '—'}</p></div>
        <div className="rounded-2xl bg-stone-100 p-3"><p className="text-xs text-stone-500">Стоимость дня</p><p className="mt-1 font-black">{day ? formatMoney(day.day_cost) : '—'}</p></div>
        <div className="rounded-2xl bg-stone-100 p-3"><p className="text-xs text-stone-500">Доходы</p><p className="mt-1 font-black">{day && 'income_total' in day ? formatMoney(day.income_total) : '—'}</p></div>
      </div>
      {explanation && <p className="mt-3 text-sm text-amber-900">{explanation}</p>}
      <p className="mt-3 text-xs text-stone-500">Стоимость дня учитывается в прогнозе к вечеру, а после завершения дня — в текущем балансе. Повседневные расходы уменьшают её неиспользованную часть.</p>
      <DayCostEditor key={selectedDate} date={selectedDate} currentCost={day?.day_cost} />
      <div className="mt-6 flex items-center justify-between">
        <h3 className="font-bold">Операции</h3>
        <Button variant="secondary" className="min-h-9 px-3 py-1" onClick={() => openEvent()}><Plus size={15} />Добавить</Button>
      </div>
      <div className="mt-3 grid gap-2">
        {notice && <div ref={feedback} role="status" tabIndex={-1} className="mb-4 flex items-center justify-between gap-2 rounded-2xl bg-teal-50 p-4 text-sm"><p>{notice}</p><Button variant="ghost" aria-label="Закрыть уведомление" onClick={() => setNotice(null)}><X size={16} /></Button></div>}
        <DayOperations key={selectedDate} day={day} anchor={anchor} interaction={interaction} />
      </div>
    </aside>
  )
}

function Summary({
  forecast,
  balance,
  onEditHorizon,
  onEditBalance,
}: {
  forecast: { money_for_life: Money; horizon_date: string; days_until_horizon: number; required_remaining: Money; horizon_policy: 'END_OF_MONTH' | 'NEXT_INCOME' | 'CUSTOM_DATE' }
  balance: Money
  onEditHorizon: () => void
  onEditBalance: () => void
}) {
  return (
    <div id="forecast-summary" className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
      <StatCard
        label="Деньги на жизнь"
        value={formatMoney(forecast.money_for_life)}
        icon={<TrendingUp size={18} />}
        tone="accent"
        hint={`Прогноз на ${formatDate(forecast.horizon_date)} с учётом доходов и расходов`}
      />
      <StatCard label="Текущий баланс" value={formatMoney(balance)} icon={<Coins size={18} />} onClick={onEditBalance} hint="Свободные деньги с учётом сверки, фактов и завершённых дней, без целей" />
      <StatCard
        label="До горизонта"
        value={`${forecast.days_until_horizon} дн.`}
        icon={<Clock3 size={18} />}
        onClick={onEditHorizon}
      />
      <StatCard label="Обязательные расходы" value={formatMoney(forecast.required_remaining)} icon={<CalendarDays size={18} />} />
    </div>
  )
}

export function Dashboard() {
  const currentDate = useFinancialDateRefresh()
  const savings = useSavings()
  const navigation = useNavigation()
  const planning = usePlanning(currentDate)
  const [range, setRange] = useState(() => {
    const now = parseISO(today())
    return { from: toApiDate(startOfMonth(now)), to: toApiDate(endOfMonth(now)) }
  })
  const onRange = useCallback((from: string, to: string) => setRange((old) => old.from === from && old.to === to ? old : { from, to }), [])
  const [onboardingOpen, setOnboardingOpen] = useState(false)
  useEffect(() => {
    // Only explicit logout can be cancelled. Session expiry still clears the UI immediately.
    const guardLogout = (event: MouseEvent) => {
      if (!(event.target instanceof Element) || !event.target.closest('button[aria-label="Выйти"]')) return
      if ((hasOpenDraft() || document.querySelector('[data-day-draft]'))
        && !window.confirm('Выйти и отказаться от ввода? Выход не отменяет отправленные операции.')) {
        event.preventDefault()
        event.stopPropagation()
      }
    }
    document.addEventListener('click', guardLogout, true)
    return () => document.removeEventListener('click', guardLogout, true)
  }, [])
  const forecast = useForecast()
  const balance = useBalance()
  const calendar = useCalendar(range.from, range.to)
  const selectedDate = useUIStore((state) => state.selectedDate)
  const setHorizonOpen = useUIStore((state) => state.setHorizonOpen)
  const setBalanceOpen = useUIStore((state) => state.setBalanceOpen)
  const ranges = useMemo(() => openRanges(calendar.data), [calendar.data])
  const selectedDay = withOngoing(calendar.data?.days.find(day => day.date === selectedDate), ranges)
  const explanation = calendar.reason === 'distance' ? 'Итоги месяца недоступны. Календарь выходит за пределы расчёта в 3660 дней.'
    : calendar.reason === 'limit' ? 'Итоги месяца недоступны. Превышен лимит количества операций для расчёта.'
    : calendar.reason === 'overflow' ? 'Итоги месяца недоступны. Суммы превышают допустимый диапазон расчёта.' : undefined
  const currentForecast = forecast.error ? undefined : forecast.data
  const currentBalance = balance.error ? undefined : balance.data
  const errors = [forecast.error, balance.error, calendar.error]
  const needsAnchor = errors.some((error) => error instanceof ApiError && error.code === 'ANCHOR_REQUIRED')
  const messages = new Set(errors.filter(error => error && !(error instanceof ApiError && error.code === 'ANCHOR_REQUIRED'))
    .map(error => error instanceof ApiError && error.code === 'CALCULATION_OVERFLOW'
      ? 'Расчёт сводки недоступен. Суммы превышают допустимый диапазон.' : errorMessage(error)))
  const loadingSummary = forecast.isLoading || balance.isLoading

  return (
    <>
      <main className="budget-workspace mx-auto max-w-[1480px] px-4 py-5 sm:px-6 sm:py-7">
        <Navigation {...navigation} />
        <div id="calendar" tabIndex={-1} className="budget-anchor" aria-label="Календарь" role="group">
          <div className="mb-5">
            <p className="text-sm font-semibold text-teal-700">Финансовый календарь</p>
            <div className="mt-1 flex flex-wrap items-center justify-between gap-2">
              <h1 className="text-2xl font-black tracking-tight sm:text-3xl">План на месяц</h1>
              <CushionCalculator financialDate={currentDate} goals={savings.error ? undefined : savings.data?.goals}
                calendarVersion={JSON.stringify([calendar.data?.version, savings.data?.version, !!savings.error])} dayCost={calendar.data?.days.find(day => day.date === currentDate)?.day_cost} />
            </div>
            {currentForecast && (
              <button
                type="button"
                onClick={() => setHorizonOpen(true)}
                className="mt-1 text-left text-sm text-stone-500 underline decoration-stone-300 underline-offset-2 transition hover:text-teal-800 hover:decoration-teal-400"
              >
                Горизонт: {horizonPolicyLabels[currentForecast.horizon_policy].toLowerCase()} · {formatDate(currentForecast.horizon_date)} ({currentForecast.days_until_horizon} дн.)
              </button>
            )}
          </div>
          <GapNotice planning={planning} open={() => navigation.open('planning')} />
          {[...messages].map(message => <div key={message} className="mb-4"><ErrorNotice>{message}</ErrorNotice></div>)}
          {explanation && !selectedDate && <p role="status" className="mb-4 rounded-2xl bg-amber-50 p-4 text-sm text-amber-900">{explanation}</p>}
          {needsAnchor && <div className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-teal-200 bg-teal-50 p-4 text-sm"><p>Баланс пока неизвестен — операции и прошлые даты доступны.</p><Button variant="secondary" onClick={() => setOnboardingOpen(true)}>Указать текущий остаток</Button></div>}
          {currentBalance?.needs_balance_review && <div className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-amber-200 bg-amber-50 p-4 text-sm"><p>Расчёт обновлён. Сверьте текущий остаток. Планы учитываются отдельно от фактов, поэтому прежние расчётные суммы могли измениться.</p><Button variant="secondary" onClick={() => setBalanceOpen(true)}>Сверить остаток</Button></div>}
          {loadingSummary && !needsAnchor ? <LoadingBlock /> : currentForecast && currentBalance && (
              <Summary
                forecast={currentForecast}
                balance={currentBalance.computed_balance}
                onEditHorizon={() => setHorizonOpen(true)}
                onEditBalance={() => setBalanceOpen(true)}
              />
          )}
          <div className={`mt-5 grid gap-5 ${selectedDate ? 'lg:grid-cols-[minmax(0,1fr)_360px]' : ''}`}>
            <CalendarView ranges={ranges} days={calendar.data?.days ?? emptyDays} onRange={onRange} currentDate={currentDate} />
            <DayDetail day={selectedDay} explanation={explanation} anchor={currentBalance?.anchor?.anchored_at} />
          </div>
        </div>
        <div id="goals" tabIndex={-1} className="budget-anchor" aria-label="Цели" role="group">
          <PlayPanel />
          <GoalsPanel financialDate={currentDate} />
        </div>
        <div id="planning" tabIndex={-1} className="budget-anchor" aria-label="Прогноз" role="group">
          <ForecastHistory forecast={currentBalance && !forecast.isFetching ? currentForecast : undefined} />
          <PlanningPanel planning={planning} />
        </div>
        <div id="analytics" tabIndex={-1} className="budget-anchor" aria-label="Отчёты" role="group">
          {navigation.analyticsOpen ? <><AnalyticsPanel standalone /><StatementImport /></> :
            <Button className="mt-4 w-full" variant="secondary" onClick={() => navigation.open('analytics')}>Открыть аналитику</Button>}
        </div>
      </main>
      <OnboardingModal open={onboardingOpen} onClose={() => setOnboardingOpen(false)} />
      <EventModal />
      <BalanceModal anchor={currentBalance?.anchor} />
      <HorizonModal />
      <SettingsModal />
    </>
  )
}
