import { useState, type FormEvent } from 'react'
import { AmountField } from './AmountField'
import { parseAmount } from './format'
import { calculateCushion, type Estimate } from './calculateCushion'
import { CalculationOutput } from './CalculationOutput'
import { Runway } from './Runway'
import { useCalculation } from './useCalculation'

export function ManualForm() {
  const [reserve, setReserve] = useState('')
  const [expenses, setExpenses] = useState('')
  const { pending, result, error, run, reset } = useCalculation<Estimate>()
  const cushion = parseAmount(reserve, 0)
  const spending = parseAmount(expenses, 1)

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const { amount } = cushion
    const cost = spending.amount
    if (amount === undefined || cost === undefined) return
    void run(signal => calculateCushion(amount, cost, signal))
  }

  return (
    <form autoComplete="off" onSubmit={submit} onChange={() => reset()}>
      <p className="text-sm text-stone-600">Оценим, на сколько дней хватит денег без доходов, если тратить равномерно.</p>
      <div className="my-4 grid grid-cols-1 gap-3">
        <AmountField label="Сумма подушки, ₽" value={reserve} onChange={setReserve} error={reserve && cushion.error} autoFocus />
        <AmountField label="Расходы за 30 дней, ₽" value={expenses} onChange={setExpenses} error={expenses && spending.error}
          hint="Учтите все обычные расходы, включая обязательные платежи." />
      </div>
      <p className="mb-3 text-xs leading-relaxed text-stone-600">Только по нажатию «Рассчитать» обе суммы уйдут на ваш сервер без сохранения. Бюджет и календарь не изменятся.</p>
      <CalculationOutput disabled={!!cushion.error || !!spending.error} pending={pending} error={error}>
        {result && <Runway estimate={result} />}
      </CalculationOutput>
    </form>
  )
}
