import type { Category, Occurrence } from '../api/schemas'
import { isSalaryCategory } from './salary'

export function eventTitle(occurrence: Pick<Occurrence, 'kind' | 'category_id' | 'comment'>, categories: readonly Category[] = []): string {
  if (occurrence.comment.trim()) return occurrence.comment
  const category = categories.find((item) => item.id === occurrence.category_id)
  return occurrence.kind === 'INCOME' && isSalaryCategory(category) ? 'Зарплата' : 'Без комментария'
}
