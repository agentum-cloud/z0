// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { readFileSync, readdirSync } from 'node:fs'
import { expect, it } from 'vitest'
import { type Branch, type BranchStep, type FlowPart, type FlowStep, canonicalJson, createHypermedia, createTransport, inspectFlowDraft, jsonAt, newDraft, parseJson, readBranches, putJsonAt, readFlow, rewriteFlow, writeBranches } from './index.ts'

const c1 = { field: '$input.amount', gt: 100 }
const c2 = { all: [{ field: '$input.state', eq: 'new' }, { field: '$input.size', ne: null }] }
const c3 = { not: { field: '$steps.ask.price', lte: 9 } }
const extra = { field: '$steps.a.code', eq: null }
const call = (stepId: string): FlowStep => ({ stepId, operationId: 'create_note', requestBody: { text: stepId } })
const step = (stepId: string, ...also: unknown[]): BranchStep => ({ step: call(stepId), also })
const asked = { stepId: 'ask', operationId: 'get_offer', outputs: { price: '$response.body#/unit' } }
const three: Branch = { cases: [{ when: c1, steps: [step('a'), step('b', extra, c3), step('c')] }, { when: c2, steps: [step('d')] }, { when: c3, steps: [step('e')] }], otherwise: [step('f'), step('g', extra)] }
const json = (value: unknown) => JSON.parse(JSON.stringify(value)) as unknown

it('writes the cases of a branch as the conditions of plain steps, and knows them again', () => {
  const parts: FlowPart[] = [{ step: asked }, three, { step: call('last') }]
  const steps = writeBranches(parts)
  const [n1, n2, n3] = [c1, c2, c3].map(not => ({ not }))
  expect(steps).toEqual([asked, { ...call('a'), when: c1 }, { ...call('b'), when: { all: [c1, extra, c3] } }, { ...call('c'), when: c1 }, { ...call('d'), when: { all: [n1, c2] } },
    { ...call('e'), when: { all: [n1, n2, c3] } }, { ...call('f'), when: { all: [n1, n2, n3] } }, { ...call('g'), when: { all: [n1, n2, n3, extra] } }, call('last')])
  expect(readBranches(json(steps))).toEqual(parts)
  // an if and its else, and two of them one after the other
  const one = (when: FlowStep, a: string, b: string): Branch => ({ cases: [{ when, steps: [step(a)] }], otherwise: [step(b), step(b + '2', extra)] })
  const pair = [one(c1, 'h', 'i'), one(c2, 'j', 'k')]
  expect(writeBranches(pair)?.map(s => s.when)).toEqual([c1, n1, { all: [n1, extra] }, c2, n2, { all: [n2, extra] }])
  expect(readBranches(writeBranches(pair))).toEqual(pair)
})

const isList = (x: unknown): x is readonly unknown[] => Array.isArray(x)

// every JSON that differs from x in one node: an object or a list is left out, wrapped in a not or an all, turned, and a text or a number is another
function* oneNodeOff(x: unknown): Generator {
  if (isList(x)) {
    yield [...x, { field: '$input.id', ne: null }, { field: '$input.id', ne: '' }]
    if (x.length > 1) yield x.toReversed()
    for (const [i, one] of x.entries()) {
      if (x.length > 1) yield x.toSpliced(i, 1)
      for (const other of oneNodeOff(one)) yield x.with(i, other)
    }
  } else if (typeof x === 'object' && x !== null) {
    yield { not: x }
    yield { all: [x] }
    for (const [key, one] of Object.entries(x as Readonly<Record<string, unknown>>)) {
      if (key === 'all') yield { any: one }
      for (const other of oneNodeOff(one)) yield { ...x, [key]: other }
    }
  } else yield typeof x === 'string' ? x + 'x' : 7
}

