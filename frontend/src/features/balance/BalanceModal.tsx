import { useState } from 'react'
import { useSavings } from '../../api/savings'
import type { Money } from '../../api/schemas'
import { Button, Field, Input, Modal } from '../../components/ui'
import { formatDate, moscowDate } from '../../lib/dates'
import { formatMoney, kopecksToInput } from '../../lib/money'
import { useUIStore } from '../../stores/uiStore'
import { CommandFeedback } from '../savings/CommandFeedback'
import { useDraftGuard, useSavingsCommand } from '../savings/useSavingsCommand'
import { FreeBalance } from './FreeBalance'
import { freeAmount } from './freeAmount'

type Props = { anchor?: { amount: Money; anchored_at: string } }

export function BalanceModal({ anchor }: Props) {
  const open = useUIStore(state => state.balanceOpen)
  const savings = useSavings()
  return open ? <Reconcile anchor={anchor} savings={savings} /> : null
}

function Reconcile({ anchor, savings }: Props & { savings: ReturnType<typeof useSavings> }) {
  const { data, error, refetch } = savings
  const command = useSavingsCommand()
  const [draft, setDraft] = useState<{ value: string; version?: string }>()
  const input = draft?.value ?? (data?.free ? kopecksToInput(data.free.amount) : '')
  const parsed = freeAmount(input, data)
  const stale = !!draft?.version && draft.version !== data?.version
  useDraftGuard(!!draft || command.locked)
  const close = () => useUIStore.getState().setBalanceOpen(false)
  const cancel = () => {
    if (command.repeat) {
      if (!window.confirm('Результат неизвестен. Закрыть без повтора и сверить остатки?')) return
      void command.refresh()
    }
    close()
  }

  return (
    <Modal open onClose={command.pending ? undefined : cancel} title="Текущий баланс">
      <form autoComplete="off" className="space-y-4 wrap-anywhere" onSubmit={event => {
        event.preventDefault()
        if (!data || stale || error || parsed.amount === undefined) return
        void command.send(data.version, { action: 'reconcile', amount: parsed.amount }, close)
      }}>
        <p className="text-sm text-stone-600">Укажите только свободные деньги. Если на счёте лежат и накопления, вычтите их из суммы на счёте.</p>
        {data?.free && !error && <div className="rounded-2xl bg-stone-100 p-4 text-sm">
          <p>Сейчас в расчёте: <strong>{formatMoney(data.free)}</strong></p>
          {anchor && <p className="mt-1 text-stone-600">Последняя точка: {formatMoney(anchor.amount)} · {formatDate(moscowDate(new Date(anchor.anchored_at)))}</p>}
        </div>}
        <Field label="Новый баланс, ₽ · Свободные деньги без целей" error={draft && parsed.error}>
          <Input inputMode="decimal" value={input} disabled={command.locked} autoFocus onChange={event => {
            setDraft({ value: event.target.value, version: draft?.version ?? data?.version })
            command.clear()
          }} />
        </Field>
        <FreeBalance state={data} input={input} failed={!!error} reload={() => void refetch()} />
        {stale && !command.locked && <p role="alert">Данные изменились. Сверьте суммы перед сохранением.
          <Button type="button" variant="secondary" onClick={() => setDraft({ value: input, version: data?.version })}>Суммы проверены</Button>
        </p>}
        <CommandFeedback command={command} />
        <div className="flex flex-wrap justify-end gap-2">
          <Button type="button" variant="ghost" disabled={command.pending} onClick={cancel}>Отмена</Button>
          <Button type="submit" disabled={!!error || stale || command.locked || parsed.amount === undefined}>Сохранить</Button>
        </div>
      </form>
    </Modal>
  )
}
