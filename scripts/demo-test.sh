#!/usr/bin/env bash
# Быстрая проверка скрипта без портов, frontend и пользовательских баз.
set -euo pipefail
umask 077
unset CDPATH DATABASE_PATH HTTP_ADDR ASSISTANT_ADDR ASSISTANT_CREDENTIALS_PATH DENGOVOD_RULES_FILE
root=$(cd -P "$(dirname "$0")/.." && pwd -P)
demo=$root/scripts/demo.sh
tmp=$(mktemp -d)
trap 'find "$tmp" -depth -delete' EXIT
export DEMO_DIR="$tmp/стенд 'один'"
db=$DEMO_DIR/demo.db
copy="$tmp/копия '100' + \"50\".db"

reject() {
  if "$@" > "$tmp/out" 2> "$tmp/err"; then
    printf 'Неожиданный успех: %s\n' "$*" >&2
    exit 1
  fi
  [[ ! -s $tmp/out ]] || exit 1
}

sql() {
  sqlite3 -init /dev/null -batch -bail "$@"
}

reject env -u DEMO_DIR "$demo" init
reject env DEMO_DIR=relative "$demo" init
mkdir -p "$tmp/repo/.git"
reject env DEMO_DIR="$tmp/repo/unused" "$demo" init
for name in DATABASE_PATH HTTP_ADDR ASSISTANT_ADDR ASSISTANT_CREDENTIALS_PATH; do
  reject env "$name=test" "$demo" init
done
ln -s "$tmp" "$tmp/alias"
reject env DEMO_DIR="$tmp/alias/new" "$demo" init
[[ ! -e $tmp/new && ! -e $DEMO_DIR ]] || exit 1

"$demo" init
printf 'dengovod-demo-v1\n' | cmp -s - "$DEMO_DIR/.dengovod-demo"
openssl x509 -in "$DEMO_DIR/localhost.pem" -text -noout > "$tmp/cert"
grep -Fq 'IP Address:127.0.0.1' "$tmp/cert"
grep -Fq 'DNS:localhost' "$tmp/cert"
reject "$demo" init
binding=$DEMO_DIR/.demo-dataset
sql "$db" 'SELECT dataset_id FROM dataset_identity;' | cmp -s - "$binding"
for file in "$binding" "$db"; do
  mv "$file" "$tmp/removed"
  reject "$demo" backup "$copy"
  [[ ! -e $file ]] || exit 1
  mv "$tmp/removed" "$file"
  chmod 644 "$file"
  reject "$demo" backup "$copy"
  chmod 600 "$file"
done

# Совместимая база другого стенда не должна получить копию с нашей привязкой.
DEMO_DIR="$tmp/second" "$demo" init
mv "$db" "$tmp/original"
cp "$tmp/second/demo.db" "$db"
reject "$demo" backup "$copy"
cmp -s "$db" "$tmp/second/demo.db"
[[ ! -e $copy && ! -e $copy.sha256 ]] || exit 1
mv "$tmp/original" "$db"

# Используем штатные таблицы профиля и фактов. Все суммы в копейках.
sql "$db" <<'SQL'
INSERT INTO users VALUES('11111111-1111-4111-8111-111111111111','demo',CURRENT_TIMESTAMP);
INSERT INTO settings(user_id,updated_at) SELECT id,CURRENT_TIMESTAMP FROM users;
SQL

payment() {
  cat <<SQL
UPDATE ledger_clock SET value=value+1;
INSERT INTO financial_events(id,user_id,kind,necessity,amount,recurrence_type,start_date,created_at,updated_at)
SELECT printf('22222222-2222-4222-8222-%012d',value),users.id,'EXPENSE','REQUIRED',$1,'NONE',
       '2026-07-01',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM users,ledger_clock;
INSERT INTO occurrence_states(event_id,user_id,occurrence_date,status,effective_at,sequence,kind,necessity,amount,comment,created_at)
SELECT e.id,user_id,start_date,'CONFIRMED','2026-07-01 09:00:00',value,kind,necessity,amount,comment,created_at
FROM financial_events e,ledger_clock WHERE e.id=printf('22222222-2222-4222-8222-%012d',value);
SQL
}

total() {
  sql "$1" "SELECT sum(amount) FROM occurrence_states WHERE status='CONFIRMED' AND kind='EXPENSE'"
}

