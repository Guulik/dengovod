import { useEffect, useRef } from 'react'
import { Button, ErrorNotice } from '../../components/ui'
import type { SavingsCommand } from './useSavingsCommand'

export function CommandFeedback({ command }: { command: SavingsCommand }) {
  const { pending, error, repeat } = command
  const canRepeat = !!repeat
  const alert = useRef<HTMLDivElement>(null)
  useEffect(() => { if (!pending) alert.current?.focus() }, [pending, error, canRepeat])
  if (pending) return <p role="status">Сохраняем…</p>
  if (!error && !repeat) return null
  return (
    <div ref={alert} tabIndex={-1} className="grid scroll-mt-24 gap-2">
      <ErrorNotice>
        {error}
        {repeat && <p>Результат пока неизвестен. Повторите ту же команду. Если закроете окно, перед новой отправкой сверьте остатки.</p>}
      </ErrorNotice>
      {repeat && <Button type="button" onClick={repeat}>Повторить действие</Button>}
    </div>
  )
}
