import { describe, expect, it } from 'vitest'
import { calculateSalary, calendarDaysInMonth, countWorkedDates, isSalaryCategory, parseSalaryRubles } from './salary'
import type { Category } from '../api/schemas'
import { productionCalendarFixture } from '../test/productionCalendarFixture'

describe('salary calculator: calendar days and exact kopecks', () => {
  it.each([['2026-02', 28], ['2028-02', 29], ['2100-02', 28], ['2000-02', 29], ['2026-04', 30], ['2026-07', 31]])('uses the Gregorian length of %s', (month, days) => {
    expect(calendarDaysInMonth(month)).toBe(days)
    expect(calculateSalary(10_000_000, 20, 20)).toBe(10_000_000)
  })
  it('calculates 100000 rubles × 15 / 30', () => {
    expect(calculateSalary(parseSalaryRubles('100 000'), 10, 15)).toBe(6_666_667)
  })
  it('rounds only the final amount half up, with no float multiplication', () => {
    expect(calculateSalary(1, 10, 20)).toBe(1)
    expect(calculateSalary(1, 9, 20)).toBe(0)
    expect(calculateSalary(10001, 10, 20)).toBe(5001)
    expect(calculateSalary(Number.MAX_SAFE_INTEGER, 20, 20)).toBe(Number.MAX_SAFE_INTEGER)
    expect(calculateSalary(Number.MAX_SAFE_INTEGER, 10, 20)).toBe(4503599627370496)
  })
  it('counts unique valid dates and allows zero worked days', () => {
    expect(countWorkedDates('2025-11', ['2025-11-01', '2025-11-01'], productionCalendarFixture(2025))).toBe(1)
    expect(countWorkedDates('2024-04', ['2024-04-27'], productionCalendarFixture(2024))).toBe(1)
    expect(() => countWorkedDates('2025-11', ['2025-11-03'], productionCalendarFixture(2025))).toThrow()
    expect(calculateSalary(10000, 0, 19)).toBe(0)
    expect(countWorkedDates('2026-02', [], productionCalendarFixture(2026))).toBe(0)
    expect(() => calculateSalary(10000, 0, 0)).toThrow()
  })
  it.each([['2026-02', ['2026-02-29']], ['2028-02', ['2028-03-01']], ['2026-04', ['2026-04-00']], ['2026-04', ['2026-4-01']]])('rejects dates outside %s', (month, dates) => {
    expect(() => countWorkedDates(month, dates, productionCalendarFixture(Number(month.slice(0, 4))))).toThrow()
  })
  it.each([-1, 0.5, 31, Number.POSITIVE_INFINITY, Number.NaN, Number.MAX_SAFE_INTEGER + 1])('rejects invalid worked day count %s', (days) => {
    expect(() => calculateSalary(10000, days, 20)).toThrow()
  })
  it.each(['', '-1', '0', '1.001', '1e3', 'Infinity', 'NaN', '90071992547409.92', '1,2.3', '\t12'])('rejects invalid or unsafe salary %s', (salary) => {
    expect(() => parseSalaryRubles(salary)).toThrow()
  })
  it('parses decimal kopecks exactly up to the safe integer limit', () => {
    expect(parseSalaryRubles('0,01')).toBe(1)
    expect(parseSalaryRubles('90 071 992 547 409,91')).toBe(Number.MAX_SAFE_INTEGER)
    expect(() => calculateSalary(Number.MAX_SAFE_INTEGER + 1, 1, 20)).toThrow()
  })
  it('requires stable salary identity or a strictly scoped legacy default', () => {
    const base: Category = { id: 'salary', name: 'Зарплата', kind: 'INCOME', is_default: true }
    expect(isSalaryCategory(base)).toBe(false)
    expect(isSalaryCategory({ ...base, system_code: null })).toBe(false)
    expect(isSalaryCategory({ ...base, name: 'Другой заголовок', system_code: 'SALARY' })).toBe(true)
    expect(isSalaryCategory({ ...base, is_default: false })).toBe(false)
    expect(isSalaryCategory({ ...base, kind: 'EXPENSE' })).toBe(false)
    expect(isSalaryCategory({ ...base, name: 'зарплата' })).toBe(false)
    expect(isSalaryCategory({ ...base, system_code: 'OTHER' })).toBe(false)
  })
})
