#!/usr/bin/env bash
# Локальный стенд только для вымышленных данных.
set -euo pipefail
umask 077
unset CDPATH
root=$(cd -P "$(dirname "$0")/.." && pwd -P)
marker=dengovod-demo-v1

fail() {
  printf 'demo: %s\n' "$1" >&2
  exit 1
}

require_new() {
  [[ ! -e $1 && ! -L $1 ]] || fail "Уже существует файл или каталог назначения."
}

# Проверяем родителя, пока сам файл или каталог ещё может не существовать.
outside_repo() {
  local path=$1 parent
  [[ $path == /* && $path != */ && $path != */. && $path != */.. && $path != *$'\n'* ]] ||
    fail "Нужен абсолютный путь без завершающего слеша."
  # Стандартные системные псевдонимы macOS, в том числе у mktemp.
  if [[ $OSTYPE == darwin* && ( $path == /var/* || $path == /tmp/* ) ]]; then
    path=/private$path
  fi
  parent=$(dirname "$path")
  [[ $(cd -P "$parent" && pwd -P) == "$parent" && ! -L $path ]] ||
    fail "Каталог назначения должен существовать, ссылки запрещены."
  while [[ $parent != / ]]; do
    [[ ! -e $parent/.git && ! $parent -ef $root ]] || fail "Выберите путь вне репозитория."
    parent=$(dirname "$parent")
  done
  printf '%s\n' "$path"
}

if [[ $OSTYPE == darwin* ]]; then
  mode() { stat -f '%Lp' "$1"; }
  links() { stat -f '%l' "$1"; }
else
  mode() { stat -c '%a' "$1"; }
  links() { stat -c '%h' "$1"; }
fi

regular() {
  [[ -f $1 && ! -L $1 && -O $1 && $(links "$1") == 1 ]] ||
    fail "Нужен обычный файл владельца без ссылок."
}

private_file() {
  regular "$1"
  [[ $(mode "$1") == 600 ]] || fail "Закрытым файлам нужны права 0600."
}

check_demo() {
  local file
  [[ -d $DEMO_DIR && -O $DEMO_DIR && $(mode "$DEMO_DIR") == 700 ]] ||
    fail "Требуется личный каталог стенда с правами 0700."
  regular "$DEMO_DIR/.dengovod-demo"
  regular "$DEMO_DIR/localhost.pem"
  private_file "$DEMO_DIR/localhost-key.pem"
  private_file "$DEMO_DIR/.demo-dataset"
  private_file "$db"
  printf '%s\n' "$marker" | cmp -s - "$DEMO_DIR/.dengovod-demo" || fail "Неверный маркер стенда."
  for file in "$db-journal" "$db-wal" "$db-shm"; do
    if [[ -e $file || -L $file ]]; then private_file "$file"; fi
  done
}

# Сборка и снимок находятся на том же томе, что и результат.
prepare_stage() {
  stage=$(mktemp -d "$(dirname "$1")/.demo.XXXXXXXX")
  trap 'find "$stage" -maxdepth 1 -type f -delete; rmdir "$stage"' EXIT
}

build_demo() {
  (cd "$root/backend" && go build -mod=readonly -buildvcs=false -o "$stage/demo" ./cmd/demo)
}

init_demo() {
  mkdir -m 700 "$DEMO_DIR"
  openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 365 \
    -keyout "$DEMO_DIR/localhost-key.pem" -out "$DEMO_DIR/localhost.pem" \
    -config /dev/stdin <<'EOF'
[req]
prompt = no
distinguished_name = dn
x509_extensions = ext
[dn]
CN = localhost
[ext]
subjectAltName = IP:127.0.0.1,DNS:localhost
basicConstraints = critical,CA:FALSE
extendedKeyUsage = serverAuth
EOF
  if [[ $1 == init ]]; then
    "$stage/demo" init-db
  else
    link "$stage/demo.db" "$db"
    link "$stage/.demo-dataset" "$DEMO_DIR/.demo-dataset"
  fi
  printf '%s\n' "$marker" > "$DEMO_DIR/.dengovod-demo"
}

serve_demo() {
  local binary="$DEMO_DIR/.demo-server"
  check_demo
  export DEMO_DIST="${DEMO_DIST-$root/frontend/dist}" DEMO_HTTPS_ADDR="${DEMO_HTTPS_ADDR-127.0.0.1:8443}"
  [[ $DEMO_DIST == /* ]] || fail "DEMO_DIST должен быть абсолютным."
  if [[ -e $binary || -L $binary ]]; then
    regular "$binary"
    go version -m "$binary" | grep -Fx $'\tpath\tgithub.com/alshatilov/dengovod/backend/cmd/demo' >/dev/null ||
      fail "Путь для сборки занят другим файлом."
  fi
  prepare_stage "$binary"
  build_demo
  mv "$stage/demo" "$binary"
  rmdir "$stage"
  trap - EXIT
  exec "$binary"
}

checksum() {
  local digest
  digest=$(openssl dgst -sha256 < "$stage/demo.db") || fail "Не удалось вычислить SHA-256."
  printf '%s %s\n' "$marker" "${digest##* }"
}

sqlite_read() {
  sqlite3 -batch -bail -init /dev/null -readonly "$@"
}

# Только завершённый автономный снимок можно читать без блокировок.
snapshot_sql() {
  (cd "$stage" && sqlite_read 'file:demo.db?immutable=1' "$1")
}

check_integrity() {
  local result
  result=$(snapshot_sql 'PRAGMA integrity_check; PRAGMA foreign_key_check;')
  [[ $result == ok ]] || fail "Проверка копии SQLite не пройдена."
}

check_binding() {
  DEMO_DIR="$stage" "$stage/demo" check-db
}

backup_demo() {
  local dest=$1
  check_demo
  require_new "$dest"
  require_new "$dest.sha256"
  [[ ! -e $(dirname "$dest")/.dengovod-demo ]] || fail "Храните копию отдельно от стенда."
  prepare_stage "$dest"
  cat "$DEMO_DIR/.demo-dataset" > "$stage/.demo-dataset"
  # В команде SQLite нет пользовательских путей, даже при кавычках в имени.
  (cd "$stage" && sqlite_read "$db" '.timeout 5000' '.backup demo.db')
  check_integrity
  build_demo
  check_binding
  checksum > "$stage/manifest"
  link "$stage/manifest" "$dest.sha256"
  if ! link "$stage/demo.db" "$dest"; then
    if [[ $dest.sha256 -ef $stage/manifest ]]; then unlink "$dest.sha256"; fi
    fail "Копия не опубликована."
  fi
}

restore_demo() {
  local source=$1
  require_new "$DEMO_DIR"
  regular "$source"
  regular "$source.sha256"
  prepare_stage "$DEMO_DIR"
  cat "$source" > "$stage/demo.db"
  checksum | cmp -s - "$source.sha256" || fail "Неверная контрольная сумма или формат копии."
  check_integrity
  snapshot_sql 'SELECT dataset_id FROM dataset_identity WHERE singleton=1;' > "$stage/.demo-dataset"
  build_demo
  DEMO_DIR="$stage" "$stage/demo" restore-db
  mv "$stage/restored.db" "$stage/demo.db"
  snapshot_sql 'SELECT dataset_id FROM dataset_identity WHERE singleton=1;' > "$stage/.demo-dataset"
  check_binding
  init_demo restore
}

[[ -z ${DATABASE_PATH:-} && -z ${HTTP_ADDR:-} && -z ${ASSISTANT_ADDR:-} && -z ${ASSISTANT_CREDENTIALS_PATH:-} ]] ||
  fail "Уберите настройки обычного сервера и ассистента."
[[ -n ${DEMO_DIR:-} && $DEMO_DIR != *[?#]* ]] || fail "Задайте DEMO_DIR без символов ? и #."
DEMO_DIR=$(outside_repo "$DEMO_DIR")
db=$DEMO_DIR/demo.db
export DEMO_DIR GOWORK=off GOTOOLCHAIN=local GOPROXY=off GONOPROXY=none
case "${1:-}:$#" in
  init:1)
    require_new "$DEMO_DIR"
    prepare_stage "$DEMO_DIR"
    build_demo
    init_demo init ;;
  serve:1) serve_demo ;;
  backup:2|restore:2)
    copy=$2
    [[ $copy == /* ]] || copy=$PWD/$copy
    copy=$(outside_repo "$copy")
    if [[ $1 == backup ]]; then backup_demo "$copy"; else restore_demo "$copy"; fi ;;
  *) fail "scripts/demo.sh init | serve | backup <новый файл> | restore <файл копии>" ;;
esac
