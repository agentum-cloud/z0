// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest'
import { inspectCondition, parseJson, readFlow } from './index.ts'

const price = '$steps.ask.price'
const min = '$input.min'
const first = { stepId: 'ask', operationId: 'get_offer', outputs: { price: '$response.body#/unit' } }
const guard = { field: price, gte: { ref: min } }
const flow = (body: unknown, when: unknown = guard) => JSON.stringify({
  trigger: { type: 'order.create' },
  steps: [first, { stepId: 'use', operationId: 'create_note', when, requestBody: body }],
})

/** A draft that is known in every part and reads nothing that is not there. */
const isSound = (text: string) => { const draft = readFlow(text); return draft !== undefined && draft.unread.length === 0 && draft.reads.every(({ code }) => code === undefined) }

it('tracks both guard operands, direct values and ref nodes and changes only their step IDs', () => {
  const text = flow({
    tag: { literal: price }, description: 'text ' + price + ' here',
    data: { literal: { [price]: 'kept', ref: price } }, amount: { ref: price }, other: price,
    'a/b~c': { '/': [{ ref: price }, 2] },
  }).replace(',2]', ',1.00]').replace('"kept"', '9007199254740993')
  const review = readFlow(text)
  expect(review?.reads).toEqual([
    { pointer: '/steps/1/when/field', name: price, role: 'field' },
    { pointer: '/steps/1/when/gte/ref', name: min, role: 'ref' },
    { pointer: '/steps/1/requestBody/amount/ref', name: price, role: 'ref' },
    { pointer: '/steps/1/requestBody/other', name: price, role: 'direct' },
    { pointer: '/steps/1/requestBody/a~1b~0c/~1/0/ref', name: price, role: 'ref' },
  ])
  const changed = review?.rename('ask', 'request')
  expect(changed?.edits).toHaveLength(5)
  expect(changed?.text).toContain('"field":"$steps.request.price"')
  expect(changed?.text).toContain('"amount":{"ref":"$steps.request.price"}')
  expect(changed?.text).toContain('"$steps.ask.price":9007199254740993')
  expect(changed?.text).toContain('1.00')
  expect(readFlow(changed?.text ?? '')?.rename('request', 'ask')?.text).toBe(text)
  for (const to of ['use', 'ask', 'undo', 'x'.repeat(41), 'a.b']) expect(review?.rename('ask', to)).toBeUndefined()
})

it('rejects partial renames, including unknown nodes, forward references, duplicate keys and unbound sources', () => {
  const text = flow({ price })
  for (const draft of [
    text.slice(0, -1), text.replace('"steps"', '"steps":[],"steps"'),
    text.replace('"when"', '"future":{},"when"'), text.replace('ask.price', 'use.price'),
    text.replace('ask.price', 'foo.price'), flow({ amount: { future: { ref: price } } }),
    text.replace('"trigger"', '"missing"'),
  ]) expect(isSound(draft), draft).toBe(false)
  // a string beside an operator is a text, as the service reads it
  const text2 = flow({ tag: { literal: price } }, { field: min, eq: price })
  expect(readFlow(text2)?.reads.map(site => site.name)).toEqual([min])
  expect(readFlow(text2)?.rename('ask', 'request')?.text).toBe(text2.replace('"stepId":"ask"', '"stepId":"request"'))
})

