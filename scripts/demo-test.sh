#!/usr/bin/env bash
# Быстрая проверка скрипта без портов, frontend и пользовательских баз.
set -euo pipefail
umask 077
unset CDPATH DATABASE_PATH HTTP_ADDR ASSISTANT_ADDR ASSISTANT_CREDENTIALS_PATH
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
  [[ ! -s $tmp/out ]]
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
[[ ! -e $tmp/new && ! -e $DEMO_DIR ]]

"$demo" init
printf 'dengovod-demo-v1\n' | cmp -s - "$DEMO_DIR/.dengovod-demo"
openssl x509 -in "$DEMO_DIR/localhost.pem" -text -noout > "$tmp/cert"
grep -Fq 'IP Address:127.0.0.1' "$tmp/cert"
grep -Fq 'DNS:localhost' "$tmp/cert"
reject "$demo" init
reject "$demo" backup "$copy"
[[ ! -e $db ]]

sql "$db" < "$root/backend/internal/repository/sqlite/migrations/004_dataset_identity.sql"
sql "$db" 'CREATE TABLE expense(cents INTEGER);
  INSERT INTO expense VALUES(10000);
  CREATE TABLE child(id INTEGER REFERENCES dataset_identity(singleton));'
chmod 644 "$db"
reject "$demo" backup "$copy"
chmod 600 "$db"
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
[[ ! -e $tmp/missing ]]
printf 'занято' > "$copy.sha256"
reject "$demo" backup "$copy"
printf 'занято' | cmp -s - "$copy.sha256"
unlink "$copy.sha256"

"$demo" backup "$copy"
sql "$db" 'INSERT INTO expense VALUES(5000)'
reject "$demo" backup "$copy"
reject "$demo" restore "$copy"
restored="$tmp/стенд 2"
DEMO_DIR="$restored" "$demo" restore "$copy"
[[ $(sql "$db" 'SELECT sum(cents) FROM expense') == 15000 ]]
[[ $(sql "$restored/demo.db" 'SELECT sum(cents) FROM expense') == 10000 ]]
cmp -s "$copy" "$restored/demo.db"
for file in localhost-key.pem localhost.pem; do
  [[ -s $restored/$file ]]
  if cmp -s "$DEMO_DIR/$file" "$restored/$file"; then exit 1; fi
done

sql "$db" 'PRAGMA foreign_keys=OFF; INSERT INTO child VALUES(2)'
reject "$demo" backup "$tmp/invalid"
[[ ! -e $tmp/invalid && ! -e $tmp/invalid.sha256 ]]
# Не включать в копию незавершённую запись WAL.
export demo tmp
sql "$db" > /dev/null <<'SQL'
DELETE FROM child;
PRAGMA journal_mode=WAL;
BEGIN;
INSERT INTO expense VALUES(200);
.shell "$demo" backup "$tmp/online"
COMMIT;
SQL
DEMO_DIR="$tmp/from-wal" "$demo" restore "$tmp/online"
[[ $(sql "$tmp/from-wal/demo.db" 'SELECT sum(cents) FROM expense') == 15000 ]]
[[ $(sql "$db" 'SELECT sum(cents) FROM expense') == 15200 ]]

export DEMO_DIR="$tmp/unused"
reject "$demo" restore "$db"
sql "$tmp/other" 'CREATE TABLE other(id INTEGER)'
digest=$(openssl dgst -sha256 < "$tmp/other")
printf 'dengovod-demo-v1 %s\n' "${digest##* }" > "$tmp/other.sha256"
reject "$demo" restore "$tmp/other"
ln -s "$copy" "$tmp/linked"
cp "$copy.sha256" "$tmp/linked.sha256"
reject "$demo" restore "$tmp/linked"
sql "$copy" 'INSERT INTO expense VALUES(1)'
reject "$demo" restore "$copy"
[[ ! -e $DEMO_DIR ]]
echo 'demo.sh OK'
