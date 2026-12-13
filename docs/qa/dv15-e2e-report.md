# DV-15 independent PWA acceptance

Status: PWA demonstration checks passed on 13 December 2026. Full PWA results and targeted privacy reruns are recorded below. The legacy suite is deferred.

Contract: APPROVED `docs/delivery/DV-15.md`. Production/backend/delivery files and Git state are owned by other contributors; QA changes are restricted to the PWA fixture/config/specs, the explicitly requested independent business test and this report. User databases and live ports 5173/8080 are not used.

## Isolated deployment protocol

Run from `frontend`:

```powershell
$env:E2E_BROWSER_CHANNEL='chrome' # optional installed-Chrome fallback
npx.cmd playwright test --config playwright.pwa.config.ts
```

`e2e/pwa-server.mjs` reserves UI 4180, dev UI 4181 and API 18090 before starting anything; an occupied port is an error, never a reason to reuse/kill an unknown process. Overrides: `E2E_PWA_PORT`, `E2E_PWA_DEV_PORT`, `E2E_PWA_API_PORT`. A generated temporary directory holds the real Go executable, fresh SQLite and separate production outputs A/B. The fixture never points the backend at repository/user data. Shutdown kills only its child and removes only its validated generated temporary directory.

The agreed frontend contract is `PWA_BUILD_ID=A` / `PWA_BUILD_ID=B` for two real Vite production builds. A QA-only Vite HTML plugin additionally inserts an opaque `e2e-build` meta marker to prove which document loaded. No production source hook or financial response replacement is needed. The host rejects identical generated A/B workers. Both versions use one origin; old hashed assets remain available for an old open tab.

`POST /__e2e__/control` requires a random per-run header token, exists only on the QA host and switches the public files served on the same origin. It also permits a worker HTTP 503 or delaying/disconnecting a selected API transport request. API requests which are released are proxied to the real backend unchanged. A disconnected confirmation receives no invented financial JSON; the event created before it remains a real backend row. These transport faults are explicitly simulated network failures, not mocked financial API data.

The ordinary Playwright config remains `serviceWorkers: block`; its only matching change excludes `pwa*.spec.ts`. The separate `playwright.pwa.config.ts` uses `serviceWorkers: allow` and matches only PWA specs on desktop 1440 and mobile 390. Mobile install/offline/update visual checks resize to 320 and capture both widths; the entire identical Chromium protocol matrix is not repeated a third time. Reports/results are separate from the historical 66-test suite.

## Prepared scenarios

14 scenarios × 2 projects = 28 prepared PWA cases:

- Manifest names, scope/start URL/id, language, MIME, actual PNG dimensions 192/512/maskable512/apple180, same-origin resources and public-cache allowlist.
- Active real SW, offline transition, closing the online page and opening a fresh offline document, truthful network error instead of a zero balance/onboarding; offline API/service/file probes must never become HTML fallback; recovery online.
- Two real profiles, login/logout, real financial POSTs and backend verification; cache URL/header/body audit for API routes, mutations, fixture routes, tokens, private comments and control sums.
- Waiting A→B with no unsolicited reload; event draft and Later; update guards for balance, horizon, settings, day details, day cost, series editor, occurrence confirmation and onboarding.
- Actual pending POST, real event creation, interrupted confirmation, pending-confirm guard, retry against the real API and exactly one event.
- Another tab applies B while A keeps an unsaved draft; an actual controllerchange must occur without reloading the draft tab, which can still save the real operation.
- A different visible month/selected day survives the update offer; closing the day permits applying B and restores the visible month; logout/login/reload isolates the next user's navigation.
- Failed worker update leaves A usable and permits retry B; failed initial registration leaves the ordinary financial site usable without claiming offline readiness.
- Install decline and fallback UI, iOS instructions, emulated standalone visibility and actual dev mode without SW/cache.

Every default browser context records page errors and real worker error/console events. Unexpected exceptions and duplicate `respondWith`/`InvalidStateError` fail acceptance. Expected failed-fetch diagnostics from deliberate offline/disconnection are retained in attachments. Runtime audit does not replace worker fetches or suppress exceptions.

Install prompt events and standalone/iOS environment are explicitly UI simulations; viewport/CDP or JavaScript emulation is not a physical mobile installation. Physical device install and public HTTPS remain for #18. No #16 financial snapshot persistence or #17 background queue/idempotency claim is made.

## Preparation checks

