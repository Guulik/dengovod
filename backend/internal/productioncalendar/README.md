# Производственный календарь РФ

Провайдер обслуживает только опубликованные проверенные годы из embedded-набора.
HTTP не обращается к XMLCalendar. При обновлении данных сохранённые операции не меняются.

Команды ниже выполняются из каталога `backend`.

## Добавление года или исправление

1. Импортировать кандидат из доверенного источника:

```powershell
go run ./cmd/calendar-import -year 2026 -url https://raw.githubusercontent.com/xmlcalendar/data/master/ru/2026/calendar.xml
```

Либо импортировать локальный XML с указанием его происхождения:

```powershell
go run ./cmd/calendar-import -year 2026 -input ./calendar.xml -source-url https://xmlcalendar.ru/data/ru/2026/calendar.xml
```

При известном upstream commit передать `-upstream-commit <commit>`.
Команда выводит revision, предыдущую revision и изменённые даты. Одинаковый календарь
возвращает `unchanged: true`, не переписывая время получения опубликованного набора.
Кандидат находится в `data/candidates/YYYY.json`; его нет в API.

2. Независимо сверить исходные XML-байты и нормализованные даты с нормативными
документами. Зафиксировать SHA256 исходного файла, revision, проверившего и ссылки.
Одного существования XML на внешнем сайте недостаточно. Начальные 2024–2027 сверены
в `docs/delivery/DV7-SOURCES.md` от корня репозитория.

3. Отдельно опубликовать именно сверенный кандидат:

```powershell
go run ./cmd/calendar-import -publish -year 2026 -revision "sha256:<revision из проверки>" -source-sha256 "<точный SHA256 из проверки>" -verified-by "<проверивший>" -verified-at "2026-12-06T12:00:00Z" -reference "https://<первичный нормативный документ>"
```

`-reference` можно повторять. Без `-verified-at` используется текущий UTC.
Флаги скачивания и публикации нельзя объединить. Неверные revision/SHA, повреждённый
XML или отсутствие свидетельств проверки не заменяют действующий manifest.

XML хранится как `data/objects/<sha256>.xml`. Публикация сначала проверяет объект,
затем заменяет указывающий на него `data/published/YYYY.json` через временный файл
в том же каталоге и rename. Старые объекты не удаляются автоматически.
Все файлы в `data` защищены `.gitattributes -text`: Git не меняет проверенные байты.

## Проверки и доставка

```powershell
go test ./internal/productioncalendar ./cmd/calendar-import ./internal/transport/http -count=1
go test ./... -count=1
go vet ./...
go build ./...
go build -o ./bin/dengovod.exe ./cmd/server
```

После обновления embedded-набора техлид перезапускает приложение собранной версией
с прежними штатными `DATABASE_PATH` и `HTTP_ADDR`. Импортёр не открывает SQLite.
Во время разработки сервер с пользовательской базой не запускается.

Проверка после штатного перезапуска: авторизованные GET `/api/v1/production-calendar`
и `/api/v1/production-calendar/2026`. Неизвестный или непроверенный год даёт 404;
повреждённый опубликованный год — 503 и исключается из каталога, остальные годы
и финансовые функции продолжают работать.

## Тестовый провайдер

`productioncalendar.NewProvider(fs.FS)` принимает корень с `published` и `objects`.
Внедрение: `service.New(store, service.WithProductionCalendar(provider))`.
Тесты импортёра используют временные каталоги, фиксированные XML и подставной HTTP
client для `Fetch`; они не требуют живого интернета и не меняют встроенные данные.
