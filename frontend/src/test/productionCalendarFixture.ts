import type { ProductionCalendar, ProductionDay } from '../api/productionCalendar'
import { calendarDaysInMonth } from '../lib/salary'

// Synthetic API fixtures for frontend tests only; these are not published or
// evidence that a real calendar has passed normative review.
export function productionCalendarFixture(year: number): ProductionCalendar {
  const days: ProductionDay[] = []
  const prefix = String(year).padStart(4, '0')
  for (let month = 1; month <= 12; month++) {
    const period = `${prefix}-${String(month).padStart(2, '0')}`
    for (let number = 1; number <= calendarDaysInMonth(period); number++) {
      const date = `${period}-${String(number).padStart(2, '0')}`
      const weekday = new Date(`${date}T12:00:00Z`).getUTCDay()
      let type: ProductionDay['type'] = weekday === 0 || weekday === 6 ? 'DAY_OFF' : 'WORKING'
      if (year === 2026 && month === 1 && number <= 11) type = number <= 8 ? 'HOLIDAY' : 'DAY_OFF'
      if ((year === 2024 || year === 2026) && month === 2 && number === 23) type = 'HOLIDAY'
      if (year === 2025 && month === 11 && number === 1) type = 'SHORTENED'
      if (year === 2025 && month === 11 && number === 3) type = 'DAY_OFF'
      if (year === 2026 && month === 4 && number === 30) type = 'SHORTENED'
      if (year === 2024 && month === 4 && number === 27) type = 'WORKING'
      days.push({ date, type, holiday_title: type === 'HOLIDAY' ? 'Тестовый праздник' : null, transferred_from: null })
    }
  }
  return {
    country: 'RU', schedule: 'FIVE_DAY', year, status: 'VERIFIED', revision: `sha256:${'a'.repeat(64)}`,
    source: { name: 'XMLCalendar', url: 'https://example.com/frontend-test-calendar', retrieved_at: '2026-12-06T00:00:00Z', source_date: null, sha256: 'b'.repeat(64) },
    days,
    months: Array.from({ length: 12 }, (_, index) => {
      const monthDays = days.filter((day) => Number(day.date.slice(5, 7)) === index + 1)
      return { month: index + 1, working_days: monthDays.filter((day) => day.type === 'WORKING' || day.type === 'SHORTENED').length, shortened_days: monthDays.filter((day) => day.type === 'SHORTENED').length }
    }),
  }
}