it('takes steps that are one node off for plain steps', () => {
  const branch: Branch = { cases: three.cases.map(({ when, steps }) => ({ when, steps: steps.slice(0, 1) })), otherwise: [step('f')] }
  const steps = writeBranches([branch]) ?? []
  let tried = 0
  let others = 0
  for (const [i, { when }] of steps.entries()) {
    for (const other of oneNodeOff(when)) {
      const off = steps.with(i, { ...steps[i], when: other })
      const parts = readBranches(off)
      if (parts?.length !== off.length) {
        // it is another branch then, written as exactly: the last condition of an arm is free
        expect(canonicalJson(writeBranches(parts ?? [])), JSON.stringify(other)).toBe(canonicalJson(off))
        expect(i, JSON.stringify(other)).toBeGreaterThan(0)
        others++
      }
      tried++
    }
  }
  expect([tried > 100, others < tried / 4], String(others) + ' of ' + String(tried)).toEqual([true, true])
  for (const off of [
    steps.toSpliced(1, 0, call('between')), // a step with no condition parts them
    steps.with(2, { ...steps[2], when: { all: [{ not: c1 }, { not: c2 }, c3, extra] } }), // the case has no step with its condition alone
    steps.toSpliced(1, 1),
  ]) expect(readBranches(off)?.every(part => 'step' in part)).toBe(true)
  for (const list of [undefined, {}, [1], [[]], [null]]) expect(readBranches(list)).toBeUndefined()
})

it('refuses what it would not read again as it is', () => {
  const two = (a: FlowStep, b: FlowStep): Branch => ({ cases: [{ when: a, steps: [step('a')] }, { when: b, steps: [step('b')] }], otherwise: [] })
  const now = { field: '$input.due', lt: { date: [{ now: '-24h' }, 'UTC'] } }
  for (const part of [
    two(now, c1), two(c1, { any: [c2, { not: now }] }), // each step has a now of its own
    two(c1, extra), two(c1, { field: '$input.amount', in: [1, { ref: '$steps.b.n' }] }), // a step of the branch itself
    { cases: [{ when: c1, steps: [] }], otherwise: [step('a')] }, { cases: [], otherwise: [step('a')] },
    { cases: [{ when: c1, steps: [step('a', c2)] }], otherwise: [step('b')] },
    { cases: [{ when: c1, steps: [{ step: { ...call('a'), when: c2 }, also: [] }] }], otherwise: [step('b')] },
  ]) expect(writeBranches([part]), JSON.stringify(part)).toBeUndefined()
  for (const when of [now, extra]) expect(readBranches([{ ...call('a'), when }, { ...call('b'), when: { not: when } }])).toHaveLength(2)
  // the name of another step that begins alike, and a text that looks like a reference, are none of the branch
  expect(writeBranches([two(c1, { all: [{ field: '$steps.ab.n', eq: 1 }, { field: '$input.state', eq: '$steps.a.n' }] })])).toBeDefined()
  // a plain step that would become a step of the else beside it
  const ifElse: Branch = { cases: [{ when: c1, steps: [step('a')] }], otherwise: [step('b')] }
  expect(writeBranches([ifElse, { step: { ...call('c'), when: { not: c1 } } }])).toBeUndefined()
  expect(writeBranches([ifElse, { step: { ...call('c'), when: c1 } }])).toBeDefined()
  // and a plain step or a branch that begins as the one beside it
  expect(writeBranches([{ step: { ...call('c'), when: c1 } }, ifElse])).toBeUndefined()
  expect(writeBranches([ifElse, { cases: [{ when: { all: [{ not: c1 }, c2] }, steps: [step('c')] }], otherwise: [step('d')] }])).toBeUndefined()
  // a step behind it that asks for the not of a case with another is an arm written in another way, and one that asks for it in an any is a step of its own
  const own = { ...call('c'), when: { any: [{ not: c1 }, c2] } }
  expect(readBranches(writeBranches([ifElse, { step: own }]))).toEqual([ifElse, { step: own }])
  expect(writeBranches([ifElse, { step: { ...call('c'), when: { all: [c2, { not: c1 }] } } }])).toBeUndefined()
  // one case and no else are plain steps
  expect(writeBranches([{ cases: [{ when: c1, steps: [step('a'), step('b', c2)] }], otherwise: [] }])).toEqual([{ ...call('a'), when: c1 }, { ...call('b'), when: { all: [c1, c2] } }])
})

