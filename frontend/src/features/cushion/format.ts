import { formatMoney, parseRubles } from '../../lib/money'

export function parseAmount(text: string, minimum: number) {
  const value = text.trim()
  if (!value) return { error: 'Введите сумму' }
  if (!/^(?:\d+|\d{1,3}(?:[ \u00a0\u202f]\d{3})+)(?:[.,]\d{1,2})?$/.test(value)) {
    return { error: 'Введите сумму в рублях с точностью до копейки' }
  }
  const normalized = value.replace(/\s/g, '').replace(/^0+(?=\d)/, '')
  const amount = normalized.length > 17 ? NaN : parseRubles(normalized)
  if (!Number.isSafeInteger(amount)) return { error: 'Максимум ' + formatMoney({ amount: Number.MAX_SAFE_INTEGER, currency: 'RUB' }) }
  if (amount < minimum) return { error: 'Сумма должна быть больше нуля' }
  return { amount }
}

export const integer = new Intl.NumberFormat('ru-RU')

export function daysText(value: bigint, full = false) {
  const plural = new Intl.PluralRules('ru-RU').select(Number(value % 100n))
  if (!full) return plural === 'one' ? 'день' : plural === 'few' ? 'дня' : 'дней'
  return plural === 'one' ? 'полный день' : plural === 'few' ? 'полных дня' : 'полных дней'
}

export function rubles(kopecks: bigint) {
  const fraction = kopecks % 100n
  return integer.format(kopecks / 100n) + (fraction ? ',' + String(fraction).padStart(2, '0') : '') + '\u00a0₽'
}