it('renames a step wherever it is read, in every kind of step, and nowhere else', () => {
  const definition = {
    trigger: { type: 'order.create', criteria: { field: '$input.size', gt: 3 } },
    steps: [
      { stepId: 'x', operationId: 'get_offer', parameters: { id: '$input.id' }, outputs: { at: '$response.body#/due', n: '$response.body#/unit' }, expect: ['action_refused'],
        end: { field: '$steps.x.n', eq: 0 }, compensate: { operationId: 'void_offer', parameters: { id: '$steps.x.n' }, requestBody: { why: { concat: ['$steps.x.n', { ref: '$steps.x.code' }] } } } },
      { stepId: 'xy', operationId: 'get_offer', parameters: { id: '$steps.x.n' }, outputs: { n: '$response.body#/unit' } },
      { stepId: 'w', when: { any: [{ not: { field: '$steps.x.n', in: [1, { ref: '$steps.x.n' }, '$steps.x.n'] } }, { field: '$steps.xy.n', eq: { ref: '$steps.x.n' } }] },
        wait: { record: { resource: 'order', id: '$steps.x.n' }, until: { field: 'state', eq: 'paid' }, deadline: '$steps.x.at' }, expect: ['wait_timeout'] },
      { stepId: 'e', each: { operationId: 'list_orders', parameters: { size_lt: '$steps.x.n', due_lt: { now: '24h' } } }, steps: [
        { stepId: 'sub', when: { field: '$item.size', gt: { '*': [2, { ref: '$steps.x.n' }] } }, operationId: 'create_note', requestBody: { n: '$steps.x.n' }, outputs: { n: '$response.body#/unit' } },
        { stepId: 'next', operationId: 'create_note', requestBody: { n: { '+': [{ ref: '$steps.sub.n' }, 1] }, tag: { literal: '$steps.sub.n' } } },
      ] },
      { stepId: 'ask', operationId: 'evaluate_decision', parameters: { id: 'limits' }, requestBody: { action: 'pay', inputs: { literal: '$steps.x.n', n: '$steps.e.count' }, new: { n: '$steps.x.n' } } },
    ],
  }
  const text = JSON.stringify(definition, null, 2)
  const review = readFlow(text)
  const renamed = review?.rename('x', 'offer')
  expect(renamed?.edits.map(edit => edit.pointer)).toEqual(['/steps/0/stepId', '/steps/0/end/field', '/steps/0/compensate/parameters/id', '/steps/0/compensate/requestBody/why/concat/1/ref',
    '/steps/1/parameters/id', '/steps/2/when/any/0/not/field', '/steps/2/when/any/0/not/in/1/ref', '/steps/2/when/any/1/eq/ref', '/steps/2/wait/record/id', '/steps/2/wait/deadline',
    '/steps/3/each/parameters/size_lt', '/steps/3/steps/0/when/gt/*/1/ref', '/steps/3/steps/0/requestBody/n', '/steps/4/requestBody/inputs/literal', '/steps/4/requestBody/new/n'])
  // what is left of the old name are two texts: one beside other texts, one in a list
  expect(renamed?.text.match(/\$steps\.x\./g)).toHaveLength(2)
  expect(readFlow(renamed?.text ?? '')?.rename('offer', 'x')?.text).toBe(text)
  expect(review?.rename('sub', 'made')?.edits.map(edit => edit.pointer)).toEqual(['/steps/3/steps/0/stepId', '/steps/3/steps/1/requestBody/n/+/0/ref'])
  for (const to of ['xy', 'sub', 'undo', 'X', 'a-b', '', '9']) expect(review?.rename('x', to)).toBeUndefined()
  for (const broken of [
    text.replace('"$steps.e.count"', '"$steps.sub.n"'), text.replace('"$steps.e.count"', '"$item.size"'), text.replace('"timeout"', '"later"').replace('"deadline"', '"later"'),
    text.replace('"stepId": "next"', '"stepId": "x"'), text.replace('"when": {\n            "field": "$item.size"', '"wait": {}, "when": {\n            "field": "$item.size"'),
  ]) expect(isSound(broken), broken).toBe(false)
})

it('distinguishes null tests, null reads, invalid samples and exact comparisons', () => {
  const sample = { [price]: 5, [min]: null }
  const both = { field: min, eq: { ref: min } }
  expect([{ field: price, ne: null }, { field: price, ne: { ref: min } }, both, { not: both }]
    .map(x => inspectCondition(x)?.trySample(sample))).toEqual(['true', 'unknown', 'unknown', 'unknown'])
  const check = inspectCondition(guard)
  expect(check?.trySample({ [price]: 5 })).toBe('invalid')
  expect(check?.trySample({ ...sample, [min]: '5' })).toBe('invalid')
  expect(check?.trySample({ [price]: 9007199254740992, [min]: parseJson('9007199254740993') })).toBe('false')
  expect(inspectCondition({ any: [] })).toBeUndefined()
})

it('keeps arithmetic faults distinct from nullable values', () => {
  const bad = { '/': [1, { ref: min }] }
  expect(inspectCondition({ field: price, gt: bad })?.trySample({ [price]: 5, [min]: 0 })).toBe('unknown')
  expect(inspectCondition({ field: min, eq: null })?.trySample({ [min]: null })).toBe('true')
})

it('keeps all nine pairs for both groups and all three negations', () => {
  const terms = [{ field: price, ne: null }, { field: price, eq: null }, guard]
  const sample = { [price]: 5, [min]: null }
  const result = (when: unknown) => inspectCondition(when)?.trySample(sample).at(0)
  for (const group of ['all', 'any']) {
    expect(terms.flatMap(a => terms.map(b => result({ [group]: [a, b] }))).join('')).toBe(group === 'all' ? 'tfufffufu' : 'ttttfutuu')
  }
  expect(terms.map(not => result({ not })).join('')).toBe('ftu')
})

