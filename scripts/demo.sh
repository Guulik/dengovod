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

check_demo() {
  local file
  [[ -d $DEMO_DIR && -O $DEMO_DIR && $(mode "$DEMO_DIR") == 700 ]] ||
    fail "Требуется личный каталог стенда с правами 0700."
  for file in .dengovod-demo localhost.pem localhost-key.pem; do
    regular "$DEMO_DIR/$file"
  done
  [[ $(mode "$DEMO_DIR/localhost-key.pem") == 600 ]] || fail "Ключу нужны права 0600."
  printf '%s\n' "$marker" | cmp -s - "$DEMO_DIR/.dengovod-demo" || fail "Неверный маркер стенда."
  for file in "$db" "$db-journal" "$db-wal" "$db-shm"; do
    if [[ -e $file || -L $file ]]; then regular "$file"; fi
  done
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
  if [[ -n ${1:-} ]]; then link "$1" "$db"; fi
  printf '%s\n' "$marker" > "$DEMO_DIR/.dengovod-demo"
}

serve_demo() {
  local binary="$DEMO_DIR/.demo-server"
  check_demo
  export DEMO_DIR DEMO_DIST="${DEMO_DIST-$root/frontend/dist}" DEMO_HTTPS_ADDR="${DEMO_HTTPS_ADDR-127.0.0.1:8443}"
  [[ $DEMO_DIST == /* ]] || fail "DEMO_DIST должен быть абсолютным."
  export GOWORK=off GOTOOLCHAIN=local GOPROXY=off GONOPROXY=none
  if [[ -e $binary || -L $binary ]]; then
    regular "$binary"
    go version -m "$binary" | grep -Fx $'\tpath\tgithub.com/alshatilov/dengovod/backend/cmd/demo' >/dev/null ||
      fail "Путь для сборки занят другим файлом."
  fi
  cd "$root/backend"
  go build -mod=readonly -buildvcs=false -o "$binary" ./cmd/demo
  exec "$binary"
}

# Временные файлы находятся на том же томе, что и результат, для link(2).
stage_copy() {
  stage=$(mktemp -d "$(dirname "$1")/.demo.XXXXXXXX")
  trap 'find "$stage" -maxdepth 1 -type f -delete; rmdir "$stage"' EXIT
}

checksum() {
  local digest
  digest=$(openssl dgst -sha256 < "$stage/demo.db") || fail "Не удалось вычислить SHA-256."
  printf '%s %s\n' "$marker" "${digest##* }"
}

sqlite_read() {
  sqlite3 -batch -bail -init /dev/null -readonly "$@"
}

check_snapshot() {
  local result
  # Завершённый снимок самодостаточен, даже если исходная БД работала в WAL.
  result=$(cd "$stage" && sqlite_read 'file:demo.db?immutable=1' 'PRAGMA integrity_check; PRAGMA foreign_key_check;
    SELECT count(*) FROM dataset_identity WHERE singleton=1 AND length(dataset_id)=36;')
  [[ $result == $'ok\n1' ]] || fail "Проверка копии SQLite не пройдена."
}

backup_demo() {
  local dest=$1
  check_demo
  regular "$db"
  [[ $(mode "$db") == 600 ]] || fail "Базе стенда нужны права 0600."
  require_new "$dest"
  require_new "$dest.sha256"
  [[ ! -e $(dirname "$dest")/.dengovod-demo ]] || fail "Храните копию отдельно от стенда."
  stage_copy "$dest"
  # В команде SQLite нет пользовательских путей, даже при кавычках в имени.
  (cd "$stage" && sqlite_read "$db" '.timeout 5000' '.backup demo.db')
  check_snapshot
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
  stage_copy "$DEMO_DIR"
  cat "$source" > "$stage/demo.db"
  checksum | cmp -s - "$source.sha256" || fail "Неверная контрольная сумма или формат копии."
  check_snapshot
  init_demo "$stage/demo.db"
}

[[ -z ${DATABASE_PATH:-} && -z ${HTTP_ADDR:-} && -z ${ASSISTANT_ADDR:-} && -z ${ASSISTANT_CREDENTIALS_PATH:-} ]] ||
  fail "Уберите настройки обычного сервера и ассистента."
[[ -n ${DEMO_DIR:-} && $DEMO_DIR != *[?#]* ]] || fail "Задайте DEMO_DIR без символов ? и #."
DEMO_DIR=$(outside_repo "$DEMO_DIR")
db=$DEMO_DIR/demo.db
case "${1:-}:$#" in
  init:1) init_demo ;;
  serve:1) serve_demo ;;
  backup:2|restore:2)
    copy=$2
    [[ $copy == /* ]] || copy=$PWD/$copy
    copy=$(outside_repo "$copy")
    if [[ $1 == backup ]]; then backup_demo "$copy"; else restore_demo "$copy"; fi ;;
  *) fail "scripts/demo.sh init | serve | backup <новый файл> | restore <файл копии>" ;;
esac
