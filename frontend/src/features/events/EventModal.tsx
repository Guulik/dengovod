import { useQueryClient } from '@tanstack/react-query'
import { CheckPrevious } from './CheckPrevious'
import { useAuthStore } from '../../stores/authStore'
import { zodResolver } from '@hookform/resolvers/zod'
import { Save } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { z } from 'zod'
import { queryKeys, useCategories, type OperationCommand, type OperationPlan } from '../../api/hooks'
import { useDraftGuard } from '../savings/useSavingsCommand'
import { useSavings, activeSource, isPlanForecastOverflow, useForecastForPlan } from '../../api/savings'
import { FundingSelect, PurchaseSummary } from './Funding'
import { PlanForecast } from './PlanForecast'
import type { Occurrence } from '../../api/schemas'
import { commandId, selectOperationDay, target, useOperationCommand } from './useOperationCommand'
import { errorMessage } from '../../api/client'
import { Button, ErrorNotice, Field, Input, Modal, Select } from '../../components/ui'
import { moscowDate, today } from '../../lib/dates'
import { kopecksToInput, parseRubles } from '../../lib/money'
import { useUIStore } from '../../stores/uiStore'
import { isSalaryCategory } from '../../lib/salary'
import { SalaryCalculator } from './SalaryCalculator'
import { defaultEffectiveTime, effectiveTimeToApi } from '../../lib/occurrences'
import { FactFields } from './FactFields'

const schema = z.object({
  kind: z.enum(['INCOME', 'EXPENSE']),
  necessity: z.enum(['REQUIRED', 'OPTIONAL']),
  amount: z.string().refine((value) => parseRubles(value) > 0, 'Введите положительную сумму в допустимом диапазоне'),
  categoryId: z.string(),
  comment: z.string().max(240, 'Не больше 240 символов'),
  date: z.iso.date('Выберите корректную дату').refine(value => !value.startsWith('0000'), 'Выберите корректную дату'),
})
type FormData = z.infer<typeof schema>

export function EventModal() {
  const { eventOpen, editingOperation, closeEvent, setNotice } = useUIStore()
  const client = useQueryClient()
  const session = useAuthStore(state => state.sessionId)
  const [uncertain, setUncertain] = useState<{ date: string; session: number }>()
  if (!eventOpen || (editingOperation && editingOperation.status !== 'PLANNED')) return null
  if (uncertain?.session === session) {
    return <CheckPrevious date={uncertain.date} cancel={closeEvent} checked={() => setUncertain(undefined)} />
  }
  return <OperationForm key={editingOperation?.operation_id ?? 'new'} existing={editingOperation} abandon={date => {
    setUncertain({ date, session })
    closeEvent()
    setNotice('Ответ потерян. Перед следующей записью сверьте календарь и остатки.')
    void client.invalidateQueries({ queryKey: queryKeys.session(session) })
  }} />
}

