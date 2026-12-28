import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { deferred, userA, userB } from '../../test/fixtures'
import { useAuthStore } from '../../stores/authStore'
import { Progress } from './Progress'

const goal = { id: userA.id, name: 'Запас', balance: { amount: 25, currency: 'RUB' as const }, forecast: null, archived_at: null }
const row = { goal_id: goal.id, sequence: '1', target_kopecks: '100', remaining_kopecks: '75', percent: 25, reached: false }
const fetchMock = vi.fn<typeof fetch>()
const client = new QueryClient()
const snap = (data = row) => Response.json({ version: 'fin', goals: [data] })
const mount = () => render(<QueryClientProvider client={client}><Progress goal={goal} version="fin" /></QueryClientProvider>)
const click = async (name: string) => fireEvent.click(await screen.findByRole('button', { name }))
const input = () => screen.getByLabelText(/^Сумма цели/)
beforeEach(() => {
  vi.stubGlobal('fetch', fetchMock)
  useAuthStore.getState().setAuth('a', userA)
})
afterEach(() => {
  client.clear()
  fetchMock.mockReset()
  vi.unstubAllGlobals()
  act(() => useAuthStore.getState().logout())
})

it('retries the exact target change without touching the financial journal', async () => {
  fetchMock.mockResolvedValueOnce(snap())
  mount()
  expect(await screen.findByRole('progressbar')).toHaveAttribute('aria-valuenow', '25')
  await click('Изменить сумму цели')
  fireEvent.change(input(), { target: { value: '0,25' } })
  fetchMock.mockRejectedValueOnce(new Error('lost receipt'))
  await click('Сохранить сумму')
  await screen.findByRole('alert')
  const first = fetchMock.mock.calls[1][1]?.body as string
  expect(JSON.parse(first)).toMatchObject({ target_kopecks: 25, goal_id: goal.id, expected_sequence: '1' })
  fetchMock.mockResolvedValueOnce(Response.json({ command_id: JSON.parse(first).command_id, sequence: '2' }))
    .mockResolvedValueOnce(snap({ ...row, sequence: '2', target_kopecks: '25', remaining_kopecks: '0', reached: true, percent: 100 }))
  await click('Повторить команду')
  expect(await screen.findByText('Цель достигнута')).toBeVisible()
  expect(screen.getByText(/Осталось накопить/)).toHaveTextContent('0 ₽')
  expect(fetchMock.mock.calls[2][1]?.body).toBe(first)
  expect(fetchMock.mock.calls.every(([url]) => url === '/api/v1/savings/progress')).toBe(true)
})

it('keeps the signed deficit exact and discards a draft when switching owners', async () => {
  fetchMock.mockResolvedValueOnce(snap({ ...row, target_kopecks: '9007199254740991', remaining_kopecks: '18014398509481982', percent: 0 }))
  mount()
  expect(await screen.findByText(/Осталось накопить/)).toHaveTextContent('180 143 985 094 819,82')
  await click('Изменить сумму цели')
  const response = deferred<Response>()
  fetchMock.mockReturnValueOnce(response.promise)
  await click('Убрать ориентир')
  expect(JSON.parse(fetchMock.mock.calls[1][1]?.body as string).target_kopecks).toBeNull()
  fetchMock.mockResolvedValueOnce(Response.json({ version: 'other', goals: [] }))
  act(() => useAuthStore.getState().setAuth('b', userB))
  await act(async () => response.resolve(snap()))
  await waitFor(() => expect(screen.queryByRole('progressbar')).toBeNull())
  expect(screen.queryByLabelText(/^Сумма цели/)).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})
