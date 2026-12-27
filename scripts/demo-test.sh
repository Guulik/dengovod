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

sql "$db" 'CREATE TABLE expense(cents INTEGER);
  INSERT INTO expense VALUES(10000);
  CREATE TABLE child(id INTEGER REFERENCES dataset_identity(singleton));'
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
sql "$db" 'INSERT INTO expense VALUES(5000)'
reject "$demo" backup "$copy"
reject "$demo" restore "$copy"
restored="$tmp/стенд 2"
DEMO_DIR="$restored" "$demo" restore "$copy"
[[ $(sql "$db" 'SELECT sum(cents) FROM expense') == 15000 ]] || exit 1
[[ $(sql "$restored/demo.db" 'SELECT sum(cents) FROM expense') == 10000 ]] || exit 1
cmp -s "$copy" "$restored/demo.db"
cmp -s "$binding" "$restored/.demo-dataset"
for file in localhost-key.pem localhost.pem; do
  [[ -s $restored/$file ]] || exit 1
  if cmp -s "$DEMO_DIR/$file" "$restored/$file"; then exit 1; fi
done

sql "$db" 'PRAGMA foreign_keys=OFF; INSERT INTO child VALUES(2)'
reject "$demo" backup "$tmp/invalid"
[[ ! -e $tmp/invalid && ! -e $tmp/invalid.sha256 ]] || exit 1
# Без WAL видны только прежние 15000. В снимок должны попасть ещё 300,
# а незавершённые 200 останутся только в оригинале после COMMIT.
export demo tmp
sql "$db" > /dev/null <<'SQL'
DELETE FROM child;
PRAGMA journal_mode=WAL;
PRAGMA wal_autocheckpoint=0;
INSERT INTO expense VALUES(300);
.shell test -s '"$DEMO_DIR/demo.db-wal"' && cp '"$DEMO_DIR/demo.db"' '"$tmp/without-wal"'
BEGIN;
INSERT INTO expense VALUES(200);
.shell '"$demo"' backup '"$tmp/online"'
COMMIT;
SQL
DEMO_DIR="$tmp/from-wal" "$demo" restore "$tmp/online"
[[ $(sql "$tmp/without-wal" 'SELECT sum(cents) FROM expense') == 15000 ]] || exit 1
[[ $(sql "$tmp/from-wal/demo.db" 'SELECT sum(cents) FROM expense') == 15300 ]] || exit 1
[[ $(sql "$db" 'SELECT sum(cents) FROM expense') == 15500 ]] || exit 1

export DEMO_DIR="$tmp/unused"
reject "$demo" restore "$db"
# Обе копии корректны как файлы SQLite и имеют верную контрольную сумму.
for fault in history identity; do
  file="$tmp/$fault"
  cp "$copy" "$file"
  if [[ $fault == history ]]; then
    sql "$file" 'DELETE FROM schema_migrations WHERE version=(SELECT max(version) FROM schema_migrations)'
    sql "$file" 'SELECT dataset_id FROM dataset_identity' | cmp -s - "$binding"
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
sql "$copy" 'INSERT INTO expense VALUES(1)'
reject "$demo" restore "$copy"
[[ ! -e $DEMO_DIR ]] || exit 1
[[ -z $(find "$tmp" -name '.demo.*' -print) ]] || exit 1
echo 'demo.sh OK'
