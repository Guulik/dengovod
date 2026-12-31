import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import type { PaymentStatus } from '../calendar/OccurrenceCard'
import type { Occurrence } from '../../api/schemas'
import type { SavingsState } from '../../api/savings'
import { Button, ErrorNotice, Modal } from '../../components/ui'
import { useUIStore } from '../../stores/uiStore'
import { SignedAmount } from '../events/Funding'
import { SalaryTemplate } from './SalaryTemplate'
import { AllocationForm } from './AllocationForm'
import { CommandFeedback } from './CommandFeedback'
import { GoalNameForm } from './GoalNameForm'
import { goalLabel } from './goalNames'
import { GoalPlans } from './GoalPlans'
import { TransferForm } from './TransferForm'
import { selectDay, useDraftGuard, useSavingsCommand, type Receipt } from './useSavingsCommand'

const titles = {
  create: 'Создать цель', rename: 'Переименовать цель', allocate: 'Распределить деньги',
  return: 'Вернуть в свободные', move: 'Переместить в другую цель', spend: 'Потратить из цели',
  archive: 'Архивировать цель', restore: 'Восстановить цель', forecast: 'Обязательные расходы',
}

export type GoalAction = { action: keyof typeof titles; id?: string }

type Props = {
  state: SavingsState
  selection: GoalAction
  readFailed: boolean
  close: (receipt?: Receipt) => void
  onUncertain: () => void
}

