import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '../../stores/authStore'
import { useBudgetStatus } from '../../pwa/budgetIdentity'
import { deferred, userA, userB } from '../../test/fixtures'
import { PurchaseTemplates } from './PurchaseTemplates'
import { accessTemplates, applyChange } from './storage'
import { emptyPurchase, purchaseFields, templateSchema, templateValues, type Draft } from './templates'

vi.mock('./storage', async importOriginal => ({
  ...await importOriginal<typeof import('./storage')>(),
  accessTemplates: vi.fn(),
}))

const dataset = '33333333-3333-4333-8333-333333333333'
const scope = { owner: userA.id, dataset }
const draft: Draft = {
  kind: 'EXPENSE', amount: '', categoryId: '', necessity: 'REQUIRED', comment: '', amountRange: false, dateRange: false,
}
const coffee = templateSchema.parse({
  id: crypto.randomUUID(), revision: crypto.randomUUID(), name: 'Кофе', amount: 18050,
  categoryId: '', necessity: 'OPTIONAL', comment: 'Капучино',
})
const list = { scope, items: [coffee] }
const read = vi.mocked(accessTemplates)
const open = () => fireEvent.click(screen.getByRole('button', { name: 'Шаблоны покупок' }))
const select = async () => fireEvent.change(await screen.findByLabelText('Выберите шаблон'), { target: { value: coffee.id } })

beforeEach(() => {
  useAuthStore.getState().setAuth('test', userA)
  useAuthStore.setState({ dataset })
  vi.stubGlobal('indexedDB', {})
  read.mockReset().mockResolvedValue(list)
})
afterEach(() => {
  vi.unstubAllGlobals()
  useAuthStore.getState().logout()
})

