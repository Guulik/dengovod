import { describe, expect, it } from 'vitest'
import { eventTitle } from './eventTitle'
import type { Category } from '../api/schemas'

describe('one title rule for stored occurrence snapshots', () => {
  const category: Category = { id: 'salary', name: 'Переименованная категория', kind: 'INCOME', is_default: true, system_code: 'SALARY' }
  const snapshot = { kind: 'INCOME' as const, category_id: 'salary', comment: '' }
  it('labels SALARY income without storing a generated comment', () => {
    expect(eventTitle(snapshot, [category])).toBe('Зарплата')
    expect(snapshot.comment).toBe('')
    expect(eventTitle({ ...snapshot, comment: '  ' }, [category])).toBe('Зарплата')
    expect(eventTitle({ ...snapshot, comment: 'Аванс' }, [category])).toBe('Аванс')
  })
  it('never uses an editable series, user category names or expense metadata', () => {
    expect(eventTitle({ ...snapshot, kind: 'EXPENSE' }, [category])).toBe('Без комментария')
    expect(eventTitle(snapshot, [{ ...category, name: 'Зарплата', system_code: null }])).toBe('Без комментария')
    expect(eventTitle(snapshot)).toBe('Без комментария')
    expect(eventTitle({ ...snapshot, category_id: 'other' }, [category])).toBe('Без комментария')
  })
})
