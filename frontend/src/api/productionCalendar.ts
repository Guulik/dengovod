import { z } from 'zod'
import { calendarDaysInMonth } from '../lib/salary'

const yearSchema = z.number().int().min(1).max(9999)
const dateSchema = z.string().regex(/^\d{4}-\d{2}-\d{2}$/).refine((value) => {
  try { return Number(value.slice(8)) >= 1 && Number(value.slice(8)) <= calendarDaysInMonth(value.slice(0, 7)) } catch { return false }
}, 'Некорректная календарная дата')
export const productionCalendarYearsSchema = z.object({ available_years: z.array(yearSchema) }).refine(
  ({ available_years }) => available_years.every((year, index) => index === 0 || year > available_years[index - 1]),
  'Годы должны быть уникальными и отсортированными',
)
export const productionCalendarSchema = z.object({
  country: z.literal('RU'), schedule: z.literal('FIVE_DAY'), year: yearSchema,
  status: z.literal('VERIFIED'), revision: z.string().regex(/^sha256:[a-f0-9]{64}$/i),
  source: z.object({
    name: z.literal('XMLCalendar'), url: z.string().url(), retrieved_at: z.string().datetime({ offset: true }),
    source_date: dateSchema.nullable(), sha256: z.string().regex(/^[a-f0-9]{64}$/i),
  }),
  months: z.array(z.object({ month: z.number().int().min(1).max(12), working_days: z.number().int().min(0).max(31), shortened_days: z.number().int().min(0).max(31) })).length(12),
  days: z.array(z.object({
    date: dateSchema, type: z.enum(['WORKING', 'SHORTENED', 'DAY_OFF', 'HOLIDAY']),
    holiday_title: z.string().nullable(), transferred_from: dateSchema.nullable(),
  })),
}).superRefine((calendar, ctx) => {
  const expected: string[] = []
  for (let month = 1; month <= 12; month++) {
    const prefix = `${String(calendar.year).padStart(4, '0')}-${String(month).padStart(2, '0')}`
    for (let day = 1; day <= calendarDaysInMonth(prefix); day++) expected.push(`${prefix}-${String(day).padStart(2, '0')}`)
  }
  if (calendar.days.length !== expected.length || calendar.days.some((day, index) => day.date !== expected[index])) {
    ctx.addIssue({ code: 'custom', path: ['days'], message: 'Календарь должен содержать все даты года по порядку без повторов' })
  }
  for (let month = 1; month <= 12; month++) {
    const norms = calendar.months.filter((item) => item.month === month)
    const days = calendar.days.filter((day) => Number(day.date.slice(5, 7)) === month)
    if (norms.length !== 1 || norms[0].working_days !== days.filter((day) => day.type === 'WORKING' || day.type === 'SHORTENED').length || norms[0].shortened_days !== days.filter((day) => day.type === 'SHORTENED').length) {
      ctx.addIssue({ code: 'custom', path: ['months'], message: `Норма месяца ${month} не соответствует датам` })
    }
  }
})
export const productionCalendarSchemaForYear = (year: number) => productionCalendarSchema.refine((calendar) => calendar.year === year, 'Получен календарь другого года')
export type ProductionCalendar = z.infer<typeof productionCalendarSchema>
export type ProductionDay = ProductionCalendar['days'][number]
