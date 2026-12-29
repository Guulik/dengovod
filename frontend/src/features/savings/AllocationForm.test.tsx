import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { deferred } from '../../test/fixtures'
import { AllocationForm, type AllocationFormProps, type AllocationSnapshot } from './AllocationForm'

const rent = { id: 'rent', name: 'Аренда', balance: 0 }
const phone = { id: 'phone', name: 'Айфончик', balance: 0 }
const archived = { id: 'old', name: 'Архив', balance: 0, archived: true }
const initial = { free: 10_000_000, goals: [rent, phone, archived] }
const max = Number.MAX_SAFE_INTEGER

function setup(snapshot: AllocationSnapshot = initial) {
  const onConfirm = vi.fn<AllocationFormProps['onConfirm']>().mockResolvedValue(undefined)
  const view = (data: AllocationSnapshot) => <AllocationForm snapshot={data} onConfirm={onConfirm} />
  const { rerender } = render(view(snapshot))
  return { onConfirm, refresh: (next: AllocationSnapshot) => rerender(view(next)) }
}

const button = (name: string | RegExp) => screen.getByRole('button', { name })
const select = (index = 0) => screen.getAllByRole('combobox')[index]
const input = (index = 0) => screen.getAllByRole('textbox')[index]
const change = (field: HTMLElement, value: string) => fireEvent.change(field, { target: { value } })
const review = () => fireEvent.click(button('Проверить'))
const confirm = () => fireEvent.click(button(/^Распределить /))
function enter(value: string, goal = rent.id, index = 0) {
  change(select(index), goal)
  change(input(index), value)
}

