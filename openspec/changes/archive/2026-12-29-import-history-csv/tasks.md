## 1. Подготовка и реализация

- [x] 1.1 Backend. Уточнить контракт и проверить openspec validate import-history-csv --strict
- [x] 1.2 Backend. Синтетические тесты, разбор CSV, сверка, команды, доступ и защита повторов
- [x] 1.3 Техлид и frontend. Подключить маршрут под auth и noStore, отдельный выбор и подтверждение, построчные результаты без сохранения выписки

## 2. Приёмка

- [x] 2.1 Backend. Проверить серверные тесты с race на временной SQLite
- [x] 2.2 QA и техлид. Независимая проверка повторов, истории и неизменности остатка, приватности, UI и регрессий


## Проверки backend

Режим high, ветка `feature/budget-tools`, реализация `dabab8a`. На `d8814b2` с дополнительным тестом смены набора при чтении и текущими тестами QA прошли следующие проверки.

- `openspec validate import-history-csv --strict`
- Из backend `go test -race -count=1 -timeout 90s ./internal/domain/statement ./internal/service ./internal/transport/http -run 'Statement|Import|CSV|OperationStrictCommandBoundary'`
- Из backend `go vet ./internal/domain/statement ./internal/service ./internal/transport/http`

Проверены временная SQLite и вымышленные данные, московская граница сверки, дата 0100-01-01, лимиты тела и команды, подтверждение через штатный маршрут, повтор и смена набора. Окончательная приёмка и проверка интерфейса остаются у QA и техлида.

[Приёмка, команды, SHA и ограничения](../../../../docs/delivery/BUDGET-TOOLS.md). Прогоны выполнены локально. Мобильные сценарии проверялись в эмуляции.
