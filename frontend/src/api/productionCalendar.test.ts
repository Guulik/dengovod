import { describe, expect, it } from 'vitest'
import { productionCalendarSchema, productionCalendarSchemaForYear, productionCalendarYearsSchema } from './productionCalendar'
import { productionCalendarFixture } from '../test/productionCalendarFixture'

describe('strict production calendar API boundary', () => {
  it.each([2024, 2026])('accepts a full internally consistent test year %s', (year) => {
    const calendar = productionCalendarSchemaForYear(year).parse(productionCalendarFixture(year))
    expect(calendar.days).toHaveLength(year === 2024 ? 366 : 365)
    expect(calendar.months[1].working_days).toBe(year === 2024 ? 20 : 19)
  })
  it.each(['missing', 'duplicate', 'order', 'year', 'norm', 'shortened', 'type', 'status', 'month'])('rejects %s corruption instead of allowing a fallback', (corruption) => {
    const calendar = productionCalendarFixture(2026)
    if (corruption === 'missing') calendar.days.pop()
    if (corruption === 'duplicate') calendar.days[1] = calendar.days[0]
    if (corruption === 'order') [calendar.days[0], calendar.days[1]] = [calendar.days[1], calendar.days[0]]
    if (corruption === 'year') calendar.year = 2025
    if (corruption === 'norm') calendar.months[0].working_days++
    if (corruption === 'shortened') calendar.months[0].shortened_days++
    if (corruption === 'type') (calendar.days[0] as { type: string }).type = 'UNKNOWN'
    if (corruption === 'status') (calendar as { status: string }).status = 'CANDIDATE'
    if (corruption === 'month') calendar.months[1] = calendar.months[0]
    expect(productionCalendarSchemaForYear(2026).safeParse(calendar).success).toBe(false)
  })
  it('rejects a complete response for a different requested year', () => {
    expect(productionCalendarSchemaForYear(2025).safeParse(productionCalendarFixture(2026)).success).toBe(false)
    expect(productionCalendarSchema.safeParse(productionCalendarFixture(2026)).success).toBe(true)
    expect(productionCalendarYearsSchema.safeParse({ available_years: [2024, 2026] }).success).toBe(true)
    expect(productionCalendarYearsSchema.safeParse({ available_years: [2026, 2024] }).success).toBe(false)
  })
})
