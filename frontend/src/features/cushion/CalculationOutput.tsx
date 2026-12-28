import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { Button, ErrorNotice } from '../../components/ui'

type Props = { disabled: boolean; pending?: boolean; error?: string; children: ReactNode }

export function CalculationOutput({ disabled, pending, error, children }: Props) {
  const output = useRef<HTMLDivElement>(null)
  const ready = !!children || !!error
  useLayoutEffect(() => {
    if (ready) output.current?.scrollIntoView?.({ block: 'nearest' })
  }, [ready])
  return (
    <>
      <Button type="submit" className="min-h-11 w-full" disabled={disabled} aria-disabled={!!pending}>Рассчитать</Button>
      <div ref={output} className="scroll-mt-20">
        <div role="status" aria-atomic="true">
          {pending && <p className="mt-3 text-center text-sm text-teal-800">Рассчитываем…</p>}
          {children}
        </div>
        {error && <div className="mt-3"><ErrorNotice>{error}</ErrorNotice></div>}
      </div>
    </>
  )
}
