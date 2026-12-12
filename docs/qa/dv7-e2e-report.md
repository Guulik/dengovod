# DV-7: независимая e2e-приёмка

Обновлено: **2026-12-12**, Europe/Moscow. Источник ожиданий — APPROVED `docs/delivery/DV-7.md`, issues #7/#11/#12. **Окончательная production-база: backend `ea334fc`, frontend/HEAD `c43f7c2`. Итог — 66/66 PASS, 33 desktop + 33 mobile, 0 failed, 0 skipped, 0 flaky, errors=[].** После полного зелёного результата QA-файлы заморожены.

История до последнего fix: на frontend checkpoint `f806fba` новые DV-7 дали **14/14 PASS**, затем полный набор — **64/64 PASS**. Дополнительная native-month проверка выявила P2 (**2/2 FAIL**), не покрытый исходными 64. После production fix `c43f7c2` адресный повтор — **2/2 PASS, 0 skipped**, затем итоговый полный — **66/66 PASS**. Все исходные и окончательные отчёты сохранены раздельно.

## P2: незавершённый type=month — воспроизведение и исправление

Независимый `frontend/e2e/dv7-native-month.spec.ts` работает с реальным Chrome, настоящим API и новой SQLite. До исправления, без подмены JSON и без присваивания DOM value/validity, воспроизведено:

1. В новом доходе SALARY указать ручные **1234 ₽** и раскрыть помощник; оклад 100000, месяц 2026-01, число рабочих дней 10 дают обычный расчёт.
2. Щёлкнуть сегмент нативного месяца и удалить его клавишей Backspace; альтернативная последовательность теста — ArrowRight → Backspace. После Tab: `value=""`, `validity.badInput=true`, `validity.valid=false`.
3. Нажать «Сохранить» при раскрытом помощнике и неизменной положительной ручной сумме.

Ожидалось: событие сохраняется с amount=123400, ошибка помощника не блокирует основной form. Фактически: форма остаётся открытой, в обоих trace.network **0 POST /api/v1/events**. Assert закрытия формы не проходит; это реальное native-validation ограничение UI, не ошибка QA-селектора/API. Нативные флаги приложены к HTML report как `native-month-validity`. Ни collapse, ни force click, ни обход native validation тестом не применялись.

Исходный адресный `$env:E2E_BROWSER_CHANNEL='chrome'; npx.cmd playwright test e2e/dv7-native-month.spec.ts` — **2 FAIL, 0 PASS, 0 skipped**, exit 1, 35.6 с. Это тот же production JS `index-D8p7b_vg.js`, что в исходном зелёном прогоне 64. Повторов/полного набора до сигнала готовности fix не выполнялось.

После production fix `c43f7c2` выполнена та же адресная команда: **2 PASS, 0 failed, 0 skipped, 0 flaky**, exit 0, 10.8 с. В обоих приложенных native metadata и в итоговом полном прогоне сохранены **`value="", badInput=true, valid=false`** — сценарий действительно воспроизвёл нативное незавершённое поле и не был пропущен. Нажатие «Сохранить» теперь создаёт через настоящий API событие с ручной суммой **123400 коп.**, что дополнительно подтверждено GET списка событий. Проверка успешна в desktop и mobile-390; финансовые/валидационные assertions QA не ослаблялись.

## Изоляция

Существующий стенд собирает production frontend и настоящий Go backend, запускает их на отдельных 4179/18089 и создаёт новую SQLite в системной временной папке. Пользовательская БД, исходный O: и live 5173/8080 не используются. Production, backend, delivery-документы, git и package/config QA не меняет.

Все календарные данные читаются из настоящего авторизованного `/api/v1/production-calendar/{year}`. Финансовые операции создаются в настоящем API тестовых профилей. Ожидания 15 рабочих дней января 2026, 66666.67/100000 ₽ и конкретные даты-исключения заданы из ТЗ, production-библиотека расчёта в тесты не импортируется. Для выбора всех рабочих дат используется фактический календарь API, при этом их количество отдельно ожидается равным 15.

Проверка задержки удерживает неизменённый реальный ответ 2025 года через `route.fetch`, затем возвращает его после выбора 2026. Проверка неизвестного года использует настоящий 404 для 9999; ответа-подделки и fallback-данных нет. Повреждённые/неполные ответы и 503 опубликованного года не имитируются в e2e: это отдельная provider/API и frontend schema/component приёмка. Проверку публикации/импорта источников этот отчёт не заменяет.

## Новые сценарии

