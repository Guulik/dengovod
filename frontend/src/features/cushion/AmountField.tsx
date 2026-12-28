import { Field, Input } from '../../components/ui'

type Props = {
  label: string
  value: string
  onChange: (value: string) => void
  error?: string
  autoFocus?: boolean
  hint?: string
}

export function AmountField({ label, value, onChange, error, autoFocus, hint }: Props) {
  return (
    <Field label={label} error={error} hint={hint}>
      <Input autoFocus={autoFocus} autoComplete="off" inputMode="decimal" className="min-w-0 text-base tabular-nums"
        value={value} onChange={event => onChange(event.target.value)} aria-invalid={!!error} />
    </Field>
  )
}