it('keeps the cases and the bytes through every sequence of four edits', () => {
  const edits: ((b: Branch, n: number) => Branch)[] = [
    (b, n) => ({ ...b, cases: [...b.cases, { when: { field: '$input.n', eq: n }, steps: [step('n' + String(n)), step('m' + String(n), extra)] }] }),
    (b, n) => ({ ...b, cases: [{ when: { any: [c1, { field: '$input.n', eq: n }] }, steps: [step('n' + String(n))] }, ...b.cases] }),
    b => ({ ...b, cases: b.cases.slice(1) }),
    b => ({ ...b, cases: b.cases.toReversed() }),
    (b, n) => ({ ...b, cases: b.cases.with(-1, { steps: [], ...b.cases.at(-1), when: { field: '$input.size', lt: n } }) }),
    b => ({ ...b, otherwise: b.otherwise.length > 0 ? [] : [step('else'), step('more', extra, c2)] }),
  ]
  const moved = (b: Branch) => [...b.cases.flatMap(c => c.steps), ...b.otherwise].map(s => [s.step.stepId, s.also])
  let kept = 0
  const go = (branch: Branch, n: number) => {
    const around: FlowPart[] = [{ step: asked }, branch, { step: call('last') }]
    const steps = writeBranches(around)
    const arms = branch.cases.length + Number(branch.otherwise.length > 0)
    if (branch.cases.length === 0) expect(steps).toBeUndefined()
    else {
      const text = JSON.stringify(steps)
      const parts = readBranches(JSON.parse(text))
      expect(canonicalJson(writeBranches(parts ?? []))).toBe(canonicalJson(steps))
      if (arms > 1) {
        expect(parts).toEqual(around)
        const found = parts?.[1]
        if (found && 'cases' in found) expect(moved(found)).toEqual(moved(branch))
      } else expect(parts?.every(part => 'step' in part)).toBe(true)
      kept++
    }
    if (n < 4 && branch.cases.length > 0) for (const edit of edits) go(edit(branch, n), n + 1)
  }
  go(three, 0)
  expect(kept).toBeGreaterThan(1000)
})

// The definitions of the repository: the rules of the ERP and every example of the documents.
const root = new URL('../../../../../../', import.meta.url)
function definitions(): { readonly steps: readonly FlowStep[] }[] {
  const found: { steps: FlowStep[] }[] = []
  const collect = (x: unknown) => {
    if (typeof x !== 'object' || x === null) return
    if ('steps' in x && Array.isArray(x.steps) && !('each' in x)) found.push(x as { steps: FlowStep[] })
    else Object.values(x).forEach(collect)
  }
  const rules = 'examples/erp/internal/erptest/rules/'
  for (const file of readdirSync(new URL(rules, root))) if (file.endsWith('.json')) collect(parseJson(readFileSync(new URL(rules + file, root), 'utf8')))
  for (const file of ['docs/flow.md', 'docs/by-hand.md', 'examples/erp/README.md']) {
    for (const [, block = ''] of readFileSync(new URL(file, root), 'utf8').matchAll(/^ *```json\n([^]*?)^ *```/gm)) {
      try {
        collect(parseJson(block))
      } catch {
        // (a part of a definition)
      }
    }
  }
  return found
}

it('changes nothing of a flow of this repository by reading it, and renames each of its steps and back', () => {
  const all = definitions()
  expect(all.length).toBeGreaterThan(30)
  let branches = 0
  for (const definition of all) {
    const parts = readBranches(definition.steps)
    branches += parts?.filter(part => 'cases' in part).length ?? 0
    expect(canonicalJson(writeBranches(parts ?? []))).toBe(canonicalJson(definition.steps))
    const text = JSON.stringify({ trigger: { type: 'order.create' }, ...definition }) // (the examples leave it out)
    const review = inspectFlowDraft(text)
    expect(review, text).toBeDefined()
    expect(rewriteFlow(text, parseJson(text))).toBe(text)
    for (const id of review?.steps ?? []) {
      const renamed = review?.rename(id, 'renamed')?.text ?? ''
      expect(renamed).not.toContain('"$steps.' + id + '.')
      expect(inspectFlowDraft(renamed)?.rename('renamed', id)?.text).toBe(text)
    }
  }
  expect(branches).toBe(1) // the documents have one, and no flow of the ERP is written so
})

