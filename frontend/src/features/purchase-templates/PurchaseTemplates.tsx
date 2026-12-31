import { useId, useLayoutEffect, useRef, useState } from 'react'
import { commandId } from '../events/useOperationCommand'
import { currentSession } from '../../api/session'
import { Button, Field, Input, Select } from '../../components/ui'
import { formatKopecks } from '../../lib/money'
import { useBudgetStatus } from '../../pwa/budgetIdentity'
import { useAuthStore } from '../../stores/authStore'
import { accessTemplates, checkScope, type Change } from './storage'
import { availableCategory, emptyPurchase, purchaseFields, templateValues, type Categories, type Draft, type PurchaseFields } from './templates'

type Props = {
  draft: Draft
  categories: Categories
  onApply: (values: PurchaseFields) => void
}

export function PurchaseTemplates(props: Props) {
  const session = useAuthStore(s => s.sessionId)
  const owner = useAuthStore(s => s.token && s.user?.id)
  const dataset = useAuthStore(s => s.dataset)
  const identityError = useBudgetStatus(s => s.identityError)
  if (!owner || props.draft.kind !== 'EXPENSE') return null
  if (!dataset || identityError || !hasStorage()) return <Unavailable />
  return <Panel key={`${session}:${owner}:${dataset}`} {...props} />
}

function hasStorage() {
  try { return !!globalThis.indexedDB } catch { return false }
}

function Unavailable() {
  return <p className="text-sm text-stone-600">Шаблоны недоступны. Расход можно ввести вручную.</p>
}

