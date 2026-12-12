# Независимая QA business: DV-7

Дата итогового прогона и отчёта: **12.12.2026, Europe/Moscow**. Основание: APPROVED `docs/delivery/DV-7.md` и нормативная сверка `docs/delivery/DV7-SOURCES.md`, включая обязательную привязку Verification.SourceSHA256 к исходным байтам.

**Результат: PASS.** Все **69 независимых бизнес-тестов верхнего уровня** прошли: прежние 48 + **21 DV-7** (10 HTTP, 4 provider/normalizer, 7 importer/fetch). Табличные подслучаи отдельно в это число не включены. Полный Go test, vet и build также завершились с exit 0. Продуктовых расхождений в принятой backend-матрице не обнаружено; ожидающих пунктов этой матрицы нет.

Проверяемый снимок, переданный техлидом: ветка `release/DV-7`, checkpoint `f806fba02951597f8fa871ed28b58b4a8b418fe2`, production backend `ea334fca158867c9cdee1b6689b623526746a4fd` без последующих изменений. Три QA Go-файла сохранены в checkpoint до паузы. При финальном возобновлении тесты и production не изменялись; создан только этот отчёт. QA не переключал ветки, не выполнял git-write и не открывал пользовательскую SQLite или исходную копию `O:\tre\dengovod`.

## Команды и фактические результаты

