import { useQuery } from '@tanstack/react-query'
import { z } from 'zod'
import { ApiError, apiRequest } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { usePwaState } from '../../pwa/state'

const month = z.string().regex(/^(?!0000)\d{4}-(0[1-9]|1[0-2])$/)
const amount = z.int().nonnegative()
const percentage = z.string().regex(/^(?:\d{1,2}\.\d|100\.0)$/)
const reportSchema = z.object({
  month, today: z.iso.date(), through: z.iso.date(), days: z.int().min(1).max(31),
  income_kopecks: amount, expenses_kopecks: amount, daily_kopecks: amount.nullable(),
  surplus_kopecks: z.int(), savings_percent: z.string().regex(/^-?\d{1,18}\.\d$/).nullable(),
  plan: z.object({
    income_kopecks: amount, expenses_kopecks: amount, compared: amount,
    matched: amount, without_plan: amount, accuracy_percent: percentage.nullable(),
  }),
  categories: z.array(z.object({
    name: z.string().min(1), amount_kopecks: z.int().positive(), percent: percentage,
  })),
  largest: z.array(z.object({
    category: z.string(), comment: z.string(), date: z.iso.date(), amount_kopecks: z.int().positive(),
  })).max(5),
  trend: z.array(z.object({
    month, expenses_kopecks: amount, capital_kopecks: z.int().nullable(), in_goals_kopecks: z.int(),
  })).min(1).max(6),
})

export type Report = z.infer<typeof reportSchema>

export function useReport(selection: string | null) {
  const session = useSession()
  const offline = usePwaState(state => state.offline)
  const valid = selection === null || month.safeParse(selection).success
  const query = useQuery({
    queryKey: [...queryKeys.session(session.sessionId), 'analytics', selection, offline],
    queryFn: ({ signal }) => apiRequest('/analytics' + (selection ? '?month=' + selection : ''),
      reportSchema.refine(r => r.month === (selection ?? r.today.slice(0, 7)) &&
        r.through.startsWith(r.month) && r.through <= r.today && r.trend.at(-1)?.month === r.month),
      { signal, session }),
    networkMode: 'always', enabled: !offline && valid && !!session.token, retry: false, staleTime: 0, gcTime: 0,
  })
  return { query, valid, offline }
}

export function reportError(error: unknown) {
  if (error instanceof ApiError) {
    switch (error.code) {
      case 'VALIDATION_ERROR':
        return error.details.some(item => item.field === 'range')
          ? 'За месяц слишком много операций. Выберите другой месяц.'
          : 'Выберите текущий или прошедший месяц.'
      case 'CALCULATION_OVERFLOW': return 'Суммы за этот период выходят за пределы расчёта.'
      case 'OFFLINE': return 'Для отчёта нужно подключение к сети.'
      case 'CALCULATION_TIMEOUT': return 'Сервер не успел подготовить отчёт. Попробуйте ещё раз.'
    }
  }
  return 'Не удалось получить отчёт. Попробуйте ещё раз.'
}
