import type { KeyboardEvent } from 'react'

export function containTab(event: KeyboardEvent<HTMLElement>) {
  const controls = event.currentTarget.querySelectorAll<HTMLElement>('button:enabled, input:enabled, select:enabled, textarea:enabled, a[href], [tabindex="0"]')
  const first = controls[0]
  const last = controls[controls.length - 1]
  if (event.target === event.currentTarget || event.target === (event.shiftKey ? first : last)) {
    event.preventDefault()
    const next = event.shiftKey ? last : first
    next?.focus()
  }
}
