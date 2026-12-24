// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs'
import { build } from 'vite'
import { describe, expect, it } from 'vitest'

/** The production build of the package, built the way `pnpm run build` builds it, kept in memory: file name to text. */
async function productionBuild(): Promise<Map<string, string>> {
  const result = await build({ root: new URL('..', import.meta.url).pathname, logLevel: 'silent', build: { write: false } })
  const files = new Map<string, string>()
  for (const one of Array.isArray(result) ? result : [result]) {
    if (!('output' in one)) continue
    for (const file of one.output) {
      const source = file.type === 'asset' ? file.source : file.code
      files.set(file.fileName, typeof source === 'string' ? source : new TextDecoder().decode(source))
    }
  }
  return files
}

const built = productionBuild()
const text = async (extension: string): Promise<string> =>
  [...(await built).entries()].flatMap(([name, source]) => (name.endsWith(extension) ? [source] : [])).join('\n')

// The stylesheet of the toasts is the package's own, its colours and the variables it sets on its elements too. What is seen of it takes the theme's
// (src/components/toasts.tsx), so its rules are left out of what is asked of ours.
const ours = async (): Promise<string> => (await text('.css')).replaceAll(/@keyframes swipe-out-\w+\{(?:[^{}]*\{[^{}]*\})*\}|[^{}]*(?:sonner|data-rich-colors)[^{}]*\{[^{}]*\}/g, '')

// The default token set (`theme.default.css`) is the one place a colour literal ships: the Go writer that serves the stored theme writes it
// from default.json, and a Go test proves it equal. The declarations of its variables are taken out before the literal checks, so a literal
// from anywhere else (a class with an arbitrary colour value, a variable written by hand) still fails them.
async function withoutDefaultTokens(): Promise<string> {
  const names = [...readFileSync(new URL('./theme.default.css', import.meta.url), 'utf8').matchAll(/^ {2}(--[\w-]+):/gm)].flatMap((m) => (m[1] ? [m[1]] : []))
  return [...new Set(names)].reduce((css, name) => css.replaceAll(new RegExp(`${name}:[^;}]*;?`, 'g'), ''), await ours())
}

// Tailwind compiles every class it finds in the sources, and this file is one of them: `bg-primary` is a token of the theme (it must
// compile); `bg-red-500` is the default palette (it must not exist), so a class can name no colour but the theme's.
describe('the production CSS', () => {
  it('has the theme tokens, not the default palette', async () => {
    expect(await text('.css')).toContain('.bg-primary')
    expect(await text('.css')).not.toContain('bg-red-500')
  }, 60_000)

  // Tailwind's own radii, shadows and fonts are literals too (`shadow-lg` is `0 10px 15px #0000001a`): they do not exist, the theme's do, and
  // each reads a theme variable. A class named in this file is compiled when the theme has it; `font-serif` is one the theme does not name.
  it('has the theme radius, shadows and fonts, not the default ones', async () => {
    const css = await text('.css')
    for (const owned of ['rounded-md', 'rounded-xl', 'shadow-sm', 'shadow-lg', 'font-sans']) expect(css).toContain(`.${owned}`)
    expect(css).toContain('.rounded-xl{border-radius:calc(var(--radius) + 4px)}')
    expect(css).toContain('.shadow-sm{--tw-shadow:var(--shadow-sm-value)')
    expect(css).not.toContain('.font-serif')
    expect(await withoutDefaultTokens()).not.toContain('0000001a') // the colour of Tailwind's shadows
  }, 60_000)

  // The other shadow namespaces of Tailwind (`drop-shadow-lg`, `inset-shadow-sm`, `text-shadow-lg`) carry literal colours as well, and
  // `ring-offset-2` draws Tailwind's own white. The hexes that may ship are `#0000`, transparent, which the base styles use, and the white
  // that Tailwind's `properties` layer gives `--tw-ring-offset-color` (a variable only a `ring-offset` class reads, and none is used); and the black
  // and white that theme.css keeps for the shadcn parts, with the shade behind a sheet that is made of the black (`bg-black/50`).
  it('has no drop, inset or text shadow, and ships no literal colour', async () => {
    const css = (await withoutDefaultTokens())
      .replaceAll(/--tw-ring-offset-color(?::#fff;|\{syntax:"\*";inherits:false;initial-value:#fff\})/g, '')
      .replaceAll(/--color-(?:black:#000|white:#fff)\b/g, '')
      .replaceAll(/\.bg-black\\\/50\{background-color:#0{6}80\b/g, '')
    for (const default_ of ['drop-shadow-lg', 'inset-shadow-sm', 'text-shadow-lg']) expect(css).not.toContain(`.${default_}`)
    expect(css).not.toMatch(/#(?!0000\b)[\da-f]{3,8}\b/i)
  }, 60_000)

  it('reads no class from the lint rule tests (they hold classes with colour literals)', async () => {
    expect(await text('.css')).not.toContain('ff0000')
  }, 60_000)
})

// Tailwind never reports a class whose variable has no value: `border-border` compiles to `var(--border)`, and a variable nobody defines makes
// the border black, the background transparent and the radius 0, which is what the page looked like before the default token set existed. So
// every variable the bundle's CSS reads (with no fallback) is declared by the bundle's CSS, the default token set among it. The `--radix-*`
// variables are the one exception, with the widths of the sidebar: Radix and the sidebar set them on the element at run time.
describe('the production CSS variables', () => {
  it('are all declared: no rule reads a variable that nothing defines', async () => {
    const css = await ours()
    const declared = new Set([...css.matchAll(/(--[\w-]+)\s*:/g), ...css.matchAll(/@property\s+(--[\w-]+)/g)].map((m) => m[1]))
    const read = [...css.matchAll(/var\(\s*(--[\w-]+)\s*\)/g)].map((m) => m[1] ?? '')
    const missing = [...new Set(read)].filter((name) => !declared.has(name) && !/^--(?:radix-|sidebar-width|skeleton-width)/.test(name))
    expect(read.length).toBeGreaterThan(50)
    expect(missing).toEqual([])
  }, 60_000)
})

// The Go handler embeds `dist/` and serves it under `/app-assets/`: a flat folder (a dot directory such as `.vite` is skipped by go:embed),
// and a page whose language and nonce the handler writes.
describe('the production files', () => {
  it('write no <style> element for the toasts, whose stylesheet is in the bundle', async () => {
    expect(await text('.css')).toContain('[data-sonner-toaster]')
    expect(await text('.js')).toContain('data-sonner-toaster')
    expect(await text('.js')).not.toContain('[data-sonner-toaster]')
  }, 60_000)

  it('are flat, with the manifest in a plain file, and the page names them under /app-assets/', async () => {
    const files = await built
    expect([...files.keys()].filter((name) => name.includes('/'))).toEqual([])
    expect(files.has('manifest.json')).toBe(true)
    const page = files.get('index.html') ?? ''
    expect(page).toMatch(/src="\/app-assets\/index-[\w-]+\.js"/)
    expect(page).not.toContain('/app-assets/assets/')
  }, 60_000)

  it('leave the language of the page to the handler', async () => {
    const page = (await built).get('index.html') ?? ''
    expect(page).toContain('lang="__Z0_LANG__"')
    expect(page).not.toMatch(/lang="(?!__Z0_LANG__)/)
  }, 60_000)
})
