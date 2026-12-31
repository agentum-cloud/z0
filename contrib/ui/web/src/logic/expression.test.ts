// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { canonicalJson, parseJson, previewNumber, type ExpressionCapability } from '../sdk'
import { changedTable, formula, numericSheet, parseFormula, typedSamples } from './expression'

const capability: ExpressionCapability = {
  contract: 'expression.v1',
  context: 'decision.first.number',
  operators: ['+', '-', '*', '/', 'min', 'max', 'round'],
  maxLength: 1003,
  scale: 12,
  revision: '1',
}
const table = {
  hit: 'FIRST',
  inputs: ['a', 'b', 'c'].map((name) => ({ name, type: 'decimal' })),
  outputs: [{ name: 'cost', type: 'decimal' }],
  default: { cost: 0 },
  rows: [{ key: 'low', when: { not: { field: '$input.b', lte: 0 } }, then: { cost: { '-': [{ ref: '$input.a' }, { '-': [{ ref: '$input.b' }, { ref: '$input.c' }] }] } } }],
}
describe('a numeric result cell', () => {
  it('round trips grouping, zero, negation and every unedited field without a JavaScript number conversion', () => {
    const sheet = numericSheet(table, capability)
    const cell = sheet?.cells[0]
    if (!cell) throw Error('no cell')
    expect(formula(cell.value)).toBe('$input.a - ($input.b - $input.c)')
    expect(parseFormula(formula(cell.value), capability)).toEqual({ ok: true, value: cell.value })
    for (const amount of ['9007199254740993', '0.12345678901234567', '0']) {
      const next = changedTable(sheet, cell, parseJson(amount))
      expect(JSON.stringify(next)).toContain(`"then":{"cost":${amount}}`)
      expect(canonicalJson(next)).toContain('"not":{"field":"$input.b","lte":0}')
      expect(formula(numericSheet(next, capability)?.cells[0]?.value)).toBe(amount)
      expect(formula(cell.value)).toBe('$input.a - ($input.b - $input.c)')
    }
  })
  it('is changed in a line that has a title too, which stays', () => {
    const titled = { ...table, rows: table.rows.map((row) => ({ ...row, title: 'Phí thấp' })) }
    const sheet = numericSheet(titled, capability)
    const cell = sheet?.cells[0]
    if (!cell) throw Error('no cell')
    expect(canonicalJson(changedTable(sheet, cell, 5))).toContain('"title":"Phí thấp"')
  })
  it('reopens a valid tree after formatting and expansion of the saved numbers', () => {
    const sheet = numericSheet(table, capability)
    const cell = sheet?.cells[0]
    if (!sheet || !cell) throw Error('no cell')
    const sum = '(' + '1+'.repeat(8) + '1)'
    for (const text of ['-1e998', '1e999', '1e700+1e700+1e700', (sum + '+').repeat(8) + sum, '1+('.repeat(16) + '1' + ')'.repeat(16)]) {
      const parsed = parseFormula(text, capability)
      if (!parsed.ok) throw Error(text)
      const preview = previewNumber(parsed.value, [], {})
      expect(preview.ok).toBe(true)
      const body = JSON.stringify(changedTable(sheet, cell, parsed.value))
      const stored = parseJson(body.replaceAll('1e700', '1' + '0'.repeat(700)).replaceAll('1e998', '1' + '0'.repeat(998)).replaceAll('1e999', '1' + '0'.repeat(999)))
      const reopened = numericSheet(stored, capability)?.cells[0]
      expect(previewNumber(reopened?.value, [], {})).toEqual(preview)
    }
  })
  it('keeps an unsupported or partially hidden table read-only', () => {
    for (const value of [
      { ...table, hit: 'PRIORITY' },
      { ...table, inputs: [] },
      { ...table, mask: [] },
      { ...table, rows: [{ ...table.rows[0], when: { unknown: {} } }] },
      { ...table, rows: [...table.rows, { key: 'x', then: { cost: { future: 1 } } }] },
    ]) {
      expect(numericSheet(value, capability)).toBeUndefined()
    }
  })
  it('parses a closed grammar at the input limit and preserves left associativity', () => {
    for (const s of ['0.1 + 0.2', '1 - 2 - 3', 'round(2.345,2)', '-1 + min(1,2)', 'max(-1, 3*4)', '-(2+3)', '1e-7', '2 * (3+4)']) {
      const parsed = parseFormula(s, capability)
      if (!parsed.ok) throw Error(s)
      expect(parseFormula(formula(parsed.value), capability)).toEqual(parsed)
    }
    const parsed = parseFormula('1 - 2 - 3', capability)
    expect(parsed.ok && previewNumber(parsed.value, [], {})).toEqual({ ok: true, value: '-4' })
    for (const s of ['1.2.3', '1 +', 'window.alert(1)', '()', 'one(2)', '1 '.repeat(1025), '('.repeat(25) + '1' + ')'.repeat(25)])
      expect(parseFormula(s, capability).ok).toBe(false)
  })
  it('keeps an empty sample distinct from zero and malformed input', () => {
    const { sources } = numericSheet(table, capability) ?? { sources: [] }
    const result = typedSamples(sources, { '$input.a': '0', '$input.b': '', '$input.c': 'bad' }, capability)
    expect(result.invalid).toEqual(new Set(['$input.c']))
    expect(result.inputs).toEqual({ a: 0 })
    expect(result.trial).toEqual({ '$input.a': 0 })
  })
})
