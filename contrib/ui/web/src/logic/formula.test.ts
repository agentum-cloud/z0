// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest'
import { documents } from '../__fixtures__/shipped'
import { canonicalJson, computeFields, parseJson, readFlow, rewriteFlow } from '../sdk'
import { fits } from './flow-names'
import { formula, parseFormula } from './expression'
import { isObject } from './words'

it('reopens every shipped and generated formula with exactly the same tree', () => {
  let seen = 0
  const check = (value: unknown) => {
    const text = formula(value)
    const read = parseFormula(text)
    expect(read.ok && canonicalJson(read.value), text).toBe(canonicalJson(value))
    seen++
  }
  const scan = (node: unknown) => {
    if (Array.isArray(node)) node.forEach(scan)
    if (!isObject(node)) return
    const [key = ''] = Object.keys(node)
    if (Object.keys(node).length === 1 && ['+', '-', '*', '/', 'min', 'max', 'round', 'abs', 'trim', 'concat', 'split_part', 'length', 'date', 'fold', 'now', 'ref'].includes(key) && !isObject(node[key])) check(node)
    Object.values(node).forEach(scan)
  }
  for (const { value } of documents) scan(value)
  expect(seen).toBeGreaterThan(0)
  const leaves = [parseJson('9007199254740993'), parseJson('0.000000000000000000000001234567890123456789'), { ref: '$steps.a.b' }, -2]
  for (const op of ['+', '-', '*', '/', 'min', 'max']) for (const a of leaves) for (const b of leaves) {
    check({ round: [{ abs: [{ [op]: [a, { '-': [b, a] }] }] }, 2] })
  }
  for (const one of [null, false, 0, '', { concat: ['a"b', '$steps.a.b'] }, { date: [{ now: '-24h' }, 'UTC'] }, { split_part: ['a/b', '/', 1] }]) check(one)
  for (const text of ['unknown(1)', 'round(1)', '1 2', 'abs(1, 2)', 'now(2)', '[]', 'min(1,)', '3 ** 2']) expect(parseFormula(text).ok, text).toBe(false)
})

it('distinguishes a missing sample, hidden data, empty and zero, and checks siblings against one scope', () => {
  const scope = [{ field: '$input.n', kind: 'decimal' }]
  const calc = { stepId: 'fee', compute: { n: { '+': [{ ref: '$input.n' }, 0] }, bad: '$steps.fee.n', text: { concat: ['x', 'y'] }, fail: { '/': [1, 0] } } }
  expect(computeFields(calc, scope).map(one => one.result)).toEqual(['unknown', 'hidden', '"xy"', 'error'])
  for (const value of [null, 0, parseJson('9007199254740993.123456789')]) expect(computeFields(calc, scope, { '$input.n': value })[0]?.result).toBe(JSON.stringify(value))
  expect(computeFields(calc, scope, { '$input.n': undefined })[0]).toMatchObject({ kind: 'decimal', result: 'hidden' })
  const values = {
    day: { date: ['2026-12-31T20:00:00Z', 'Asia/Ho_Chi_Minh'] },
    text: { split_part: [{ trim: ['  x/y  '] }, '/', 2] },
    size: { length: ['🌱é'] },
    invalid: { round: [1, 13] },
    literal: { literal: '$input.n' },
    missing: { ref: '$steps.not_here.price' },
    same: { ref: '$steps.fee.n' },
    empty: '$steps.first.empty',
  }
  const sources = [...scope, { field: '$steps.fee.n', kind: 'decimal' }, { field: '$steps.first.empty', kind: 'null' }]
  expect(computeFields({ stepId: 'fee', compute: values }, sources).map(cell => cell.result))
    .toEqual(['"2027-01-01"', '"y"', '3', 'error', '"$input.n"', 'hidden', 'hidden', 'null'])
  expect(computeFields({ stepId: 'a', compute: { id: '$input.id' } }, [{ field: '$input.id', kind: 'ref', list: '/things' }])[0]?.list).toBe('/things')
})

it('keeps all other cells and readers through every sequence of up to four edits', () => {
  const walk = (text: string, depth: number) => {
    const doc = parseJson(text) as { steps: [{ stepId: string; compute: Record<string, unknown> }, unknown] }
    const step = doc.steps[0]
    const old = step.compute
    const name = Object.hasOwn(old, 'a') ? 'a' : 'b'
    const other = name === 'a' ? 'b' : 'a'
    const renamed = readFlow(text)?.renameCell('fee', name, other) ?? expect.fail(text)
    const put = (compute: Record<string, unknown>) => rewriteFlow(text, { steps: [{ ...step, compute }, doc.steps[1]] })
    const { extra, ...rest } = old
    const replaced = { ...old, [name]: { abs: [-depth] } }
    const changed = extra === undefined ? { ...old, extra: false } : rest
    const { [name]: original, ...others } = old
    for (const [next, want] of [[renamed, { ...others, [other]: original }], [put(replaced), replaced], [put(changed), changed]] as const) {
      const key = next === renamed ? other : name
      expect(next).toContain('"unknown": {"future": 9007199254740993.00}')
      expect(readFlow(next)?.reads).toMatchObject([{ name: '$steps.fee.' + key }])
      const reader = { stepId: 'send', compute: { sum: '$steps.fee.' + key } }
      expect(canonicalJson(parseJson(next))).toBe(canonicalJson({ steps: [{ ...step, compute: want }, reader] }))
      if (depth < 4) walk(next, depth + 1)
    }
  }
  walk('{"steps":[{"stepId":"fee","compute":{"a":1,"unknown": {"future": 9007199254740993.00},"kept":false}},{"stepId":"send","compute":{"sum":"$steps.fee.a"}}]}', 1)
})

it('keeps the kinds of cells for comparisons but accepts computed numbers in either numeric field', () => {
  const cells = computeFields({ stepId: 'a', compute: { zero: 0, n: { round: [1.5, 0] }, amount: 1.5, id: '$input.n', empty: null, word: 'flat' } }, [{ field: '$input.n', kind: 'int' }])
  expect(cells.map(one => one.kind)).toEqual(['int', 'decimal', 'decimal', 'int', 'null', 'string'])
  for (const cell of cells) {
    const name = { ...cell, from: 'step' as const, empty: true, computed: true, cmps: [], refused: [] }
    for (const type of ['int', 'decimal']) expect(fits({ name: 'n', type, required: true }, name)).toBe(['int', 'decimal'].includes(cell.kind))
    expect(fits({ name: 'kind', type: 'string', options: ['house', 'flat'] }, name)).toBe(['null', 'string'].includes(cell.kind))
  }
})

it('rejects invalid time zones before propagating an empty instant', () => {
  for (const instant of [null, '2026-12-31T20:00:00Z']) for (const zone of ['+07:00', '-04:00', '/', 'Local']) {
    expect(computeFields({ stepId: 'a', compute: { day: { date: [instant, zone] } } }, [])[0]?.result).toBe('error')
  }
})

it('writes decimals in full, uses the signs on the buttons and preserves only necessary grouping', () => {
  const labels = new Map([['$input.amount', '[Amount]']])
  const term = { round: [{ '-': [{ '*': [{ ref: '$input.amount' }, 1e-7] }, { '/': [1e21, 2] }] }, 2] }
  expect(formula(term, 0, labels)).toBe('round([Amount] × 0.0000001 − 1000000000000000000000 ÷ 2, 2)')
  expect(formula({ '*': [{ '+': [1, 2] }, { '/': [3, 4] }] }, 0, labels)).toBe('(1 + 2) × (3 ÷ 4)')
})
