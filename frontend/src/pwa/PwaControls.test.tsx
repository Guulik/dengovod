import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router-dom'
import { PwaControls } from './PwaControls'
import { initialPwaState, usePwaState } from './state'
import { useUpdateBlockers } from './updateGuard'
import { Modal } from '../components/ui'
import { useUIStore } from '../stores/uiStore'
import { useAuthStore } from '../stores/authStore'
import { LoginPage } from '../features/auth/LoginPage'
import { DayCostEditor } from '../features/calendar/DayCostEditor'

let client: QueryClient
beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  useAuthStore.getState().logout()
  usePwaState.setState({ ...initialPwaState, offline: false })
  useUpdateBlockers.setState({ ids: new Set() })
})
afterEach(() => { client.clear(); vi.restoreAllMocks(); useUIStore.getState().reset() })
const wrap = (children?: React.ReactNode) => <QueryClientProvider client={client}><PwaControls enabled />{children}</QueryClientProvider>
describe('PWA controls without financial draft loss', () => {
  it('shows shell readiness only when ready, explains offline finance, and hides install in standalone', () => {
    render(wrap())
    expect(screen.queryByText(/Оболочка готова/)).not.toBeInTheDocument()
    act(() => usePwaState.setState({ offline: true, shellReady: true, standalone: true }))
    expect(screen.getByText(/Финансовые данные не обновляются/)).toBeVisible()
    expect(screen.getByText(/Оболочка готова/)).toBeVisible()
    expect(screen.queryByRole('button', { name: /установить/i })).not.toBeInTheDocument()
  })
  it('allows deferral and restoring the update notice without applying it', () => {
    usePwaState.setState({ updateAvailable: true })
    render(wrap())
    fireEvent.click(screen.getByRole('button', { name: 'Позже' }))
    expect(screen.queryByRole('button', { name: 'Обновить' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Доступно обновление' }))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeEnabled()
    expect(usePwaState.getState().applying).toBe(false)
  })
  it('protects generic dialogs including onboarding, releases the guard when closed', () => {
    usePwaState.setState({ updateAvailable: true })
    const h = render(wrap(<Modal open title="Первая сверка"><input defaultValue="12345" /></Modal>))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeDisabled()
    fireEvent.change(screen.getByRole('textbox'), { target: { value: '98765' } })
    act(() => usePwaState.setState({ offline: true }))
    expect(screen.getByRole('textbox')).toHaveValue('98765')
    h.rerender(wrap(<Modal open={false} title="Первая сверка">черновик</Modal>))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeEnabled()
  })
  it('protects the real day-cost editor even independently of an open day panel', () => {
    usePwaState.setState({ updateAvailable: true })
    render(wrap(<DayCostEditor date="2026-12-12" currentCost={{ amount: 10000, currency: 'RUB' }} />))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Изменить стоимость дня' }))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText('Стоимость этого дня, ₽'), { target: { value: '200' } })
    act(() => usePwaState.setState({ updateDismissed: true }))
    expect(screen.getByLabelText('Стоимость этого дня, ₽')).toHaveValue('200')
    fireEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    fireEvent.click(screen.getByRole('button', { name: 'Доступно обновление' }))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeEnabled()
  })
  it('protects a typed login draft', () => {
    usePwaState.setState({ updateAvailable: true })
    render(wrap(<MemoryRouter><LoginPage /></MemoryRouter>))
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeEnabled()
    fireEvent.change(screen.getByLabelText('Имя пользователя'), { target: { value: 'мой профиль' } })
    expect(screen.getByRole('button', { name: 'Обновить' })).toBeDisabled()
  })
  it('provides an iOS home screen instruction without promising a programmatic prompt', () => {
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('iPhone')
    render(wrap())
    fireEvent.click(screen.getByRole('button', { name: 'Как установить' }))
    expect(screen.getByText(/В Safari.*Поделиться.*На экран Домой/)).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Установить' })).not.toBeInTheDocument()
  })
})
