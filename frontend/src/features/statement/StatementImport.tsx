import { useQueryClient } from '@tanstack/react-query'
import { FileUp } from 'lucide-react'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { isCurrentSession } from '../../api/session'
import { Button, ErrorNotice, Modal } from '../../components/ui'
import { formatDate, moscowDateTime } from '../../lib/dates'
import { formatMoney } from '../../lib/money'
import { replaceDataset } from '../../pwa/budgetIdentity'
import { usePwaState } from '../../pwa/state'
import { useDraftGuard } from '../savings/useSavingsCommand'
import { confirmRow, importError, previewFile, verifyIdentity, type Preview } from './statement'

const pageSize = 20
const check = 'mt-0.5 size-5 shrink-0 accent-teal-800'
const note = 'text-sm text-stone-600'

export function StatementImport() {
  const session = useSession()
  return session.token ? <Launcher key={session.sessionId} /> : null
}

function Launcher() {
  const [open, setOpen] = useState(false)
  const offline = usePwaState(s => s.offline)
  return <div>
    <Button type="button" variant="secondary" onClick={() => setOpen(true)} disabled={offline}>
      <FileUp size={16} aria-hidden="true" />Импорт выписки CSV
    </Button>
    {offline && <p className={note}>Для импорта нужна сеть.</p>}
    {open && <ImportDialog close={() => setOpen(false)} offline={offline} />}
  </div>
}

