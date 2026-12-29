import { useQuery } from '@tanstack/react-query'
import { apiRequest } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { savingsStateSchema } from '../../api/savings'
import { operationsCalendarSchema } from '../../api/schemas'
import { Button, ErrorNotice, Modal } from '../../components/ui'
import { formatDate } from '../../lib/dates'
import { planDates, planPrice } from '../../lib/planRange'
import { formatMoney } from '../../lib/money'

// Read only the affected day and balances. Never replay an abandoned POST.
export function CheckPrevious({ date, cancel, checked }: { date: string; cancel: () => void; checked: () => void }) {
  const session = useSession()
  const query = useQuery({
    queryKey: [...queryKeys.session(session.sessionId), 'check-previous', date],
    retry: false, gcTime: 0, refetchOnMount: 'always', networkMode: 'always',
    queryFn: async ({ signal }) => {
      const [calendar, state] = await Promise.all([
        apiRequest(`/calendar?view=operations&from=${date}&to=${date}`, operationsCalendarSchema, { signal, session }),
        apiRequest('/savings/state', savingsStateSchema, { signal, session }),
      ])
      if (state.revision !== calendar.version || calendar.days[0]?.date !== date) throw new Error('Stale calendar')
      return { state, items: calendar.days[0].events }
    },
  })
  const data = !query.isFetching && !query.error && query.data
  return <Modal open title="Проверьте предыдущую запись" onClose={cancel}>
    <div className="grid gap-3 text-sm wrap-anywhere">
      <p>Ответ на предыдущую команду потерян. Если операция за {formatDate(date)} уже в календаре, повторно вводить её не нужно.</p>
      {query.isFetching && <p role="status">Обновляем календарь и остатки…</p>}
      {query.error && <ErrorNotice>Не удалось сверить данные. <Button type="button" onClick={() => void query.refetch()}>Обновить данные</Button></ErrorNotice>}
      {data && <>
        {data.items.length === 0 && <p>На эту дату операций нет.</p>}
        <ul>{data.items.map(item => <li key={item.operation_id}>
          {{ CONFIRMED: 'Факт', PLANNED: 'План', CANCELLED: 'Отменено' }[item.status]} · {item.comment || (item.kind === 'INCOME' ? 'Доход' : 'Расход')} · {item.status === 'CONFIRMED' ? formatMoney(item.amount) : planPrice(item)}
          {item.date_to && item.status !== 'CONFIRMED' && ' · ' + planDates(item)}
        </li>)}</ul>
        <p>Свободно сейчас · {data.state.free ? formatMoney(data.state.free) : 'остаток неизвестен'}</p>
        <ul>{data.state.goals.map(goal => <li key={goal.id}>{goal.name} · {formatMoney(goal.balance)}</li>)}</ul>
      </>}
      <Button type="button" variant="secondary" onClick={cancel}>Вернуться к календарю</Button>
      {data && <Button type="button" onClick={checked}>Сверил, продолжить ввод</Button>}
    </div>
  </Modal>
}
