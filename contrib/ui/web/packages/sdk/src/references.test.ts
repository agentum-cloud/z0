// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest'
import { inspectCondition, inspectFlowDraft, inspectTimedCall, timedCallDefinition, parseJson } from './index.ts'

const price = '$steps.ask.price'
const min = '$input.min'
const first = { stepId: 'ask', operationId: 'get_offer', outputs: { price: '$response.body#/unit' } }
const guard = { field: price, gte: { ref: min } }
const flow = (body: unknown, when: unknown = guard) => JSON.stringify({
  trigger: { type: 'order.create' },
  steps: [first, { stepId: 'use', operationId: 'create_note', when, requestBody: body }],
})

it('tracks both guard operands, direct values and ref nodes and changes only their step IDs', () => {
  const text = flow({
    tag: { literal: price }, description: 'text ' + price + ' here',
    data: { literal: { [price]: 'kept', ref: price } }, amount: { ref: price }, other: price,
    'a/b~c': { '/': [{ ref: price }, 2] },
  }).replace(',2]', ',1.00]').replace('"kept"', '9007199254740993')
  const review = inspectFlowDraft(text)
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
  expect(inspectFlowDraft(changed?.text ?? '')?.rename('request', 'ask')?.text).toBe(text)
  for (const to of ['use', 'ask', 'undo', 'x'.repeat(41), 'a.b']) expect(review?.rename('ask', to)).toBeUndefined()
})

it('rejects partial renames, including unknown nodes, forward references, duplicate keys and unbound sources', () => {
  const text = flow({ price })
  for (const draft of [
    text.slice(0, -1), text.replace('"steps"', '"steps":[],"steps"'),
    text.replace('"when"', '"future":{},"when"'), text.replace('ask.price', 'use.price'),
    text.replace('ask.price', 'foo.price'), flow({ amount: { future: { ref: price } } }),
    text.replace('"trigger"', '"missing"'),
  ]) expect(inspectFlowDraft(draft)).toBeUndefined()
  // a string beside an operator is a text, as the service reads it
  const text2 = flow({ tag: { literal: price } }, { field: min, eq: price })
  expect(inspectFlowDraft(text2)?.reads.map(site => site.name)).toEqual([min])
  expect(inspectFlowDraft(text2)?.rename('ask', 'request')?.text).toBe(text2.replace('"stepId":"ask"', '"stepId":"request"'))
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
  const review = inspectFlowDraft(text)
  const renamed = review?.rename('x', 'offer')
  expect(renamed?.edits.map(edit => edit.pointer)).toEqual(['/steps/0/stepId', '/steps/0/end/field', '/steps/0/compensate/parameters/id', '/steps/0/compensate/requestBody/why/concat/1/ref',
    '/steps/1/parameters/id', '/steps/2/when/any/0/not/field', '/steps/2/when/any/0/not/in/1/ref', '/steps/2/when/any/1/eq/ref', '/steps/2/wait/record/id', '/steps/2/wait/deadline',
    '/steps/3/each/parameters/size_lt', '/steps/3/steps/0/when/gt/*/1/ref', '/steps/3/steps/0/requestBody/n', '/steps/4/requestBody/inputs/literal', '/steps/4/requestBody/new/n'])
  // what is left of the old name are two texts: one beside other texts, one in a list
  expect(renamed?.text.match(/\$steps\.x\./g)).toHaveLength(2)
  expect(inspectFlowDraft(renamed?.text ?? '')?.rename('offer', 'x')?.text).toBe(text)
  expect(review?.rename('sub', 'made')?.edits.map(edit => edit.pointer)).toEqual(['/steps/3/steps/0/stepId', '/steps/3/steps/1/requestBody/n/+/0/ref'])
  for (const to of ['xy', 'sub', 'undo', 'X', 'a-b', '', '9']) expect(review?.rename('x', to)).toBeUndefined()
  for (const broken of [
    text.replace('"$steps.e.count"', '"$steps.sub.n"'), text.replace('"$steps.e.count"', '"$item.size"'), text.replace('"timeout"', '"later"').replace('"deadline"', '"later"'),
    text.replace('"stepId": "next"', '"stepId": "x"'), text.replace('"when": {\n            "field": "$item.size"', '"wait": {}, "when": {\n            "field": "$item.size"'),
  ]) expect(inspectFlowDraft(broken)).toBeUndefined()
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

it('keeps an incomplete or oversized rewrite out of the draft', () => {
  expect(inspectFlowDraft(flow({}).replace('ask.price', 'ask.other'))).toBeUndefined()
  expect(inspectFlowDraft(flow({}).padEnd(65536))?.rename('ask', 'longer')).toBeUndefined()
})

it('round trips a wait and a conditional call, or leaves the whole definition to its author', () => {
  const plan = { resource: 'booking', field: 'state', until: ['confirmed'], timeout: '72h', operation: 'release_booking', waitId: 'hold', callId: 'release', refusal: 'locked' }
  const doc = timedCallDefinition(plan)
  const text = JSON.stringify(doc)
  expect(inspectTimedCall(text)).toEqual(plan)
  expect(doc.steps[1]).toMatchObject({ when: { field: '$steps.hold.code', ne: null }, expect: [{ row: 'locked' }] })
  expect(inspectTimedCall(text.replace('"72h"', '"6h","timeout":"72h"'))).toBeUndefined()
  expect(inspectTimedCall(text.replace('hold.code', 'other.code'))).toBeUndefined()
  expect(inspectTimedCall(text.replace('"ne":null', '"eq":null'))).toBeUndefined()
  expect(inspectTimedCall(JSON.stringify({ ...doc, trigger: { ...doc.trigger, criteria: { field: '$input.size', gt: 3 } } }))).toBeUndefined()
  expect(inspectTimedCall('[{')).toBeUndefined()
  const several = { ...plan, until: ['confirmed', 'released'] }
  expect(timedCallDefinition(several).steps[0]).toMatchObject({ wait: { until: { field: 'state', in: ['confirmed', 'released'] } } })
  expect(inspectTimedCall(JSON.stringify(timedCallDefinition(several)))).toEqual(several)
  expect(inspectTimedCall(text.replace('"eq":"confirmed"', '"in":["confirmed"]'))).toBeUndefined()
  expect(inspectTimedCall(text.replace('"eq":"confirmed"', '"in":["confirmed",2]'))).toBeUndefined()
  const plain = { ...plan, refusal: '' }
  expect(inspectTimedCall(JSON.stringify(timedCallDefinition(plain)))).toEqual(plain)
})
