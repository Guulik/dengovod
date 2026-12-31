import type { SavingsCommand } from '../savings/useSavingsCommand'

export function confirmClose(dirty: boolean, command: SavingsCommand) {
  if (!command.repeat) return !dirty || window.confirm('Закрыть форму и потерять несохранённые изменения?')
  if (!window.confirm('Результат неизвестен. Закрыть без повтора и сверить остатки?')) return false
  void command.refresh()
  return true
}
