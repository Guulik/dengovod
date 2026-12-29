import { useEffect, useState, useSyncExternalStore } from 'react'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { currentSession, isCurrentSession } from '../api/session'
import { queryKeys } from '../api/hooks'
import { dismissRejection, observeQueue, readQueue, syncQueue } from '../api/outbox'
import { categoriesSchema } from '../api/schemas'
import { snapshotRequest, snapshotTime } from '../api/snapshots'
import { Button } from '../components/ui'
import { formatMoney } from '../lib/money'
import { formatDate, moscowDateTime } from '../lib/dates'
import { budgetScope, resetVerification, storageFailure, storedScope, useBudgetStatus } from './budgetIdentity'
import { usePwaState } from './state'
import { useUpdateBlocker } from './updateGuard'

function updateTimes(client: QueryClient, offline: boolean) {
  const stamps = new Set<string>()
  const keys = queryKeys.session(currentSession().sessionId)
  for (const query of client.getQueryCache().findAll({ queryKey: keys, type: 'active' })) {
    const time = snapshotTime(query.state.data, offline)
    if (!time || query.state.error) continue
    const kind = String(query.queryKey[2])
    const title = query.queryKey[5] === 'operations' ? 'Календарь без итогов'
      : ({ balance: 'Остаток', forecast: 'Прогноз', calendar: 'Календарь' } as Record<string, string>)[kind]
    if (!title) continue
    const date = moscowDateTime(new Date(time))
    stamps.add(title + ' · ' + date.slice(0, 10).split('-').reverse().join('.') + ' ' + date.slice(11, 16))
  }
  return [...stamps].join('  /  ')
}

type Queue = Awaited<ReturnType<typeof readQueue>>
export function OfflineBudget() {
  const client = useQueryClient()
  const cache = client.getQueryCache()
  const offline = usePwaState(state => state.offline)
  const { identityError, storageError, datasetChanged } = useBudgetStatus()
  const [queue, setQueue] = useState<Queue>()
  const [busy, setBusy] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const times = useSyncExternalStore(cache.subscribe, () => updateTimes(client, offline))
  useUpdateBlocker(busy)

  // The network event can arrive while the queue effect is being restarted.
  // Observe the actual store transition once, even if React batches both renders.
  useEffect(() => usePwaState.subscribe((state, previous) => {
    if (previous.offline && !state.offline) {
      resetVerification()
      setAttempt(value => value + 1)
    }
  }), [])

  useEffect(() => {
    const session = currentSession()
    const controller = new AbortController()
    let stopped = false
    let revision = 0
    const active = () => !stopped && isCurrentSession(session)
    async function refreshQueue() {
      if (!active()) return
      const scope = storedScope(session)
      if (!scope) return
      const current = ++revision
      try {
        const result = await readQueue(session, scope)
        if (active() && current === revision) setQueue(result)
      } catch { if (active()) storageFailure() }
    }
    async function refreshData() {
      if (!isCurrentSession(session)) return
      await client.invalidateQueries({ queryKey: queryKeys.session(session.sessionId) })
    }
    async function start() {
      const scope = await budgetScope(session)
      if (!scope || !active()) return
      await refreshQueue()
      if (!offline && active() && !useBudgetStatus.getState().identityError) {
        // Warm only the offline copy. An editor must fetch its own live options.
        void snapshotRequest('/categories', categoriesSchema, { session, signal: controller.signal }).catch(() => undefined)
        setBusy(true)
        if (attempt > 0) await refreshData()
        await syncQueue(session, scope, refreshData)
      }
    }
    const stop = observeQueue(() => void refreshQueue(), () => void refreshData())
    void start().catch(() => { if (active()) storageFailure() })
      .finally(() => { if (active()) setBusy(false) })
    return () => {
      stopped = true
      controller.abort()
      stop()
    }
  }, [client, offline, attempt])

  function retry() {
    resetVerification()
    setAttempt(value => value + 1)
  }
  function dismiss(id: string) {
    const session = currentSession()
    const scope = storedScope(session)
    if (scope && window.confirm('Убрать отклонённую запись с устройства? Операции на сервере не изменятся.')) {
      void dismissRejection(session, scope, id).catch(storageFailure)
    }
  }

  const entries = queue?.entries ?? []
  if (!datasetChanged && !times && !storageError && !identityError && !entries.length && !queue?.incompatible && !queue?.changed) return null
  return <aside aria-label="Данные на устройстве" className="border-b border-amber-200 bg-amber-50 text-amber-950">
    <div className="mx-auto grid max-w-[1480px] gap-2 px-4 py-3 text-sm wrap-anywhere sm:px-6">
      {times && <p role="status"><strong>Сохранённые данные могут устареть.</strong> Последнее обновление по Москве. {times}</p>}
      {storageError && <p role="alert">Хранилище устройства недоступно. Проверьте свободное место и разрешения сайта. Не очищайте данные до проверки очереди.</p>}
      {identityError && <p role="alert">Не удалось проверить профиль и базу. Синхронизация приостановлена.</p>}
      {queue?.incompatible && <p role="alert">Есть записи неизвестного формата. Обновите приложение. Они остаются на устройстве.</p>}
      {(datasetChanged || queue?.changed) && <div className="flex flex-wrap items-center gap-2">
        <p role="alert">База изменилась. {datasetChanged && 'Прежние формы закрыты. Сверьте календарь перед повторным вводом. '}
          {queue?.changed && 'Записи из прежней базы сохранены отдельно. Проверьте набор данных с владельцем сервера.'}</p>
        {datasetChanged && <Button type="button" variant="secondary" onClick={() => useBudgetStatus.setState({ datasetChanged: false })}>Понятно</Button>}
      </div>}
      {entries.length > 0 && <>
        <p role="status"><strong>Операции на устройстве · {entries.length}</strong> Выход сохранит очередь для этого профиля. Очистка данных сайта удалит её.</p>
        <ul className="grid gap-2">{entries.map(({ body, status, reason }) => <li key={body.command_id} className="rounded-xl bg-white px-3 py-2">
          <p>{body.plan.kind === 'EXPENSE' ? 'Расход' : 'Доход'} · {body.fact ? 'Факт' : 'План'} · {formatMoney(body.plan.amount)} · {formatDate(body.plan.date)}
            {body.fact && ' · исполнено ' + moscowDateTime(new Date(body.fact.effective_at)).replace('T', ' ') + ' МСК'}
            {body.plan.comment && ' · ' + body.plan.comment}</p>
          {status === 'rejected'
            ? <><p>{reason === 'VALIDATION_ERROR' ? 'Проверьте данные и создайте исправленную операцию.' : 'Сервер отклонил операцию. Сверьте календарь и источник оплаты.'}</p>
              <Button type="button" variant="ghost" onClick={() => dismiss(body.command_id)}>Убрать отклонённую запись</Button></>
            : <p>{status === 'unknown' && 'Результат неизвестен. '}Ожидает синхронизации</p>}
        </li>)}</ul>
      </>}
      {!offline && (identityError || times || entries.some(item => item.status !== 'rejected')) &&
        <Button className="justify-self-start" type="button" variant="secondary" disabled={busy} onClick={retry}>
          {busy ? 'Синхронизация…' : 'Повторить синхронизацию'}
        </Button>}
    </div>
  </aside>
}
