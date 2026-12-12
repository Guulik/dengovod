import { afterEach, describe, expect, it } from 'vitest'
import { restoreNavigationCheckpoint, saveNavigationCheckpoint } from './navigation'
import { useUIStore } from '../stores/uiStore'
import { useAuthStore } from '../stores/authStore'
import { userA, userB } from '../test/fixtures'

const key = 'dengovod-pwa-navigation'
afterEach(() => { useAuthStore.getState().logout(); sessionStorage.clear() })
describe('navigation checkpoint for a consented update', () => {
  it('stores only user-bound month/date and consumes the checkpoint once', () => {
    useAuthStore.getState().setAuth('secret-A', userA)
    useUIStore.setState({ visibleMonth: '2027-02-01', selectedDate: '2027-02-28', notice: 'private amount 123' })
    saveNavigationCheckpoint(userA.id)
    expect(JSON.parse(sessionStorage.getItem(key)!)).toEqual({ userId: userA.id, visibleMonth: '2027-02-01', selectedDate: '2027-02-28' })
    useUIStore.getState().reset()
    restoreNavigationCheckpoint(userA.id)
    expect(useUIStore.getState()).toMatchObject({ visibleMonth: '2027-02-01', selectedDate: '2027-02-28', notice: null })
    expect(sessionStorage.getItem(key)).toBeNull()
    useUIStore.getState().reset()
    restoreNavigationCheckpoint(userA.id)
    expect(useUIStore.getState().visibleMonth).toBeNull()
  })
  it.each([null, userB.id])('ignores a checkpoint for a different or anonymous user %s', (user) => {
    useUIStore.setState({ visibleMonth: '2027-02-01', selectedDate: '2027-02-28' })
    saveNavigationCheckpoint(userA.id)
    useUIStore.getState().reset()
    restoreNavigationCheckpoint(user)
    expect(useUIStore.getState().visibleMonth).toBeNull()
    expect(useUIStore.getState().selectedDate).toBeNull()
    expect(sessionStorage.getItem(key)).toBeNull()
  })
  it.each(['{"userId":', JSON.stringify({ userId: userA.id, visibleMonth: '2027-02-01', selectedDate: '2027-02-29' }), JSON.stringify({ userId: userA.id, visibleMonth: '2027-13-01', selectedDate: null }), JSON.stringify({ userId: userA.id })])('rejects malformed or impossible dates', (raw) => {
    sessionStorage.setItem(key, raw)
    restoreNavigationCheckpoint(userA.id)
    expect(useUIStore.getState().visibleMonth).toBeNull()
    expect(sessionStorage.getItem(key)).toBeNull()
  })
  it('clears navigation on logout and direct account changes', () => {
    useAuthStore.getState().setAuth('A', userA)
    useUIStore.getState().setVisibleMonth('2027-02-01')
    saveNavigationCheckpoint(userA.id)
    useAuthStore.getState().setAuth('B', userB)
    expect(useUIStore.getState().visibleMonth).toBeNull()
    expect(sessionStorage.getItem(key)).toBeNull()
    saveNavigationCheckpoint(userB.id)
    useAuthStore.getState().logout()
    expect(sessionStorage.getItem(key)).toBeNull()
  })
})
