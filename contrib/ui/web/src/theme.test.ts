// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { build } from 'vite'
import { describe, expect, it } from 'vitest'

/** The production CSS of the package, built the way `pnpm run build` builds it, kept in memory. */
async function productionCss(): Promise<string> {
  const result = await build({ root: new URL('..', import.meta.url).pathname, logLevel: 'silent', build: { write: false } })
  return (Array.isArray(result) ? result : [result])
    .flatMap((one) => ('output' in one ? one.output : []))
    .flatMap((file) => (file.type === 'asset' && file.fileName.endsWith('.css') && typeof file.source === 'string' ? [file.source] : []))
    .join('\n')
}

const css = productionCss()

// Tailwind compiles every class it finds in the sources, and this file is one of them: `bg-primary` is a token of the theme (it must
// compile); `bg-red-500` is the default palette (it must not exist), so a class can name no colour but the theme's.
describe('the production CSS', () => {
  it('has the theme tokens, not the default palette', async () => {
    expect(await css).toContain('.bg-primary')
    expect(await css).not.toContain('bg-red-500')
  }, 60_000)

  it('reads no class from the lint rule tests (they hold classes with colour literals)', async () => {
    expect(await css).not.toContain('ff0000')
  }, 60_000)
})
