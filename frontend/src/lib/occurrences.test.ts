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
  it.each([
    ['2013-07-31T20:30:00Z', '2013-07-31T23:30:00'],
    ['2013-07-31T21:00:00Z', '2013-08-01T00:00:00'],
    ['0001-01-01T00:00:00+03:00', '0001-01-01T00:00:00'],
    ['0099-12-31T20:59:59Z', '0099-12-31T23:59:59'],
    ['0999-12-31T21:00:00Z', '1000-01-01T00:00:00'],
    ['9999-12-31T20:59:59Z', '9999-12-31T23:59:59'],
  ])('uses the server UTC+03 offset and four-digit years for %s', (instant, local) => {
    expect(moscowDate(new Date(instant))).toBe(local.slice(0, 10))
    expect(moscowDateTime(new Date(instant))).toBe(local)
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
