import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { VitePWA } from 'vite-plugin-pwa'
import { fileURLToPath } from 'node:url'
import { shellBuildId } from './pwa-build.ts'

const buildId = shellBuildId(fileURLToPath(new URL('.', import.meta.url)))
export default defineConfig(() => ({
  // Distinct A/B URLs also exercise an old tab requesting a removed asset.
  build: { rolldownOptions: { output: { entryFileNames: `assets/[name]-[hash]-${buildId}.js`, chunkFileNames: `assets/[name]-[hash]-${buildId}.js` } } },
  plugins: [react(), tailwindcss(), VitePWA({
    strategies: 'generateSW', injectRegister: false, registerType: 'prompt',
    devOptions: { enabled: false },
    includeAssets: [], includeManifestIcons: false,
    manifest: {
      id: '/', name: 'Деньговод', short_name: 'Деньговод', lang: 'ru',
      description: 'Финансовый календарь и прогноз денег на жизнь',
      start_url: '/', scope: '/', display: 'standalone',
      theme_color: '#f4f1e9', background_color: '#f4f1e9',
      icons: [
        { src: '/pwa-icons/icon-192.png', sizes: '192x192', type: 'image/png', purpose: 'any' },
        { src: '/pwa-icons/icon-512.png', sizes: '512x512', type: 'image/png', purpose: 'any' },
        { src: '/pwa-icons/maskable-512.png', sizes: '512x512', type: 'image/png', purpose: 'maskable' },
      ],
    },
    workbox: {
      cacheId: `dengovod-shell-${buildId}`,
      cleanupOutdatedCaches: false, skipWaiting: false, clientsClaim: false,
      importScripts: ['/pwa-runtime.js'],
      globPatterns: ['index.html', 'theme-init.js', 'assets/*.{js,css,png,svg,jpg,jpeg,webp,woff,woff2}', 'pwa-icons/*.png', 'favicon.svg'],
      globIgnores: ['**/*.map', '**/e2e/**', '**/*.json'],
      navigateFallback: '/index.html',
      navigateFallbackAllowlist: [/^\/$/, /^\/login\/?$/],
      navigateFallbackDenylist: [/^\/api(?:\/|$)/, /^\/__/, /\.[^/]+$/],
    },
  })],
  server: {
    host: '127.0.0.1',
    proxy: {
      '/api/v1/': {
        target: 'http://127.0.0.1:8080',
        changeOrigin: true,
        bypass(req) {
          // Vite normalizes dot segments after matching the prefix. Check the raw UI path first.
          if (!/^\/api\/v1\/[a-zA-Z0-9-]+(?:\/[a-zA-Z0-9-]+)*(?:\?|$)/.test(req.url ?? '')) return false
        },
      },
    },
  },
  test: {
    environment: 'jsdom',
    setupFiles: './src/test/setup.ts',
  },
}))
