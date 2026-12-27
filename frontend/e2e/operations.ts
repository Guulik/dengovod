import { expect, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { moscowToday } from './helpers'

type Headers = Record<string, string>
type Operation = {
  operation_id: string
  version: string
  scheduled_date: string
  plan_available: boolean
  status: 'PLANNED' | 'CONFIRMED' | 'CANCELLED'
  amount: { amount: number; currency: 'RUB' }
  category_id: string | null
  comment: string
}

export async function operationsOn(request: APIRequestContext, headers: Headers, date = moscowToday(), view: 'default' | 'operations' = 'default'): Promise<Operation[]> {
  const params = new URLSearchParams({ from: date, to: date })
  if (view === 'operations') params.set('view', view)
  const response = await request.get(`/api/v1/calendar?${params}`, { headers })
  expect(response.status()).toBe(200)
  const { version, days, summary } = await response.json()
  expect(version).toMatch(/^\d+$/)
  expect(days).toHaveLength(1)
  expect(days[0].date).toBe(date)
  if (view === 'operations') {
    expect(summary).toBeNull()
    expect(Object.keys(days[0]).sort()).toEqual(['date', 'day_cost', 'events'])
  }
  for (const item of days[0].events) {
    expect(item.version).toBe(version)
    expect(typeof item.plan_available).toBe('boolean')
  }
  return days[0].events
}

export async function seedOperation(request: APIRequestContext, headers: Headers, input: {
  kind: 'INCOME' | 'EXPENSE'; amount: number; comment: string; date?: string; effectiveAt?: string; categoryId?: string; budget?: boolean
}) {
  const date = input.date ?? moscowToday()
  const response = await request.post('/api/v1/operations/create', { headers, data: {
    command_id: randomUUID(),
    plan: { date, kind: input.kind, necessity: 'REQUIRED', amount: { amount: input.amount, currency: 'RUB' }, category_id: input.categoryId ?? null, comment: input.comment },
    ...(input.effectiveAt ? { fact: { effective_at: input.effectiveAt, counts_toward_day_budget: input.budget ?? false } } : {}),
  } })
  expect(response.status()).toBe(200)
  const receipt = await response.json()
  expect(receipt.operation_id).toMatch(new RegExp(`^[a-f0-9-]{36}:${date}$`))
  return receipt.operation_id as string
}

// A write now returns a receipt. Verify persisted values from the actual calendar.
export async function savePlan(page: Page, modal: Locator, headers: Headers) {
  const saved = page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/operations/create' && response.request().method() === 'POST')
  await modal.getByRole('button', { name: 'Сохранить', exact: true }).click()
  const response = await saved
  expect(response.status()).toBe(200)
  const receipt = await response.json()
  const { plan } = response.request().postDataJSON()
  await expect(modal).toBeHidden()
  const matches = (await operationsOn(page.request, headers, plan.date)).filter(item => item.operation_id === receipt.operation_id)
  expect(matches).toHaveLength(1)
  expect(matches[0]).toMatchObject({ status: 'PLANNED', scheduled_date: plan.date, version: receipt.version })
  return matches[0]
}
