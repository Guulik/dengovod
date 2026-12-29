import { calendarDaysInMonth } from './salary'
import { today } from './dates'

export { moscowDateTime } from './dates'

export function defaultEffectiveTime(occurrenceDate: string): string {
  return occurrenceDate === today() ? '' : `${occurrenceDate}T12:00`
}

export function effectiveTimeToApi(value: string, now = new Date()): string {
  // Empty means the user's current instant, captured before any create/refetch awaits.
  // Sending it explicitly also keeps that intent when the request crosses Moscow midnight.
  if (!value) return now.toISOString()
  const valid = /^((?!0000)\d{4})-(\d{2})-(\d{2})T([01]\d|2[0-3]):([0-5]\d)(?::([0-5]\d))?$/.exec(value)
  if (!valid || Number(valid[1]) < 1) throw new Error('Укажите корректные дату и время исполнения')
  const [, year, month, day] = valid
  // Gregorian month validation, including early years, without UTC date-only parsing.
  const length = calendarDaysInMonth(`${year}-${month}`)
  if (Number(day) < 1 || Number(day) > length) throw new Error('Укажите корректную дату исполнения')
  const result = new Date(`${value.length === 16 ? `${value}:00` : value}+03:00`)
  if (!Number.isFinite(result.getTime())) throw new Error('Укажите корректные дату и время исполнения')
  if (result > now) throw new Error('Фактическое исполнение не может быть в будущем')
  return result.toISOString()
}
