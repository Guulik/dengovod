// Reproducible, local SVG → PNG conversion. No remote images or CDN.
import { chromium } from '@playwright/test'
import { mkdir, writeFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'

const root = new URL('../public/', import.meta.url)
const bank = '<path d="M112 216 256 136l144 80M136 232v128m80-128v128m80-128v128m80-128v128M112 384h288M96 408h320" fill="none" stroke="#fcfbf8" stroke-width="24" stroke-linecap="round" stroke-linejoin="round"/>'
const svg = (maskable) => `<svg xmlns="http://www.w3.org/2000/svg" width="512" height="512" viewBox="0 0 512 512"><rect width="512" height="512" rx="${maskable ? 0 : 104}" fill="#115e59"/><g transform="translate(256 256) scale(${maskable ? 0.8 : 1}) translate(-256 -256)">${bank}</g></svg>`
await mkdir(new URL('pwa-icons/', root), { recursive: true })
await writeFile(new URL('favicon.svg', root), svg(false))
const browser = await chromium.launch({ channel: 'chrome', headless: true })
try {
  for (const [name, size, maskable] of [['icon-192', 192, false], ['icon-512', 512, false], ['maskable-512', 512, true], ['apple-touch-180', 180, false]]) {
    const page = await browser.newPage({ viewport: { width: size, height: size }, deviceScaleFactor: 1 })
    await page.setContent(`<style>html,body{margin:0;width:100%;height:100%}svg{width:100%;height:100%;display:block}</style>${svg(maskable)}`)
    await page.screenshot({ path: fileURLToPath(new URL(`pwa-icons/${name}.png`, root)), omitBackground: true })
    await page.close()
  }
} finally { await browser.close() }
