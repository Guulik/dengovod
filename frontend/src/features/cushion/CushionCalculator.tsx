import { ShieldCheck } from 'lucide-react'
import { useState } from 'react'
import { Button, Modal } from '../../components/ui'
import { useAuthStore } from '../../stores/authStore'
import { CalendarForm } from './CalendarForm'
import { ManualForm } from './ManualForm'

import type { SavingsGoal } from '../../api/savings'
import type { Money } from '../../api/schemas'

export type CushionProps = { goals?: SavingsGoal[]; financialDate?: string; calendarVersion?: string; dayCost?: Money }

const title = 'На сколько хватит подушки?'

function CalculatorModes(props: CushionProps) {
  const [manual, setManual] = useState(false)
  return (
    <>
      <div role="group" aria-label="Способ расчёта" className="mb-4 grid grid-cols-2 gap-1 rounded-2xl bg-stone-200/70 p-1">
        {['По календарю', 'Свои расходы'].map((label, index) => (
          <Button type="button" variant="ghost" key={label} aria-pressed={manual === (index === 1)}
            className="px-1 aria-pressed:bg-white aria-pressed:text-teal-900 aria-pressed:shadow-sm"
            onClick={() => setManual(index === 1)}>{label}</Button>
        ))}
      </div>
      {manual ? <ManualForm /> : <CalendarForm {...props} />}
    </>
  )
}

export function CushionCalculator(props: CushionProps) {
  const session = useAuthStore(state => state.sessionId)
  const [openFor, setOpenFor] = useState<number | null>(null)
  return (
    <>
      <Button type="button" variant="secondary" aria-haspopup="dialog" onClick={() => setOpenFor(session)}
        className="min-h-11 border-teal-700/25 bg-teal-50 text-teal-900 hover:bg-teal-100">
        <ShieldCheck size={18} aria-hidden="true" />{title}
      </Button>
      <Modal open={openFor === session} title={title} onClose={() => setOpenFor(null)}>
        <CalculatorModes {...props} />
      </Modal>
    </>
  )
}
