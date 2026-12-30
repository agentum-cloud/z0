// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest'
import { createHypermedia, createTransport, expressionCapability, parseJson, previewNumber } from './index.ts'

const qty = { ref: '$input.qty' }
const sources = [{ ...qty, type: 'int' }]
const evaluate = { method: 'POST', href: '/decisions/one/evaluate' } as const
const expression = {
  contract: 'expression.v1', context: 'decision.first.number', revision: '1',
  operators: ['+', '-', '*', '/', 'min', 'max', 'round'], scale: 12, maxLength: 1003,
}

describe('a number in a FIRST result', () => {
  it('discovers just this revision, only from its own offered operation', () => {
    expect(expressionCapability({ ...evaluate, expression })).toEqual(expression)
    expect(expressionCapability(evaluate)).toBeUndefined()
    expect(expressionCapability({ ...evaluate, expression: { ...expression, revision: '2' } })).toBeUndefined()
    expect(expressionCapability({ ...evaluate, expression: { ...expression, operators: ['+'] } })).toBeUndefined()
    expect(expressionCapability({ ...evaluate, expression, high_impact: true })).toBeUndefined()
  })
  it('checks the entire definition before reading a sample', () => {
    expect(previewNumber({ '+': [qty, { ref: '$input.no' }] }, sources, {}, '/then/a~1b~0c')).toMatchObject({
      ok: false, phase: 'definition', pointer: '/then/a~1b~0c/+/1/ref',
    })
    expect(previewNumber({ '/': [qty, { '-': [2, 2] }] }, sources, {})).toMatchObject({ phase: 'definition', code: 'division_by_zero' })
    expect(previewNumber({ '/': [qty, 1] }, sources, {}, '', 'int')).toMatchObject({ phase: 'definition' })
    expect(previewNumber(qty, [{ ...qty, type: 'decimal' }], { '$input.qty': 2 }, '', 'int')).toMatchObject({ phase: 'definition' })
    expect(previewNumber(qty, sources, {})).toMatchObject({ phase: 'sample', code: 'missing_input' })
    for (const bad of [null, '3', 1.5]) expect(previewNumber(qty, sources, { '$input.qty': bad })).toMatchObject({ phase: 'sample' })
    for (const bad of [{ min: [1] }, { round: [1, 13] }, { round: [qty, qty] }, { round: [1, { '+': [0, 1] }] }, { ref: qty.ref, other: 0 }, { literal: 1 }, '1', null]) {
      expect(previewNumber(bad, sources, {})).toMatchObject({ ok: false, phase: 'definition' })
    }
  })
  it('keeps the exact result and rejects an oversized intermediate even if it later shrinks', () => {
    const run = (value: unknown) => previewNumber(value, sources, { '$input.qty': 21 })
    for (const [input, value] of [
      [{ '+': [{ '/': [qty, 2] }, 1] }, '11.5'],
      [{ '+': [0.1, 0.2] }, '0.3'],
      [{ '/': [-1, 3] }, '-0.333333333333'],
      [{ '*': [{ '/': [1, 3] }, 3] }, '0.999999999999'],
      [{ round: [2.345, 2] }, '2.34'], [{ round: [2.355, 2] }, '2.36'], [{ round: [-2.5, 0] }, '-2'],
      [{ max: [{ min: [12, -7] }, -1] }, '-1'],
      [{ '-': [5, { '-': [3, 2] }] }, '4'],
      [{ '+': [parseJson('9007199254740993'), 2] }, '9007199254740995'],
    ] as const) expect(run(input)).toEqual({ ok: true, value })
    const a = parseJson('1e501')
    const b = parseJson('1e502')
    expect(run({ '*': [a, a] })).toEqual({ ok: true, value: '1' + '0'.repeat(1002) })
    expect(run({ '/': [{ '*': [a, b] }, a] })).toMatchObject({ ok: false, phase: 'definition', pointer: '/~1/0' })
    expect(run({ '/': [1, { '-': [2, 2] }] })).toMatchObject({ ok: false, code: 'division_by_zero' })
    expect(previewNumber({ '/': [1, 2] }, sources, {}, '', 'int')).toMatchObject({ ok: false })
  })
  it('limits normalized literal tokens to 1000 bytes and keeps the arithmetic ceiling separate', () => {
    for (const [compact, stored] of [
      ['1e999', '1' + '0'.repeat(999)],
      ['-1e998', '-1' + '0'.repeat(998)],
      ['-1e-997', '-0.' + '0'.repeat(996) + '1'],
    ] as const) {
      for (const text of [compact, stored]) {
        expect(previewNumber(parseJson(text), [], {})).toEqual({ ok: true, value: stored })
      }
    }
    for (const text of ['-1e999', '-1e-999', '-1e1000', '-1e-1000', '-1' + '0'.repeat(999), '-0.' + '0'.repeat(998) + '1', '-1' + '0'.repeat(1000)]) {
      expect(previewNumber(parseJson(text), [], {})).toMatchObject({ ok: false, phase: 'definition', code: 'too_large' })
    }
  })
  it('counts the enclosing FIRST table and preserves integer spelling and range', () => {
    const add = (x: unknown) => ({ '+': [1, x] })
    let tree: unknown = qty
    for (let i = 0; i < 17; i++) tree = add(tree)
    expect(previewNumber(tree, sources, { '$input.qty': 0 })).toEqual({ ok: true, value: '17' })
    expect(previewNumber(add(tree), sources, {})).toMatchObject({ ok: false, phase: 'definition', code: 'too_large' })
    const scaled = parseJson('9007199254740993.0')
    for (const term of [scaled, add(scaled)]) {
      expect(previewNumber(term, [], {}, '', 'int')).toMatchObject({ ok: false, phase: 'definition' })
    }
    expect(previewNumber(scaled, [], {})).toEqual({ ok: true, value: '9007199254740993' })
    expect(previewNumber(qty, sources, { '$input.qty': scaled })).toMatchObject({ phase: 'sample' })
    for (const [n, delta] of [['9223372036854775807', 1], ['-9223372036854775808', -1]] as const) {
      const input = { '$input.qty': parseJson(n) }
      expect(previewNumber(qty, sources, input, '', 'int')).toEqual({ ok: true, value: n })
      expect(previewNumber({ '+': [qty, delta] }, sources, input, '', 'int')).toMatchObject({ phase: 'runtime' })
    }
  })
  it('checks required names from the saved table locally, without adding them to the request', async () => {
    for (const outputs of [{ other: 1 }, { score: 0 }, { score: false }, { score: null }]) {
      const fetch = vi.fn((...args: Parameters<typeof globalThis.fetch>) => {
        expect(args[1]?.body).toBe(JSON.stringify({ version_id: 'v', inputs: {} }))
        return Promise.resolve(Response.json({ outputs, row: 'r', version_id: 'v' }))
      })
      const client = createHypermedia(createTransport({ baseUrl: 'https://test.invalid', fetch }))
      if (!client.evaluate) throw new Error('no evaluate')
      expect((await client.evaluate(evaluate, { version_id: 'v', inputs: {} }, { requiredOutputs: ['score'] })).ok).toBe('score' in outputs)
      expect(fetch).toHaveBeenCalledTimes(1)
    }
  })
  it('refuses a mismatched, mixed or incomplete answer without retrying', async () => {
    for (const text of [
      '{"outputs":{},"row":"r","version_id":"v"}',
      '{"outputs":{"n":1},"row":"r","version_id":"other"}',
      '{"outputs":{"n":1},"row":"r","version_id":"v","effect":"allow"}',
      '{"outputs":{"n":1},"version_id":"v"}',
      '<html>not an answer</html>',
    ]) {
      const fetch = vi.fn(() => Promise.resolve(new Response(text)))
      const client = createHypermedia(createTransport({ baseUrl: 'https://test.invalid', fetch }))
      if (!client.evaluate) throw new Error('no evaluate')
      expect((await client.evaluate(evaluate, { version_id: 'v', inputs: {} })).ok).toBe(false)
      expect(fetch).toHaveBeenCalledTimes(1)
    }
  })
  it('makes one plain read with the exact saved version, no write key or hidden retry', async () => {
    const text = '{"outputs":{"n":9007199254740993},"row":"r","version_id":"v"}'
    const fetch = vi.fn((...args: Parameters<typeof globalThis.fetch>) => {
      expect(args[1]?.method).toBe('POST')
      return Promise.resolve(new Response(text))
    })
    const client = createHypermedia(createTransport({ baseUrl: 'https://test.invalid', fetch }))
    if (!client.evaluate) throw new Error('no evaluate')
    const body = { version_id: 'v', inputs: { n: parseJson('9007199254740993') } }
    const result = await client.evaluate(evaluate, body)
    expect(result.ok && JSON.stringify(result.data)).toBe(text)
    await expect(client.evaluate({ ...evaluate, href: '/decisions/one/activate' }, body)).rejects.toThrow()
    expect(fetch).toHaveBeenCalledTimes(1)
    const options = fetch.mock.calls[0]?.[1]
    expect(new Headers(options?.headers).has('Idempotency-Key')).toBe(false)
    expect(options?.body).toBe(JSON.stringify(body))
  })
})
