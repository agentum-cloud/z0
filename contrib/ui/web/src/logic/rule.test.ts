// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The difference of two rules misses nothing: a person says yes to what they were shown.
import { describe, expect, it } from 'vitest'
import type { Doc } from '../sdk'
import { changeOf, versionsOf, warningsOf } from './rule'
import type { Terms } from './words'

const TERMS: Terms = { one: 'quote', fieldsOf: () => [], many: (name) => `${name}s` }
const row = (key: string, value: unknown, field = 'amount') => ({ key, when: { field, gt: value }, then: { effect: 'deny' } })
const table = (rows: readonly object[], more: object = {}) => ({ hit: 'PRIORITY', inputs: [], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows, ...more })
const change = (before: unknown, after: unknown, resource: string | undefined = 'quote') => changeOf(before, after, resource, TERMS)
const keys = ({ rows }: ReturnType<typeof changeOf>) => rows.map(({ key, before, after }) => `${key} ${before === undefined ? 'new' : after === undefined ? 'gone' : 'changed'}`)

describe('the difference of two versions', () => {
  it('is by the key of each row: new, gone and changed, and how many stay', () => {
    const one = change(table([row('a', 1), row('b', 2), row('c', 3)]), table([row('c', 3), row('a', 9), row('d', 4)]))
    expect(keys(one)).toEqual(['a changed', 'b gone', 'd new'])
    expect(one.same).toBe(1)
    expect(one.rest).toEqual([])
  })

  it('has every row for new when nothing is in force, and none between a table and itself', () => {
    expect(keys(change(undefined, table([row('a', 1)])))).toEqual(['a new'])
    expect(change(table([row('a', 1)]), table([row('a', 1)]))).toMatchObject({ rows: [], rest: [], same: 1 })
  })

  it('has a row that reads as before when an input it reads is another one, through the inputs that one reads too', () => {
    const inputs = (limit: number) => [{ name: 'limit', value: limit }, { name: 'left', value: { '-': [{ ref: '$input.limit' }, 1] } }, { name: 'other', value: 1 }]
    const rows = [{ key: 'reads', when: { field: '$input.left', lt: 1 }, then: { effect: 'deny' } }, row('reads-none', 1)]
    expect(keys(change(table(rows, { inputs: inputs(1) }), table(rows, { inputs: inputs(2) })))).toEqual(['reads changed'])
  })

  it('has the order of the rows of a table of values that takes the first, and not that of a permission', () => {
    const [a, b] = [{ key: 'a', then: { rate: 1 } }, { key: 'b', then: { rate: 2 } }]
    const first = (rows: readonly object[]) => ({ hit: 'FIRST', inputs: [], outputs: [{ name: 'rate' }], rows })
    expect(changeOf(first([a, b]), first([b, a]), undefined, TERMS).rest).toEqual([{ what: 'order', before: ['a', 'b'], after: ['b', 'a'] }])
    expect(change(table([row('a', 1), row('b', 2)]), table([row('b', 2), row('a', 1)])).rest).toEqual([])
  })

  it('has what else of a table is another: how a row is chosen, what it can give, and what it gives when none fits', () => {
    const before = table([], { hit: 'FIRST' })
    expect(change(before, table([], { outputs: [], default: { effect: 'allow' } })).rest.map(({ what }) => what)).toEqual(['hit', 'outputs', 'default'])
  })
})

const doc = (id: string, at: string, more: object = {}): Doc => Object.assign({ _links: {} }, { id, created_at: at }, more)

describe('the versions of a rule', () => {
  it('are numbered from the first, the newest first, and have no number when not all were read', () => {
    const docs = [doc('b', '2026-01-02'), doc('c', '2026-01-03'), doc('a', '2026-01-01')]
    expect(versionsOf(docs, false).map(({ id, number }) => [id, number])).toEqual([['c', 3], ['b', 2], ['a', 1]])
    expect(versionsOf(docs, true).map(({ number }) => number)).toEqual([undefined, undefined, undefined])
  })

  it('have their warnings, each at its row', () => {
    const version = doc('a', '', { table: table([row('a', 1), row('b', 2)]), warnings: [{ field: '/rows/1/when', detail: 'x' }, { field: '/inputs/0', detail: 'y' }, { field: '/rows/9', detail: 'z' }, 'no warning'] })
    expect(warningsOf(version)).toEqual([{ detail: 'x', row: 'b' }, { detail: 'y' }, { detail: 'z' }])
  })
})
