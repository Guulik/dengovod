# Деньговод

Финансовый календарь: прогнозирует баланс и «деньги на жизнь» до выбранного горизонта.

## Требования

- Go 1.26.1+
- Node.js 24 LTS

## Запуск

Для приёмки используй [изолированный запуск на loopback с временной SQLite](docs/PROJECT_GUIDE.md#запуск-из-корня-git-репозитория) и вымышленный профиль. Команда `make dev` по умолчанию запускает Vite и Go на 127.0.0.1. Для стенда можно явно задать адрес через `npm run dev -- --host <адрес>` и `HTTP_ADDR`. Без явного `DATABASE_PATH` она использует `backend/data/dengovod.db`. **До первого запуска новой версии на существующей БД останови сервер и сделай проверенную резервную копию.** Миграция 004 выполняется и при выключенном доступе ассистента.

```bash
tmpdir=$(mktemp -d) && ASSISTANT_ADDR= DATABASE_PATH="$tmpdir/demo.db" make dev
```

- Frontend: http://127.0.0.1:5173
- Backend: http://127.0.0.1:8080
- В примере SQLite создаётся во временном каталоге.

Для [показа PWA по HTTPS на этом компьютере](docs/delivery/PWA-DEMO.md) подготовь отдельную базу с вымышленными данными и запусти `make demo`. В инструкции есть проверка TLS, резервное копирование и восстановление.

## Локальный доступ ассистента

[API чтения финансового снимка](docs/architecture/assistant-api-v1.md) по умолчанию выключен. Для него нужны отдельный порт на `127.0.0.1` и отдельная база разрешений. [Инструкция оператора](docs/architecture/assistant-access-v1.md) описывает выпуск и отзыв ключей, миграцию и восстановление. [Критерии приёмки #22/#23](openspec/specs/assistant-read-api/spec.md).

## Удалённый доступ через Tailscale (для теста интерфейса с телефона)

Только для вымышленных данных в изолированной сети. Вход по имени без пароля открывает существующий профиль. Не перенаправляй порт ассистента через Tailscale, Vite или другие прокси.

Mac остаётся дома включённым, телефон подключается через Tailscale VPN.

### 1. Установить Tailscale на Mac

```bash
brew install tailscale
brew install --cask tailscale   # GUI-приложение (потребует пароль)
```

Открой **Tailscale** из Applications и войди в аккаунт (Google/GitHub/Microsoft).

### 2. Установить Tailscale на телефон

- [iOS App Store](https://apps.apple.com/app/tailscale/id1475387142)
- [Google Play](https://play.google.com/store/apps/details?id=com.tailscale.ipn)

Войди в **тот же аккаунт**, что на Mac.

### 3. Запустить приложение для удалённого доступа

На Mac:

```bash
tmpdir=$(mktemp -d) && ASSISTANT_ADDR= DATABASE_PATH="$tmpdir/demo.db" make dev-remote
```

Команда проверит Tailscale и покажет URL вида `http://100.x.x.x:5173`. Чтобы выбрать другой порт, задай `DENGOVOD_PORT` перед запуском. Если порт занят, Vite завершится с ошибкой.

### 4. Открыть на телефоне

1. Убедись, что Tailscale на телефоне включён (Connected).
2. Открой в браузере URL, который показал `make dev-remote`.
3. Логинься как обычно.

### Полезные команды

```bash
make tailscale-setup   # проверить, что Tailscale готов
make tailscale-url     # показать только URL
```

### Важно

- Mac должен быть включён и не спать (Системные настройки → Энергосбережение → «Предотвращать переход в режим сна при питании от сети»).
- Для доступа с телефона оставь `make dev-remote` запущенным на Mac.
- Команда `make dev-remote` привязывает Vite к IPv4 Tailscale, Go остаётся на 127.0.0.1 при стандартных настройках. Доступ к Vite даёт доступ к API интерфейса через прокси. Разрешай доступ только своим устройствам. Для других сценариев понадобится защищённый вход.

## Проверка

```bash
make test
make build
```

Архитектура описана в [`docs/architecture`](docs/architecture/README.md).

## Работа команды и приёмка

Роли и порядок поставки: [`docs/delivery/README.md`](docs/delivery/README.md). Утверждённые сценарии: [`SPEC.md`](docs/delivery/SPEC.md), финансовые правила и API: [`CONTRACT.md`](docs/delivery/CONTRACT.md). Текущий статус: [`STATUS.md`](docs/delivery/STATUS.md).

Браузерные тесты используют собственные серверы и временную SQLite-базу:

```bash
cd frontend
npx playwright install chromium
npm run test:e2e
```

Проверяются desktop и мобильный экран 390px. Порты по умолчанию 4179 и 18089; при необходимости задать `E2E_PORT` и `E2E_API_PORT`. Тесты не подключаются к уже запущенному приложению. Команды unit/build/e2e также запускаются в GitHub Actions.

