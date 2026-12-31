import { useState } from 'react'
import type { SavingsGoal, SavingsState } from '../../api/savings'
import { Button, Field, Input } from '../../components/ui'
import { goalLabel, sameName } from './goalNames'
import type { Receipt, SavingsCommand } from './useSavingsCommand'

type Props = {
  state: SavingsState
  command: SavingsCommand
  goal?: SavingsGoal
  inline?: boolean
  done: (result: Receipt, id?: string) => void
  cancel: () => void
}

export function GoalNameForm({ state, command, goal, inline, done, cancel }: Props) {
  const [value, setValue] = useState(goal?.name ?? '')
  const [touched, setTouched] = useState(false)
  const [version, setVersion] = useState(state.version)
  const stale = inline && version !== state.version
  const [pastedControl, setPastedControl] = useState(false)
  const name = value.trim()
  const error = pastedControl || /\p{Cc}/u.test(name) ? 'Уберите управляющие символы'
    : [...name].length > 80 ? 'Введите не больше 80 символов'
    : (touched || value) && !name ? 'Введите название' : undefined
  const matches = !name || error ? [] : state.goals.filter(item => item.id !== goal?.id && sameName(name, item.name))

  return (
    <form autoComplete="off" className="grid min-w-0 grid-cols-1 gap-3" onSubmit={event => {
      event.preventDefault()
      if (stale || !name || error || matches.length || goal?.name === name) return
      const action = goal ? { action: 'rename' as const, goal_id: goal.id, name } : { action: 'create' as const, name }
      void command.send(state.version, action, receipt => done(receipt, receipt.created_goal_id ?? undefined))
    }}>
      {inline && <p className="text-sm">Если отменить распределение, цель останется с нулевым остатком.</p>}
      <Field label="Название" error={error} hint="От 1 до 80 символов">
        <Input autoFocus value={value} onBlur={() => setTouched(true)} aria-invalid={!!error || !!matches.length} onChange={event => {
          setValue(event.target.value)
          setPastedControl(false)
        }} onPaste={event => {
          if (/\p{Cc}/u.test(event.clipboardData.getData('text').trim())) {
            event.preventDefault()
            setPastedControl(true)
          }
        }} />
      </Field>
      {stale && !command.locked && <div role="alert">
        <p>Список целей или остатки изменились. Проверьте название.</p>
        <Button type="button" variant="secondary" onClick={() => { setVersion(state.version); command.clear() }}>Продолжить с новыми данными</Button>
      </div>}
      {!!matches.length && <div role="alert" className="grid gap-2 text-sm text-amber-900">
        {matches.map(item => item.archived_at ? <div key={item.id} className="grid gap-2">
          <p>«{goalLabel(item, state.goals)}» уже в архиве. Восстановление вернёт эту цель с её историей.</p>
          <Button variant="secondary" type="button" disabled={!!stale} onClick={() => void command.send(state.version,
            { action: 'restore', goal_id: item.id }, receipt => done(receipt, item.id))}>Восстановить цель</Button>
        </div> : <p key={item.id}>Название занято. Выберите другое.</p>)}
      </div>}
      <Button type="submit" disabled={stale || !name || !!error || !!matches.length || goal?.name === name}>
        {goal ? 'Сохранить название' : 'Создать цель'}
      </Button>
      <Button type="button" variant="ghost" onClick={cancel}>Отмена</Button>
    </form>
  )
}
