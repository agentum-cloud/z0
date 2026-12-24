// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The rows of a list on screen, a page at a time. A page that repeats rows (a `next` that points back, a record that moved while the person
// read) must not draw them twice, nor under one key.
import { type Doc, link } from '../sdk'

export interface Row {
  /** Its `self` link; a row with no `self` has the number of its page and its place in the page. */
  readonly key: string
  readonly item: Doc
}

/** The rows with those of `page` (the `n`th page read) added: a row whose `self` is already there is left out, and so is a second one of the same page. */
export function addPage(rows: readonly Row[], page: readonly Doc[], n: number): readonly Row[] {
  const seen = new Set(rows.map((row) => row.key))
  const out = [...rows]
  page.forEach((item, i) => {
    const self = link(item, 'self')
    const key = self ?? `page ${String(n)} row ${String(i)}` // a `self` is a path: it begins with `/`, so the two kinds of key never meet
    if (self !== undefined && seen.has(key)) return
    seen.add(key)
    out.push({ key, item })
  })
  return out
}