function ImportDialog({ close, offline }: { close: () => void; offline: boolean }) {
  const session = useSession()
  const client = useQueryClient()
  const [file, setFile] = useState<File>()
  const [consent, setConsent] = useState(false)
  const [preview, setPreview] = useState<Preview>()
  const [selected, setSelected] = useState(new Map<string, number>())
  const [review, setReview] = useState(false)
  const [page, setPage] = useState(0)
  const [confirmed, setConfirmed] = useState(0)
  const [sending, setSending] = useState<number>()
  const [failed, setFailed] = useState<number>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const pending = useRef<AbortController | null>(null)
  const rows = preview?.rows.filter(row => !review || (row.command && selected.get(row.command.command_id) === row.line)) ?? []
  const finished = review && confirmed === rows.length
  const started = failed !== undefined || confirmed > 0
  useDraftGuard(busy || (selected.size > 0 && !finished))
  useEffect(() => () => pending.current?.abort(), [])

  const content = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const root = content.current
    if (!root) return
    // A stage transition can remove every currently focusable control.
    if (busy) root.focus({ preventScroll: true })
    else if (error) (root.querySelector<HTMLElement>('[data-retry]:enabled') ?? root).focus()
    else if (preview || document.activeElement === root || document.activeElement === document.body) {
      (root.querySelector<HTMLElement>('input:enabled,button:enabled') ?? root).focus()
    }
  }, [busy, preview, review, finished, error, offline])

  async function submit() {
    if (pending.current || offline || !file && !review || finished) return
    const controller = new AbortController()
    pending.current = controller
    setBusy(true)
    setError('')
    let line: number | undefined
    try {
      if (!preview && file && consent) {
        setPreview(await previewFile(session, controller.signal, file))
        setFile(undefined)
        setConsent(false)
      } else if (preview && review) {
        await verifyIdentity(session, controller.signal, preview.dataset_id)
        for (let i = confirmed; i < rows.length; i++) {
          const row = rows[i]
          if (!row.command) throw new Error()
          line = row.line
          setSending(line)
          setFailed(undefined)
          setPage(Math.floor(i / pageSize))
          await confirmRow(session, controller.signal, row.command)
          setConfirmed(i + 1)
        }
      }
    } catch (failure) {
      if (!isCurrentSession(session) || controller.signal.aborted) return
      if (failure instanceof ApiError && failure.code === 'DATASET_CHANGED') {
        replaceDataset(session, null)
        return
      }
      if (line !== undefined) setFailed(line)
      setError(importError(failure, line !== undefined))
    } finally {
      if (line !== undefined && isCurrentSession(session)) {
        void client.invalidateQueries({ queryKey: queryKeys.session(session.sessionId) })
      }
      pending.current = null
      setBusy(false)
      setSending(undefined)
    }
  }

  function changeReview(value: boolean) {
    setPage(0)
    setReview(value)
    setError('')
  }

  return <Modal open title="Импорт выписки CSV" wide onClose={busy ? undefined : close}>
    <div ref={content} tabIndex={-1} aria-busy={busy} className="grid min-w-0 grid-cols-1 gap-4 text-sm text-stone-800 wrap-anywhere">
      {!preview ? <>
        <p>Добавьте выполненные операции за дни до последней сверки. Вы сами выберете строки после проверки.</p>
        <div className="grid gap-2 rounded-xl bg-stone-100 p-3">
          <strong>Дата · Сумма · Описание</strong>
          <p>Разделяйте столбцы точкой с запятой или запятой. Можно добавить «Валюта» и «Статус». Удалите лишние столбцы и личные данные.</p>
          <p>Дата в формате ДД.ММ.ГГГГ или ГГГГ-ММ-ДД. Время по Москве, по умолчанию 12:00. Расходы укажите со знаком минус, доходы со знаком плюс или без знака.</p>
          <p className={note}>Рубли · UTF-8 · до 1000 записей · до 1 МиБ с учётом упаковки в JSON.</p>
        </div>
        <label className="grid min-w-0 gap-2 font-semibold">Файл CSV
          <input type="file" accept=".csv,text/csv" disabled={busy}
            className="w-full min-w-0 rounded-xl border border-stone-200 bg-white p-2 file:mr-2 file:rounded-lg file:bg-teal-50 file:p-2 file:text-teal-900"
            onChange={event => { setFile(event.target.files?.[0]); setConsent(false); setError('') }} />
        </label>
        <label className="flex items-start gap-3">
          <input className={check} type="checkbox" checked={consent} disabled={!file || busy}
            onChange={event => setConsent(event.target.checked)} />
          Разрешаю отправить весь файл на сервер этого приложения для проверки. Сама выписка не сохраняется.
        </label>
      </> : <>
        <div className="grid gap-1 rounded-xl bg-teal-50 p-3 text-teal-950">
          <strong>{review ? 'Подтверждение' : 'Выберите операции'} · {selected.size}</strong>
          <p>В историю попадут фактические операции до {formatDate(preview.anchor_date)} по Москве. Текущий остаток не изменится.</p>
          <p>Источник расходов — свободные деньги. Без категорий и целей. Не выбирайте переводы и уже внесённые операции.</p>
          {review && <p>Если вы удалили ранее импортированную операцию, повторный импорт подтвердит прежнюю запись по квитанции, но не восстановит её.</p>}
        </div>
        {rows.some(row => row.possible_duplicate) && <p className="rounded-xl bg-amber-50 p-3 text-amber-950">
          Проверьте возможные повторы. Из одинаковых строк можно выбрать одну. Отдельную покупку с теми же данными внесите вручную.
        </p>}
        <ol key={String(review) + page} aria-label="Строки выписки" className="grid max-h-[38svh] grid-cols-1 gap-2 overflow-y-auto">
          {rows.slice(page * pageSize, (page + 1) * pageSize).map(({ line, command, error, possible_duplicate }, index) => {
            const checked = command && selected.get(command.command_id) === line
            return <li key={line} className="rounded-xl border border-stone-200 bg-white p-3">
              {command ? <label className="flex items-start gap-3">
                {!review && <input type="checkbox" className={check} aria-label={'Выбрать строку ' + line}
                  checked={!!checked} disabled={!checked && selected.has(command.command_id)}
                  onChange={event => {
                    const next = new Map(selected)
                    if (event.target.checked) next.set(command.command_id, line)
                    else next.delete(command.command_id)
                    setSelected(next)
                  }} />}
                <span className="grid min-w-0 flex-1 gap-1">
                  <span className={note}>Строка {line} · {formatDate(command.plan.date)} · {moscowDateTime(new Date(command.fact.effective_at)).slice(11)}</span>
                  <strong>{command.plan.kind === 'EXPENSE' ? 'Расход −' : 'Доход +'}{formatMoney(command.plan.amount)}</strong>
                  <bdi>{command.plan.comment}</bdi>
                  {possible_duplicate && <strong className="text-amber-800">Возможный повтор</strong>}
                  {review && <span className="font-semibold">{page * pageSize + index < confirmed ? 'Подтверждено'
                    : sending === line ? 'Отправляем…' : failed === line ? 'Нет подтверждения' : 'Не отправлено'}</span>}
                </span>
              </label> : <p className="text-red-800">Строка {line} · {error}</p>}
            </li>
          })}
        </ol>
        {rows.length > pageSize && <div className="flex flex-wrap items-center justify-between gap-2">
          <Button type="button" variant="secondary" disabled={busy || !page} onClick={() => setPage(page - 1)}>Назад</Button>
          <span>{page + 1} из {Math.ceil(rows.length / pageSize)}</span>
          <Button type="button" variant="secondary" disabled={busy || (page + 1) * pageSize >= rows.length} onClick={() => setPage(page + 1)}>Далее</Button>
        </div>}
        {review && <p role="status">Подтверждено {confirmed} из {rows.length}. {finished ? 'Импорт завершён.' :
          'Каждая запись сохраняется отдельно. Повтор той же команды не создаёт дубль.'}</p>}
      </>}
      {offline && <p role="alert">Для продолжения нужна сеть. Автоматической отправки не будет.</p>}
      {error && <ErrorNotice>{failed !== undefined && 'Строка ' + failed + '. '}{error}</ErrorNotice>}
      <div className="flex flex-wrap justify-end gap-2">
        {!preview ? <Button data-retry type="button" disabled={!file || !consent || offline || busy} onClick={submit}>
          {busy ? 'Проверяем…' : 'Проверить выписку'}
        </Button> : !review ? <>
          <Button type="button" variant="secondary" onClick={() => { setPreview(undefined); setSelected(new Map()); setPage(0) }}>Другой файл</Button>
          <Button type="button" disabled={!selected.size} onClick={() => changeReview(true)}>Проверить выбор</Button>
        </> : finished ? <Button type="button" onClick={close}>Готово</Button> : <>
          {!started && <Button type="button" variant="secondary" disabled={busy} onClick={() => changeReview(false)}>Изменить выбор</Button>}
          <Button data-retry type="button" disabled={offline || busy} onClick={submit}>
            {busy ? 'Импортируем…' : started ? 'Повторить с этой строки' : 'Подтвердить импорт'}
          </Button>
        </>}
      </div>
    </div>
  </Modal>
}
