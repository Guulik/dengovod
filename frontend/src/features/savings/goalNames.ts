import type { SavingsGoal } from '../../api/savings'

// The server owns uniqueness. A Unicode case-insensitive literal matches simple case folding.
export function sameName(name: string, other: string) {
  return new RegExp('^' + name.trim().replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$', 'iu').test(other.trim())
}

export function goalLabel(goal: SavingsGoal, goals: SavingsGoal[]) {
  if (!goals.some(other => other.id !== goal.id && sameName(goal.name, other.name))) return goal.name
  return `${goal.name} · ${goal.id}`
}
