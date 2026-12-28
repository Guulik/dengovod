import type { SavingsState } from '../../api/savings'
import { Button, ErrorNotice } from '../../components/ui'
import { parseRubles } from '../../lib/money'
import { SignedAmount } from '../events/Funding'

export function freeAmount(input: string, state?: SavingsState) {
  const amount = parseRubles(input)
  if (!input.trim() || !Number.isSafeInteger(amount) || amount < 0) return { error: 'Укажите сумму от нуля с точностью до копейки' }
  if (!state) return {}
  const total = amount + state.in_goals.amount
  if (!Number.isSafeInteger(total)) return { error: 'Всего денег после сверки выходит за допустимый диапазон' }
  return { amount, total }
}

export function FreeBalance({ state, input, failed, reload }: {
  state?: SavingsState; input: string; failed: boolean; reload: () => void
}) {
  const { total } = freeAmount(input, state)
  if (failed) return <ErrorNotice>Не удалось получить остатки. <Button type="button" variant="secondary" onClick={reload}>Повторить чтение</Button></ErrorNotice>
  if (!state) return <p role="status">Получаем баланс…</p>
  return <div className="space-y-1 rounded-2xl bg-teal-50 p-3 text-sm text-teal-950 wrap-anywhere" aria-live="polite">
    <p>В целях <strong><SignedAmount value={state.in_goals} /></strong> · не изменится</p>
    <p>Всего денег после сверки <strong><SignedAmount value={total === undefined ? null : { amount: total, currency: 'RUB' }} /></strong></p>
  </div>
}