- `npx.cmd tsc --project e2e/tsconfig.json`: PASS.
- `node --check e2e/pwa-server.mjs`: PASS.
- Targeted `npx.cmd oxlint` for all new QA TypeScript/fixture/config files: PASS.
- Full `npm.cmd run build` (`tsc -b && vite build`), after fixing QA-only Testing Library options and explicitly typing the reload spy: **PASS**, including generated real SW (`vite-plugin-pwa 2.0.0`, 9 precache entries). The non-blocking existing large-bundle warning remains. Independent 8-scenario UI rerun after these type fixes: **8 PASS / 0 FAIL / 0 SKIP**, 23.18s. No production source was changed for these fixes.
- `npx.cmd playwright test --config playwright.pwa.config.ts --list`: discovery only; final prepared count 28 (browser execution pending).
- `npx.cmd playwright test --list`: existing 66 tests in 13 files; no PWA multiplication.
- Independent observable UI tests are in `src/pwa/pwa.business.test.tsx`; real controls/controller/dialog/mutation lifecycle, substituted browser facade. `npx.cmd vitest run src/pwa/pwa.business.test.tsx`: **8 PASS / 0 FAIL / 0 SKIP**, 15.04s. Initial run was 6 PASS, 2 QA selector failures because a field label includes help text. Only selectors were corrected. The restricted sandbox first refused Vite child-process spawning (`EPERM`); the authorized Windows process run completed successfully. These UI results are not real-SW e2e evidence.

## Demonstration checks

The initial broad PWA run on `a0bff9b` recorded 18 passes and 10 failures. Its [Playwright report](../../frontend/e2e/.artifacts/pwa-full-initial-report/index.html) preserves those results. The 13 December scope covers the PWA demonstration and defers the broader matrix and the 66-case legacy rerun.

Targeted baseline on `a0bff9b`: **10 passed, 0 failed, 0 skipped, 0 flaky** (1.2 minutes). Chrome desktop and mobile 390 verified the public manifest and icons, install fallback, a cold offline launch, a waiting update with an open draft, and applying B in another tab. After B activated, the old tab fetched A's distinct JavaScript URL with `cache: no-store` while offline. The response came from the real service worker and matched A's SHA-256. The old tab then saved its draft via the real API. [Baseline Playwright report](../../frontend/e2e/.artifacts/pwa-demo-before-fix-report/index.html)

Reviewed the install fallback, cold offline page and draft screenshots at 390 and 320 pixels. PWA instructions and draft fields fit both widths. At 320, the calendar grid clips at its right edge within the calendar card. All seven columns appear at 390.

The first-visit regression opens A once, waits for the initial worker to activate, checks that the original document still has no controller and applies B through the UI. The earlier 10-case baseline did not include this path.

Before the final fix (controller SHA-256 `9e04281a76ece908163d68b0796136f9e8a5b09c7b4ecf2bcba131bc4f509df5`), the first-visit regression recorded **0 passed, 2 failed, 0 skipped, 0 flaky**. At the pre-click observation the document had no controller, the active worker was activated, `waiting` was null and a worker was installing. The click left the document on A for 12 seconds and the UI showed «Новая версия не загрузилась». An earlier run with the same controller passed the 10 ordinary demo checks. Its two first-visit cases stopped before the click because they also required `waiting`. [Before-fix Playwright report](../../frontend/e2e/.artifacts/pwa-demo-first-visit-before-final-fix-report/index.html)

On frozen `f3160c9`, **12 passed, 0 failed, 0 skipped, 0 flaky** in 1.1 minutes, including both first-visit cases. Both browsers kept the original uncontrolled document A up to the explicit click and reached B afterwards. [Demonstration Playwright report](../../frontend/e2e/.artifacts/pwa-demo-final-report/index.html)

Full PWA run on the same production revision: **28 passed, 2 failed, 0 skipped, 0 flaky** in 1.5 minutes. Both failures were in test instrumentation: CDP could no longer read the login response body after the test reloaded the page. Dev, standalone, editor guards and pending confirmation passed on both projects after QA fixture corrections. [Full-run Playwright report](../../frontend/e2e/.artifacts/pwa-full-f3160c9-report/index.html)

Corrected the privacy test to read the Authorization header of a real balance GET and verify each profile's balance before auditing Cache Storage. The targeted rerun (`--grep 'реальные профили'`) recorded **2 passed, 0 failed, 0 skipped, 0 flaky** in 18.3 seconds. Both UI-created operations were verified in the real API and both Cache Storage audits passed. This accounts for all 30 cases across the full run and the targeted rerun. Playwright typecheck, fixture syntax and targeted lint passed. [Privacy Playwright report](../../frontend/e2e/.artifacts/pwa-report/index.html)

The source blocks updates while day details are open, so the real UI path verifies selected-day preservation while the offer arrives, then closes the detail before accepting and checks month restoration. It does not claim that a non-null selected date was restored by an update accepted while that same date remained open.
