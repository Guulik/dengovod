import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { Button, ErrorNotice } from '../../components/ui'

type Props = { disabled: boolean; pending?: boolean; error?: string; children: ReactNode }

export function CalculationOutput({ disabled, pending, error, children }: Props) {
  const output = useRef<HTMLDivElement>(null)
  const ready = !!children || !!error
  useLayoutEffect(() => {
    if (!ready) return
    output.current?.focus({ preventScroll: true })
    output.current?.scrollIntoView?.({ block: 'start' })
  }, [ready])
  return (
    <>
      <Button type="submit" className="min-h-11 w-full" onFocus={event => event.currentTarget.scrollIntoView?.({ block: 'nearest' })} disabled={disabled} aria-disabled={!!pending}>Рассчитать</Button>
      <div ref={output} tabIndex={ready ? 0 : -1} role="region" aria-label="Результат расчёта" className="scroll-mt-20 rounded-2xl focus-visible:outline-2 focus-visible:outline-teal-700">
        <div role="status" aria-atomic="true">
          {pending && <p className="mt-3 text-center text-sm text-teal-800">Рассчитываем…</p>}
          {children}
        </div>
        {error && <div className="mt-3"><ErrorNotice>{error}</ErrorNotice></div>}
      </div>
    </>
  )
}