payment 10000 | sql "$db"
chmod 755 "$DEMO_DIR"
reject "$demo" backup "$copy"
chmod 700 "$DEMO_DIR"
printf '\n' >> "$DEMO_DIR/.dengovod-demo"
reject "$demo" backup "$copy"
printf 'dengovod-demo-v1\n' > "$DEMO_DIR/.dengovod-demo"
ln -s "$tmp/missing" "$db-wal"
reject "$demo" backup "$copy"
unlink "$db-wal"
link "$db" "$tmp/duplicate"
reject "$demo" backup "$copy"
unlink "$tmp/duplicate"
ln -s "$tmp/missing" "$copy"
reject "$demo" backup "$copy"
unlink "$copy"
[[ ! -e $tmp/missing ]] || exit 1
printf 'занято' > "$copy.sha256"
reject "$demo" backup "$copy"
printf 'занято' | cmp -s - "$copy.sha256"
unlink "$copy.sha256"

"$demo" backup "$copy"
payment 5000 | sql "$db"
reject "$demo" backup "$copy"
reject "$demo" restore "$copy"
restored="$tmp/стенд 2"
for file in "$db" "$binding" "$copy" "$copy.sha256"; do
  cp "$file" "$file.before"
done
DEMO_DIR="$restored" "$demo" restore "$copy"
for file in "$db" "$binding" "$copy" "$copy.sha256"; do
  cmp -s "$file" "$file.before"
done
[[ $(total "$db") == 15000 ]] || exit 1
[[ $(total "$restored/demo.db") == 10000 ]] || exit 1
sql "$restored/demo.db" 'SELECT dataset_id FROM dataset_identity' | cmp -s - "$restored/.demo-dataset"
if cmp -s "$binding" "$restored/.demo-dataset"; then exit 1; fi
DEMO_DIR="$tmp/again" "$demo" restore "$copy"
if cmp -s "$tmp/again/.demo-dataset" "$restored/.demo-dataset"; then exit 1; fi
for file in localhost-key.pem localhost.pem; do
  [[ -s $restored/$file ]] || exit 1
  if cmp -s "$DEMO_DIR/$file" "$restored/$file"; then exit 1; fi
done

sql "$db" "PRAGMA foreign_keys=OFF; INSERT INTO settings(user_id,updated_at) VALUES('unknown',CURRENT_TIMESTAMP)"
reject "$demo" backup "$tmp/invalid"
[[ ! -e $tmp/invalid && ! -e $tmp/invalid.sha256 ]] || exit 1
# Без WAL видны только прежние 15000. В снимок должны попасть ещё 300,
# а незавершённые 200 останутся только в оригинале после COMMIT.
export demo tmp
sql "$db" > /dev/null <<SQL
DELETE FROM settings WHERE user_id='unknown';
PRAGMA journal_mode=WAL;
PRAGMA wal_autocheckpoint=0;
$(payment 300)
.shell test -s '"\$DEMO_DIR/demo.db-wal"' && cp '"\$DEMO_DIR/demo.db"' '"\$tmp/without-wal"'
BEGIN;
$(payment 200)
.shell '"\$demo"' backup '"\$tmp/online"'
COMMIT;
SQL
DEMO_DIR="$tmp/from-wal" "$demo" restore "$tmp/online"
[[ $(total "$tmp/without-wal") == 15000 ]] || exit 1
[[ $(total "$tmp/from-wal/demo.db") == 15300 ]] || exit 1
[[ $(total "$db") == 15500 ]] || exit 1

export DEMO_DIR="$tmp/unused"
reject "$demo" restore "$db"
# Сами файлы SQLite и контрольные суммы корректны.
for fault in history identity schema; do
  file="$tmp/$fault"
  cp "$copy" "$file"
  if [[ $fault == history ]]; then
    sql "$file" 'DELETE FROM schema_migrations WHERE version=(SELECT max(version) FROM schema_migrations)'
    sql "$file" 'SELECT dataset_id FROM dataset_identity' | cmp -s - "$binding"
  elif [[ $fault == schema ]]; then
    sql "$file" 'CREATE TRIGGER extra AFTER UPDATE ON dataset_identity BEGIN DELETE FROM occurrence_states; END;'
  else
    sql "$file" "UPDATE dataset_identity SET dataset_id='00000000-0000-0000-0000-000000000000'"
  fi
  [[ $(sql "$file" 'PRAGMA integrity_check; PRAGMA foreign_key_check;') == ok ]] || exit 1
  digest=$(openssl dgst -sha256 < "$file")
  printf 'dengovod-demo-v1 %s\n' "${digest##* }" > "$file.sha256"
  reject "$demo" restore "$file"
  [[ ! -e $DEMO_DIR && $(openssl dgst -sha256 < "$file") == "$digest" ]] || exit 1
done
ln -s "$copy" "$tmp/linked"
cp "$copy.sha256" "$tmp/linked.sha256"
reject "$demo" restore "$tmp/linked"
payment 1 | sql "$copy"
reject "$demo" restore "$copy"
[[ ! -e $DEMO_DIR ]] || exit 1
[[ -z $(find "$tmp" -name '.demo.*' -print) ]] || exit 1
echo 'demo.sh OK'