- Январь 2026: API норма 15 и 09.01 нерабочий; число дней 10 даёт 66666,67 ₽, 15 — ровно 100000 ₽. Сумма меняется только явной кнопкой. Применённые 66666,67 сохраняются и видны после reload; дата выплаты остаётся прежней.
- Режим дат января: 10 уникальных рабочих дат дают тот же результат; выключение/повторное включение даты меняют счётчик 10→9→10. Выходной 09.01 disabled; все 15 рабочих дат дают и сохраняют 100000 ₽.
- Ноябрь 2025: 01.11 SHORTENED и доступен, 03.11 нерабочий и disabled. Проверяются рабочая суббота 27.04.2024 и сокращённый 30.04.2026. Смена года/месяца сбрасывает выбор; февраль 2024 — 29 календарных дат/20 рабочих, 2026 — 28/19. Оклад, ручная сумма и дата выплаты сохраняются.
- По умолчанию калькулятор свёрнут, `aria-expanded`/`aria-controls` согласованы. Enter/Space раскрывают и сворачивают; после повторного раскрытия оклад, месяц и дни сохраняются, сумма не применена. Неверное число дней помощника не блокирует сохранение положительной ручной суммы.
- Настоящий 404 неизвестного года: применение заблокировано, старый результат не используется, ручные 76543,21 ₽ и дата выплаты сохраняются в событии даже при раскрытом помощнике.
- Загрузка другого года: применение блокируется до получения подходящих данных; поздний реальный ответ 2025 не переписывает выбранный январь 2026, норму 15, результат и ручную сумму.
- Пустой комментарий SALARY показывает «Зарплата», а API сохраняет пустую строку. Свой комментарий имеет приоритет. После подтверждения и редактирования категории/комментария серии факт сохраняет «Зарплата» по снимку. Доход без категории и комментария остаётся «Без комментария». Все названия повторно проверяются после reload.

Проекты: desktop 1440×1000 и mobile 390×844. В основных мобильных сценариях выполняется resize до 320×844 перед применением/сохранением, сменой календаря или повторным раскрытием. Отсутствие горизонтальной прокрутки проверено. На обеих ширинах визуально просмотрены реальные viewport-снимки с суммой, кнопкой раскрытия, окладом, месяцем, нормой, числом дней, результатом, применением и подписью источника. Поля и текст читаются, горизонтальной обрезки нет. Высокий помощник доступен через штатную вертикальную прокрутку модального окна. Обрезка первоначального element-crop со sticky header исправлена только в QA-захвате: сохраняются два реальных положения viewport, DOM не меняется.

## Намеренная адаптация старых сценариев

Только `frontend/e2e/salary.spec.ts` и `frontend/e2e/zz-visual.spec.ts`:

- Добавлено первое явное раскрытие калькулятора (#11).
- Пример 15/30 календарных дней заменён утверждённым 10/15 рабочих дней января 2026 (66666,67 ₽).
- 1 и 29 февраля 2024 — два рабочих дня из нормы 20: ожидается 10000 ₽ вместо прежних 6896,55 ₽.
- Half-up проверяется на 0,01 ₽ × 10/20; границы числа дней и сброс режима теперь используют рабочую норму 15. Для выбора даты вместо нерабочего 1 января используется рабочий 12 января.
- Визуальный сценарий использует новый январский расчёт 66666,67 ₽.

Сохранены проверки ручной корректировки суммы, DTO, reload, выплаты, нулевой операции и неверного ввода. Другие прежние сценарии не менялись, под фактические баги ожидания не подгонялись.

## Команды и результаты

Рабочая директория: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend`.

- `npm.cmd run test:e2e:typecheck` — PASS, включая дополнительный native-month spec.
- `npm.cmd run lint` — PASS, включая новый native-month spec.
- `npx playwright test --list e2e/dv7-calculator.spec.ts e2e/dv7-calendar-errors.spec.ts e2e/dv7-salary-title.spec.ts` — PASS, 14 проверок.
- `npx.cmd playwright test --list` — PASS, полный discovery: **64 проверки в 12 файлах**. Это обнаружение тестов, не браузерный прогон.
- Прежний адресный старт 2026-12-06 отменён по прямой просьбе пользователя после 5 завершённых PASS; это **отмена**, не product failure и не полный результат.
- `$env:E2E_BROWSER_CHANNEL='chrome'; npx.cmd playwright test e2e/dv7-calculator.spec.ts e2e/dv7-calendar-errors.spec.ts e2e/dv7-salary-title.spec.ts` — **14/14 PASS**, exit 0, `14 passed (51.6s)`. Начало **2026-12-12 09:32:24 MSK**, HTML duration **51560.421 мс**; desktop 7, mobile 7.
- `$env:E2E_BROWSER_CHANNEL='chrome'; npx.cmd playwright test` — **64/64 PASS**, exit 0, `64 passed (2.2m)`. Начало **2026-12-12 09:34:05 MSK**, HTML duration **129439.727 мс (129.4 с)**; desktop 32, mobile 32.
- Независимо прочитаны embedded ZIP обоих зелёных отчётов: `total=14/64, expected=14/64, unexpected=0, flaky=0, skipped=0, ok=true, errors=[]`. Зелёный полный `.last-run.json` также был `passed`, `failedTests=[]`. После добавления отдельного P2 последний report/results относятся к двум красным native-month проверкам, а зелёные HTML архивированы.
- Полный запуск работал с `%TEMP%/dengovod-e2e-dcJ2io/test.sqlite`; после teardown каталога нет, слушателей 4179/18089 — 0. Перед первым запуском 12.12 оба порта были свободны; чужие процессы не останавливались. Браузер: установленный Chrome **158.0.8127.108**, Playwright 1.65.1; это Chrome fallback, не пользовательский профиль браузера. Production build и Go backend успешны.
- После fix `c43f7c2`: `$env:E2E_BROWSER_CHANNEL='chrome'; npx.cmd playwright test e2e/dv7-native-month.spec.ts` — **2/2 PASS**, exit 0, `2 passed (10.8s)`. Начало **2026-12-12 09:44:13 MSK**, HTML duration **10770.609 мс**; failed/skipped/flaky=0. Исходный красный repro не перезаписан.
- Окончательный `$env:E2E_BROWSER_CHANNEL='chrome'; npx.cmd playwright test` — **66/66 PASS**, exit 0, `66 passed (2.1m)`. Начало **2026-12-12 09:45:21 MSK**, HTML duration **127338.500 мс (127.3 с)**; desktop=33, mobile-390=33.
- Независимая проверка embedded ZIP окончательного полного отчёта: `total=66, expected=66, unexpected=0, skipped=0, flaky=0, ok=true, errors=[]`. По файлам: calendar-midnight 2; DV7 calculator 8, calendar-errors 4, native-month 2, salary-title 2; DV8 draft 6, day-cost 6, rollover 4; plan/fact 12; regression 10; salary 6; session-mutation 2; visual 2. Во всех expected=total и skipped=0. `.last-run.json`: `status=passed`, `failedTests=[]`.
- Итоговый стенд использовал `%TEMP%/dengovod-e2e-SjIMGR/test.sqlite`; после teardown каталог отсутствует, слушателей на 4179/18089 — 0. В production и тестовых файлах после полного зелёного прогона изменений QA не делал; завершён только этот отчёт.

## Артефакты

Абсолютные пути:

- Зелёный полный HTML report **64/64**: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\dv7-full-64-report\index.html`.
- Зелёный адресный DV-7 report **14/14**: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\dv7-targeted-report\index.html`.
- Красный native-month report до fix **2 FAIL**: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\dv7-native-month-before-fix-report\index.html`.
- Зелёный native-month report после fix **2/2 PASS**: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\dv7-native-month-after-fix-report\index.html`.
- Окончательный полный report **66/66 PASS**: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\dv7-full-66-report\index.html` (также в стандартном `report/index.html`).
- Его screenshot/error-context/trace по проектам: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\history\dv7-native-month-before-fix-results\`.
- Ввод и раскрытие, 390px: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\visual\dv7-calculator-inputs-390.png`.
- Ввод и раскрытие, 320px: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\visual\dv7-calculator-inputs-320.png`.
- Результат/применение, 390px: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\visual\dv7-calculator-viewport-390.png`.
- Результат/применение, 320px: `C:\Users\sasha\Documents\ChatGPT\ДЕньговод\frontend\e2e\.artifacts\visual\dv7-calculator-viewport-320.png`.

## Изменённые QA-файлы

- Новые: `frontend/e2e/dv7-helpers.ts`, `dv7-calculator.spec.ts`, `dv7-calendar-errors.spec.ts`, `dv7-salary-title.spec.ts`; дополнительная P2-регрессия — `dv7-native-month.spec.ts`.
- Намеренно адаптированы: `frontend/e2e/salary.spec.ts`, `frontend/e2e/zz-visual.spec.ts`.
- Отчёт: `docs/qa/dv7-e2e-report.md`.

Native-month P2 закрыт независимыми **2/2** и окончательным полным **66/66**, без skip и без обходов QA. Открытых блокирующих дефектов в покрытых браузерных сценариях нет. QA-файлы заморожены; продуктовый код и git QA не менял, финансовые ожидания не ослаблялись. Проверки источников/импорта, повреждённых provider-наборов и полный CI остаются отдельными доказательствами техлида и независимой backend/frontend приёмки.