it('reads a draft that is not finished as far as it is known, and renames all but what a part that it does not know reads', () => {
  const doc = {
    trigger: { type: 'order.create', criteria: { field: '$old.size', gt: 3 } },
    steps: [
      first,
      { stepId: 'odd', operationId: 'create_note', sing: '$steps.ask.price', requestBody: { note: '$steps.ask.price' } },
      { stepId: 'open', requestBody: { amount: {}, other: price }, when: {} },
      { stepId: 'later', operationId: 'create_note', requestBody: { a: '$steps.last.n', b: '$steps.nobody.n', c: '$item.n' } },
      { stepId: 'last', operationId: 'get_offer', outputs: { n: '$response.body#/unit' } },
      { stepId: 'use', operationId: 'create_note', requestBody: { a: '$steps.last.n' } },
    ],
  }
  const text = JSON.stringify(doc)
  const draft = readFlow(text)
  expect(draft?.steps).toEqual(['ask', 'odd', 'open', 'later', 'last', 'use'])
  expect(draft?.unread).toEqual(['/steps/1', '/steps/2/when', '/steps/2/requestBody/amount'])
  expect(draft?.reads.map(({ pointer, code }) => [pointer, code])).toEqual([
    ['/trigger/criteria/field', 'unknown_path'], ['/steps/1/requestBody/note', undefined], ['/steps/2/requestBody/other', undefined],
    ['/steps/3/requestBody/a', 'unknown_path'], ['/steps/3/requestBody/b', 'unknown_path'], ['/steps/3/requestBody/c', 'unknown_path'], ['/steps/5/requestBody/a', undefined],
  ])
  // what is not known reads it, so nobody can say that every place would follow; the rest is renamed
  expect(draft?.rename('ask', 'request')).toBeUndefined()
  expect(draft?.rename('last', 'end')?.text).toBe(text.replaceAll('$steps.last.', '$steps.end.').replace('"stepId":"last"', '"stepId":"end"'))
  for (const broken of ['', '[]', '{"steps":{}}', text.replace('"sing"', '"stepId":"x","sing"'), text.slice(1)]) expect(readFlow(broken), broken).toBeUndefined()
})

it('says which steps have run before another one wherever its condition holds, and never one of another arm', () => {
  const [big, web] = [{ field: '$input.amount', gt: 100 }, { field: '$input.channel', eq: 'web' }]
  const now = { field: '$input.due', lt: { now: '1h' } }
  const step = (stepId: string, when?: unknown) => ({ stepId, operationId: 'get_offer', ...(when === undefined ? {} : { when }), outputs: { n: '$response.body#/unit' } })
  const draft = readFlow(JSON.stringify({ trigger: { type: 'order.create' }, steps: [step('a'), step('b', big), step('c', { all: [big, web] }), step('d', { not: big }), step('e', now), step('f')] }))
  const before = (when: unknown) => draft?.ranBefore(5, when)
  expect(before(undefined)).toEqual(['a'])
  expect(before(big)).toEqual(['a', 'b'])
  expect(before({ all: [web, big] })).toEqual(['a', 'b', 'c'])
  expect(before({ not: big })).toEqual(['a', 'd'])
  // (each step has a now of its own)
  expect(before(now)).toEqual(['a'])
  expect(draft?.ranBefore(1, { all: [web, big] })).toEqual(['a'])
})

it('compute reads earlier steps, keeps exact numbers and publishes cells together', () => {
  const text = '{"steps":[{"stepId":"a","compute":{"x":9007199254740993,"other":null}},{"stepId":"b","compute":{"n":{"ref":"$steps.a.x"},"s":"$steps.a.other"},"end":{"field":"$steps.b.n","gt":0}}]}'
  expect(isSound(text)).toBe(true)
  expect(readFlow(text)?.rename('a', 'start')?.text).toBe(text.replaceAll('"a"', '"start"').replaceAll('$steps.a.', '$steps.start.'))
  expect(readFlow(text.replace('$steps.a.x', '$steps.b.s'))?.reads[0]).toMatchObject({ code: 'unknown_path', pointer: '/steps/1/compute/n/ref' })
})

it('renames just a cell and its readers, even in an each, and refuses ambiguous changes', () => {
  const text = '{"steps":[{"stepId":"fee","compute":{"x": 9007199254740993.00,"y":0},"end":{"field":"$steps.fee.x","gt":1}},{"stepId":"a","each":{"operationId":"list_rows"},"steps":[{"stepId":"b","operationId":"create_row","requestBody":{"x":"$steps.fee.x","y":{"literal":"$steps.fee.x"}},"compensate":{"requestBody":{"x":{"+":[{"ref":"$steps.fee.x"},1]}}}}]}]}'
  const draft = readFlow(text)
  const changed = draft?.renameCell('fee', 'x', 'due')
  expect(changed).toBe(text.replace('"x": ', '"due": ').replaceAll('$steps.fee.x', '$steps.fee.due').replace('"literal":"$steps.fee.due"', '"literal":"$steps.fee.x"'))
  for (const to of ['y', 'x', '', 'Bad', 'a.b', 'a'.repeat(41)]) expect(draft?.renameCell('fee', 'x', to)).toBeUndefined()
  expect(readFlow(text.replace('"each":', '"future":"$steps.fee.x","each":'))?.renameCell('fee', 'x', 'due')).toBeUndefined()
})
