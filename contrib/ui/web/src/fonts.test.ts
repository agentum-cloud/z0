// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// The three Inter files the stylesheet uses are copies of the files of @fontsource-variable/inter 5.3.0 (SIL OFL 1.1), kept in src/fonts so that the
// build does not name a folder pnpm chose (the manifest of the build would differ from one checkout to another).
const sums: Record<string, string> = {
  'inter-latin-ext-wght-normal.woff2': '34b9c504cab7a73e37b746343a449132e56cf7b5481af2cb81dc74dcff25c956',
  'inter-latin-wght-normal.woff2': '3100e775e8616cd2611beecfa23a4263d7037586789b43f035236a2e6fbd4c62',
  'inter-vietnamese-wght-normal.woff2': '5c66f9e07e90c6d4ac4922cc68d60de26c17b1858e677fb5e603fce3952b3ff2',
}
const here = (name: string): URL => new URL(`./fonts/${name}`, import.meta.url)

describe('the vendored fonts', () => {
  it.each(Object.entries(sums))('%s is the file it was copied as', (name, sum) => {
    expect(createHash('sha256').update(readFileSync(here(name))).digest('hex')).toBe(sum)
  })

  it('come with the licence text', () => {
    expect(readFileSync(here('OFL.txt'), 'utf8')).toContain('SIL Open Font License, Version 1.1')
  })

  it('are the files the stylesheet names, and no path of node_modules is named there', () => {
    const css = readFileSync(new URL('./index.css', import.meta.url), 'utf8')
    for (const name of Object.keys(sums)) expect(css).toContain(`url('./fonts/${name}')`)
    expect(css).not.toContain('node_modules')
  })
})
