import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { CalendarDays, ChartNoAxesColumn, ChartSpline, Target } from 'lucide-react'

export const sections = [
  { id: 'calendar', label: 'Календарь', Icon: CalendarDays },
  { id: 'goals', label: 'Цели', Icon: Target },
  { id: 'planning', label: 'Прогноз', Icon: ChartSpline },
  { id: 'analytics', label: 'Аналитика', Icon: ChartNoAxesColumn },
] as const

type Section = typeof sections[number]['id']

export function useNavigation() {
  const [active, setActive] = useState<Section>('calendar')
  const [analyticsOpen, setAnalyticsOpen] = useState(false)
  const [destination, setDestination] = useState<Section>()
  const anchorScrollY = useRef<number | null>(null)
  function open(id: Section) {
    if (id === 'analytics') setAnalyticsOpen(true)
    setDestination(id)
    setActive(id)
  }
  useLayoutEffect(() => {
    if (!destination) return
    const target = document.getElementById(destination)
    target?.focus({ preventScroll: true })
    target?.scrollIntoView?.({ block: 'start', behavior: 'instant' })
    anchorScrollY.current = window.scrollY
    setDestination(undefined)
  }, [destination])

  useEffect(() => {
    function track() {
      // Near the page end a short section may never reach the marker.
      // Ignore the jump's own scroll event until the viewport actually moves.
      if (window.scrollY === anchorScrollY.current) return
      anchorScrollY.current = null
      const marker = Math.min(160, window.innerHeight / 3)
      const visible = sections.filter(({ id }) => {
        const rect = document.getElementById(id)?.getBoundingClientRect()
        return rect && rect.height > 0 && rect.top <= marker
      })
      const last = visible.at(-1)
      if (last) setActive(last.id)
    }
    window.addEventListener('scroll', track, { passive: true })
    return () => window.removeEventListener('scroll', track)
  }, [])
  return { active, open, analyticsOpen }
}
