import { format, parseISO } from 'date-fns'
import { ru } from 'date-fns/locale'

export const toApiDate = (date: Date) => format(date, 'yyyy-MM-dd')

// Financial instants use the server's fixed UTC+03, including before 2014.
export function moscowDateTime(date = new Date()): string {
  return new Date(date.getTime() + 3 * 60 * 60 * 1000).toISOString().slice(0, 19)
}

export const moscowDate = (date: Date) => moscowDateTime(date).slice(0, 10)
export const today = () => moscowDate(new Date())
export const formatDate = (value: string) => format(parseISO(value), 'd MMMM yyyy', { locale: ru })
