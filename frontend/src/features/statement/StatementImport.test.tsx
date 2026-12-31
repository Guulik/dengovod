import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { queryKeys } from '../../api/hooks'
import { useAuthStore } from '../../stores/authStore'
import { usePwaState } from '../../pwa/state'
import { deferred, receipt, userA, userB } from '../../test/fixtures'
import { StatementImport } from './StatementImport'
import { readStatement } from './statement'

const dataset = 'a903c730-c361-4d91-a2cf-c686eb778d94'
const identity = { user_id: userA.id, dataset_id: dataset }
const csv = 'Дата;Сумма;Описание\n01.07.2026;-12,30;Пример'
const row = {
  line: 2, possible_duplicate: false, error: null,
  command: {
    command_id: 'c280466d-a0f0-5425-93d8-4030fd361869', expected_dataset_id: dataset, funding_aware: true,
    plan: {
      date: '2026-07-01', kind: 'EXPENSE', necessity: 'REQUIRED', amount: { amount: 1230, currency: 'RUB' },
      category_id: null, goal_id: null, comment: 'Пример',
    },
    fact: { effective_at: '2026-07-01T12:00:00+03:00', goal_id: null, counts_toward_day_budget: false },
  },
}
const second = { ...row, line: 3, command: { ...row.command,
  command_id: 'c280466d-a0f0-5425-93d8-4030fd361861', plan: { ...row.command.plan, comment: 'Кино' },
} }
const preview = { dataset_id: dataset, anchor_date: '2026-07-05', rows: [row, second] }
const button = (name: string) => screen.getByRole('button', { name })
function file(bytes = new TextEncoder().encode(csv)) {
  return Object.assign(new File([bytes], 'test.csv'), { arrayBuffer: async () => bytes.buffer })
}
let client: QueryClient
const fetchMock = vi.fn<typeof fetch>()

beforeEach(() => {
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
  client = new QueryClient()
  useAuthStore.getState().setAuth('token-A', userA)
  useAuthStore.setState({ dataset })
})