describe('Распределение свободных денег', () => {
  it('шаблон подставляет копейки, не проводит перевод и допускает разовую правку', async () => {
    const submit = vi.fn().mockResolvedValue(true)
    render(<AllocationForm snapshot={initial} onConfirm={submit} renderTemplate={fill =>
      <button type="button" onClick={() => fill([{ goal_id: rent.id, amount: 1500001 }, { goal_id: phone.id, amount: 9000000 }])}>Шаблон</button>} />)
    fireEvent.click(button('Шаблон'))
    expect(select()).toHaveFocus()
    expect(button('Проверить')).toBeDisabled()
    expect(screen.queryByText('Шаблон')).toBeNull()
    change(input(1), '10000')
    review()
    expect(submit).not.toHaveBeenCalled()
    await act(async () => confirm())
    expect(submit).toHaveBeenCalledWith([{ goal_id: rent.id, amount: 1500001 }, { goal_id: phone.id, amount: 1000000 }])
  })

  it('показывает итог по обеим целям и трём остаткам, позволяет исправить и отправляет один пакет', async () => {
    const { onConfirm } = setup()
    const request = deferred<void>()
    onConfirm.mockReturnValueOnce(request.promise)
    enter('30 000')
    fireEvent.click(button('Ещё цель'))
    expect(select(1)).toHaveFocus()
    expect(within(select(1)).getByRole('option', { name: /Аренда/ })).toBeDisabled()
    expect(screen.queryByRole('option', { name: /Архив/ })).not.toBeInTheDocument()
    enter('20000', phone.id, 1)
    expect(screen.getByText(/Останется свободно/)).toHaveTextContent('Останется свободно 50 000 ₽')
    review()
    expect(screen.getByRole('heading')).toHaveFocus()
    expect(screen.getByText('Аренда').parentElement).toHaveTextContent('0 ₽ → 30 000 ₽')
    expect(screen.getByText('Айфончик').parentElement).toHaveTextContent('0 ₽ → 20 000 ₽')
    expect(screen.getByText('Свободно сейчас').parentElement).toHaveTextContent('100 000 ₽ → 50 000 ₽')
    expect(screen.getByText('В целях').parentElement).toHaveTextContent('0 ₽ → 50 000 ₽')
    expect(screen.getByText('Всего денег').parentElement).toHaveTextContent('100 000 ₽ → 100 000 ₽')
    fireEvent.click(button('Исправить'))
    expect(input()).toHaveValue('30 000')
    change(input(1), '20 000,01')
    review()
    expect(onConfirm).not.toHaveBeenCalled()
    const submit = button(/^Распределить 50\s000,01\s₽$/)
    act(() => {
      submit.click()
      submit.click()
    })
    expect(button('Исправить')).toBeDisabled()
    expect(button('Отправляем…')).toBeDisabled()
    fireEvent.click(button('Отправляем…'))
    expect(onConfirm).toHaveBeenCalledTimes(1)
    expect(onConfirm).toHaveBeenCalledWith([
      { goal_id: rent.id, amount: 3_000_000 }, { goal_id: phone.id, amount: 2_000_001 },
    ])
    await act(async () => request.resolve())
    expect(input()).toHaveValue('')
    expect(button('Проверить')).toBeDisabled()
  })

  it('удаляет только выбранную строку, возвращает фокус и освобождает цель', () => {
    setup()
    enter('35')
    fireEvent.click(button('Ещё цель'))
    enter('42', phone.id, 1)
    fireEvent.click(button(/Удалить строку.*Аренда/))
    expect(select()).toHaveFocus()
    expect(select()).toHaveValue(phone.id)
    expect(input()).toHaveValue('42')
    expect(screen.getByRole('option', { name: /Аренда/ })).toBeEnabled()
    review()
    expect(button(/^Распределить 42\s₽$/)).toBeEnabled()
  })

  it('отклоняет превышение на копейку и принимает весь остаток', async () => {
    const { onConfirm } = setup({ ...initial, free: 100 })
    enter('0,60')
    fireEvent.click(button('Ещё цель'))
    enter('0.41', phone.id, 1)
    expect(screen.getByRole('alert')).toHaveTextContent('Не хватает 0,01 ₽')
    expect(button('Проверить')).toBeDisabled()
    change(input(1), '0,40')
    review()
    expect(screen.getByText('Свободно сейчас').parentElement).toHaveTextContent('1 ₽ → 0 ₽')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    await act(async () => { confirm() })
    expect(onConfirm).toHaveBeenCalledWith([{ goal_id: rent.id, amount: 60 }, { goal_id: phone.id, amount: 40 }])
  })

  it('сохраняет обе строки после отказа, даже если снимок обновился во время отправки', async () => {
    const { onConfirm, refresh } = setup()
    const request = deferred<void>()
    onConfirm.mockReturnValueOnce(request.promise)
    enter('1')
    fireEvent.click(button('Ещё цель'))
    enter('2,12', phone.id, 1)
    review()
    confirm()
    refresh({ ...initial, free: 200 })
    expect(screen.getByRole('status')).toHaveTextContent('Отправляем')
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    await act(async () => request.reject(new Error('rejected')))
    expect(screen.getByText(/Не удалось подтвердить/)).toHaveFocus()
    expect(input()).toHaveValue('1')
    expect(input(1)).toHaveValue('2,12')
    expect(select(1)).toHaveValue(phone.id)
    expect(button('Проверить')).toBeDisabled()
    change(input(1), '1')
    review()
    expect(onConfirm).toHaveBeenCalledTimes(1)
    await act(async () => { confirm() })
    expect(onConfirm).toHaveBeenLastCalledWith([{ goal_id: rent.id, amount: 100 }, { goal_id: phone.id, amount: 100 }])
  })

  it.each([
    [{ ...initial, free: 0 }, /положительный остаток/],
    [{ free: 100, goals: [archived] }, /создайте активную цель/],
  ] as const)('показывает отказ и сохраняет черновик при блокировке формы, вариант %#', async (blocked, reason) => {
    const original = { ...initial, free: 100 }
    const { onConfirm, refresh } = setup(original)
    const request = deferred<void>()
    onConfirm.mockReturnValueOnce(request.promise)
    enter('0,60')
    fireEvent.click(button('Ещё цель'))
    enter('0,40', phone.id, 1)
    review()
    confirm()
    refresh(blocked)
    await act(async () => request.reject(new Error('rejected')))
    expect(screen.getByText(reason)).toBeInTheDocument()
    expect(screen.getByText(/Не удалось подтвердить/)).toHaveFocus()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    refresh(original)
    expect(select()).toHaveValue(rent.id)
    expect(input()).toHaveValue('0,60')
    expect(select(1)).toHaveValue(phone.id)
    expect(input(1)).toHaveValue('0,40')
    expect(onConfirm).toHaveBeenCalledTimes(1)
  })

  it.each([0, 1])('после проверки фокусирует недоступную цель в строке с индексом %i', index => {
    const { refresh, onConfirm } = setup()
    enter('1')
    fireEvent.click(button('Ещё цель'))
    expect(select(1)).toHaveFocus()
    enter('2', phone.id, 1)
    review()
    refresh({ ...initial, goals: initial.goals.map((g, i) => i === index ? { ...g, archived: true } : g) })
    expect(select(index)).toHaveFocus()
    expect(select(index)).toBeInvalid()
    expect(select(index)).toHaveAccessibleDescription('Цель недоступна. Нажмите «Удалить строку».')
    expect(button('Проверить')).toBeDisabled()
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('сбрасывает проверку при изменении данных, в том числе после возврата прежних сумм', () => {
    const { refresh, onConfirm } = setup()
    enter('30')
    review()
    refresh(structuredClone(initial))
    expect(button(/^Распределить 30\s₽$/)).toBeEnabled()
    refresh({ ...initial, free: 5000 })
    expect(screen.getByRole('alert')).toHaveTextContent('Данные изменились')
    refresh(initial)
    expect(screen.queryByRole('button', { name: /^Распределить / })).not.toBeInTheDocument()
    expect(input()).toHaveValue('30')
    review()
    refresh({ ...initial, goals: [{ ...rent, balance: -10 }, phone] })
    expect(button('Проверить')).toBeEnabled()
    review()
    refresh({ ...initial, goals: [{ ...rent, archived: true }, phone] })
    expect(select()).toHaveFocus()
    expect(select()).toHaveAccessibleDescription('Цель недоступна. Выберите другую.')
    expect(button('Проверить')).toBeDisabled()
    change(select(), phone.id)
    expect(input()).toHaveValue('30')
    expect(button('Проверить')).toBeEnabled()
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it.each([null, 0, -1])('объясняет блокировку при свободном остатке %s', free => {
    setup({ ...initial, free })
    expect(screen.getByText(free === null ? /сверьте остаток/ : /положительный остаток/)).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('не предлагает архивные цели при отсутствии активных', () => {
    setup({ free: 1, goals: [archived] })
    expect(screen.getByText(/создайте активную цель/)).toBeInTheDocument()
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
  })

  it('направляет фокус на сообщение об отказе даже без обновления снимка', async () => {
    const { onConfirm } = setup()
    onConfirm.mockRejectedValueOnce(new Error('rejected'))
    enter('1')
    fireEvent.click(button('Ещё цель'))
    enter('2', phone.id, 1)
    review()
    confirm()
    expect(await screen.findByText(/Не удалось подтвердить/)).toHaveFocus()
    expect(input(1)).toHaveValue('2')
  })

  it('связывает подсказку с пустым выбором после ухода из поля', () => {
    setup()
    change(input(), '1')
    fireEvent.blur(select())
    expect(select()).toHaveAccessibleName('Цель 1')
    expect(select()).toHaveAccessibleDescription('Выберите цель')
    expect(select()).toHaveAttribute('aria-invalid', 'true')
    expect(button('Проверить')).toBeDisabled()
    change(select(), rent.id)
    expect(select()).not.toHaveAccessibleDescription()
    expect(button('Проверить')).toBeEnabled()
  })

  it('различает превышение диапазона и точность меньше копейки', () => {
    setup({ ...initial, free: max })
    enter('90 071 992 547 409,92')
    expect(screen.getByText(/Сумма вне допустимого диапазона/)).toHaveTextContent('90 071 992 547 409,91 ₽')
    expect(button('Проверить')).toBeDisabled()
    change(input(), '1,001')
    expect(screen.getByText(/с точностью до копейки/)).toBeInTheDocument()
  })

  it('проверяет выбор цели, пустую сумму и формат без округления', () => {
    setup()
    change(input(), '1')
    expect(button('Проверить')).toBeDisabled()
    enter('')
    fireEvent.blur(input())
    expect(screen.getByText('Введите сумму')).toBeInTheDocument()
    for (const value of ['0', '-1', '0,001', '1e3', '90071992547409,92']) {
      change(input(), value)
      expect(input()).toBeInvalid()
      expect(button('Проверить')).toBeDisabled()
    }
  })

  it('проверяет переполнение пакета, отдельной цели и общего итога', () => {
    const { refresh } = setup({ ...initial, free: max })
    enter('90071992547409,91')
    expect(button('Проверить')).toBeEnabled()
    fireEvent.click(button('Ещё цель'))
    enter('0,01', phone.id, 1)
    expect(screen.getByRole('alert')).toHaveTextContent('Сумма распределения слишком велика')
    expect(button('Проверить')).toBeDisabled()
    refresh({ free: max, goals: [{ ...rent, balance: max }, { ...phone, balance: -max }] })
    expect(screen.getByText('Остаток цели слишком велик')).toBeInTheDocument()
    expect(button('Проверить')).toBeDisabled()
    refresh({ free: max, goals: [{ ...rent, balance: 1 }] })
    expect(screen.getByRole('alert')).toHaveTextContent('вне допустимого диапазона')
  })

  it('сохраняет копейку и знак при взаимном погашении больших остатков', () => {
    setup({ free: 1, goals: [
      { ...rent, balance: max }, { id: 'third', name: 'Резерв', balance: 2 }, { ...phone, balance: -max },
    ] })
    enter('0,01', phone.id)
    review()
    expect(screen.getByText('Айфончик').parentElement).toHaveTextContent('минус −90 071 992 547 409,91 ₽ → минус −90 071 992 547 409,9 ₽')
    expect(screen.getByText('В целях').parentElement).toHaveTextContent('0,02 ₽ → 0,03 ₽')
    expect(screen.getByText('Всего денег').parentElement).toHaveTextContent('0,03 ₽ → 0,03 ₽')
  })
})
