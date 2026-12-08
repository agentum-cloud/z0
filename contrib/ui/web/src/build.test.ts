// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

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

// Tailwind compiles every class it finds in the sources, and this file is one of them: `bg-primary` is a token of the theme (it must
// compile); `bg-red-500` is the default palette (it must not exist), so a class can name no colour but the theme's.
describe('the production CSS', () => {
  it('has the theme tokens, not the default palette', async () => {
    expect(await text('.css')).toContain('.bg-primary')
    expect(await text('.css')).not.toContain('bg-red-500')
  }, 60_000)

  // Tailwind's own radii, shadows and fonts are literals too (`shadow-lg` is `0 10px 15px #0000001a`): they do not exist, only the theme's
  // `rounded-md` and `font-sans` do. A class named in this file is compiled when the theme has it.
  it('has the theme radius and font, not the default radii, shadows and fonts', async () => {
    const css = await text('.css')
    for (const owned of ['rounded-md', 'font-sans']) expect(css).toContain(`.${owned}`)
    // `rounded-full` is left out on purpose: it does not read a theme radius (it is a fixed `calc(infinity * 1px)`), so it compiles
    // whenever a file names it, and this file does.
    for (const default_ of ['rounded-xl', 'shadow-lg', 'shadow-sm', 'font-mono', 'font-serif']) expect(css).not.toContain(`.${default_}`)
    expect(css).not.toContain('0000001a') // the colour of Tailwind's shadows
  }, 60_000)

  // The other shadow namespaces of Tailwind (`drop-shadow-lg`, `inset-shadow-sm`, `text-shadow-lg`) carry literal colours as well, and
  // `ring-offset-2` draws Tailwind's own white. The one hex that may ship is `#0000`, transparent, which the base styles use.
  it('has no drop, inset or text shadow, and ships no literal colour', async () => {
    const css = await text('.css')
    for (const default_ of ['drop-shadow-lg', 'inset-shadow-sm', 'text-shadow-lg']) expect(css).not.toContain(`.${default_}`)
    expect(css).not.toMatch(/#(?!0000\b)[\da-f]{3,8}\b/i)
  }, 60_000)

  it('reads no class from the lint rule tests (they hold classes with colour literals)', async () => {
    expect(await text('.css')).not.toContain('ff0000')
  }, 60_000)
})

// The Go handler embeds `dist/` and serves it under `/app-assets/`: a flat folder (a dot directory such as `.vite` is skipped by go:embed),
// and a page whose language and nonce the handler writes.
describe('the production files', () => {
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
