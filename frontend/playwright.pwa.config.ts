import { defineConfig } from '@playwright/test'
import { randomUUID } from 'node:crypto'

const port = Number(process.env.E2E_PWA_PORT ?? 4180)
const devPort = Number(process.env.E2E_PWA_DEV_PORT ?? 4181)
const runToken = randomUUID()

export default defineConfig({
  testDir: './e2e',
  testMatch: ['**/pwa*.spec.ts', '**/offline*.spec.ts'],
  globalTeardown: './e2e/teardown.ts',
  metadata: { e2eRunToken: runToken, e2ePort: port, e2eDevPort: devPort },
  outputDir: './e2e/.artifacts/pwa-results',
  fullyParallel: false,
  workers: 1,
  timeout: 60_000,
  expect: { timeout: 12_000 },
  forbidOnly: Boolean(process.env.CI),
  retries: 0,
  reporter: [['list'], ['html', { outputFolder: './e2e/.artifacts/pwa-report', open: 'never' }]],
  use: {
    baseURL: `http://127.0.0.1:${port}`,
    channel: process.env.E2E_BROWSER_CHANNEL,
    timezoneId: 'Europe/Moscow',
    locale: 'ru-RU',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    serviceWorkers: 'allow',
  },
  projects: [
    { name: 'pwa-desktop', use: { browserName: 'chromium', viewport: { width: 1440, height: 1000 } } },
    { name: 'pwa-mobile-390', use: { browserName: 'chromium', viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } },
  ],
  webServer: {
    command: 'node e2e/pwa-server.mjs',
    url: `http://127.0.0.1:${port}/__e2e__/ready`,
    env: { E2E_RUN_TOKEN: runToken, E2E_PWA_PORT: String(port), E2E_PWA_DEV_PORT: String(devPort) },
    timeout: 240_000,
    reuseExistingServer: false,
    stdout: 'pipe',
    stderr: 'pipe',
  },
})
