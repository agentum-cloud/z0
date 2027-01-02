// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The difference of two rules misses nothing: a person says yes to what they were shown.
import { describe, expect, it } from 'vitest'
import { type Doc, canonicalJson } from '../sdk'
import { exactly } from './exact'
import { changeOf, versionsOf, warningsOf } from './rule'
import { type Terms, plain, wordsIn } from './words'

const TERMS: Terms = { one: 'quote', oneOf: (name) => name.replaceAll('_', ' '), fieldsOf: () => [], many: (name) => `${name}s`, listOf: () => undefined, at: () => undefined, acts: () => false }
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

  it('says nothing of inputs that one of the two leaves out and that the other has none of', () => {
    const { inputs, ...without } = table([row('a', 1)])
    expect(inputs).toEqual([])
    expect(change(undefined, without)).toMatchObject({ rows: [{ key: 'a' }], rest: [], turned: [] })
    expect(change(without, table([row('a', 1)]))).toMatchObject({ rows: [], rest: [], same: 1 })
    expect(change(table([row('a', 1)]), without)).toMatchObject({ rows: [], rest: [], same: 1 })
    expect(change(without, table([row('a', 1)], { inputs: [{ name: 'n', value: 1 }] })).rest).toMatchObject([{ what: 'unread' }]) // (one that is new is said)
  })

  it('has a row that reads as before when an input it reads is another one, through the inputs that one reads too', () => {
    const inputs = (limit: number) => [{ name: 'limit', value: limit }, { name: 'left', value: { '-': [{ ref: '$input.limit' }, 1] } }, { name: 'other', value: 1 }]
    const rows = [{ key: 'reads', when: { field: '$input.left', lt: 1 }, then: { effect: 'deny' } }, row('reads-none', 1)]
    expect(keys(change(table(rows, { inputs: inputs(1) }), table(rows, { inputs: inputs(2) })))).toEqual(['reads changed'])
  })

  const says = ({ rest }: ReturnType<typeof changeOf>) => rest.map(({ what, before, after }) => [what, plain(wordsIn(before)), plain(wordsIn(after))])
  const first = (rows: readonly object[], more: object = {}) => ({ hit: 'FIRST', inputs: [], outputs: [{ name: 'rate', type: 'int' }], rows, ...more })
  const [a, b, c] = [{ key: 'large', when: { field: 'amount', gt: 9 }, then: { rate: 1 } }, { key: 'rest', then: { rate: 2 } }, { key: 'free', when: { field: 'amount', gte: 0 }, then: { rate: 0 } }]

  it('has the order of the rows of a table of values, where the first that fits decides, and not that of a permission', () => {
    expect(says(changeOf(first([a, b]), first([b, a]), undefined, TERMS))).toEqual([['order', '1. Large, 2. Rest', '1. Rest, 2. Large']])
    const [x, y] = [row('a', 1), row('b', 2)]
    expect(change(table([x, y]), table([y, x]))).toMatchObject({ rows: [], rest: [], same: 2, turned: [{ at: ['rows'], before: ['a', 'b'], after: ['b', 'a'], order: true }] })
    const alike = (rows: readonly object[]) => first(rows, { hit: 'PRIORITY', outputs: [{ name: 'rate', values: ['a', 'b'] }] }) // (of two that rank alike the first is taken)
    expect(says(changeOf(alike([a, b]), alike([b, a]), undefined, TERMS))).toHaveLength(1)
  })

  it('says where a new row stands among those that stay, so that a line put first and one put last do not read alike', () => {
    const [before, before1, last] = [[c, a, b], [a, c, b], [a, b, c]].map((rows) => changeOf(first([a, b]), first(rows), undefined, TERMS))
    expect([before, before1, last].map((one) => one?.rows.map(({ key, place }) => [key, place]))).toEqual([
      [['free', 'It is the first line.']],
      [['free', 'It stands after “Large” and before “Rest”.']],
      [['free', 'It is the last line.']],
    ])
    expect([before, before1, last].map((one) => (one === undefined ? [] : says(one)))).toEqual([[['order', '1. Large, 2. Rest', '1. Free, 2. Large, 3. Rest']], [['order', '1. Large, 2. Rest', '1. Large, 2. Free, 3. Rest']], []])
  })

  it('has what else of a table is another, on both sides: how a row is chosen, what it can give, and what it gives when none fits', () => {
    const [before, after] = [first([a], { default: { rate: 3 } }), first([a], { hit: 'PRIORITY', outputs: [{ name: 'rate', values: ['1', '2'] }], default: undefined })]
    expect(says(changeOf(before, after, undefined, TERMS))).toEqual([
      ['hit', 'The first line that fits decides.', 'Of the lines that fit, the one whose value comes first here decides: 1, 2'],
      ['outputs', 'Rate: int', 'Rate: “1”, “2”'],
      ['default', 'Rate: 3', 'When no line fits, there is no answer.'],
    ])
  })

  it('has the exact list of each line, in the row and in the inputs it reads, though the two are drawn alike', () => {
    const [at, again] = ['2026-12-25T07:00:00Z', '2026-12-25T08:00:00+01:00']
    const made = (due: string, seen: string) => table([{ key: 'line', when: { all: [{ field: 'due_at', lt: due }, { field: '$input.late', gte: 1 }] }, then: { effect: 'deny' } }], { inputs: [{ name: 'late', value: { count: { resource: 'bill', where: { field: 'due_at', lt: seen } } } }] })
    expect(change(made(at, at), made(again, again)).rows.map((one) => one.leaves)).toEqual([
      [
        { at: ['when', 'all', 0, 'lt'], before: at, after: again },
        { at: ['inputs', 'late', 'value', 'count', 'where', 'lt'], before: at, after: again },
      ],
    ])
  })

  it('has under a new line all of it, and what is new in the inputs it reads', () => {
    const more = { name: 'late', value: 1 }
    const line = { key: 'line', when: { field: '$input.late', gte: 1 }, then: { effect: 'deny' } }
    expect(change(table([row('a', 1)]), table([row('a', 1), line], { inputs: [more] })).rows.map((one) => one.leaves)).toEqual([
      [
        { at: [], before: undefined, after: line },
        { at: ['inputs', 'late'], before: undefined, after: more },
      ],
    ])
  })

  it('leaves nothing of the exact list out: what no line takes is among the rest, or stands in another order that says nothing', () => {
    const LISTS = [{ hit: 'FIRST' }, { inputs: [{ name: 'n', value: 1 }, { name: 'm', value: 2 }] }, { inputs: [{ name: 'm', value: 2 }, { name: 'n', value: 3 }] }, { inputs: [{ value: 1 }] }, { inputs: null }, { note: 'x' }, { default: null }, { outputs: [] }, {}]
    const ROWS: readonly (readonly object[])[] = [[row('a', 1), row('b', 2)], [row('b', 2), row('a', 1)], [row('a', 1), row('a', 2)], [{ when: {} }], [row('a', { ref: '$input.n' })], [row('c', 1), row('a', 3)]]
    const all = ROWS.flatMap((rows) => LISTS.map((more) => table(rows, more)))
    for (const resource of ['quote', undefined]) {
      for (const before of all.filter((_, i) => i % 7 === 0)) {
        for (const after of all) {
          const { rows, rest, turned } = changeOf(before, after, resource, TERMS)
          const said = new Set([...rows.flatMap((one) => one.leaves.map((leaf) => canonicalJson({ ...leaf, at: leaf.at[0] === 'inputs' && leaf.at.length > 1 ? leaf.at : ['rows', one.key, ...leaf.at] }))), ...rest.flatMap((one) => one.leaves).concat(turned).map((leaf) => canonicalJson(leaf))])
          expect([...said].sort()).toEqual(exactly(before, after).map((leaf) => canonicalJson(leaf)).sort())
        }
      }
    }
  })

  it('has an input that no row reads, and what it does not know by the list alone', () => {
    const spare = (n: number) => table([row('a', 1)], { inputs: [{ name: 'spare', value: n }] })
    expect(says(change(spare(1), spare(2)))).toEqual([['unread', 'spare: 1', 'spare: 2']])
    expect(says(change(table([row('a', 1)]), table([row('a', 1), row('a', 1)])))[0]?.[0]).toBe('other')
    expect(change(table([row('a', 1)]), table([row('a', 1), row('a', 1)])).same).toBe(0)
    expect(change(table([row('a', 1)]), table([row('a', 1)], { note: 'x' })).rest).toEqual([{ what: 'other', before: undefined, after: undefined, leaves: [{ at: ['note'], before: undefined, after: 'x' }] }])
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
    const rows = [{ ...row('no', 1), then: { effect: 'deny' } }, { ...row('all', 1), then: { effect: 'allow' } }]
    expect(warningsOf(doc('a', '', { table: table(rows), warnings: [{ code: 'row_idle', field: '/rows/1', detail: 'x', by: ['no', 'all'] }] }))).toEqual([{ detail: 'x', row: 'all', idle: { denied: ['no'], allowed: ['all'] } }])
  })
})
