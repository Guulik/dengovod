import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Navigation } from './Navigation'
import { useNavigation } from './useNavigation'

function Page() {
  const navigation = useNavigation()
  return <>
    <Navigation {...navigation} />
    <div id="calendar" tabIndex={-1} />
    <div id="goals" tabIndex={-1} />
  </>
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it('keeps the explicit section when the bottom of the page prevents aligning a short anchor', () => {
  const { container } = render(<Page />)
  const calendar = container.querySelector<HTMLElement>('#calendar')!
  const goals = container.querySelector<HTMLElement>('#goals')!
  vi.stubGlobal('innerHeight', 900)
  vi.stubGlobal('scrollY', 0)
  vi.spyOn(calendar, 'getBoundingClientRect').mockImplementation(() => new DOMRect(0, -window.scrollY, 390, 960))
  vi.spyOn(goals, 'getBoundingClientRect').mockImplementation(() => new DOMRect(0, 960 - window.scrollY, 390, 160))
  goals.scrollIntoView = () => { vi.stubGlobal('scrollY', 600) }
  const current = () => screen.getByRole('link', { current: 'location' })

  fireEvent.click(screen.getByRole('link', { name: 'Цели' }))
  expect(goals).toHaveFocus()
  fireEvent.scroll(window)
  expect(current()).toHaveTextContent('Цели')
  vi.stubGlobal('scrollY', 210)
  fireEvent.scroll(window)
  expect(current()).toHaveTextContent('Календарь')
  vi.stubGlobal('scrollY', 840)
  fireEvent.scroll(window)
  expect(current()).toHaveTextContent('Цели')
})
