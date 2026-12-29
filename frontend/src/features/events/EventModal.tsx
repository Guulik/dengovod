import { useQueryClient } from '@tanstack/react-query'
import { usePwaState } from '../../pwa/state'
import { PurchaseTemplates } from '../purchase-templates/PurchaseTemplates'
import { CheckPrevious } from './CheckPrevious'
import { useAuthStore } from '../../stores/authStore'
import { zodResolver } from '@hookform/resolvers/zod'
import { Save } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useForm, type UseFormReturn } from 'react-hook-form'
import { z } from 'zod'
import { queryKeys, useCategories, type OperationCommand, type OperationPlan } from '../../api/hooks'
import { useDraftGuard } from '../savings/useSavingsCommand'
import { useSavings, activeSource, isPlanForecastOverflow, useForecastForPlan } from '../../api/savings'
import { FundingSelect } from './Funding'
import { FactConsequences } from './FactConsequences'
import { PlanForecast } from './PlanForecast'
import type { Occurrence } from '../../api/schemas'
import { commandId, selectOperationDay, target, useOperationCommand } from './useOperationCommand'
import { errorMessage } from '../../api/client'
import { Button, ErrorNotice, Field, Input, Modal, Select } from '../../components/ui'
import { formatDate, moscowDate, moscowDateTime, today } from '../../lib/dates'
import { formatMoney, kopecksToInput, parseRubles } from '../../lib/money'
import { isOverdue } from '../../lib/planRange'
import { useUIStore } from '../../stores/uiStore'
import { isSalaryCategory } from '../../lib/salary'
import { SalaryCalculator } from './SalaryCalculator'
import { defaultEffectiveTime } from '../../lib/occurrences'
import { calendarEffectiveTime, calendarYearError, firstCalendarDate } from './calendarTime'
import { FactFields } from './FactFields'

function allowsRanges(data: { kind: OperationPlan['kind']; asFact: boolean }) {
  return data.kind === 'EXPENSE' && !data.asFact
}

function calendarDate(message: string) {
  return z.iso.date(message)
    .refine(value => !value.startsWith('0000'), message)
    .refine(value => value >= firstCalendarDate, calendarYearError)
}
const validDate = calendarDate('Выберите корректную дату')
const validEndDate = calendarDate('Выберите дату окончания периода')
const estimateSchema = z.object({
  kind: z.enum(['INCOME', 'EXPENSE']),
  asFact: z.boolean(),
  amount: z.string().refine(value => parseRubles(value) > 0, 'Введите положительную сумму в допустимом диапазоне'),
  date: validDate,
  amountRange: z.boolean(),
  amountMin: z.string(),
  dateRange: z.boolean(),
  dateTo: z.string(),
}).superRefine((data, ctx) => {
  if (!allowsRanges(data)) return
  if (data.amountRange) {
    const min = parseRubles(data.amountMin)
    const max = parseRubles(data.amount)
    if (!(min > 0)) {
      ctx.addIssue({ code: 'custom', path: ['amountMin'], message: 'Введите положительную сумму с точностью до копейки' })
    } else if (max > 0 && min >= max) {
      ctx.addIssue({ code: 'custom', path: ['amountMin'], message: 'Минимум должен быть меньше максимума' })
    }
  }
  if (data.dateRange) {
    const end = validEndDate.safeParse(data.dateTo)
    if (!end.success) {
      ctx.addIssue({ code: 'custom', path: ['dateTo'], message: end.error.issues[0].message })
    } else if (validDate.safeParse(data.date).success && data.dateTo <= data.date) {
      ctx.addIssue({ code: 'custom', path: ['dateTo'], message: 'Конец периода должен быть позже начала' })
    }
  }
})
const operationSchema = (original?: string) => estimateSchema.safeExtend({
  necessity: z.enum(['REQUIRED', 'OPTIONAL']),
  categoryId: z.string(),
  // Imported descriptions can be longer. Preserve them across unrelated edits.
  comment: z.string().refine(text => text === original || text.length <= 240, 'Не больше 240 символов'),
})
type FormData = z.infer<ReturnType<typeof operationSchema>>