Рабочий каталог Go: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\backend`. Среда: `go version go1.26.5 windows/amd64`, `CGO_ENABLED=0`. Для каждого процесса использован отдельный временный build cache:

```powershell
$env:GOCACHE = Join-Path $env:TEMP 'dengovod-qa-business-go-build'
go test ./... -run '^TestBusiness' -count=1 -v -timeout=120s
go test ./... -count=1 -timeout=120s
go vet ./...
go build ./...
```

- **Полный бизнес-набор: PASS, exit 0.** Productioncalendar 1.597 s, sqlite 2.565 s, HTTP 5.486 s. Все 69 функций и их табличные варианты выполнены. Остальные пакеты при фильтре TestBusiness не содержат подходящих тестов — сообщения `no tests to run` не считаются дополнительными проверками.
- **Полный Go-набор: PASS, exit 0.** Cmd/calendar-import 2.147 s, domain 1.107 s, forecast 0.952 s, productioncalendar 4.400 s, sqlite 5.723 s, HTTP 9.119 s. Cmd/server, domain/repository и service — без тестов.
- **`go vet ./...`: PASS, exit 0.**
- **`go build ./...`: PASS, exit 0.**
- **`gofmt -l`** трёх QA Go-файлов — пустой вывод, форматирование соответствует gofmt. Использовалась проверка без `-w`.

Go дополнительно печатал отказ доступа при создании служебного `AppData\Roaming\go\telemetry\local\upload.token`. Он не остановил команды: коды завершения 0, тестовые пакеты PASS. Настройки Go/телеметрии пользователя QA не менял. Это диагностическое сообщение окружения, не failure приложения.

Адресный прогон до паузы **06.12.2026** уже прошёл и отдельно 12.12 не повторялся:

```powershell
go test ./internal/productioncalendar ./internal/transport/http -run '^TestBusinessDV7' -count=1 -v -timeout=120s
```

Его существующий результат: **21 тест DV-7 PASS, exit 0**, productioncalendar 2.123 s, HTTP 1.915 s. После просьбы остановиться были получены только результаты уже выполнявшейся команды; новые прогоны тогда не запускались. Итоговые результаты 12.12 выше получены после явного возобновления пользователем и включают DV-7 внутри полного бизнес-набора и полного Go-набора.

## Устройство независимых проверок

HTTP-тесты используют настоящий router → service → временную SQLite, реальные опубликованные fixtures, fake app.Now и действительную авторизацию приложения. Для ошибок provider используется согласованный `service.WithProductionCalendar(productioncalendar.NewProvider(fs.FS))` с изолированной копией настоящих файлов. Финансовые ответы не подменяются моками.

Provider/importer проверяются внешним пакетом `productioncalendar_test`, через публичные Normalize/NewProvider/Years/Year/Stage/Publish/Fetch. Импорт выполняется только в `t.TempDir`; исправленные и испорченные кандидаты не попадают в исходную папку data. Синтетическая verification относится только к временному тестовому хранилищу и не означает нормативного утверждения новых исходных байтов для поставки.

Fetch-тесты используют переданный локальный RoundTripper: успех, отключённый источник, HTTP 503, malformed HTTP 200, превышение размера и запрещённый redirect. Живой XMLCalendar для выполнения тестов не нужен. Runtime API и provider читают локальный embedded/fs.FS набор; готовый кандидат не является публикацией.

Контрольные SHA256 закреплены буквальными значениями из DV7-SOURCES. Хэши байтов независимо проверяются стандартным crypto/sha256, без production Hash. Месячные/годовые нормы и контрольные даты заданы literal-ожиданиями; списки рабочих дат января 2026 и февраля 2024/2026 также закреплены явно. Подсчёт типов возвращённых дней используется только как дополнительный инвариант согласованности DTO, а не как единственный oracle правильности календаря.

Нормативную сверку всех 1461 исходных дат выполнил backend reviewer, её основания и ограничения сохранены в DV7-SOURCES. Эта QA проверяет совпадение точных reviewed raw bytes, полноту 1461 дат в API, метаданные и независимые контрольные нормы/даты; отдельный полный нормативный расчёт всех типов дней повторно не заявляется.

## Матрица — все пункты PASS

**HTTP/API — 10 тестов.**

1. `TestBusinessDV7CatalogContainsInitialVerifiedYears`: начальный каталог точно `[2024,2025,2026,2027]`, в возрастающем порядке.
2. `TestBusinessDV7PublishedYearsHaveCompleteDTOAndLiteralNorms`: RU/FIVE_DAY/VERIFIED, revision, источник/даты/исходный SHA256; 12 уникальных месяцев; все 365/366 уникальных дат по возрастанию, четыре допустимых типа, обязательные nullable поля. Январь 2026 = 15, февраль 2024 = 20, февраль 2026 = 19. Годовые рабочие/сокращённые: 2024 = 248/5, остальные = 247/4. Проверены рабочие/сокращённые субботы 27.04.2024, 02.11.2024, 28.12.2024, 01.11.2025, 20.02.2027; 09.01.2026, 03.11.2025 и согласованные выходные 2027; 30.04.2026 SHORTENED.
3. `TestBusinessDV7CalendarEndpointsRequireAuthentication`: каталог и год, включая отсутствующий/неверный год, без действительной сессии дают 401 UNAUTHORIZED; календарных данных в ошибке нет.
4. `TestBusinessDV7InvalidAndUnavailableYearsNeverFallBack`: восемь неверных форм года дают 400 VALIDATION_ERROR; корректные, но отсутствующие 0001/2023/2028/9999 дают 404 PRODUCTION_CALENDAR_YEAR_UNAVAILABLE. Нет fallback или частичного календаря.
5. `TestBusinessDV7SharedCalendarReadsPreservePrivateFinancialState`: пользователи A/B, один без якоря, получают одинаковый календарь. Settings/events/categories/overrides/balance/forecast/финансовый calendar пользователя A до и после чтения совпадают.
6. `TestBusinessDV7ManualSalaryPersistsWhenCalendarYearIsUnavailable`: после 404 календаря ручной доход в системной SALARY сохраняется с точной суммой и category_id; пустой комментарий не заменяется отображаемым названием.
7. `TestBusinessDV7PublishedYearIsIndependentOfClockAndRepeatedReads`: fake Now меняется между 2024 и 2028, включая московскую границу даты; опубликованный календарь 2026, revision и provenance остаются неизменными.
8. `TestBusinessDV7DamagedYearDoesNotDisableHealthyYearsOrFinancialAPI`: повреждение XML/SHA или manifest даёт 503 PRODUCTION_CALENDAR_UNAVAILABLE без days/months; неверифицированный год — 404. Год исключён из каталога, здоровый 2024 доступен, финансовый CRUD/подтверждение/баланс работают.
9. `TestBusinessDV7CatalogueReflectsLocalVerifiedFilesInsteadOfHardcodedYears`: подставленный набор с двумя годами возвращает именно `[2024,2027]`; удалённый 2026 — 404. Статический каталог в обработчике этим сценарием не проходит.
10. `TestBusinessDV7CandidateDirectoryIsNotAPIPublication`: candidate без published manifest не виден в API; каталог — `[]`, год — 404; ручная операция создаётся.

**Provider/normalizer — 4 теста.**

11. `TestBusinessDV7ReviewedRawBytesAndManifestEvidence`: четыре точных исходных SHA256, VERIFIED manifest, версия нормализатора, verification с тем же raw SHA, сохранённые первичные нормативные ссылки и literal годовые нормы.
12. `TestBusinessDV7CorruptYearIsIsolatedFromHealthyYears`: 11 вариантов повреждения/неверифицированности — raw checksum, отсутствующий object, malformed manifest, страна, год, normalizer version, revision, source_date, отсутствие verification, неверный verification SHA, CANDIDATE. Ошибочный год не возвращает частичные days; остальные три доступны; неизвестный год не подменяется.
13. `TestBusinessDV7ProviderHonorsCancelledContext`: отменённый context у Years/Year возвращает context.Canceled без частичных результатов.
14. `TestBusinessDV7XMLMonthDayExceptionsAndZeroNorm`: неоднозначная `02.03` означает 3 февраля, не 2 марта; f=`01.10` — 10 января без требования отдельного XML-исключения. t=3 делает субботу рабочей, t=2 делает воскресенье сокращённым рабочим с вкладом ровно 1. Старый XML без страны разворачивается как RU в доверенном контексте; нулевая месячная норма остаётся допустимым значением данных.

**Importer/fetch — 7 тестов.**

15. `TestBusinessDV7StagePublishAndIdenticalImportsAreSeparateAndIdempotent`: Stage создаёт только candidate, API provider его не публикует. Повтор с новым retrieved_at — no-op без изменения файлов/revision. Публикация без evidence или с неверной revision отклонена; явный Publish работает; повторные Stage/Publish сохраняют активные файлы byte-for-byte.
16. `TestBusinessDV7CorrectedCandidateCannotReplacePublishedDataUntilVerified`: синтетическое изменение только 30 апреля даёт новую revision и точный ChangedDates, до Publish активен старый календарь. Старый raw SHA verification отклонён. Новая явная verification публикует исправленный временный набор, старый immutable object не перезаписан.
17. `TestBusinessDV7SameRevisionDifferentRawBytesCannotReuseOldVerification`: добавленная XML whitespace сохраняет normalized revision, но меняет raw SHA. При замене кандидата старое подтверждение байтов не принимается; активная версия и все файлы до/после отказа совпадают.
18. `TestBusinessDV7InvalidCandidatesPreserveEveryPublishedByte`: 15 вариантов malformed/wrong year/country/missing sections/duplicate date/неверной даты/невисокосного 29.02/DD.MM/unpadded/unknown type/ссылки h/working holiday/неверного или собственного f/trailing document. Каждый отказ сохраняет весь snapshot файлов и прежний активный SHA.
19. `TestBusinessDV7CandidateWriteFailureAndCancelledPublishKeepActivePair`: реальный отказ замены candidate-файла из-за целевой директории не меняет действующую пару published manifest + source object. Отменённый Publish не меняет файлы. Неиспользуемый новый immutable object после отказа установки кандидата допустим; активные данные остаются корректными и byte-identical.
20. `TestBusinessDV7FetchUsesLocalTransportAndFailuresPreserveActiveVersion`: пять транспортных сценариев; успешное чтение не меняет raw bytes. Сеть/503/oversize отклонены, malformed body не проходит Stage. Старые активные/candidate файлы сохранены.
21. `TestBusinessDV7UntrustedFetchAndRedirectAreRejectedBeforeLeavingTrustedSource`: четыре недоверенных URL не достигают транспорта; redirect с разрешённого источника на чужой host отклонён до второго запроса.

## Границы результата и передача

- Backend/API/provider/import business-матрица выполнена полностью. Новых тестов после возобновления 12.12 не добавлялось, ожидания не менялись; принятые QA-файлы остаются замороженными до решения ревью.
- Браузерные расчёт/BigInt/half-up, переключение года, stale response/AbortSignal, сворачивание, native validation, отображение названия зарплаты, aria/клавиатура и mobile относятся к frontend/e2e QA. Эти API-тесты не объявляются браузерными e2e и не заменяют соответствующий отчёт.
- Локальный `go test -race` не запускался при CGO_ENABLED=0; race остаётся проверкой CI. Полный обычный Go-набор, включая собственные cmd/calendar-import tests исполнителя, выполнен; отдельный ручной запуск CLI-бинарника этой QA не заявляется.
- Сбой питания/crash процесса в момент финального rename, многопроцессная гонка публикации и произвольное изменение ОС/прав доступа не моделировались. Проверены конкретные отказы валидации, raw-byte verification, установки candidate и отмена Publish, указанные в матрице.

Реальная пользовательская база не использовалась. Публикацию ветки, PR/CI/merge и закрытие issues выполняет техлид после остальных проверок и ревью; этот отчёт фиксирует независимую backend business-приёмку.