function OperationForm({ existing, abandon }: { existing: Occurrence | null; abandon: (date: string) => void }) {
  const { selectedDate, closeEvent, spendingGoalId, setNotice } = useUIStore()
  const categoryQuery = useCategories()
  const { send, pending, retry, message, stale } = useOperationCommand()
  const [asFact, setAsFact] = useState(!!spendingGoalId)
  const [goalId, setGoalId] = useState(existing?.planned_goal_id ?? spendingGoalId)
  const [discard, setDiscard] = useState(false)
  const [budget, setBudget] = useState(false)
  const [validationError, setValidationError] = useState('')
  const formRef = useRef<HTMLFormElement>(null)
  const { register, handleSubmit, watch, setValue, formState: { errors, isDirty } } = useForm<FormData>({
    resolver: zodResolver(schema),
    defaultValues: {
      kind: existing?.kind ?? 'EXPENSE',
      necessity: existing?.necessity ?? 'REQUIRED',
      amount: existing ? kopecksToInput(existing.amount.amount) : '',
      categoryId: existing?.category_id ?? '',
      comment: existing?.comment ?? '',
      date: spendingGoalId ? today() : existing?.scheduled_date ?? selectedDate ?? today(),
    },
  })
  const kind = watch('kind')
  const categoryId = watch('categoryId')
  const date = watch('date')
  const future = !date || date > today()
  const [effectiveTime, setEffectiveTime] = useState(() => defaultEffectiveTime(date))
  const savings = useSavings(kind === 'EXPENSE')
  const state = savings.error ? undefined : savings.data
  const selectedGoalId = kind === 'EXPENSE' ? goalId : null
  const source = activeSource(state, selectedGoalId)
  const amount = parseRubles(watch('amount'))
  const purchase = !existing && asFact && !future
  // Updated balances may already include an operation whose receipt is still missing.
  const showEffects = !pending && !retry
  const draft = showEffects && !purchase && source && amount > 0 && schema.shape.date.safeParse(date).success ? {
    scheduled_date: date, amount: { amount, currency: 'RUB' as const }, necessity: watch('necessity'),
    operation_id: existing?.operation_id, category_id: categoryId || null, comment: watch('comment'),
  } : null
  const preview = useForecastForPlan(state, source, draft)
  // An unrepresentable projection must not prevent repairing an existing plan.
  const blockedPreview = preview.error && !(existing && isPlanForecastOverflow(preview.error))
  const waitingForSource = Boolean(selectedGoalId && (!source || savings.isFetching || (draft && (preview.isFetching || blockedPreview))))
  const categories = categoryQuery.data?.categories.filter((category) => category.kind === kind) ?? []
  const category = categories.find(item => item.id === categoryId)
  const unavailable = Boolean(categoryId && categoryQuery.data && !category)
  const error = validationError || message
  const alert = useRef<HTMLDivElement>(null)
  useEffect(() => { if (error) alert.current?.focus() }, [error])

  const dirty = isDirty || goalId !== (existing?.planned_goal_id ?? spendingGoalId) || purchase
  useDraftGuard(Boolean(dirty || retry || pending))

  const requestClose = () => {
    if (discard) return setDiscard(false)
    if (retry || ((goalId || existing?.planned_goal_id || spendingGoalId) && dirty)) return setDiscard(true)
    closeEvent()
  }

  const save = async (command: OperationCommand) => {
    if (command.action !== 'create' && command.action !== 'edit') return
    const receipt = await send(command)
    if (!receipt || !formRef.current?.isConnected) return
    if (retry || (!receipt.matchesCalendar && receipt.hasCalendar)) {
      closeEvent()
      setNotice('Исходная команда принята. Проверьте текущее состояние в календаре.')
      return
    }
    const fact = command.action === 'create' && command.fact
    selectOperationDay(fact ? moscowDate(new Date(fact.effective_at)) : command.plan.date, formRef.current)
    closeEvent()
  }

  const submit = (data: FormData) => {
    if (pending || retry || stale || unavailable || waitingForSource || discard) return
    setValidationError('')
    // Exclude the salary calculator's independent month editor.
    const inputs = formRef.current?.querySelectorAll<HTMLInputElement>('input[name], input[type="datetime-local"]')
    if (inputs && [...inputs].some(input => input.validity.badInput)) {
      setValidationError('Завершите ввод даты или числа операции')
      return
    }
    const plan: OperationPlan = {
      date: data.date,
      goal_id: data.kind === 'EXPENSE' ? goalId : null,
      kind: data.kind,
      necessity: data.kind === 'INCOME' ? 'REQUIRED' : data.necessity,
      amount: { amount: parseRubles(data.amount), currency: 'RUB' },
      category_id: data.categoryId || null,
      comment: data.comment.trim(),
    }
    if (existing) return save({ action: 'edit', ...target(existing), plan })
    try {
      const fact = asFact && !future ? {
        effective_at: effectiveTimeToApi(effectiveTime),
        goal_id: plan.goal_id,
        counts_toward_day_budget: data.kind === 'EXPENSE' && !plan.goal_id && budget,
      } : undefined
      return save({ action: 'create', command_id: commandId(), plan, fact })
    } catch (cause) {
      setValidationError(cause instanceof Error ? cause.message : 'Проверьте время исполнения')
    }
  }

  return (
    <Modal open title={existing ? 'Изменить операцию' : 'Новая операция'} onClose={pending ? undefined : requestClose}>
      <form ref={formRef} noValidate className="grid min-w-0 grid-cols-1 gap-5" onSubmit={handleSubmit(submit)}>
        <fieldset className="grid min-w-0 grid-cols-1 gap-5" disabled={pending || Boolean(retry) || discard}>
          <div className="grid grid-cols-2 gap-2 rounded-xl bg-stone-100 p-1">
            {(['EXPENSE', 'INCOME'] as const).map((value) => (
              <label key={value} className="cursor-pointer">
                <input type="radio" value={value} className="peer sr-only" {...register('kind', { onChange: () => setBudget(false) })} />
                <span className="block rounded-lg px-3 py-2 text-center text-sm font-semibold text-stone-500 peer-focus-visible:ring-2 peer-focus-visible:ring-teal-700 peer-checked:bg-white peer-checked:text-stone-900 peer-checked:shadow-sm">
                  {value === 'EXPENSE' ? 'Расход' : 'Доход'}
                </span>
              </label>
            ))}
          </div>
          {kind === 'EXPENSE' && (
            <Field label="Важность">
              <Select {...register('necessity')}>
                <option value="REQUIRED">Обязательный</option>
                <option value="OPTIONAL">Необязательный</option>
              </Select>
            </Field>
          )}
          {kind === 'EXPENSE' && <FundingSelect label="Источник" savings={savings} value={goalId} onChange={id => {
            setGoalId(id)
            setBudget(false)
          }} />}
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label="Сумма, ₽" error={errors.amount?.message}>
              <Input inputMode="decimal" placeholder="2 500" autoFocus {...register('amount')} />
            </Field>
            <Field label="Категория">
              <Select {...register('categoryId')} value={categoryId} disabled={categoryQuery.isLoading}
                aria-invalid={unavailable} aria-describedby={unavailable ? 'category-error' : undefined}>
                <option value="">Без категории</option>
                {categoryId && !category && <option value={categoryId} disabled>{unavailable ? 'Категория недоступна' : 'Текущая категория'}</option>}
                {categories.map((category) => <option key={category.id} value={category.id}>{category.name}</option>)}
              </Select>
            </Field>
          </div>
          {unavailable && <div id="category-error"><ErrorNotice>Выберите другую категорию для этого вида операции или укажите «Без категории».</ErrorNotice></div>}
          {categoryQuery.error && <ErrorNotice>{errorMessage(categoryQuery.error)}</ErrorNotice>}
          {kind === 'INCOME' && isSalaryCategory(category) && (
            <SalaryCalculator key={`${existing?.operation_id ?? 'new'}-${categoryId}`} onApply={(amount) => setValue('amount', kopecksToInput(amount), { shouldDirty: true, shouldValidate: true })} />
          )}
          <Field label="Комментарий" error={errors.comment?.message}>
            <textarea className="min-h-20 w-full resize-y rounded-xl border border-stone-200 bg-white p-3 text-sm outline-none focus:border-teal-700 focus:ring-3 focus:ring-teal-700/10" placeholder="Например, аренда квартиры" {...register('comment')} />
          </Field>
          <Field label="Дата операции" error={errors.date?.message}>
            <Input type="date" min="0001-01-01" max="9999-12-31" {...register('date', { onChange: event => {
              if (!spendingGoalId || event.target.value > today()) setAsFact(false)
              setEffectiveTime(defaultEffectiveTime(event.target.value))
            } })} />
          </Field>
          {!existing && <div className="grid gap-3">
            <Field label="Состояние">
              <Select value={!future && asFact ? 'CONFIRMED' : 'PLANNED'} onChange={(event) => setAsFact(event.target.value === 'CONFIRMED')}>
                <option value="PLANNED">План</option>
                {!future && <option value="CONFIRMED">Факт — уже исполнено</option>}
              </Select>
            </Field>
            {future && <p className="text-xs text-stone-500">Будущая операция сохраняется как план.</p>}
            {!future && asFact && <FactFields effectiveTime={effectiveTime} onTimeChange={setEffectiveTime} expense={kind === 'EXPENSE' && !goalId} countsTowardBudget={budget} onBudgetChange={setBudget} />}
          </div>}
          {draft && source && state && <PlanForecast forecast={preview} goal={source} draft={draft} date={state.financial_date} />}
          {showEffects && purchase && state && amount > 0 && kind === 'EXPENSE' && (!selectedGoalId || source) &&
            <PurchaseSummary state={state} source={source} amount={amount} effectiveTime={effectiveTime} />}
        </fieldset>
        {error && <div ref={alert} tabIndex={-1}><ErrorNotice>{error} {retry && 'Результат неизвестен. Повтор отправит те же данные.'}</ErrorNotice></div>}
        {discard ? <div className="grid gap-2" role="alert">
          <p>Закрыть без сохранения? Введённые данные будут потеряны.{retry && ' Выход не отменяет отправленную операцию. Сверьте календарь перед новой записью.'}</p>
          <Button type="button" autoFocus onClick={() => setDiscard(false)}>Продолжить ввод</Button>
          <Button type="button" variant="danger" onClick={() => {
            if (retry?.action === 'create' || retry?.action === 'edit') {
              abandon(retry.action === 'create' && retry.fact ? moscowDate(new Date(retry.fact.effective_at)) : retry.plan.date)
            } else closeEvent()
          }}>Отказаться от ввода</Button>
        </div> : retry
          ? <Button type="button" disabled={pending} onClick={() => void save(retry)}>{pending ? 'Сохраняем…' : 'Повторить сохранение'}</Button>
          : <Button type="submit" className="sm:ml-auto" disabled={pending || stale || unavailable || waitingForSource}><Save size={17} />{pending ? 'Сохраняем…' : 'Сохранить'}</Button>}
      </form>
    </Modal>
  )
}
