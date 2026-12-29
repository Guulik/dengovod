import { z } from 'zod'
import { ApiError, apiRequest } from '../../api/client'
import { operationReceiptSchema } from '../../api/schemas'
import { assertCurrentSession, type Session } from '../../api/session'
import { moscowDate } from '../../lib/dates'
import { replaceDataset } from '../../pwa/budgetIdentity'
import { useAuthStore } from '../../stores/authStore'

const command = z.strictObject({
  command_id: z.uuid({ version: 'v5' }), expected_dataset_id: z.uuid(), funding_aware: z.literal(true),
  plan: z.strictObject({
    date: z.iso.date(), kind: z.enum(['EXPENSE', 'INCOME']), necessity: z.literal('REQUIRED'),
    amount: z.strictObject({ amount: z.int().positive(), currency: z.literal('RUB') }),
    category_id: z.null(), goal_id: z.null(), comment: z.string().min(1),
  }),
  fact: z.strictObject({
    effective_at: z.iso.datetime({ offset: true }), goal_id: z.null(), counts_toward_day_budget: z.literal(false),
  }),
})
const preview = z.strictObject({
  dataset_id: z.uuid(), anchor_date: z.iso.date(),
  rows: z.array(z.strictObject({
    line: z.int().min(2), command: command.nullable(), possible_duplicate: z.boolean(), error: z.string().min(1).nullable(),
  })).min(1).max(1000),
}).refine(p => p.rows.every(({ command: c, line, error }, i) =>
  (!i || line > p.rows[i - 1].line) && (c === null ? error !== null :
    error === null && c.expected_dataset_id === p.dataset_id && c.plan.date < p.anchor_date &&
    moscowDate(new Date(c.fact.effective_at)) === c.plan.date)))
export type Preview = z.infer<typeof preview>
export type Command = z.infer<typeof command>

const maxBytes = 1024 * 1024
const sizeError = 'Выписка превышает 1 МиБ с учётом упаковки в JSON. Разделите её на части.'
class InputError extends Error {}

export async function readStatement(file: File) {
  if (!/\.csv$/i.test(file.name) || !file.size) throw new InputError('Выберите непустой файл CSV.')
  if (file.size > maxBytes) throw new InputError(sizeError)
  let csv: string
  try {
    csv = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
  } catch {
    throw new InputError('Не удалось прочитать файл. Сохраните его в UTF-8.')
  }
  if (!csv.trim()) throw new InputError('В файле нет данных.')
  if (new TextEncoder().encode(JSON.stringify({ csv })).length > maxBytes) throw new InputError(sizeError)
  return { csv }
}

// Keep file contents and commands out of query caches, diagnostic logs and the outbox.
async function send(session: Session, signal: AbortSignal, path: string, body?: unknown) {
  signal.throwIfAborted()
  const raw = await apiRequest(path, z.unknown(), {
    session, body, method: body ? 'POST' : 'GET', mode: 'same-origin', redirect: 'error',
    signal: AbortSignal.any([signal, AbortSignal.timeout(30000)]),
  })
  signal.throwIfAborted()
  assertCurrentSession(session)
  return raw
}

function checkDataset(session: Session, actual: string, expected?: string | null) {
  if (expected && actual !== expected) {
    replaceDataset(session, actual)
    assertCurrentSession(session)
  }
}

export async function verifyIdentity(session: Session, signal: AbortSignal, expected?: string) {
  const raw = await send(session, signal, '/sync/identity')
  const identity = z.object({ user_id: z.uuid(), dataset_id: z.uuid() }).safeParse(raw)
  if (!identity.success) throw new InputError('Не удалось проверить профиль и базу данных.')
  assertCurrentSession(session)
  const { user, dataset, logout } = useAuthStore.getState()
  if (identity.data.user_id !== user?.id) {
    logout()
    assertCurrentSession(session)
  }
  checkDataset(session, identity.data.dataset_id, dataset)
  checkDataset(session, identity.data.dataset_id, expected)
  return identity.data.dataset_id
}

export async function previewFile(session: Session, signal: AbortSignal, file: File) {
  const body = await readStatement(file)
  const dataset = await verifyIdentity(session, signal)
  const result = preview.safeParse(await send(session, signal, '/import/preview', body))
  if (!result.success) throw new InputError('Не удалось проверить ответ сервера. Импорт недоступен.')
  assertCurrentSession(session)
  checkDataset(session, result.data.dataset_id, dataset)
  return result.data
}

export async function confirmRow(session: Session, signal: AbortSignal, row: Command) {
  const receipt = await send(session, signal, '/operations/create', row)
  if (!operationReceiptSchema.safeParse(receipt).success) throw new Error()
}

export function importError(error: unknown, writing: boolean) {
  if (error instanceof InputError) return error.message
  if (error instanceof ApiError) {
    if (error.code === 'ANCHOR_REQUIRED') return 'Сначала сверьте текущий остаток.'
    if (error.status === 400 && !writing) return 'Проверьте заголовки, разделители, кавычки и число записей в CSV.'
    if (error.status === 413) return sizeError
    if (writing && error.status >= 400 && error.status < 500 && ![408, 429].includes(error.status)) {
      return 'Сервер отклонил строку. Проверьте запись в календаре и исходный файл.'
    }
  }
  return writing ? 'Результат не подтверждён. Повтор отправит ту же запись без дублирования.'
    : 'Не удалось получить ответ. Проверьте подключение и повторите попытку.'
}
