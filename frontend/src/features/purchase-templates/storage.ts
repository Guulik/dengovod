import { z } from 'zod'
import type { Session } from '../../api/session'
import { assertScope, budgetScope, useBudgetStatus, type Scope } from '../../pwa/budgetIdentity'
import { templateSchema, type Template } from './templates'

const collection = z.strictObject({ owner: z.uuid(), dataset: z.uuid(), items: z.array(templateSchema) })
export type Change =
  | { action: 'create'; value: Template }
  | { action: 'update'; previous: Template; value: Template }
  | { action: 'delete'; previous: Template }

export function applyChange(items: Template[], change: Change): Template[] {
  if (change.action === 'create') {
    if (items.some(item => item.id === change.value.id)) throw new Error('Duplicate template')
    return [...items, change.value]
  }
  const index = items.findIndex(item => item.id === change.previous.id)
  if (index < 0 || items[index].revision !== change.previous.revision) throw new Error('Stale template')
  if (change.action === 'delete') return items.toSpliced(index, 1)
  if (change.value.id !== change.previous.id) throw new Error('Invalid replacement')
  return items.with(index, change.value)
}

function openDatabase() {
  return new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open('dengovod-purchase-templates', 1)
    let blocked = false
    request.onupgradeneeded = () => request.result.createObjectStore('templates')
    request.onerror = () => reject(request.error)
    request.onblocked = () => { blocked = true; reject(new Error('Storage blocked')) }
    request.onsuccess = () => {
      if (blocked) request.result.close()
      else resolve(request.result)
    }
  })
}

export function checkScope(session: Session, scope: Scope) {
  assertScope(session, scope)
  if (!session.token || useBudgetStatus.getState().identityError) throw new Error('Unavailable scope')
}

// Read, compare revisions and replace only this profile's collection in the same transaction.
export async function accessTemplates(session: Session, edit?: { scope: Scope; change: Change }) {
  const scope = await budgetScope(session)
  if (!scope) throw new Error('Unavailable scope')
  checkScope(session, edit?.scope ?? scope)
  const db = await openDatabase()
  try {
    return await new Promise<{ scope: Scope; items: Template[] }>((resolve, reject) => {
      checkScope(session, scope)
      const tx = db.transaction('templates', edit ? 'readwrite' : 'readonly')
      const store = tx.objectStore('templates')
      const key = [scope.owner, scope.dataset]
      const request = store.get(key)
      let items: Template[] = []
      tx.onabort = () => reject(tx.error ?? new Error('Storage unavailable'))
      request.onsuccess = () => {
        try {
          checkScope(session, scope)
          if (request.result !== undefined) {
            const saved = collection.parse(request.result)
            if (saved.owner !== scope.owner || saved.dataset !== scope.dataset) throw new Error('Invalid scope')
            items = saved.items
          }
          if (edit) {
            items = applyChange(items, edit.change)
            store.put(collection.parse({ ...scope, items }), key)
          }
        } catch {
          tx.abort()
        }
      }
      tx.oncomplete = () => {
        try {
          checkScope(session, scope)
          resolve({ scope, items })
        } catch (error) { reject(error) }
      }
    })
  } finally { db.close() }
}
