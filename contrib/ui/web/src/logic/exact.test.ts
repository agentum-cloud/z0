// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The exact list hides nothing: put on the first value, it gives the second, and each value in it is read back as what it is.
import { describe, expect, it } from 'vitest'
import { INPUTS, type Json, generator, isObject } from '../__fixtures__/grammar'
import { canonicalJson, parseJson } from '../sdk'
import { type Leaf, exactly, patched, textOfPlace, textOfValue } from './exact'

const nameOf = (one: unknown): unknown => (isObject(one) ? (one['key'] ?? one['name']) : undefined)

/** A value with one line of the list put on it. */
function put(value: unknown, { at: [step, ...more], ...leaf }: Leaf): unknown {
  if (step === undefined) {
    if (leaf.order !== true) return leaf.after
    const all = value as readonly unknown[]
    return (leaf.after as readonly unknown[]).map((key) => all.find((one) => nameOf(one) === key))
  }
  const rest = { ...leaf, at: more }
  if (!Array.isArray(value)) {
    const { [step]: was, ...others } = value as Json
    const will = put(was, rest)
    return will === undefined ? others : { ...others, [step]: will }
  }
  const list = value as readonly unknown[]
  const found = typeof step === 'number' ? step : list.findIndex((one) => nameOf(one) === step)
  const at = found < 0 || found >= list.length ? list.length : found
  return [...list.slice(0, at), put(list[at], rest), ...list.slice(at + 1)]
}
/** What a list has lost is taken out at the end, for the places after it are counted with it. */
const without = (value: unknown): unknown => (Array.isArray(value) ? value.filter((one) => one !== undefined).map(without) : isObject(value) ? Object.fromEntries(Object.entries(value).map(([name, one]) => [name, without(one)])) : value)
const applied = (before: unknown, leaves: readonly Leaf[]): unknown => without([...leaves.filter(({ order }) => order === undefined), ...leaves.filter(({ order }) => order === true)].reduce(put, before))

const lines = (before: unknown, after: unknown) => exactly(before, after).map(({ at, before: was, after: will }) => [textOfPlace(at), was, will])

describe('the exact list of what changes', () => {
  it('put on the first of two tables gives the second, whatever the two are', () => {
    let count = 0
    const tableOf = (seed: number) => {
      const { condition, next, pick } = generator(seed)
      const keys = ['a', 'b', 'c', 'd'].filter(() => next(3) > 0).sort(() => next(3) - 1)
      const row = (key: string) => ({ key, ...(next(4) === 0 ? {} : { when: condition(3) }), then: pick([{ effect: 'deny' }, { effect: 'allow', fields: ['a', 'b'] }]) })
      const rows = keys.map(row)
      return { hit: pick(['PRIORITY', 'FIRST']), inputs: pick([INPUTS, INPUTS.toReversed(), INPUTS.slice(1), []]), rows: next(8) === 0 ? [...rows, ...rows] : rows, ...pick([{}, { default: null }, { default: { rate: next(3) } }]) }
    }
    for (let seed = 1; seed <= 400; seed++) {
      const [before, after] = [tableOf(seed), tableOf(seed % 2 === 0 ? seed + 1 : seed + 7)]
      const leaves = exactly(before, after)
      expect(canonicalJson(applied(before, leaves)), JSON.stringify([before, after])).toBe(canonicalJson(after))
      expect(leaves.length === 0).toBe(canonicalJson(before) === canonicalJson(after))
      expect(exactly(before, before)).toEqual([])
      count += leaves.length
    }
    expect(count).toBeGreaterThan(2000)
  })

  it('names each place in the words of the document, with nothing where one side has none', () => {
    expect(lines({ when: { all: [1, { gt: 10 }] } }, { when: { all: [1, { gt: 15 }] } })).toEqual([['when.all[1].gt', 10, 15]])
    expect(lines({ a: null }, {})).toEqual([['a', null, undefined]])
    expect(lines([1, 2], [2])).toEqual([['[0]', 1, 2], ['[1]', 2, undefined]])
    expect(lines({ 'a b': 1, 'x\u200b': [1], '0': 1 }, { 'a b': 2, 'x\u200b': [2], '0': 2 })).toEqual([['0', 1, 2], ['["a b"]', 1, 2], ['["x\\u200b"][0]', 1, 2]])
  })

  it('goes by the keys of rows and the names of inputs, and by places where one has none or two have the same', () => {
    const row = (key: string, n: number) => ({ key, n })
    expect(lines({ rows: [row('a', 1), row('b', 1)] }, { rows: [row('b', 2)] })).toEqual([['rows.a', row('a', 1), undefined], ['rows.b.n', 1, 2]])
    expect(lines({ rows: [row('a', 1), row('a', 2)] }, { rows: [row('a', 1), row('a', 3)] })).toEqual([['rows[1].n', 2, 3]])
    expect(lines({ rows: [row('a', 1), { n: 2 }] }, { rows: [row('a', 1), { n: 3 }] })).toEqual([['rows[1].n', 2, 3]])
    expect(exactly({ rows: [row('a', 1), row('b', 1)] }, { rows: [row('c', 1), row('a', 1), row('b', 1)] }).at(-1)).toEqual({ at: ['rows'], before: ['a', 'b'], after: ['c', 'a', 'b'], order: true })
  })

  it('writes a value so that nothing in it hides, and so that it is read back as it is', () => {
    expect(textOfValue('a\u200bb\u00a0c')).toBe(String.raw`"a\u200bb\u00a0c"`)
    expect(textOfValue('\\u200b')).toBe(String.raw`"\\u200b"`)
    expect(textOfValue({ b: [1, 'x,y: z'], a: null })).toBe('{"a": null, "b": [1, "x,y: z"]}')
    expect(textOfValue(parseJson('9007199254740993'))).toBe('9007199254740993')
    expect(textOfValue('\u1ecb')).toBe('"\u1ecb"')
    const texts = ['Thi\u0323', '\u212b', '\u1112\u1161', 'a  b', ' a ', '\u{e0041}x', '\u202e', '\n"\\', '⟨U+200B⟩', '\ud800']
    const written = texts.map((text) => textOfValue(text))
    expect(written.map((text) => JSON.parse(text) as unknown)).toEqual(texts)
    expect(written.filter((text) => text !== text.normalize('NFC') || /\p{Cf}|\p{Mn}| {2}/u.test(text))).toEqual([])
  })

  it('has a merge patch put on the value it is an edit of', () => {
    expect(patched({ a: 1, b: { c: 1, d: 1 }, e: [1] }, { a: null, b: { c: 2, x: null }, e: [2], f: { g: null } })).toEqual({ b: { c: 2, d: 1 }, e: [2], f: {} })
    expect([patched({ a: 1 }, 3), patched(3, { a: 1 }), patched({ a: 1 }, null)]).toEqual([3, { a: 1 }, null])
  })
})
