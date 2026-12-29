import { effectiveTimeToApi } from '../../lib/occurrences'

// FullCalendar resolves years 0001–0099 as 1901–1999 when navigating to
// either a saved plan or its actual Moscow date.
export const firstCalendarDate = '0100-01-01'
export const calendarYearError = 'Проверьте год. Календарь поддерживает даты с 0100 года.'

export function calendarEffectiveTime(value: string, now?: Date) {
  if (value && value.slice(0, 10) < firstCalendarDate) throw new Error(calendarYearError)
  return effectiveTimeToApi(value, now)
}
