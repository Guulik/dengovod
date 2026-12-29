type Store = 'snapshots' | 'outbox'
let connection: Promise<IDBDatabase> | undefined

function openBudget() {
  if (connection) return connection
  connection = new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open('dengovod-budget', 1)
    request.onupgradeneeded = () => {
      request.result.createObjectStore('snapshots')
      request.result.createObjectStore('outbox')
    }
    request.onblocked = () => reject(new Error('Storage upgrade blocked'))
    request.onerror = () => reject(request.error)
    request.onsuccess = () => {
      const db = request.result
      db.onversionchange = () => { db.close(); connection = undefined }
      db.onclose = () => { connection = undefined }
      resolve(db)
    }
  }).catch(error => { connection = undefined; throw error })
  return connection
}

// A request can succeed before a quota error aborts its transaction.
export async function transaction<T>(
  name: Store, mode: 'readonly' | 'readwrite', submit: (store: IDBObjectStore) => IDBRequest<T>,
): Promise<T> {
  const db = await openBudget()
  return new Promise((resolve, reject) => {
    const tx = db.transaction(name, mode, name === 'outbox' ? { durability: 'strict' } : undefined)
    const request = submit(tx.objectStore(name))
    tx.onabort = () => reject(tx.error ?? new Error('Storage transaction aborted'))
    tx.oncomplete = () => resolve(request.result)
  })
}

export const ownerRange = (owner: string) => IDBKeyRange.bound([owner], [owner, []])

export function purgeSnapshots(owner: string) {
  return transaction('snapshots', 'readwrite', store => store.delete(ownerRange(owner)))
}
