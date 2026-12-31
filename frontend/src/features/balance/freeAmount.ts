import type { SavingsState } from '../../api/savings'
import { parseRubles } from '../../lib/money'

export function freeAmount(input: string, state?: SavingsState) {
  const amount = parseRubles(input)
  if (!input.trim() || !Number.isSafeInteger(amount) || amount < 0) return { error: 'Укажите сумму от нуля с точностью до копейки' }
  if (!state) return {}
  const total = amount + state.in_goals.amount
  if (!Number.isSafeInteger(total)) return { error: 'Всего денег после сверки выходит за допустимый диапазон' }
  return { amount, total }
}
