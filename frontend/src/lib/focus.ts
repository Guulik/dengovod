import type { KeyboardEvent } from 'react'

export function containTab(event: KeyboardEvent<HTMLElement>) {
  const candidates = event.currentTarget.querySelectorAll<HTMLElement>('button:enabled, input:enabled, select:enabled, textarea:enabled, a[href], [tabindex="0"], summary')
  const controls = [...candidates].filter(control => !control.closest('[hidden], [inert]') && !control.matches(':disabled'))
  const first = controls[0]
  const last = controls[controls.length - 1]
  if (!first || event.target === event.currentTarget || event.target === (event.shiftKey ? first : last)) {
    event.preventDefault()
    const next = event.shiftKey ? last : first
    next?.focus()
  }
}
