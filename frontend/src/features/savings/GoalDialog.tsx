import { useState } from 'react'
import type { SavingsState } from '../../api/savings'
import { Button, ErrorNotice, Modal } from '../../components/ui'
import { useUIStore } from '../../stores/uiStore'
import { AllocationForm } from './AllocationForm'
import { CommandFeedback } from './CommandFeedback'
import { GoalNameForm } from './GoalNameForm'
import { goalLabel } from './goalNames'
import { GoalPlans } from './GoalPlans'
import { TransferForm } from './TransferForm'
import { useDraftGuard, useSavingsCommand, type Receipt } from './useSavingsCommand'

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
}

export function GoalDialog({ state, selection: { id, action }, readFailed, close }: Props) {
  const command = useSavingsCommand()
  const [dirty, setDirty] = useState(false)
  const [discard, setDiscard] = useState(false)
  const [version, setVersion] = useState(state.version)
  const eventOpen = useUIStore(store => store.eventOpen)
  const goal = state.goals.find(item => item.id === id)
  const plans = state.plans.filter(plan => plan.goal_id === id)
  const name = goal && goalLabel(goal, state.goals)
  const stale = version !== state.version && !['allocate', 'archive', 'forecast', 'spend'].includes(action)
  const protectedDraft = dirty || command.locked
  useDraftGuard(protectedDraft)

  function dismiss() {
    if (command.pending) return
    if (protectedDraft && !discard) return setDiscard(true)
    if (command.repeat) void command.refresh()
    close()
  }

  function content() {
    if (action === 'allocate') return <AllocationForm snapshot={{
      version: state.version, free: state.free?.amount ?? null,
      goals: state.goals.map(item => ({
        id: item.id, name: goalLabel(item, state.goals), balance: item.balance.amount, archived: !!item.archived_at,
      })),
    }}
      onConfirm={lines => command.send(state.version, { action, lines }, close)}
      renderCreate={finish => <GoalNameForm state={state} command={command} inline
        cancel={() => { command.clear(); finish() }} done={(_, created) => { setDirty(true); finish(created) }} />} />
    if (action === 'create') return <GoalNameForm state={state} command={command} done={close} cancel={dismiss} />
    if (!goal || (!!goal.archived_at !== (action === 'restore'))) return <ErrorNotice>Цель недоступна. Проверьте список целей.</ErrorNotice>
    if (action === 'rename') return <GoalNameForm state={state} command={command} goal={goal} done={close} cancel={dismiss} />
    if (action === 'return' || action === 'move') return <TransferForm goal={goal} state={state}
      move={action === 'move'} command={command} done={close} />
    if (action === 'spend') return <>
      <p>Покупка уже есть в календаре? Откройте план и подтвердите исполнение. Для новой покупки создайте факт.</p>
      <Button onClick={() => {
        close()
        useUIStore.getState().openEvent(null, goal.id)
      }}>Новая покупка</Button>
      <Button variant="secondary" onClick={() => {
        close()
        useUIStore.getState().setSelectedDate(state.financial_date)
      }}>Открыть календарь</Button>
      {!!plans.length && <GoalPlans state={state} plans={plans} refresh={command.refresh} onConfirm={() => close()} />}
    </>
    if (action === 'forecast') return <>
      <p>Учтены неоплаченные обязательные расходы, включая просроченные.</p>
      <GoalPlans state={state} plans={plans.filter(p => p.necessity === 'REQUIRED' && p.scheduled_date <= state.horizon_date)}
        refresh={command.refresh} />
    </>
    if (action === 'archive') return <>
      {goal.balance.amount !== 0 && <p>Для архива нужен нулевой остаток. Сначала переместите деньги или пополните цель до нуля.</p>}
      {!!plans.length && <p>У цели «{name}» остались запланированные расходы. Измените источник оплаты или отмените эти планы.</p>}
      <GoalPlans state={state} plans={plans} refresh={command.refresh} />
      {goal.balance.amount === 0 && !plans.length && <>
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
    <Modal open={!eventOpen} title={titles[action]} onClose={command.pending ? undefined : discard ? () => setDiscard(false) : dismiss}>
      {discard && <div className="grid gap-3">
        <p>Закрыть без сохранения черновика? Уже отправленные действия не отменятся.</p>
        <Button autoFocus onClick={() => setDiscard(false)}>Продолжить ввод</Button>
        <Button variant="secondary" onClick={dismiss}>Закрыть без сохранения</Button>
      </div>}
      <div hidden={discard} className="space-y-3 wrap-anywhere">
        <CommandFeedback command={command} />
        {readFailed && <ErrorNotice>Не удалось обновить остатки. <Button variant="secondary" onClick={command.refresh}>Повторить чтение</Button></ErrorNotice>}
        {stale && !command.locked && <div role="alert">
          <p>Данные изменились. Проверьте актуальные суммы.</p>
          <Button variant="secondary" onClick={() => { setVersion(state.version); command.clear() }}>Продолжить с новыми данными</Button>
        </div>}
        <fieldset disabled={command.locked || stale || readFailed} className="grid min-w-0 grid-cols-1 gap-3"
          onChange={() => { setDirty(true); command.clear() }}>
          {goal && <p className="font-bold text-teal-800">{name}</p>}
          {content()}
        </fieldset>
      </div>
    </Modal>
  )
}
