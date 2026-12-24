// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import type { Doc } from '../sdk'
import { addPage } from './rows'

const doc = (self?: string): Doc => ({ _links: self === undefined ? {} : { self: { href: self } } })

describe('addPage', () => {
  it('adds the rows of a page after those on screen', () => {
    const first = addPage([], [doc('/a/1'), doc('/a/2')], 0)
    expect(addPage(first, [doc('/a/3')], 1).map((row) => row.key)).toEqual(['/a/1', '/a/2', '/a/3'])
  })

  it('leaves out a row whose self is on screen, and a second one of the same page', () => {
    const first = addPage([], [doc('/a/1'), doc('/a/2')], 0)
    expect(addPage(first, [doc('/a/2'), doc('/a/3'), doc('/a/3'), doc('/a/1')], 1).map((row) => row.key)).toEqual(['/a/1', '/a/2', '/a/3'])
  })

  it('keeps every row that has no self, each under a key of its own: its page and its place', () => {
    const first = addPage([], [doc(), doc()], 0)
    const both = addPage(first, [doc(), doc('/a/1')], 1)
    expect(both.map((row) => row.key)).toEqual(['page 0 row 0', 'page 0 row 1', 'page 1 row 0', '/a/1'])
    expect(new Set(both.map((row) => row.key)).size).toBe(both.length)
  })
})
