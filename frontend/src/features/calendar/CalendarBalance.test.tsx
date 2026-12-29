import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { useAuthStore } from '../../stores/authStore'
import { occurrenceFixture, userA } from '../../test/fixtures'
import { Dashboard } from './Dashboard'

it('shows the full ruble amounts before, during and after a planned purchase in the calendar', async () => {
  vi.useFakeTimers({ toFake: ['Date'] }).setSystemTime(new Date('2026-07-27T10:00:00Z'))
  useAuthStore.getState().setAuth('A', userA)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const zero = { amount: 0, currency: 'RUB' }
  const purchase = {
    ...occurrenceFixture, kind: 'EXPENSE', comment: 'Warcraft', amount: { amount: 180000, currency: 'RUB' },
    scheduled_date: '2026-07-28', date_to: '2026-07-30',
  }
  const days = [1000000, 820000, 850000, 819999, 12345000].map((amount, index) => ({
    date: `2026-07-${27 + index}`, day_cost: zero, events: index === 1 ? [purchase] : [],
    expected_balance: { amount, currency: 'RUB' },
    money_for_life: zero, income_total: zero, optional_total: zero, required_total: zero,
  }))
  vi.stubGlobal('fetch', async (url: string) => url.includes('/calendar?')
    ? Response.json({ version: '1', days, summary: null })
    : Response.json({ error: { code: 'ANCHOR_REQUIRED', message: 'Нет данных' } }, { status: 409 }))
  try {
    render(<QueryClientProvider client={client}><Dashboard /></QueryClientProvider>)
    const cell = (day: number) => screen.getByRole('button', { name: `Открыть ${day} июля 2026` })
    await screen.findByTitle('10 000 ₽')
    expect(cell(27)).toHaveTextContent('10 000')
    expect(cell(28)).toHaveTextContent('8 200')
    expect(cell(29)).toHaveTextContent('8 500')
    expect(cell(30)).toHaveTextContent('8 199,99')
    expect(cell(30)).toHaveAccessibleDescription(/^Продолжается период расхода\. Баланс на конец дня 8\s199,99\s₽$/)
    expect(cell(31)).toHaveTextContent('123,45 тыс.')
    expect(cell(31)).toHaveAccessibleDescription(/^Баланс на конец дня 123\s450\s₽$/)
  } finally {
    client.clear()
    useAuthStore.getState().logout()
    vi.unstubAllGlobals()
    vi.useRealTimers()
  }
})
