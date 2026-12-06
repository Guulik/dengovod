import { useEffect, useRef, useState } from 'react'
import { errorMessage } from '../../api/client'
import { useBalance, useSetAnchor } from '../../api/hooks'
import { Button, ErrorNotice, Field, Input, Modal } from '../../components/ui'
import { formatDate, moscowDate } from '../../lib/dates'
import { currentSession, isCurrentSession } from '../../api/session'
import { formatMoney, kopecksToInput, parseRubles } from '../../lib/money'
import { useUIStore } from '../../stores/uiStore'

export function BalanceModal() {
  const open = useUIStore((state) => state.balanceOpen)
  const setBalanceOpen = useUIStore((state) => state.setBalanceOpen)
  const { data: balance } = useBalance()
  const setAnchor = useSetAnchor()
  const [amount, setAmount] = useState('')
  const draftInitialized = useRef(false)

  useEffect(() => {
    if (!open) {
      draftInitialized.current = false
      setAmount('')
      return
    }
    if (!balance || draftInitialized.current) return
    draftInitialized.current = true
    setAmount(kopecksToInput(balance.computed_balance.amount))
  }, [balance, open])

  const parsed = parseRubles(amount)
  const invalid = !Number.isInteger(parsed) || parsed < 0

  const save = async () => {
    if (invalid) return
    const session = currentSession()
    await setAnchor.mutateAsync(parsed)
    if (isCurrentSession(session)) setBalanceOpen(false)
  }

  const anchorDate = balance ? moscowDate(new Date(balance.anchor.anchored_at)) : null

  return (
    <Modal open={open} onClose={() => setBalanceOpen(false)} title="Текущий баланс">
      <div className="space-y-4">
        <p className="text-sm text-stone-600">
          Текущий баланс — расчётный остаток с учётом подтверждённых операций и стоимости завершённых дней. Сверьте его с деньгами на счетах и укажите реальную сумму сейчас: дальнейший расчёт начнётся от этой точки.
        </p>
        {balance && (
          <div className="rounded-2xl bg-stone-100 p-4 text-sm">
            <p>
              Сейчас в расчёте: <strong>{formatMoney(balance.computed_balance)}</strong>
            </p>
            {anchorDate && (
              <p className="mt-1 text-stone-500">
                Последняя точка: {formatMoney(balance.anchor.amount)} · {formatDate(anchorDate)}
              </p>
            )}
          </div>
        )}
        <Field label="Новый баланс, ₽" hint="Сумма на счетах прямо сейчас">
          <Input inputMode="decimal" value={amount} onChange={(event) => {
            // A user can start typing before the first balance response arrives.
            draftInitialized.current = true
            setAmount(event.target.value)
          }} autoFocus />
        </Field>
        {setAnchor.error && <ErrorNotice>{errorMessage(setAnchor.error)}</ErrorNotice>}
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={() => setBalanceOpen(false)}>
            Отмена
          </Button>
          <Button onClick={() => void save().catch(() => undefined)} disabled={setAnchor.isPending || invalid}>
            {setAnchor.isPending ? 'Сохраняем…' : 'Сохранить'}
          </Button>
        </div>
      </div>
    </Modal>
  )
}
