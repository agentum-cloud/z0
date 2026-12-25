// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/library.mjs: writes lib/, the package `@agentum-cloud/z0-ui` as npm has it (`pnpm pack` runs it and packs that folder, publishConfig.directory):
//   index.js, index.d.ts   the interface (src/index.ts), one module, with the packages it is made of left as imports
//   vite.js, vite.d.ts     the preset of the build (src/vite.ts)
//   *.css, fonts/          the stylesheet as Tailwind reads it, in the build of the application, and Inter
//   package.json           what this folder's says of the package, and nothing of how it is made: no script, no tool
// A declaration is there only when one of the two names it, and says the file it means, so it is found under any `moduleResolution`.
import { execFileSync } from 'node:child_process'
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, posix } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import { NOTICES, noticesOfCopies } from '../src/notices.ts'

const web = fileURLToPath(new URL('../', import.meta.url))
const [src, lib] = [join(web, 'src'), join(web, 'lib')]
const read = (...path) => readFileSync(join(...path), 'utf8')
const write = (name, text) => {
  mkdirSync(dirname(join(lib, name)), { recursive: true })
  writeFileSync(join(lib, name), text)
}
rmSync(lib, { recursive: true, force: true })

// a name of a package, but for the two the shadcn copies have for files of ours (vite.config.ts)
const isPackage = (id) => !/^(?:[./\0]|@\/|cn$)/.test(id)
// the shadcn copies say "use client", which means nothing in a page that has no server
const onLog = (level, log, next) => {
  if (log.code !== 'MODULE_LEVEL_DIRECTIVE') next(level, log)
}
const alias = [
  { find: /^@\//, replacement: `${src}/` },
  { find: /^cn$/, replacement: `${src}/lib/cn.ts` },
  { find: /^(?:\.{1,2}\/)+sdk$/, replacement: '@agentum-cloud/z0-sdk' }, // (src/sdk.ts only gives it on)
]
for (const [name, entry] of [['index', 'index.ts'], ['vite', 'vite.ts']]) {
  await build({
    configFile: false,
    root: web,
    logLevel: 'warn',
    publicDir: false,
    resolve: { alias },
    // the stylesheet is the build of the application's to make: index.js names it (below)
    plugins: [{ name: 'no-css', enforce: 'pre', load: (id) => (id.endsWith('/src/index.css') ? { code: '', moduleSideEffects: false } : undefined) }],
    build: { outDir: lib, emptyOutDir: false, minify: false, target: 'es2023', lib: { entry: join(src, entry), formats: ['es'], fileName: () => `${name}.js` }, rolldownOptions: { external: isPackage, onLog } },
  })
}
write('index.js', `import './index.css'\n${read(lib, 'index.js')}`)

// here the classes are read from src; there from index.js, and from the sources of the application, which the preset adds
const [ours, theirs] = ["@import 'tailwindcss' source('./');", "@import 'tailwindcss' source(none);\n@source './index.js';"]
const css = read(src, 'index.css')
if (!css.includes(ours)) throw new Error(`src/index.css does not say ${ours}`)
write('index.css', css.replace(ours, theirs))
for (const name of ['theme.css', 'theme.default.css', 'fonts']) cpSync(join(src, name), join(lib, name), { recursive: true })
cpSync(join(web, 'packages/sdk/LICENSE'), join(lib, 'LICENSE'))
cpSync(join(web, 'library.md'), join(lib, 'README.md'))
write(NOTICES, `THIRD-PARTY NOTICES\n\nThis package holds a copy of the parts below, each under its own licence. The packages it depends on have their own.\n\n${noticesOfCopies(src)}`)

// the declarations: those the two entries lead to
const types = mkdtempSync(join(web, 'node_modules/.types-'))
try {
  execFileSync(join(web, 'node_modules/.bin/tsc'), ['-p', 'tsconfig.library.json', '--outDir', types], { cwd: web, stdio: 'inherit' })
  const [left, done] = [['index', 'vite'], new Set()]
  for (let name = left.pop(); name !== undefined; name = left.pop()) {
    if (done.has(name)) continue
    done.add(name)
    // (a stylesheet has no declaration, and an import of one is an error under `noUncheckedSideEffectImports`)
    const text = read(types, `${name}.d.ts`).replaceAll(/^import ['"].*\.css['"];?\n/gm, '').replaceAll(/(\bfrom |\bimport\(|^import )(['"])((?:\.|@\/|cn['"])[^'"]*|cn)\2/gm, (_, before, quote, id) => {
      const to = (id === 'cn' ? 'lib/cn' : id.startsWith('@/') ? id.slice(2) : posix.join(posix.dirname(name), id)).replace(/\.tsx?$/, '')
      left.push(to)
      const path = posix.relative(posix.dirname(name), to)
      return `${before}${quote}${path.startsWith('.') ? path : `./${path}`}.js${quote}`
    })
    write(`${name}.d.ts`, text)
  }
} finally {
  rmSync(types, { recursive: true, force: true })
}

const { name, version, type, description, license, repository, engines, dependencies, peerDependencies } = JSON.parse(read(web, 'package.json'))
const sdk = JSON.parse(read(web, 'packages/sdk/package.json'))
write(
  'package.json',
  `${JSON.stringify({ name, version, type, description, license, repository, engines, sideEffects: ['*.css'], exports: { '.': './index.js', './vite': './vite.js' }, dependencies: { ...dependencies, [sdk.name]: sdk.version }, peerDependencies }, null, 2)}\n`,
)
