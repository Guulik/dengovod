import type { CalendarDay, Occurrence } from '../../api/schemas'

export function openRanges(calendar?: { days: CalendarDay[]; ongoing_ranges?: Occurrence[] }) {
  const ranges = new Map<string, Occurrence>()
  if (calendar) {
    for (const item of calendar.ongoing_ranges ?? []) {
      if (item.status === 'PLANNED' && item.date_to) ranges.set(item.operation_id, item)
    }
    for (const day of calendar.days) {
      for (const item of day.events) {
        if (item.status === 'PLANNED' && item.date_to) ranges.set(item.operation_id, item)
        else ranges.delete(item.operation_id)
      }
    }
  }
  return [...ranges.values()]
}

export function continuesOn(item: Occurrence, date: string) {
  return item.scheduled_date < date && !!item.date_to && date <= item.date_to
}

// Only day details receive the links. Daily totals and the cached events stay untouched.
export function withOngoing(day: CalendarDay | undefined, ranges: Occurrence[]) {
  if (!day || !ranges.length) return day
  const events = new Map(day.events.map(item => [item.operation_id, item]))
  for (const item of ranges) {
    if (continuesOn(item, day.date) && !events.has(item.operation_id)) events.set(item.operation_id, item)
  }
  return { ...day, events: [...events.values()] }
}