describe('Шаблоны покупок', () => {
  it('из формы берёт только четыре поля и проверяет границы суммы', () => {
    const filled = { ...draft, date: '2027-01-01', asFact: true, goalId: dataset, amount: '180,50' }
    expect(templateValues(filled, [])).toEqual({ amount: 18050, categoryId: '', comment: '', necessity: 'REQUIRED' })
    expect(templateValues({ ...draft, amount: '90071992547409,91' }, [])?.amount).toBe(Number.MAX_SAFE_INTEGER)
    for (const amount of ['0', '-1', '0,001', '90071992547409,92']) {
      expect(templateValues({ ...draft, amount }, [])).toBeNull()
    }
    expect(templateValues({ ...filled, amountRange: true }, [])).toBeNull()
    expect(templateValues({ ...filled, dateRange: true }, [])).toBeNull()
    expect(templateValues({ ...filled, categoryId: dataset }, [{ id: dataset, name: 'Доход', kind: 'INCOME' }])).toBeNull()
    expect(templateSchema.safeParse({ ...coffee, asFact: true }).success).toBe(false)
  })

  it('не перезаписывает непустые поля и диапазоны', () => {
    expect(emptyPurchase(draft)).toBe(true)
    for (const field of [{ amount: '0' }, { comment: 'мой' }, { categoryId: dataset }, { necessity: 'OPTIONAL' },
      { amountRange: true }, { dateRange: true }, { kind: 'INCOME' }] as Partial<Draft>[]) {
      expect(emptyPurchase({ ...draft, ...field })).toBe(false)
    }
  })

  it('не перезаписывает новое решение и не воскрешает удалённое из другой вкладки', () => {
    const next = { ...coffee, name: 'Утро', revision: crypto.randomUUID() }
    const update = { action: 'update' as const, previous: coffee, value: next }
    expect(applyChange([coffee], update)).toEqual([next])
    expect(() => applyChange([next], update)).toThrow()
    expect(() => applyChange([], update)).toThrow()
    expect(() => applyChange([next], { action: 'delete', previous: coffee })).toThrow()
  })

  it('подставляет только по команде, не отправляет форму по Enter или кнопкой', async () => {
    const apply = vi.fn()
    const submit = vi.fn()
    render(<form onSubmit={e => { e.preventDefault(); submit() }}>
      <PurchaseTemplates draft={draft} categories={[]} onApply={apply} />
    </form>)
    open()
    await select()
    expect(apply).not.toHaveBeenCalled()
    expect(fireEvent.keyDown(screen.getByLabelText('Название шаблона'), { key: 'Enter' })).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: 'Подставить в расход' }))
    expect(await screen.findByText(/Проверьте покупку/)).toBeVisible()
    expect(apply).toHaveBeenCalledExactlyOnceWith({ amount: '180,5', categoryId: '', comment: 'Капучино', necessity: 'OPTIONAL' })
    expect(submit).not.toHaveBeenCalled()
    expect(read).toHaveBeenCalledTimes(2)
  })

  it.each(['изменён', 'удалён'])('обновляет список без подстановки, если шаблон %s в другой вкладке', async reason => {
    const apply = vi.fn()
    const updated = { ...coffee, revision: crypto.randomUUID(), amount: 21000 }
    read.mockResolvedValueOnce(list).mockResolvedValueOnce({ scope, items: reason === 'изменён' ? [updated] : [] })
    render(<PurchaseTemplates draft={draft} categories={[]} onApply={apply} />)
    open()
    await select()
    fireEvent.click(screen.getByText('Подставить в расход'))
    expect(await screen.findByText(new RegExp('Шаблон ' + reason))).toBeVisible()
    expect(apply).not.toHaveBeenCalled()
    expect(screen.getByText('Шаблоны покупок')).toHaveFocus()
    expect(screen.queryByText('Подставить в расход')).not.toBeInTheDocument()
    if (reason === 'изменён') expect(screen.getByLabelText('Выберите шаблон')).toHaveTextContent('210')
    else expect(screen.queryByLabelText('Выберите шаблон')).not.toBeInTheDocument()
  })

  it.each(['ввод', 'категория', 'профиль', 'набор', 'закрытие'])('проверяет актуальную форму после ожидания — %s', async reason => {
    const apply = vi.fn()
    const late = deferred<typeof list>()
    const saved = { scope, items: [{ ...coffee, categoryId: dataset }] }
    const categories = [{ id: dataset, kind: 'EXPENSE' as const, name: 'Кафе' }]
    read.mockResolvedValueOnce(saved).mockReturnValueOnce(late.promise)
    const { rerender, unmount } = render(<PurchaseTemplates draft={draft} categories={categories} onApply={apply} />)
    open()
    await select()
    fireEvent.click(screen.getByText('Подставить в расход'))
    expect(read).toHaveBeenCalledTimes(2)
    if (reason === 'ввод') rerender(<PurchaseTemplates draft={{ ...draft, amount: '210' }} categories={categories} onApply={apply} />)
    if (reason === 'категория') rerender(<PurchaseTemplates draft={draft} categories={[]} onApply={apply} />)
    if (reason === 'профиль') act(() => useAuthStore.getState().setAuth('new', userB))
    if (reason === 'набор') act(() => useAuthStore.setState({ dataset: userB.id }))
    if (reason === 'закрытие') unmount()
    await act(async () => late.resolve(saved))
    expect(apply).not.toHaveBeenCalled()
  })

  it('не подставляет исчезнувшую категорию или поверх текста', async () => {
    read.mockResolvedValue({ scope, items: [{ ...coffee, categoryId: dataset }] })
    const apply = vi.fn()
    const { rerender } = render(<PurchaseTemplates draft={draft} categories={[]} onApply={apply} />)
    open()
    await select()
    expect(screen.getByText(/Проверьте категорию/)).toBeVisible()
    expect(screen.getByText('Подставить в расход')).toBeDisabled()
    rerender(<PurchaseTemplates draft={{ ...draft, comment: 'ввод' }}
      categories={[{ id: dataset, kind: 'EXPENSE', name: 'Кафе' }]} onApply={apply} />)
    expect(screen.getByText('Подставить в расход')).toBeDisabled()
    expect(apply).not.toHaveBeenCalled()
  })

  it.each(['owner', 'dataset'])('не показывает позднее чтение при смене %s', async field => {
    const late = deferred<typeof list>()
    read.mockReturnValueOnce(late.promise)
    render(<PurchaseTemplates draft={draft} categories={[]} onApply={vi.fn()} />)
    open()
    act(() => {
      if (field === 'owner') useAuthStore.getState().setAuth('test2', userB)
      else useAuthStore.setState({ dataset: userB.id })
    })
    await act(async () => late.resolve(list))
    expect(screen.queryByText(/Кофе/)).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Выберите шаблон')).not.toBeInTheDocument()
  })

  it('скрывает ранее загруженную коллекцию при ошибке проверки', async () => {
    render(<PurchaseTemplates draft={draft} categories={[]} onApply={vi.fn()} />)
    open()
    await select()
    act(() => useBudgetStatus.setState({ identityError: true }))
    expect(screen.getByText(/Шаблоны недоступны/)).toBeVisible()
    expect(screen.queryByText(/Кофе/)).not.toBeInTheDocument()
  })

  it('не обещает успех после сбоя записи', async () => {
    read.mockResolvedValueOnce(list).mockRejectedValueOnce(new Error('abort'))
    render(<PurchaseTemplates draft={{ ...draft, ...purchaseFields(coffee) }} categories={[]} onApply={vi.fn()} />)
    open()
    await select()
    fireEvent.click(screen.getByText('Обновить шаблон из формы'))
    expect(await screen.findByText(/Шаблоны недоступны/)).toBeVisible()
    expect(screen.queryByText(/Шаблон сохранён/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Кофе/)).not.toBeInTheDocument()
  })
})
