// Screenshots of the demo, for the pages a change shows up on.
//
//   node shoot.mjs <app url> <before|after> <out dir> <page>...
//
// Pages, and the demo's published sign-in, are in pages.json. Saves each page
// as <side>-<page>-phone.webp (390 wide), and <side>-<page>-wide.webp (1280)
// for pages marked wide. Long pages are cut at 2000 px.
import { readFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import sharp from 'sharp'

const [url, side, out, ...names] = process.argv.slice(2)
if (!url || !/^(before|after)$/.test(side || '') || !out) {
  console.error('usage: node shoot.mjs <app url> <before|after> <out dir> <page>...')
  process.exit(2)
}
const here = dirname(fileURLToPath(import.meta.url))
const cfg = JSON.parse(readFileSync(join(here, 'pages.json'), 'utf8'))
const base = url.replace(/\/$/, '')
const viewports = {
  phone: { viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true },
  wide: { viewport: { width: 1280, height: 800 }, deviceScaleFactor: 1 },
}
const MAX_HEIGHT = 2000
const MAX_BYTES = 600_000 // what screenshots-post.yml accepts
mkdirSync(out, { recursive: true })

// Once per account: apps limit how often anyone can sign in.
const sessions = new Map()
async function signIn(browser, account) {
  if (sessions.has(account)) return sessions.get(account)
  const context = await browser.newContext()
  const { path, headers, form, accounts } = cfg.signIn
  const data = accounts[account]
  const res = await context.request.post(base + path, form ? { form: data, headers } : { data, headers })
  if (!res.ok()) throw new Error(`demo sign-in as ${account}: ${res.status()}`)
  sessions.set(account, await context.storageState())
  await context.close()
  return sessions.get(account)
}

// A button, tab or link with that exact text, or "css=..." for anything else,
// clicked in its corner: the middle may hold a button of its own.
async function click(page, name) {
  const target = name.startsWith('css=') ? page.locator(name)
    : page.getByRole('button', { name, exact: true })
      .or(page.getByRole('tab', { name, exact: true }))
      .or(page.getByRole('link', { name, exact: true }))
  await target.first().click(name.startsWith('css=') ? { position: { x: 6, y: 6 } } : {})
  await page.waitForLoadState('networkidle')
}

async function save(png, file) {
  for (const quality of [70, 50, 30]) {
    const webp = await sharp(png).webp({ quality }).toBuffer()
    if (webp.length > MAX_BYTES && quality > 30) continue
    writeFileSync(file, webp)
    return console.log(file, webp.length)
  }
}

// WebGL without a GPU, for the 3D pages.
const browser = await chromium.launch({ args: ['--use-angle=swiftshader', '--enable-unsafe-swiftshader'] })
let failed = 0
try {
  for (const [vp, opts] of Object.entries(viewports)) {
    for (const p of names.map(n => cfg.pages.find(q => q.name === n))) {
      if (!p || (vp === 'wide' && !p.wide)) continue
      const storageState = cfg.signIn && await signIn(browser, p.as || 'default')
      // A fixed look and time zone, and no motion, so before and after match.
      const context = await browser.newContext({ ...opts, storageState, colorScheme: 'dark', timezoneId: 'America/Denver', locale: 'en-US',
        reducedMotion: p.motion ? 'no-preference' : 'reduce' })
      try {
        const page = await context.newPage()
        const today = new Intl.DateTimeFormat('en-CA', { timeZone: 'America/Denver' }).format(new Date())
        const res = await page.goto(base + p.route.replace('{today}', today), { waitUntil: 'networkidle' })
        if (!res.ok()) throw new Error(`${p.route}: ${res.status()}`)
        for (const name of [p.click || []].flat()) await click(page, name)
        // Images further down load only when scrolled to: load them now, but
        // don't wait forever for one from another site.
        await page.evaluate(() => Promise.race([
          Promise.all([...document.images].map(i => { i.loading = 'eager'; return i.decode().catch(() => {}) })),
          new Promise(done => setTimeout(done, 10_000)),
        ]))
        // Let transitions, charts and scenes settle.
        await page.waitForTimeout(p.settle || 800)
        const height = await page.evaluate(() => document.documentElement.scrollHeight)
        const png = await page.screenshot({
          fullPage: true,
          clip: { x: 0, y: 0, width: opts.viewport.width, height: p.motion ? opts.viewport.height : Math.min(height, MAX_HEIGHT) },
          animations: p.motion ? 'allow' : 'disabled',
        })
        await save(png, join(out, `${side}-${p.name}-${vp}.webp`))
      } catch (e) {
        // A page this PR adds is not on the base branch: no "before" for it.
        if (side === 'after') failed++
        console.error(`${side} ${p.name} ${vp}: ${e.message}`)
      } finally {
        await context.close()
      }
    }
  }
} finally {
  await browser.close()
}
process.exit(failed ? 1 : 0)