afterEach(() => {
  act(() => {
    useAuthStore.getState().logout()
    usePwaState.setState({ offline: false })
  })
  client.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function open() {
  render(<QueryClientProvider client={client}><StatementImport /></QueryClientProvider>)
  fireEvent.click(button('Импорт выписки CSV'))
  fireEvent.change(screen.getByLabelText('Файл CSV'), { target: { files: [file()] } })
  fireEvent.click(screen.getByRole('checkbox'))
}

async function selectBoth() {
  fetchMock.mockResolvedValueOnce(Response.json(identity)).mockResolvedValueOnce(Response.json(preview))
  open()
  fireEvent.click(button('Проверить выписку'))
  fireEvent.click(await screen.findByLabelText('Выбрать строку 2'))
  fireEvent.click(screen.getByLabelText('Выбрать строку 3'))
  fireEvent.click(button('Проверить выбор'))
  expect(screen.getByText(/не восстановит/)).toBeVisible()
}

it('rejects invalid UTF-8, empty files and JSON over 1 MiB before any API call', async () => {
  await expect(readStatement(file(Uint8Array.of(0xff)))).rejects.toThrow('UTF-8')
  await expect(readStatement(file(new Uint8Array()))).rejects.toThrow('непустой')
  const limit = 1024 * 1024
  await expect(readStatement(file(new Uint8Array(limit + 1)))).rejects.toThrow('1 МиБ')
  const overhead = JSON.stringify({ csv: '' }).length
  const boundary = new Uint8Array(limit - overhead).fill(65)
  expect((await readStatement(file(boundary))).csv.length).toBe(boundary.length)
  boundary[0] = 34
  await expect(readStatement(file(boundary))).rejects.toThrow('1 МиБ')
  expect(fetchMock).not.toHaveBeenCalled()
})

it('keeps keyboard focus inside the dialog during preview and after the response', async () => {
  open()
  fireEvent.change(screen.getByLabelText('Файл CSV'), { target: { files: [file()] } })
  fireEvent.click(screen.getByRole('checkbox'))
  const request = deferred<Response>()
  fetchMock.mockResolvedValueOnce(Response.json(identity)).mockReturnValueOnce(request.promise)
  button('Проверить выписку').focus()
  fireEvent.click(button('Проверить выписку'))
  expect(screen.getByRole('dialog').contains(document.activeElement)).toBe(true)
  for (const shiftKey of [false, true]) {
    expect(fireEvent.keyDown(document.activeElement!, { key: 'Tab', shiftKey })).toBe(false)
  }
  request.resolve(Response.json(preview))
  expect(await screen.findByLabelText('Выбрать строку 2')).toHaveFocus()
})

it('only sends the selected file with consent to this origin and never caches the preview', async () => {
  open()
  expect(fetchMock).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('Файл CSV'), { target: { files: [file()] } })
  expect(button('Проверить выписку')).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox'))
  fetchMock.mockResolvedValueOnce(Response.json(identity)).mockResolvedValueOnce(Response.json(preview))
  fireEvent.click(button('Проверить выписку'))
  expect(await screen.findByText('Пример')).toBeVisible()
  expect(fetchMock).toHaveBeenLastCalledWith('/api/v1/import/preview', expect.objectContaining({
    method: 'POST', cache: 'no-store', mode: 'same-origin', redirect: 'error', body: JSON.stringify({ csv }),
  }))
  expect(button('Проверить выбор')).toBeDisabled()
  expect(client.getQueryCache().getAll()).toHaveLength(0)
  expect(client.getMutationCache().getAll()).toHaveLength(0)
  expect(localStorage.getItem('dengovod-auth')).not.toContain('Пример')
  act(() => useAuthStore.getState().setAuth('token-B', userB))
  expect(screen.queryByText('Пример')).toBeNull()
  fireEvent.click(button('Импорт выписки CSV'))
  expect(screen.getByLabelText('Файл CSV')).toHaveValue('')
  expect(screen.getByRole('checkbox')).not.toBeChecked()
})

it('does not upload after a profile mismatch', async () => {
  open()
  fetchMock.mockResolvedValueOnce(Response.json({ ...identity, user_id: userB.id }))
  fireEvent.click(button('Проверить выписку'))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(fetchMock).toHaveBeenCalledTimes(1)
})

it('discards an invalid preview without logging statement fields', async () => {
  const logger = vi.spyOn(console, 'error')
  open()
  fetchMock.mockResolvedValueOnce(Response.json(identity)).mockResolvedValueOnce(Response.json({
    ...preview, anchor_date: row.command.plan.date,
  }))
  fireEvent.click(button('Проверить выписку'))
  expect(await screen.findByRole('alert')).toHaveTextContent('Импорт недоступен')
  expect(screen.queryByText('Пример')).toBeNull()
  expect(logger).not.toHaveBeenCalled()
})

it('requires a fresh preview if the dataset changes before confirmation', async () => {
  await selectBoth()
  fetchMock.mockResolvedValueOnce(Response.json({ ...identity, dataset_id: userB.id }))
  fireEvent.click(button('Подтвердить импорт'))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(fetchMock).toHaveBeenCalledTimes(3)
  expect(useAuthStore.getState().dataset).toBe(userB.id)
})

it('blocks offline writes, then stops a batch on profile replacement even if the old response arrives', async () => {
  await selectBoth()
  const lost = deferred<Response>()
  fetchMock.mockResolvedValueOnce(Response.json(identity)).mockReturnValueOnce(lost.promise)
  act(() => usePwaState.setState({ offline: true }))
  expect(button('Подтвердить импорт')).toBeDisabled()
  act(() => usePwaState.setState({ offline: false }))
  expect(fetchMock).toHaveBeenCalledTimes(2)
  fireEvent.click(button('Подтвердить импорт'))
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(4))
  act(() => useAuthStore.getState().setAuth('token-B', userB))
  await act(async () => lost.resolve(Response.json(receipt)))
  expect(fetchMock.mock.calls[3][1]?.signal?.aborted).toBe(true)
  expect(fetchMock).toHaveBeenCalledTimes(4)
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('invalidates private reads after a partial result and retries only with the same command', async () => {
  await selectBoth()
  const invalidate = vi.spyOn(client, 'invalidateQueries')
  fetchMock.mockResolvedValueOnce(Response.json(identity)).mockResolvedValueOnce(Response.json(receipt))
    .mockResolvedValueOnce(Response.json({}, { status: 503 }))
  fireEvent.click(button('Подтвердить импорт'))
  expect(await screen.findByRole('alert')).toHaveTextContent('Строка 3')
  expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.session(useAuthStore.getState().sessionId) })
  fetchMock.mockResolvedValueOnce(Response.json(identity)).mockResolvedValueOnce(Response.json(receipt))
  fireEvent.click(button('Повторить с этой строки'))
  expect(await screen.findByText(/Импорт завершён/)).toBeVisible()
  const sent = fetchMock.mock.calls.filter(([url]) => url === '/api/v1/operations/create').map(([, options]) => options?.body)
  expect(sent).toEqual([row, second, second].map(r => JSON.stringify(r.command)))
  expect(invalidate).toHaveBeenCalledTimes(2)
})