it('gives each refusal of a reference at its place in the definition', async () => {
  // (a test of the service saves these definitions, and has these codes and places)
  const refusals = JSON.parse(readFileSync(new URL('__fixtures__/flow-refusals.json', import.meta.url), 'utf8')) as { name: string; definition: unknown; errors: { code: string; field: string }[] }[]
  for (const { name, definition, errors } of refusals) {
    const body = { code: 'hook_refused', status: 422, title: 'Unprocessable Entity', errors: errors.map(e => ({ ...e, detail: 'd' })) }
    const fetch = () => Promise.resolve(new Response(JSON.stringify(body), { status: 422, headers: { 'Content-Type': 'application/problem+json' } }))
    const saved = await createHypermedia(createTransport({ baseUrl: 'https://z0.test', fetch })).run({ method: 'POST', href: '/flow_versions' }, { definition }, newDraft())
    if (saved.ok) throw new Error('want a refusal')
    expect([...saved.fields].map(([field, [fault]]) => ({ code: fault?.code, field })), name).toEqual(errors)
    // and the draft alone says the same
    expect(readFlow(JSON.stringify(definition))?.reads.filter(({ code }) => code !== undefined && code !== 'step_may_be_skipped').map(({ code, pointer }) => ({ code, field: '/definition' + pointer })), name).toEqual(errors)
    for (const at of saved.fields.keys()) {
      const named = at.split('/').slice(1).reduce<unknown>((x, key) => (x as Record<string, unknown>)[key.replaceAll('~1', '/').replaceAll('~0', '~')], { definition })
      expect(JSON.stringify(named), name).toMatch(/\$(?:input|steps\.[a-z]+)\./)
    }
  }
})

it('writes a change into the text and leaves every other byte', () => {
  const text = `{ "trigger" : {"type":"order.create"},
  "steps": [
    {"stepId": "a", "operationId": "create_note", "requestBody": {"n": 1.00, "big": 9007199254740993, "t": "\\u0041"}},
    { "delay":"1h" , "stepId":"b" },
    {"stepId": "c", "operationId": "create_note", "when": {"field": "$input.amount", "gt": 1.50}}
  ] }`
  const doc = parseJson(text) as { trigger: unknown; steps: FlowStep[] }
  const [a, b, c] = doc.steps as [FlowStep, FlowStep, FlowStep]
  expect(rewriteFlow(text, parseJson(text))).toBe(text)
  expect(rewriteFlow(text, { ...doc, steps: [a, { ...b, delay: '2h' }, c] })).toBe(text.replace('1h', '2h'))
  const bytes = (i: number) => jsonAt(text, '/steps/' + String(i)) ?? ''
  for (const steps of [[c, a, b], [a, c], [a, call('new'), b, c], [{ ...a, when: c1 }, b, c]]) {
    const next = rewriteFlow(text, { ...doc, steps })
    expect(canonicalJson(parseJson(next))).toBe(canonicalJson({ ...doc, steps }))
    for (const [i, one] of [a, b, c].entries()) if (steps.includes(one)) expect(next).toContain(bytes(i))
    expect(next).toContain('"n": 1.00, "big": 9007199254740993, "t": "\\u0041"')
  }
  // a member that is undefined is none, and one that is taken away is gone
  expect(parseJson(rewriteFlow(text, { ...doc, trigger: undefined }))).toEqual({ steps: doc.steps })
  expect(rewriteFlow('{"steps":[]}', { steps: [b] })).toBe('{"steps":[{"delay":"1h","stepId":"b"}]}')
  expect(putJsonAt(text, '/steps/1', '{"stepId":"b","delay":"3h"}')).toBe(text.replace(bytes(1), '{"stepId":"b","delay":"3h"}'))
  expect([putJsonAt(text, '/steps/9', '1'), jsonAt('{', '')]).toEqual([undefined, undefined])
  expect(() => rewriteFlow('{"steps":[],"steps":[]}', {})).toThrow()
})
