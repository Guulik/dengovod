# Проверка зависимостей PWA

12.12.2026. Независимый backend reviewer проверил добавление vite-plugin-pwa2.0.0 относительно mainc6afc8a. Решение техлида: новые build-only moderate не блокируют #15 при текущих константных шаблонах сборки. Адресные обновления прежних зависимостей выполняются отдельно в [#19](https://github.com/Guulik/dengovod/issues/19), до #16/#17 и публичного deployment.

+Для #15 новых подтверждённых runtime-рисков по audit не обнаружил. **14 позиций = 10 прежних + 4 новых moderate**. Все 8 high относятся к зависимостям, версии которых уже были такими же в `c6afc8a`.

Новые позиции — одна цепочка:

`vite-plugin-pwa@2.0.0 → workbox-build@7.4.1 → glob@11.1.0 → minimatch@10.2.6`

`vite-plugin-pwa` и `workbox-build` получают severity от вложенных зависимостей. Уязвимые `glob/minimatch` работают при сборке, а не в браузере или Go backend. Workbox-код в service worker присутствует, но это другие модули.

Для текущего [vite.config.ts](C:/Users/sasha/Documents/ChatGPT/ДЕньговод/frontend/vite.config.ts) сценарии новых advisory не подтверждаются:

- `glob` продолжает обход после AbortSignal — Workbox вызывает `globSync` без signal. [Advisory](https://github.com/advisories/GHSA-3g3m-2fjr-6pw4)
- Обход absolute-ignore при фигурных скобках в пути — здесь `globIgnores` относительные. [Advisory](https://github.com/advisories/GHSA-c6wh-w8c3-cv3g)
- Amplification в minimatch требует контролируемого атакующим шаблона; шаблоны заданы константами сборки. [Advisory](https://github.com/advisories/GHSA-g3hv-75wg-m249)
- Ошибки `minimatch.escape()` требуют соответствующего использования; в просмотренном пути Workbox/glob такого вызова нет. [Advisory](https://github.com/advisories/GHSA-c859-jr93-m5j4)

**Override для этой цепочки сейчас не рекомендую.** По опубликованным диапазонам исправления требуют `glob ≥14.0.6` и `minimatch ≥11.0.8`, тогда как Workbox требует glob `^11.0.1`. Это замена major-версий вне заявленной совместимости. Audit предлагает downgrade PWA-плагина до `1.1.0` — автоматически применять его тоже не следует.

Из прежних находок заслуживают отдельного небольшого обновления:

- **Vite 8.1.4 → 8.1.6:** patch исправляет известные launch-editor проблемы на Windows. У проекта `server.host: true`, поэтому это практически значимый риск доступного по сети dev-сервера; статическая production-сборка этот сервер не содержит. [Advisory](https://github.com/advisories/GHSA-587h-7wmj-h5pm)
- **react-router-dom/react-router 7.18.1 → ≥7.18.5:** runtime-зависимость. SSR/RSC-проблемы не соответствуют текущему BrowserRouter, но route-matching ReDoS затрагивает и браузерный режим. [Advisory](https://github.com/advisories/GHSA-x8j4-g9rr-8j87)
- **Zod 4.4.3 → ≥4.6.6:** runtime-зависимость; большие невалидные массивы могут вызвать чрезмерное потребление памяти. Здесь вход — ответы API, поэтому прямого публичного серверного сценария не показано. Обновление полезно перед #16/#17 с локальными данными. Это minor, не patch. [Advisory](https://github.com/advisories/GHSA-mrhx-c7xc-m3w5)

Остальные прежние позиции — инструменты сборки/тестирования: `@vitest/mocker`, `vitest`, `nanoid`, `postcss`, `source-map-js`, `undici`. Их нельзя считать браузерными уязвимостями только по итоговой severity.

Рекомендация техлиду: **не блокировать #15 новыми moderate**, зафиксировать условия недостижимости; обновления Vite и Router провести отдельным адресным изменением с обычными проверками. Package, lock, production и git не менял.
