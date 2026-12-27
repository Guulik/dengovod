// The production API deliberately cannot create series or orphaned facts.
// Seed only the freshly migrated scratch DB before Vite accepts requests.
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'

export function seedLegacyOperations(database) {
  const db = new DatabaseSync(database)
  try {
    const now = new Date()
    const today = new Intl.DateTimeFormat('en-CA', { timeZone: 'Europe/Moscow', year: 'numeric', month: '2-digit', day: '2-digit' }).format(now)
    const [year, month] = today.split('-').map(Number)
    const nextMonth = new Date(Date.UTC(year, month, 1)).toISOString().slice(0, 10)
    const at = now.toISOString()
    const anchor = new Date(now.getTime() - 86_400_000).toISOString()
    db.exec('BEGIN IMMEDIATE')
    const tick = db.prepare('UPDATE ledger_clock SET value=value+1 WHERE id=1 RETURNING value')
    for (const project of ['desktop', 'mobile-390']) {
      for (const scenario of ['monthly', 'deleted', 'changed', 'overflow']) {
        const owner = randomUUID()
        const id = randomUUID()
        const overflow = scenario === 'overflow'
        const start = scenario === 'changed' ? nextMonth : today
        const paid = scenario !== 'monthly'
        db.prepare('INSERT INTO users(id,login,created_at) VALUES(?,?,?)').run(owner, `legacy-${scenario}-${project}`, anchor)
        db.prepare("INSERT INTO settings(user_id,horizon_policy,updated_at) VALUES(?,'END_OF_MONTH',?)").run(owner, anchor)
        db.prepare("INSERT INTO base_day_cost_history(user_id,effective_from,amount) VALUES(?,'0001-01-01',0)").run(owner)
        db.prepare('INSERT INTO anchors(id,user_id,amount,anchored_at,created_at,sequence) VALUES(?,?,?,?,?,?)')
          .run(randomUUID(), owner, overflow ? Number.MAX_SAFE_INTEGER - 100 : 1000000, anchor, anchor, tick.get().value)
        if (overflow) {
          db.prepare(`INSERT INTO financial_events(id,user_id,kind,necessity,amount,comment,recurrence_type,start_date,created_at,updated_at)
            VALUES(?,?,'INCOME','REQUIRED',200,'Старый доход','NONE',?,?,?)`)
            .run(id, owner, today, anchor, anchor)
          continue
        }
        db.prepare(`INSERT INTO financial_events(id,user_id,kind,necessity,amount,comment,recurrence_type,start_date,day_of_month,created_at,updated_at,deleted_at)
          VALUES(?,?,?,'REQUIRED',?,?,'MONTHLY_ON_DAY',?,?,?,?,?)`)
          .run(id, owner, paid ? 'EXPENSE' : 'INCOME', paid ? 60000 : 870000, paid ? 'Старый расход' : 'Ежемесячный доход',
            start, Number(start.slice(-2)), anchor, anchor, scenario === 'deleted' ? at : null)
        if (paid) {
          db.prepare(`INSERT INTO occurrence_states(event_id,user_id,occurrence_date,status,effective_at,sequence,kind,necessity,amount,comment,created_at)
            VALUES(?,?,?,'CONFIRMED',?,?,'EXPENSE','REQUIRED',60000,'Старый расход',?)`)
            .run(id, owner, today, at, tick.get().value, at)
        }
      }
    }
    db.exec('COMMIT')
  } finally { db.close() }
}
