import { z } from 'zod'
import type { Category } from '../../api/schemas'
import { kopecksToInput, parseRubles } from '../../lib/money'

export type PurchaseFields = {
  amount: string
  categoryId: string
  necessity: 'REQUIRED' | 'OPTIONAL'
  comment: string
}
export type Draft = PurchaseFields & { kind: 'EXPENSE' | 'INCOME'; amountRange: boolean; dateRange: boolean }
export type Categories = readonly Pick<Category, 'id' | 'name' | 'kind'>[]

export const templateSchema = z.strictObject({
  id: z.uuid(),
  revision: z.uuid(),
  name: z.string().trim().min(1).max(80),
  amount: z.int().positive(),
  categoryId: z.union([z.uuid(), z.literal('')]),
  necessity: z.enum(['REQUIRED', 'OPTIONAL']),
  comment: z.string().max(240),
})
export type Template = z.infer<typeof templateSchema>

export function availableCategory(id: string, categories: Categories) {
  return !id || categories.some(category => category.id === id && category.kind === 'EXPENSE')
}

export function emptyPurchase(draft: Draft) {
  return draft.kind === 'EXPENSE' && !draft.amountRange && !draft.dateRange &&
    !draft.amount && !draft.categoryId && !draft.comment && draft.necessity === 'REQUIRED'
}

export function purchaseFields(template: Template): PurchaseFields {
  const { amount, categoryId, necessity, comment } = template
  return { amount: kopecksToInput(amount), categoryId, necessity, comment }
}

export function templateValues(draft: Draft, categories: Categories) {
  const { categoryId, necessity, comment } = draft
  const amount = parseRubles(draft.amount)
  if (draft.kind !== 'EXPENSE' || draft.amountRange || draft.dateRange ||
    !(amount > 0) || comment.length > 240 || !availableCategory(categoryId, categories)) return null
  return { amount, categoryId, necessity, comment }
}
