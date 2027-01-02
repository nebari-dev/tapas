// Draws a page as a picture and a PDF in the browser of the jobs-render
// environment, and leaves both in the run's folder, where the run's page
// shows them.
import { createRequire } from 'node:module'
import { join } from 'node:path'

const bin = join(process.execPath, '..')
const { chromium } = createRequire(import.meta.url)(join(bin, '../lib/node_modules/playwright-core'))
const out = process.env.JAVO_RUN_DIR ?? '.'
const name = process.env.JAVO_PARAM_NAME ?? 'world'

const browser = await chromium.launch({ executablePath: join(bin, 'chromium') })
const page = await browser.newPage({ viewport: { width: 800, height: 420 }, deviceScaleFactor: 2 })
await page.setContent('<body style="margin:0;height:100vh;display:grid;place-items:center;font:600 56px sans-serif;background:#e8edfc;color:#1f2329"></body>')
await page.evaluate((n) => (document.body.textContent = `Hello, ${n}`), name)
await page.screenshot({ path: join(out, 'hello.png') })
await page.pdf({ path: join(out, 'hello.pdf'), width: '800px', height: '420px', printBackground: true })
await browser.close()
console.log(`Hello, ${name}: hello.png and hello.pdf are in the run's folder.`)