export function GoalDialog({ state, selection: { id, action }, readFailed, close, onUncertain }: Props) {
  const command = useSavingsCommand()
  const [dirty, setDirty] = useState(false)
  const [discard, setDiscard] = useState(false)
  const editor = useRef<HTMLDivElement>(null)
  const returnFocus = useRef<HTMLElement | null>(null)
  useLayoutEffect(() => {
    if (discard || !returnFocus.current) return
    const previous = returnFocus.current
    returnFocus.current = null
    if (previous.isConnected && !previous.matches(':disabled')) previous.focus()
    if (!editor.current?.contains(document.activeElement)) {
      editor.current?.querySelector<HTMLElement>('input:enabled, select:enabled, button:enabled')?.focus()
    }
  }, [discard])
  const [version, setVersion] = useState(state.version)
  const eventOpen = useUIStore(store => store.eventOpen)
  const [pinned, setPinned] = useState<{ item: Occurrence; status: PaymentStatus }>()
  const keepDraft = useCallback((item: Occurrence, status: PaymentStatus) => {
    setPinned({ item, status })
    return () => setPinned(undefined)
  }, [])
  const current = state.goals.find(item => item.id === id)
  const [initial] = useState(current)
  const unavailable = !!id && (!current || !!current.archived_at !== (action === 'restore'))
  const goal = unavailable ? initial : current
  const plans = state.plans.filter(plan => plan.goal_id === id)
  const name = goal && goalLabel(goal, state.goals)
  const stale = version !== state.version && !['allocate', 'archive', 'forecast', 'spend'].includes(action)
  const protectedDraft = dirty || command.locked || !!pinned
  useDraftGuard(protectedDraft)

  const sending = command.pending || pinned?.status === 'pending'
  function finish(unknown = false) {
    if (unknown) {
      onUncertain()
      void command.refresh()
    }
    close()
  }

  function dismiss() {
    if (sending) return
    if (protectedDraft && !discard) {
      const focus = document.activeElement
      returnFocus.current = focus instanceof HTMLElement && editor.current?.contains(focus) ? focus : editor.current
      return setDiscard(true)
    }
    finish(!!command.repeat || pinned?.status === 'unknown')
  }

  function content() {
    if (action === 'allocate') return <AllocationForm snapshot={{
      version: state.version, free: state.free?.amount ?? null,
      goals: state.goals.map(item => ({
        id: item.id, name: goalLabel(item, state.goals), balance: item.balance.amount, archived: !!item.archived_at,
      })),
    }}
      onConfirm={lines => command.send(state.version, { action, lines }, close)}
      renderTemplate={fill => <SalaryTemplate apply={lines => { setDirty(true); fill(lines) }} />}
      renderCreate={finish => <GoalNameForm state={state} command={command} inline
        cancel={() => { command.clear(); finish() }} done={(_, created) => { setDirty(true); finish(created) }} />} />
    if (action === 'create') return <GoalNameForm state={state} command={command} done={close} cancel={dismiss} />
    if (!goal) return null
    if (action === 'rename') return <GoalNameForm state={state} command={command} goal={goal} done={close} cancel={dismiss} />
    if (action === 'return' || action === 'move') return <TransferForm goal={goal} state={state}
      move={action === 'move'} command={command} done={close} />
    const list = <GoalPlans state={state} pinned={pinned?.item} keepDraft={keepDraft}
      plans={action === 'forecast' ? plans.filter(p => p.necessity === 'REQUIRED' && p.scheduled_date <= state.horizon_date) : plans}
      refresh={command.refresh} confirm={action === 'spend'} finish={finish} />
    if (action === 'spend') return <>
      <p>Покупка уже есть в календаре? Откройте план и подтвердите исполнение. Для новой покупки создайте факт.</p>
      <Button disabled={!!pinned} onClick={() => {
        close()
        useUIStore.getState().openEvent(null, goal.id)
      }}>Новая покупка</Button>
      <Button disabled={!!pinned} variant="secondary" onClick={() => {
        if (selectDay(state.financial_date)) close()
      }}>Открыть календарь</Button>
      {list}
    </>
    if (action === 'forecast') return <>
      <p>Учтены неоплаченные обязательные расходы, включая просроченные.</p>
      {list}
    </>
    if (action === 'archive') return <>
      {goal.balance.amount !== 0 && <p>Для архива нужен нулевой остаток. Сначала переместите деньги или пополните цель до нуля.</p>}
      {!!plans.length && <p>У цели «{name}» остались запланированные расходы. Измените источник оплаты или отмените эти планы.</p>}
      {list}
      {!pinned && goal.balance.amount === 0 && !plans.length && <>
        <p>Остаток 0 ₽, открытых расходов нет. История сохранится, цель можно будет восстановить.</p>
        <Button onClick={() => void command.send(state.version, { action, goal_id: goal.id }, close)}>Архивировать</Button>
      </>}
    </>
    return <>
      <p>Цель «{name}» снова станет активной. История сохранится, отменённые платежи останутся отменёнными.</p>
      <Button onClick={() => void command.send(state.version, { action, goal_id: goal.id }, close)}>Восстановить цель</Button>
    </>
  }

  return (
    <Modal open={!eventOpen} title={titles[action]} onClose={sending ? undefined : discard ? () => setDiscard(false) : dismiss}>
      {discard && <div className="grid gap-3">
        <p>Закрыть без сохранения черновика? Уже отправленные действия не отменятся.</p>
        <Button autoFocus onClick={() => setDiscard(false)}>Продолжить ввод</Button>
        <Button variant="secondary" onClick={dismiss}>Закрыть без сохранения</Button>
      </div>}
      <div ref={editor} hidden={discard} inert={discard} className="space-y-3 wrap-anywhere">
        <CommandFeedback command={command} />
        {readFailed && <ErrorNotice>Не удалось обновить остатки. <Button variant="secondary" onClick={command.refresh}>Повторить чтение</Button></ErrorNotice>}
        {unavailable && <ErrorNotice>Цель недоступна. Проверьте список целей.</ErrorNotice>}
        {stale && !unavailable && !command.locked && <div role="alert">
          <p>Данные изменились. Проверьте актуальные суммы.</p>
          <Button variant="secondary" onClick={() => { setVersion(state.version); command.clear() }}>Продолжить с новыми данными</Button>
        </div>}
        <fieldset disabled={discard || command.locked || stale || ((readFailed || unavailable) && !pinned)} className="grid min-w-0 grid-cols-1 gap-3"
          onChange={() => { if (!pinned) setDirty(true); command.clear() }}>
          {goal && <p className="font-bold text-teal-800">{name} · <SignedAmount value={goal.balance} /></p>}
          {content()}
        </fieldset>
      </div>
    </Modal>
  )
}
