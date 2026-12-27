import { afterEach, describe, expect, it, vi } from 'vitest'
import { moscowDate, today, toApiDate } from './dates'
import { defaultEffectiveTime, effectiveTimeToApi, moscowDateTime } from './occurrences'

afterEach(() => vi.useRealTimers())
describe('Moscow financial dates', () => {
  it('uses the Moscow date at midnight boundaries regardless of browser timezone', () => {
    vi.useFakeTimers().setSystemTime(new Date('2026-11-14T21:30:45Z'))
    expect(today()).toBe('2026-11-15')
    expect(moscowDate(new Date('2026-11-14T20:59:59Z'))).toBe('2026-11-14')
    expect(moscowDateTime()).toBe('2026-11-15T00:30:45')
    expect(defaultEffectiveTime('2026-11-15')).toBe('')
    expect(defaultEffectiveTime('2026-11-14')).toBe('2026-11-14T12:00')
  })
  it('keeps FullCalendar date-only values as calendar dates', () => {
    expect(toApiDate(new Date(2026, 10, 15))).toBe('2026-11-15')
  })
  it('converts explicit Moscow execution time without using the browser UTC offset', () => {
    const now = new Date('2026-11-15T12:00:00Z')
    expect(effectiveTimeToApi('2026-11-14T12:00', now)).toBe('2026-11-14T09:00:00.000Z')
    expect(effectiveTimeToApi('2026-11-15T15:00:00', now)).toBe(now.toISOString())
    expect(effectiveTimeToApi('', now)).toBe(now.toISOString())
    expect(effectiveTimeToApi('0001-01-01T12:00', now)).toBe('0001-01-01T09:00:00.000Z')
    expect(() => effectiveTimeToApi('2026-11-15T15:00:01', now)).toThrow('будущем')
    expect(() => effectiveTimeToApi('2026-02-29T12:00', now)).toThrow()
    expect(() => effectiveTimeToApi('0000-01-01T12:00', now)).toThrow()
    expect(() => effectiveTimeToApi('2026-11-15T24:00', now)).toThrow()
  })
  it.each(['2026-02-28', '2028-02-29', '2026-03-31', '2026-04-30'])('defaults an existing plan to noon on its current day %s', date => {
    expect(defaultEffectiveTime(date)).toBe(`${date}T12:00`)
    expect(effectiveTimeToApi(defaultEffectiveTime(date), new Date('2030-01-01'))).toBe(`${date}T09:00:00.000Z`)
  })
})
