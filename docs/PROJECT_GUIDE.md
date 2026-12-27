# Путеводитель по Деньговоду

Деньговод помогает оценить, хватит ли средств до выбранной даты. Пользователь входит по имени, сверяет фактический остаток, задаёт дневной бюджет и горизонт, планирует доходы и расходы в календаре. Подтверждение конкретного события связывает план с фактом. В сводке можно сравнить прогноз остатка и сумму, доступную после обязательств и резерва.

Вход по имени без пароля годится для локальной демонстрации на вымышленных данных. Повторное использование имени открывает тот же профиль. Не выставляй демонстрационный сервер в сеть. Автономная [оболочка PWA](delivery/PWA.md) не обеспечивает автономную запись финансовых операций.

## Карта запроса

| Где искать | Что происходит |
|---|---|
| [App.tsx](../frontend/src/App.tsx), [features](../frontend/src/features/) | React 19 и TypeScript 6. Маршруты входа и календаря, формы сверки, событий и настроек. |
| [api](../frontend/src/api/), [stores](../frontend/src/stores/) | TanStack Query 5 управляет серверными данными, Zod 4 проверяет ответы, Zustand 5 хранит сессию и состояние интерфейса. Учитывай смену профиля при обновлении кэша. |
| [main.go](../backend/cmd/server/main.go), [router.go](../backend/internal/transport/http/router.go) | Go и chi 5. Vite 8 проксирует запросы к /api/v1 на сервер. После входа клиент передаёт Bearer-токен. Сервер проверяет запрос и определяет пользователя. Скрытие маршрута в браузере не защищает данные. |
| [service](../backend/internal/service/), [domain](../backend/internal/domain/) | Прикладные операции и правила. Расчёты прогноза и истории лежат в domain/forecast. Суммы выражены в целых копейках, финансовые даты привязаны к Москве. |
| [sqlite](../backend/internal/repository/sqlite/), [productioncalendar](../backend/internal/productioncalendar/) | Хранилище, SQL и миграции. Производственный календарь поставляется отдельно от пользовательских данных. |

Следуй [правилам команды](../AGENTS.md). Держи SQL в хранилище и финансовые вычисления на сервере. Для формы используй существующие компоненты и API-хуки. Сверяй версии с [go.mod](../backend/go.mod), [package.json](../frontend/package.json) и lock-файлом.

## Запуск из корня Git-репозитория

Нужны Go 1.26.1, Node.js 24 LTS, npm и make. Для чистой установки выполни `(cd frontend && npm ci)`. Для изолированной проверки открой два терминала с POSIX-оболочкой.

До запуска проверь, что порт 8080 свободен на IPv4 и IPv6. Например, на macOS команда `lsof -nP -iTCP:8080 -sTCP:LISTEN` не должна вывести слушающий процесс. Если порт занят или сервер сообщил об ошибке привязки, останови проверку. Vite пересылает запросы на localhost:8080 и может попасть в другой экземпляр с рабочей базой.

**API с одноразовой базой**

```sh
cd backend && tmpdir=$(mktemp -d) && \
  HTTP_ADDR=127.0.0.1:8080 DATABASE_PATH="$tmpdir/demo.db" go run ./cmd/server
```

**Интерфейс**

```sh
cd frontend && npm run dev -- --host 127.0.0.1 --port 5173 --strictPort
```

Открой [календарь](http://127.0.0.1:5173) в отдельном профиле браузера. Для остановки нажми Ctrl+C в каждом терминале. У обычного `make dev` порты могут быть доступны другим устройствам, а сервер по умолчанию открывает `backend/data/dengovod.db`. Для QA всегда задавай временную базу. Не копируй рабочие данные в отчёты.

Для [демонстрации PWA](delivery/PWA-DEMO.md) нужна production-сборка с API под тем же origin. В режиме разработки service worker отключён.

## Проверки

- `make test` запускает Go и Vitest. `make build` собирает сервер и клиент.
- В backend запускай `go test -race ./...` и `go vet ./...`. В frontend используй `npm run lint` и `npm run test:e2e:typecheck`.
- В frontend установи Chromium через `npx playwright install chromium`. Запусти `npm run test:e2e`, для PWA — `npm run test:e2e:pwa`. Playwright поднимает отдельное окружение. Конфигурация проверок хранится в [verify.yml](../.github/workflows/verify.yml).

Для работы с требованиями используй [OpenSpec CLI](https://github.com/Fission-AI/OpenSpec/blob/main/docs/cli.md) из корня репозитория. Без глобальной установки доступен запуск через npm, например `npx --yes @fission-ai/openspec@2.4.2 doctor`.

## Где искать решения

- Требования переносятся в [OpenSpec](../openspec/specs/) постепенно. До переноса конкретной возможности используй [SPEC](delivery/SPEC.md), [финансовый контракт](delivery/CONTRACT.md) и связанные документы отдельных поставок. Активные изменения ведутся в [changes](../openspec/changes/).
- [Выбор Go и SQLite для самостоятельного размещения](architecture/ADR-self-hosted.md).
- [Архитектура](architecture/README.md) описывает проектные решения. [ADR-021](architecture/ADR-021-assistant-api.md) и [контракт ассистента](architecture/assistant-api-v1.md) описывают проект интеграции. Реализованные маршруты сверяй с router.go.
- [Цели, этап A](../openspec/changes/add-savings-goals/design.md#первый-этап-разработки). Расчёты в `backend/internal/domain/savings` и форма распределения в `frontend/src/features/savings/AllocationForm.tsx` пока изолированы от приложения и БД.
- Владелец одобрил [управление выбранным профилем через MCP](../openspec/changes/manage-finances-via-chatgpt/proposal.md) с чтением и записью. Пока это проект, ChatGPT не подключён. Отдельный порт API чтения реализован в `feature/assistant-api` и пока отсутствует в `feature/goals-core`.
- [Точка продолжения](delivery/RESUME.md) указывает последний проверенный этап. [Отчёты](delivery/README.md) сохраняют историю.
