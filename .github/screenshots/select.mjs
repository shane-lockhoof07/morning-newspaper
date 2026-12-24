// Which pages a change shows up on.
//
//   node select.mjs <repo root> <changed file>...   prints a JSON list of page names
//
// Read from <repo root>/.github/screenshots/pages.json. A page is taken when
// its view, anything the view imports (any depth), or one of its `files`
// changed, the closest to the change first. A script that many pages import
// (api.js) says nothing about which page looks different, so it only counts
// when nothing else does. A `global` file is round every page and adds the
// default pages; a change to these tools takes them only when no page changed.
// Tests: select.test.mjs.
import { readFileSync, readdirSync, existsSync, statSync } from 'node:fs'
import { join, dirname, resolve, relative } from 'node:path'

const [root, ...changed] = process.argv.slice(2)
const cfg = JSON.parse(readFileSync(join(root, '.github/screenshots/pages.json'), 'utf8'))
const rel = (p) => relative(root, p).split('\\').join('/')
const isFile = (p) => existsSync(p) && statSync(p).isFile()
// "web/public/" is everything under it; anything else is one file.
const matches = (f, list = []) => list.some(p => p.endsWith('/') ? f.startsWith(p) : f === p)

const SOURCE = /\.(vue|astro|m?js|ts)$/
const TEST = /(\.test\.|\/__tests__\/|\/test\/)/
const SKIP = /^(node_modules|dist|vendor|\..*)$/

// Every source file under src, and what it imports by relative path or alias.
function files(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap(d => SKIP.test(d.name) ? []
    : d.isDirectory() ? files(join(dir, d.name)) : SOURCE.test(d.name) ? [join(dir, d.name)] : [])
}
const importedBy = new Map() // file -> files that import it
if (cfg.src) {
  for (const f of files(join(root, cfg.src))) {
    if (TEST.test(rel(f))) continue
    for (const [, spec] of readFileSync(f, 'utf8').matchAll(/(?:import|from)\s*\(?\s*['"]((?:\.{1,2}|@)\/[^'"]+)['"]/g)) {
      const base = spec.startsWith('@/') ? resolve(root, cfg.src, spec.slice(2)) : resolve(dirname(f), spec)
      const target = [base, `${base}.js`, `${base}.ts`, `${base}.vue`, join(base, 'index.js')].find(isFile)
      if (!target) continue
      const key = rel(target)
      if (!importedBy.has(key)) importedBy.set(key, new Set())
      importedBy.get(key).add(rel(f))
    }
  }
}

// The pages a file is part of, and how many imports away each is. The walk
// stops at a view: what imports that (the router) is not part of it.
const viewPaths = new Set(cfg.pages.map(p => p.view).filter(Boolean))
function pagesWith(file) {
  const found = new Map()
  for (const p of cfg.pages) if (matches(file, p.files)) found.set(p.name, 0)
  const steps = new Map([[file, 0]])
  for (const cur of steps.keys()) { // a Map also visits what is added on the way
    if (viewPaths.has(cur)) {
      for (const p of cfg.pages) if (p.view === cur && !found.has(p.name)) found.set(p.name, steps.get(cur))
      continue
    }
    for (const up of importedBy.get(cur) || []) if (!steps.has(up)) steps.set(up, steps.get(cur) + 1)
  }
  return found
}

const near = new Map() // page -> fewest imports from a change
const shared = new Map() // the same, through scripts that many pages import
let everyPage = false
let tools = false
for (const f of changed) {
  if (f.startsWith('.github/screenshots/') || f === '.github/workflows/screenshots.yml') { tools = true; continue }
  if (matches(f, cfg.global)) { everyPage = true; continue }
  if (!existsSync(join(root, f)) || TEST.test(f)) continue // deleted: what used it changed too
  const pages = pagesWith(f)
  // Source that no page imports (the app's shell does): every page might show it.
  if (!pages.size && cfg.src && f.startsWith(cfg.src) && SOURCE.test(f)) everyPage = true
  const into = /\.(m?js|ts)$/.test(f) && pages.size > cfg.max ? shared : near
  for (const [name, n] of pages) into.set(name, Math.min(n, into.get(name) ?? n))
}

// The sort is stable: pages equally close stay in the order of pages.json.
const inOrder = (found) => cfg.pages.map(p => p.name).filter(n => found.has(n))
  .sort((a, b) => found.get(a) - found.get(b))

// The pages the change is about come first: with the cap, the default pages
// must not crowd them out.
let pages = inOrder(near)
if (everyPage) pages = [...new Set([...pages, ...cfg.default])]
if (!pages.length) pages = inOrder(shared)
if (!pages.length && tools) pages = cfg.default
console.log(JSON.stringify(pages.slice(0, cfg.max)))