function Panel({ draft, categories, onApply }: Props) {
  const id = useId()
  // Return focus before a button is disabled or removed inside the operation dialog.
  const panel = useRef<HTMLDivElement>(null)
  const focusToggle = () => panel.current?.querySelector('button')?.focus()
  const [session] = useState(currentSession)
  // Inputs outside the templates fieldset stay editable while IndexedDB is read.
  const form = useRef({ draft, categories, onApply })
  useLayoutEffect(() => { form.current = { draft, categories, onApply } }, [draft, categories, onApply])
  const [list, setList] = useState<Awaited<ReturnType<typeof accessTemplates>>>()
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const [selected, setSelected] = useState('')
  const [name, setName] = useState('')
  const [deleting, setDeleting] = useState(false)
  const [notice, setNotice] = useState('')
  const item = list?.items.find(t => t.id === selected)
  const values = templateValues(draft, categories)
  const empty = emptyPurchase(draft)
  const missing = item && !availableCategory(item.categoryId, categories)
  const label = name.trim()

  function choose(id: string) {
    setSelected(id)
    setName(list?.items.find(t => t.id === id)?.name ?? '')
    setDeleting(false)
    setNotice('')
  }

  function unavailable() {
    setList(undefined)
    setFailed(true)
    choose('')
  }

  async function refresh(change?: Change) {
    if (busy) return
    if (change) focusToggle()
    setBusy(true)
    setFailed(false)
    try {
      const next = await accessTemplates(session, change && list ? { scope: list.scope, change } : undefined)
      checkScope(session, next.scope)
      setList(next)
      choose('')
      if (change && change.action !== 'delete') {
        setSelected(change.value.id)
        setName(change.value.name)
        setNotice('Шаблон сохранён на этом устройстве. Операция не записана.')
      } else if (change) setNotice('Шаблон удалён.')
    } catch { unavailable() }
    finally { setBusy(false) }
  }

  function save(rename: boolean) {
    const fields = rename ? item : values
    if (!fields || !label) return
    const value = { ...fields, name: label, id: item?.id ?? commandId(), revision: commandId() }
    void refresh(item ? { action: 'update', previous: item, value } : { action: 'create', value })
  }

  async function apply() {
    if (busy || !list || !item || !empty || missing) return
    focusToggle()
    setBusy(true)
    setNotice('')
    let next: typeof list
    try {
      next = await accessTemplates(session)
      checkScope(session, list.scope)
      checkScope(session, next.scope)
    } catch {
      unavailable()
      return
    } finally { setBusy(false) }

    if (!panel.current?.isConnected || panel.current.closest('fieldset:disabled')) return
    setList(next)
    const current = next.items.find(t => t.id === item.id)
    if (!current || current.revision !== item.revision) {
      choose('')
      setNotice(current
        ? 'Шаблон изменён в другой вкладке. Проверьте новые данные и выберите его заново.'
        : 'Шаблон удалён в другой вкладке. Форма осталась без изменений.')
      return
    }
    const latest = form.current
    if (!emptyPurchase(latest.draft) || !availableCategory(current.categoryId, latest.categories)) {
      setNotice('Форма или категория изменились. Шаблон не подставлен.')
      return
    }
    latest.onApply(purchaseFields(current))
    setNotice('Проверьте покупку. Изменения в форме не меняют шаблон.')
  }

  return (
    <div ref={panel} className="grid min-w-0 gap-2 rounded-xl bg-stone-100 p-3 text-sm wrap-anywhere">
      <Button type="button" variant="secondary" aria-disabled={busy} aria-controls={id} aria-expanded={!!list}
        onClick={() => { if (busy) return; if (list) { setList(undefined); choose('') } else void refresh() }}>
        Шаблоны покупок
      </Button>
      {failed && <Unavailable />}
      {notice && <p role="status">{notice}</p>}
      {busy && <p role="status">Загружаем шаблоны…</p>}
      <div id={id} hidden={!list}>
        {list && <fieldset disabled={busy} className="grid min-w-0 gap-3">
          <p>Только в этом браузере. Шаблон не создаёт операцию.</p>
          {list.items.length > 0 && <Field label="Выберите шаблон">
            <Select value={selected} onChange={e => choose(e.target.value)}>
              <option value="">Новый шаблон</option>
              {list.items.map(t => <option key={t.id} value={t.id}>{t.name} · {formatKopecks(BigInt(t.amount))}</option>)}
            </Select>
          </Field>}
          {item && <>
            <p>{item.comment || 'Без комментария'} · {item.necessity === 'REQUIRED' ? 'Обязательный' : 'Необязательный'} · {item.categoryId
              ? categories.find(c => c.id === item.categoryId)?.name ?? 'Категория недоступна'
              : 'Без категории'}</p>
            {missing && <p role="alert">Проверьте категорию и обновите шаблон вручную.</p>}
            <Button type="button" disabled={!empty || missing} onClick={apply}>Подставить в расход</Button>
            {!empty && <p>Подстановка доступна в пустой форме расхода без диапазонов.</p>}
          </>}
          <Field label="Название шаблона">
            <Input value={name} autoComplete="off" maxLength={80} onChange={e => { setName(e.target.value); setNotice('') }}
              onKeyDown={e => { if (e.key === 'Enter') e.preventDefault() }} />
          </Field>
          {!values && <p>Для сохранения укажите точную сумму и проверьте категорию. Диапазоны не сохраняются.</p>}
          {!deleting && <>
            <Button type="button" variant="secondary" disabled={!values || !label} onClick={() => save(false)}>
              {item ? 'Обновить шаблон из формы' : 'Сохранить шаблон'}
            </Button>
            {item && <>
              {label !== item.name && <Button type="button" variant="secondary" disabled={!label} onClick={() => save(true)}>Переименовать шаблон</Button>}
              <Button type="button" variant="danger" onClick={() => { focusToggle(); setDeleting(true) }}>Удалить шаблон</Button>
            </>}
          </>}
          {deleting && item && <>
            <p>Удалить шаблон «{item.name}» с этого устройства?</p>
            <Button type="button" variant="danger" onClick={() => void refresh({ action: 'delete', previous: item })}>Да, удалить шаблон</Button>
            <Button type="button" variant="secondary" onClick={() => { focusToggle(); setDeleting(false) }}>Оставить шаблон</Button>
          </>}
        </fieldset>}
      </div>
    </div>
  )
}
