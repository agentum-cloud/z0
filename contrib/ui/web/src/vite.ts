// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// `@agentum-cloud/z0-ui/vite`: the build of an application that has pages of its own. It runs in Node, in the build alone, and nothing of the interface imports
// it. The configuration of the bundle that contrib/ui embeds (vite.config.ts) is made of the same parts, so what z0 serves is built in one way.
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { type BuildOptions, type Plugin, type PluginOption, normalizePath } from 'vite'
import { NOTICES, noticeOf, noticesOfCopies, textsOf } from './notices.ts'

/** Where contrib/ui serves the files of a bundle. */
export const BASE = '/app-assets/'

/**
 * A bundle as contrib/ui takes it: flat (no `assets/` folder and no `.vite` dot folder, which go:embed skips), with names that are hashes of the content, a
 * manifest that says which file is which, and no source map, which holds the paths of the machine that built it.
 */
export const BUNDLE = { assetsDir: '', emptyOutDir: true, manifest: 'manifest.json', sourcemap: false, target: 'es2023' } satisfies BuildOptions

/**
 * The package of the toasts writes its stylesheet into a <style> element as it is loaded. The policy of the page refuses one with no nonce, and the package takes
 * none, so the call is taken out here and index.css has the stylesheet of the package instead. A version of the package that says it in another way stops the build.
 */
export const toastsWithNoStyleElement: Plugin = {
  name: 'z0-toasts-with-no-style-element',
  transform(code, id) {
    if (!/\/sonner\/dist\/index\.m?js$/.test(id)) return undefined
    const without = code.replace(/^__insertCSS\(".*"\);?$/m, '')
    if (without === code || /createElement\(['"]style/.test(without.replace(/^function __insertCSS[\s\S]*?^}$/m, ''))) this.error('sonner writes its <style> element in a way this build does not know')
    return { code: without, map: null }
  },
}

/** The folder this file is in, which has the stylesheet of the interface beside it: `src` here, the package where it is installed. */
const HERE = import.meta.dirname

interface Manifest {
  readonly name?: string
  readonly version?: string
  readonly license?: string
  readonly homepage?: string
}

/** The package an installed file is of: the nearest folder over it whose package.json has a name and a version. */
function packageOf(file: string): { readonly dir: string; readonly manifest: Manifest } | undefined {
  for (let dir = dirname(file); dir !== dirname(dir); dir = dirname(dir)) {
    const path = join(dir, 'package.json')
    if (!existsSync(path)) continue
    const manifest = JSON.parse(readFileSync(path, 'utf8')) as Manifest
    if (manifest.name !== undefined && manifest.version !== undefined) return { dir, manifest }
  }
  return undefined
}

/** The notices of every package a file of the build is of, sorted by name. */
function noticesOf(files: Iterable<string>): string {
  const found = new Map<string, string>()
  for (const file of files) {
    const path = file.replace(/^\0/, '').replace(/\?.*$/, '')
    if (!path.includes('/node_modules/')) continue
    const { dir, manifest } = packageOf(path) ?? {}
    if (dir === undefined || manifest === undefined) continue
    const { name = '', version = '', license = 'none named', homepage } = manifest
    const id = `${name}@${version}`
    if (found.has(id)) continue
    const texts = textsOf(dir, license)
    found.set(id, noticeOf({ name: id, license, homepage }, texts.length > 0 ? texts : ['(The package ships no licence file.)']))
  }
  return [...found].sort(([a], [b]) => (a < b ? -1 : 1)).map(([, text]) => text).join('')
}

interface Chunk {
  readonly file: string
  readonly isEntry?: boolean
  readonly css?: readonly string[]
  readonly assets?: readonly string[]
}

/**
 * The preset of an application with pages of its own: `plugins: [z0ui()]` is its whole configuration. It builds `src/main.tsx`, which calls `start`, into the
 * folder that `ui.Bundle` takes in Go (`dist`). There is no index.html to write: the page, its policy and its nonce are z0's. The classes of Tailwind that the
 * files under `src` name are in the stylesheet, beside those of the interface; the theme, the fonts and the dark mode are z0's own.
 */
export function z0ui(): PluginOption {
  let root = ''
  const files = new Set<string>()
  const bundle: Plugin = {
    name: 'z0-ui',
    apply: 'build',
    enforce: 'pre', // the stylesheet has to say where the classes are before Tailwind reads it
    config: ({ root: at = process.cwd() }) => ({
      base: BASE,
      publicDir: false, // what lies there is in no manifest, so it would not be served
      resolve: { dedupe: ['react', 'react-dom'] },
      build: {
        ...BUNDLE,
        assetsInlineLimit: 0, // a font inside the stylesheet is refused by the policy of the page
        cssCodeSplit: false, // the page links its stylesheet before any script runs
        rolldownOptions: { input: join(at, 'src/main.tsx') },
      },
    }),
    configResolved(config) {
      root = config.root
    },
    transform(code, id) {
      return id.replace(/\?.*$/, '') === normalizePath(join(HERE, 'index.css')) ? { code: `${code}\n@source '${normalizePath(join(root, 'src'))}';\n`, map: null } : undefined
    },
    generateBundle(_, output) {
      for (const one of Object.values(output)) {
        for (const id of one.type === 'chunk' ? one.moduleIds : one.originalFileNames.map((name) => join(root, name))) files.add(id)
      }
      for (const id of this.getModuleIds()) if (/\.css(?:\?|$)/.test(id)) files.add(id)
      // the stylesheet of the interface takes these in by @import, which makes no module of them
      for (const name of ['tailwindcss/index.css', 'tw-animate-css']) files.add(fileURLToPath(import.meta.resolve(name)))
    },
    writeBundle({ dir = '' }) {
      // which file is which, without the places they were built from: they are paths of the folder the packages are installed in
      const chunks = Object.values(JSON.parse(readFileSync(join(dir, BUNDLE.manifest), 'utf8')) as Readonly<Record<string, Chunk>>)
      const short = chunks.map(({ file, isEntry, css, assets }) => [file, { file, isEntry, css, assets }] as const).sort(([a], [b]) => (a < b ? -1 : 1))
      writeFileSync(join(dir, BUNDLE.manifest), `${JSON.stringify(Object.fromEntries(short), null, 2)}\n`)
      const copies = existsSync(join(HERE, NOTICES)) ? readFileSync(join(HERE, NOTICES), 'utf8') : noticesOfCopies(HERE)
      writeFileSync(join(dir, NOTICES), `THIRD-PARTY NOTICES\n\nThis web app ships the code of the packages below, each under its own licence, the text of which follows its name.\n\n${copies}${noticesOf(files)}`)
    },
  }
  return [bundle, react(), tailwindcss(), toastsWithNoStyleElement]
}
