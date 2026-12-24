// node --test select.test.mjs: which pages a change gets, on a small made-up
// app, and that this repo's pages.json names files that exist.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, existsSync, rmSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { tmpdir } from 'node:os'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const root = mkdtempSync(join(tmpdir(), 'select-'))
process.on('exit', () => rmSync(root, { recursive: true, force: true }))
const put = (name, text = '') => {
  mkdirSync(dirname(join(root, name)), { recursive: true })
  writeFileSync(join(root, name), text)
}
const imports = (...from) => from.map((f, n) => `import x${n} from '${f}'\n`).join('')

const views = ['Home', 'Goals', 'Stats', 'Admin']
put('.github/screenshots/pages.json', JSON.stringify({
  default: ['home', 'goals'], max: 3, src: 'web/src/', global: ['web/src/App.vue', 'web/public/'],
  pages: [
    ...views.map(v => ({ name: v.toLowerCase(), view: `web/src/views/${v}.vue` })),
    { name: 'stats-tab', view: 'web/src/components/Tab.vue' },
    { name: 'about', files: ['templates/about.html', 'content/'] },
  ],
}))
put('web/src/lib/api.js')
put('web/src/lib/api.test.js')
put('web/src/components/Chart.vue', imports('@/lib/api'))
put('web/src/components/Tip.vue')
put('web/src/components/Card.vue', imports('./Tip.vue'))
put('web/src/components/Tab.vue', imports('../lib/api'))
put('web/src/components/Banner.vue')
put('web/src/App.vue', imports('./components/Banner.vue'))
put('web/src/views/Home.vue', imports('../lib/api', '@/components/Card.vue'))
put('web/src/views/Goals.vue', imports('../lib/api', '../components/Tip.vue'))
put('web/src/views/Stats.vue', imports('../lib/api', '../components/Chart.vue', '../components/Tab.vue'))
put('web/src/views/Admin.vue', imports('../lib/api'))
put('web/src/router.js', views.map(v => `const ${v} = () => import('./views/${v}.vue')\n`).join(''))
put('web/public/icon.svg')
put('templates/about.html')
put('content/post.md')
put('main.go')

const pick = (...changed) => JSON.parse(execFileSync(process.execPath, [join(here, 'select.mjs'), root, ...changed], { encoding: 'utf8' }))
const src = (f) => `web/src/${f}`

test('a page that changed is taken, not every page that shares api.js', () => {
  assert.deepEqual(pick(src('lib/api.js'), src('views/Admin.vue')), ['admin'])
})

test('a component, also through the @ alias, takes the page that uses it', () => {
  assert.deepEqual(pick(src('components/Chart.vue')), ['stats'])
})

test('the page that uses a component itself comes before those that use it through another', () => {
  assert.deepEqual(pick(src('components/Tip.vue')), ['goals', 'home'])
})

test('a component that is a view of its own does not take the page round it', () => {
  assert.deepEqual(pick(src('components/Tab.vue')), ['stats-tab'])
})

test('only api.js changed: some pages that use it', () => {
  assert.equal(pick(src('lib/api.js')).length, 3)
})

test('the shell, or a component only it uses, adds the default pages after the changed one', () => {
  assert.deepEqual(pick(src('App.vue')), ['home', 'goals'])
  assert.deepEqual(pick(src('components/Banner.vue')), ['home', 'goals'])
  assert.deepEqual(pick('web/public/icon.svg', src('views/Admin.vue')), ['admin', 'home', 'goals'])
})

test('files listed on a page take it', () => {
  assert.deepEqual(pick('templates/about.html'), ['about'])
  assert.deepEqual(pick('content/post.md'), ['about'])
})

test('the screenshot tools take the default pages only when no page changed', () => {
  assert.deepEqual(pick('.github/screenshots/shoot.mjs'), ['home', 'goals'])
  assert.deepEqual(pick('.github/screenshots/shoot.mjs', src('views/Admin.vue')), ['admin'])
})

test('deleted files, tests and other code: no pages', () => {
  assert.deepEqual(pick(src('components/Gone.vue'), src('lib/api.test.js'), 'main.go'), [])
})

test("this repo's pages.json: unique, safe names and files that exist", () => {
  const cfg = JSON.parse(readFileSync(join(here, 'pages.json'), 'utf8'))
  const names = cfg.pages.map(p => p.name)
  assert.equal(new Set(names).size, names.length)
  for (const n of names) assert.match(n, /^[a-z0-9-]{1,40}$/) // what screenshots-post.yml accepts
  for (const n of cfg.default) assert.ok(names.includes(n), `default page ${n}`)
  const paths = [cfg.src, ...cfg.global, ...cfg.pages.flatMap(p => [p.view, ...(p.files || [])])].filter(Boolean)
  for (const p of paths) assert.ok(existsSync(join(here, '../..', p)), `${p} does not exist: update pages.json`)
})