function planBounds(data: FormData): Pick<OperationPlan, 'amount_min' | 'date_to'> {
  if (!allowsRanges(data)) return {}
  return {
    amount_min: data.amountRange ? { amount: parseRubles(data.amountMin), currency: 'RUB' } : undefined,
    date_to: data.dateRange ? data.dateTo : undefined,
  }
}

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
  const offline = usePwaState(state => state.offline)
  const dataset = useAuthStore(state => state.dataset)
  const { send, pending, retry, message, stale } = useOperationCommand()
  const queuedRetry = retry?.action === 'create' && !!dataset
  const offlineUnavailable = !existing && offline && (!dataset || typeof indexedDB === 'undefined')
  const [goalId, setGoalId] = useState(existing?.planned_goal_id ?? spendingGoalId)
  const [discard, setDiscard] = useState(false)
  const [budget, setBudget] = useState(false)
  const [validationError, setValidationError] = useState('')
  const formRef = useRef<HTMLFormElement>(null)
  const form = useForm<FormData>({
    resolver: zodResolver(operationSchema(existing?.comment)),
    defaultValues: {
      kind: existing?.kind ?? 'EXPENSE',
      necessity: existing?.necessity ?? 'REQUIRED',
      asFact: !!spendingGoalId && !existing,
      amount: existing ? kopecksToInput(existing.amount.amount) : '',
      amountRange: !!existing?.amount_min,
      amountMin: existing?.amount_min ? kopecksToInput(existing.amount_min.amount) : '',
      dateRange: !!existing?.date_to,
      dateTo: existing?.date_to ?? '',
      categoryId: existing?.category_id ?? '',
      comment: existing?.comment ?? '',
      date: spendingGoalId ? today() : existing?.scheduled_date ?? selectedDate ?? today(),
    },
  })
  const { register, handleSubmit, watch, setValue, formState: { errors, isDirty } } = form
  const data = watch()
  const { kind, categoryId, date, asFact } = data
  const setAsFact = (value: boolean) => setValue('asFact', value, { shouldDirty: true })
  const future = !date || date > today()
  const [effectiveTime, setEffectiveTime] = useState<string | null>(() => defaultEffectiveTime(date))
  const timeChosen = useRef(false)
  const savings = useSavings(kind === 'EXPENSE')
  const state = savings.error ? undefined : savings.data
  const selectedGoalId = kind === 'EXPENSE' ? goalId : null
  const source = activeSource(state, selectedGoalId)
  const amount = parseRubles(data.amount)
  const purchase = !existing && asFact && !future
  // Updated balances may already include an operation whose receipt is still missing.
  const showEffects = !pending && !retry
  const validEstimate = estimateSchema.safeParse(data).success
  const draft = showEffects && !purchase && source && validEstimate ? {
    ...planBounds(data),
    scheduled_date: date, amount: { amount, currency: 'RUB' as const }, necessity: data.necessity,
    operation_id: existing?.operation_id, category_id: categoryId || null, comment: data.comment,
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
    if (queuedRetry) return closeEvent()
    const hasRange = data.amountRange || data.dateRange || data.amountMin || data.dateTo || existing?.amount_min || existing?.date_to
    if (retry || ((goalId || existing?.planned_goal_id || spendingGoalId || hasRange) && dirty)) return setDiscard(true)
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

  const submit = (data: FormData, submittedAt: Date) => {
    if (pending || retry || stale || unavailable || waitingForSource || discard || offlineUnavailable) return
    setValidationError('')
    // Exclude the salary calculator's independent month editor.
    const inputs = formRef.current?.querySelectorAll<HTMLInputElement>('input[name], input[type="datetime-local"]')
    if (inputs && [...inputs].some(input => input.validity.badInput)) {
      setValidationError('Завершите ввод даты или числа операции')
      return
    }
    if (purchase && effectiveTime === null) {
      setValidationError('Укажите дату и время исполнения или выберите «Сейчас»')
      return
    }
    const plan: OperationPlan = {
      ...planBounds(data),
      date: data.date,
      goal_id: data.kind === 'EXPENSE' ? goalId : null,
      kind: data.kind,
      necessity: data.kind === 'INCOME' ? 'REQUIRED' : data.necessity,
      amount: { amount: parseRubles(data.amount), currency: 'RUB' },
      category_id: data.categoryId || null,
      comment: data.comment === existing?.comment ? data.comment : data.comment.trim(),
    }
    if (existing) return save({ action: 'edit', ...target(existing), plan })
    try {
      const fact = purchase && effectiveTime !== null ? {
        effective_at: calendarEffectiveTime(effectiveTime, submittedAt),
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
      <form ref={formRef} noValidate className="grid min-w-0 grid-cols-1 gap-5" onSubmit={event => {
        // Capture the instant before the asynchronous form validation can cross midnight.
        const submittedAt = new Date()
        void handleSubmit(values => submit(values, submittedAt))(event)
      }}>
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
          {!existing && kind === 'EXPENSE' && (
            <PurchaseTemplates draft={data} categories={categories} onApply={values => {
              const options = { shouldDirty: true, shouldValidate: true }
              setValue('amount', values.amount, options)
              setValue('categoryId', values.categoryId, options)
              setValue('necessity', values.necessity, options)
              setValue('comment', values.comment, options)
            }} />
          )}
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
          <EstimateFields form={form} onDateChange={value => {
            if (value > today()) setAsFact(false)
            if (!timeChosen.current && value) setEffectiveTime(defaultEffectiveTime(value))
            setValidationError('')
          }} />
          {showEffects && validEstimate && allowsRanges(data) && (data.amountRange || data.dateRange) &&
            <RangeSummary data={data} fromGoal={!!goalId} financialDate={state?.financial_date ?? today()} />}
          <Field label="Категория">
            <Select {...register('categoryId')} value={categoryId} disabled={categoryQuery.isLoading}
              aria-invalid={unavailable} aria-describedby={unavailable ? 'category-error' : undefined}>
              <option value="">Без категории</option>
              {categoryId && !category && <option value={categoryId} disabled>{unavailable ? 'Категория недоступна' : 'Текущая категория'}</option>}
              {categories.map((category) => <option key={category.id} value={category.id}>{category.name}</option>)}
            </Select>
          </Field>
          {unavailable && <div id="category-error"><ErrorNotice>Выберите другую категорию для этого вида операции или укажите «Без категории».</ErrorNotice></div>}
          {categoryQuery.error && <ErrorNotice>{errorMessage(categoryQuery.error)}</ErrorNotice>}
          {kind === 'INCOME' && isSalaryCategory(category) && (
            <SalaryCalculator key={`${existing?.operation_id ?? 'new'}-${categoryId}`} onApply={(amount) => setValue('amount', kopecksToInput(amount), { shouldDirty: true, shouldValidate: true })} />
          )}
          <Field label="Комментарий" error={errors.comment?.message}>
            <textarea className="min-h-20 w-full resize-y rounded-xl border border-stone-200 bg-white p-3 text-sm outline-none focus:border-teal-700 focus:ring-3 focus:ring-teal-700/10" placeholder="Например, аренда квартиры" {...register('comment')} />
          </Field>
          {!existing && <div className="grid gap-3">
            <Field label="Состояние">
              <Select value={!future && asFact ? 'CONFIRMED' : 'PLANNED'} onChange={(event) => setAsFact(event.target.value === 'CONFIRMED')}>
                <option value="PLANNED">План</option>
                {!future && <option value="CONFIRMED">Факт — уже исполнено</option>}
              </Select>
            </Field>
            {future && <p className="text-xs text-stone-500">Будущая операция сохраняется как план.</p>}
            {!future && !asFact && date < today() && <p className="text-sm text-stone-700">Для записи в историю выберите «Факт — уже исполнено». План сам по себе не меняет остаток.</p>}
            {purchase && <FactFields scheduledDate={date} effectiveTime={retry?.action === 'create' && retry.fact
              ? moscowDateTime(new Date(retry.fact.effective_at)) : effectiveTime} onTimeChange={value => {
              timeChosen.current = true
              setEffectiveTime(value)
              setValidationError('')
            }} expense={kind === 'EXPENSE' && !goalId} countsTowardBudget={budget} onBudgetChange={setBudget} />}
          </div>}
          {draft && source && state && <PlanForecast forecast={preview} goal={source} draft={draft} date={state.financial_date} />}
          {showEffects && purchase && <FactConsequences kind={kind} amount={amount} goalId={selectedGoalId}
            effectiveTime={effectiveTime} countsTowardBudget={budget} state={savings.isFetching ? undefined : state} />}
        </fieldset>
        {!existing && (offline || queuedRetry) && <p role="status" className="rounded-xl bg-amber-50 p-3 text-sm text-amber-950">
          {offlineUnavailable ? 'Для автономной записи сначала подключитесь к серверу и обновите данные профиля.'
            : queuedRetry ? 'Операция сохранена на устройстве. Можно закрыть форму и проверить очередь синхронизации.'
            : 'Операция останется на этом устройстве до подключения. Баланс и календарь обновятся после синхронизации.'}
        </p>}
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
          : <Button type="submit" className="sm:ml-auto" disabled={pending || stale || unavailable || waitingForSource || offlineUnavailable}><Save size={17} />{pending ? 'Сохраняем…' : !existing && offline ? 'Сохранить на устройстве' : 'Сохранить'}</Button>}
      </form>
    </Modal>
  )
}

function EstimateFields({ form, onDateChange }: { form: UseFormReturn<FormData>; onDateChange: (date: string) => void }) {
  const { register, watch, formState: { errors } } = form
  const data = watch()
  const { amountRange, dateRange, date } = data
  const canRange = allowsRanges(data)
  const variable = canRange && amountRange
  const period = canRange && dateRange
  return (
    <fieldset className="grid min-w-0 grid-cols-1 gap-3">
      <legend className="sr-only">Сумма и дата операции</legend>
      {canRange && <div className="flex flex-wrap gap-x-5 rounded-xl bg-stone-100 px-3 text-sm font-medium text-stone-800">
        <label className="flex min-h-11 cursor-pointer items-center gap-2">
          <input type="checkbox" className="size-4 accent-teal-800" {...register('amountRange', { deps: 'amountMin' })} />
          Диапазон суммы
        </label>
        <label className="flex min-h-11 cursor-pointer items-center gap-2">
          <input type="checkbox" className="size-4 accent-teal-800" {...register('dateRange', { deps: 'dateTo' })} />
          Период
        </label>
      </div>}
      <div className="grid grid-cols-1 items-start gap-3 sm:grid-cols-2">
        <div className={variable ? 'grid grid-cols-2 items-start gap-2 sm:col-span-2' : 'min-w-0'}>
          {variable && <Field label="Сумма от, ₽" error={errors.amountMin?.message}>
            <Input inputMode="decimal" placeholder="1 300" aria-invalid={!!errors.amountMin} {...register('amountMin')} />
          </Field>}
          <Field label={variable ? 'Сумма до, ₽' : 'Сумма, ₽'} error={errors.amount?.message}>
            <Input inputMode="decimal" placeholder={variable ? '1 800' : '2 500'} autoFocus aria-invalid={!!errors.amount} {...register('amount', { deps: 'amountMin' })} />
          </Field>
        </div>
        <div className={period ? 'grid grid-cols-1 items-start gap-2 min-[380px]:grid-cols-2 sm:col-span-2' : 'min-w-0'}>
          <Field label={period ? 'Начало периода' : 'Дата операции'} error={errors.date?.message}>
            <Input className="min-w-0 px-2" type="date" min={firstCalendarDate} max="9999-12-31" aria-invalid={!!errors.date}
              {...register('date', { deps: 'dateTo', onChange: event => onDateChange(event.target.value) })} />
          </Field>
          {period && <Field label="Конец периода" error={errors.dateTo?.message}>
            <Input className="min-w-0 px-2" type="date" min={date > firstCalendarDate ? date : firstCalendarDate} max="9999-12-31" aria-invalid={!!errors.dateTo} {...register('dateTo')} />
          </Field>}
        </div>
      </div>
    </fieldset>
  )
}

function RangeSummary({ data, fromGoal, financialDate }: { data: FormData; fromGoal: boolean; financialDate: string }) {
  const maximum = formatMoney({ amount: parseRubles(data.amount), currency: 'RUB' })
  const overdue = isOverdue({ scheduled_date: data.date, date_to: data.dateRange ? data.dateTo : undefined }, financialDate)
  return (
    <p role="status" className="rounded-xl bg-teal-50 p-3 text-sm text-teal-950 wrap-anywhere">
      {fromGoal && data.necessity === 'OPTIONAL'
        ? 'Необязательный расход не уменьшит прогноз цели.'
        : !fromGoal && overdue
          ? 'Срок прошёл. Прогноз свободных денег не учитывает этот расход.'
          : <>В прогнозе с {formatDate(data.date)} один раз учтём <strong>{maximum}</strong>.</>}
      {' '}Фактический остаток не изменится.
    </p>
  )
}
