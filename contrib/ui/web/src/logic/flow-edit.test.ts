// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The changes of a definition: each leaves all else as it was, however many come one after the other, and what comes of them is read again as it is drawn.
import { describe, expect, it } from 'vitest'
import { canonicalJson, parseJson, readBranches, rewriteFlow, writeBranches } from '../sdk'
import { type Edit, type Here, addBranch, addCase, addElse, armsIn, depthOf, freeName, heresIn, insertStep, isGiven, itemsIn, moveCase, nameOfWords, nests, readersOf, removeArm, removeStep, setCase, setStep, setTrigger, setWhen, stepsIn, without } from './flow-edit'
import { isRefusedToFlow } from './flow-rights'

const c = (n: number) => ({ field: '$input.amount', gt: n })
const own = { field: '$steps.ask.code', eq: null }
const call = (stepId: string, more: object = {}) => ({ stepId, operationId: 'create_note', requestBody: { text: stepId }, ...more })
const each = { stepId: 'all', each: { operationId: 'list_notes', parameters: { size_gt: 1 } }, steps: [call('one', { requestBody: { text: '$item.text' } })], sing: { la: [1, { la: 2 }] } }
const BRANCH = { cases: [{ when: c(3), steps: [{ step: call('a'), also: [] }, { step: call('b'), also: [own, c(4)] }] }, { when: { any: [c(2), own] }, steps: [{ step: call('d'), also: [] }] }], otherwise: [{ step: call('e'), also: [] }, { step: call('f'), also: [own] }] }
const FLOW = { trigger: { type: 'order.create', criteria: c(0) }, steps: [call('ask', { expect: [{ row: 'x' }], end: c(9) }), each, ...(writeBranches([BRANCH]) ?? []), call('last', { when: { any: [c(7), own] }, compensate: { operationId: 'delete_note' } })] }
const definitionOf = (edit: Edit): unknown => ('definition' in edit ? edit.definition : expect.fail(edit.why))
const heres = (definition: unknown) => heresIn(itemsIn(definition) ?? [])
const at = (definition: unknown, id: string): Here => heres(definition).find(({ key }) => key === id) ?? expect.fail(`no step ${id}`)
const part = (definition: unknown): number => itemsIn(definition)?.find((item) => 'arms' in item)?.part ?? -1
/** What a step is, but for when it is done, and what it asks beside its arm. */
const bare = ({ step, when }: Here) => canonicalJson([without(step, 'when'), when ?? null])

type Move = { readonly name: string; readonly run: (definition: unknown, n: number) => Edit | undefined; readonly touches: (definition: unknown) => readonly string[] }
const has = (definition: unknown, id: string) => heres(definition).some(({ key }) => key === id)
const arms = (definition: unknown) => armsIn(itemsIn(definition) ?? [])
const inArm = (definition: unknown, n: number) => heres(definition).filter(({ arm }) => arm?.n === n).map(({ key }) => key)
const MOVES: readonly Move[] = [
  { name: 'a step at the beginning', run: (d, n) => insertStep(d, { part: 0 }, call(`new_${String(n)}`)), touches: () => [] },
  { name: 'a step in the second arm', run: (d, n) => (arms(d).length < 2 ? undefined : insertStep(d, { part: part(d), arm: 1, n: 1 }, call(`in_${String(n)}`))), touches: () => [] },
  { name: 'the first step of the first arm taken away', run: (d) => { const [first] = inArm(d, 0); return first === undefined ? undefined : removeStep(d, at(d, first).index) }, touches: (d) => inArm(d, 0).slice(0, 1) },
  { name: 'another condition of a step alone', run: (d, n) => (has(d, 'f') ? setWhen(d, at(d, 'f').index, c(n + 20)) : undefined), touches: () => ['f'] },
  { name: 'no condition of the last step', run: (d) => (has(d, 'last') ? setWhen(d, at(d, 'last').index, undefined) : undefined), touches: () => ['last'] },
  { name: 'one more arm', run: (d, n) => (part(d) < 0 ? undefined : addCase(d, part(d), c(n + 30))), touches: () => [] },
  { name: 'another condition of an arm', run: (d, n) => (arms(d).length < 2 ? undefined : setCase(d, { part: part(d), n: 0 }, c(n + 40))), touches: () => [] },
  { name: 'the first arm moved down', run: (d) => (arms(d).filter(({ is }) => is !== 'else').length < 2 ? undefined : moveCase(d, { part: part(d), n: 0 }, 1)), touches: () => [] },
  { name: 'the first arm taken away', run: (d) => (arms(d).length === 0 ? undefined : removeArm(d, { part: part(d), n: 0 })), touches: (d) => inArm(d, 0) },
  { name: 'another step in the place of one', run: (d, n) => (has(d, 'e') ? { definition: setStep(d, at(d, 'e').index, { ...at(d, 'e').step, requestBody: { text: String(n) } }) } : undefined), touches: () => ['e'] },
  { name: 'another start', run: (d, n) => ({ definition: setTrigger(d, { schedule: { every: `${String(n)}h` } }) }), touches: () => [] },
]

describe('a change of a definition', () => {
  it('leaves all else as it was through every sequence of four, in the definition and in its text', () => {
    const START = JSON.stringify(FLOW, null, 2).replace('"size_gt": 1', '"size_gt": 1.00')
    const KEPT = JSON.stringify(each, null, 2).replace('"size_gt": 1', '"size_gt": 1.00').replaceAll('\n', '\n    ')
    let tried = 0
    const go = (text: string, n: number, way: readonly string[]) => {
      const before = parseJson(text)
      for (const { name, run, touches } of MOVES) {
        const edit = run(before, n)
        if (edit === undefined) continue
        const said = [...way, name].join(', then ')
        if ('why' in edit) {
          expect(edit.why, said).toMatch(/levels deep|part of the “if”/)
          continue
        }
        const next = rewriteFlow(text, edit.definition)
        const after = parseJson(next)
        expect(canonicalJson(after), said).toBe(canonicalJson(edit.definition))
        // read and written again it is the same, so what is drawn is what is kept
        expect(canonicalJson(writeBranches(readBranches(stepsIn(after)) ?? [])), said).toBe(canonicalJson(stepsIn(after)))
        // what nobody touched is there, and asks what it asked; what the page does not know has every byte
        const gone = new Set(touches(before))
        const now = new Map(heres(after).map((here) => [here.key, here]))
        const isSplit = arms(after).length === 0 && arms(before).length > 0 // (the one arm that is left is plain steps, which ask all of it themselves)
        for (const here of heres(before)) {
          if (gone.has(here.key)) continue
          const is = now.get(here.key) ?? expect.fail(`${said}: ${here.key} is lost`)
          if (!isSplit || here.arm === undefined) expect(bare(is), said).toBe(bare(here))
        }
        expect(next, said).toContain(KEPT)
        for (const { step } of heres(after)) expect(depthOf(step['when']), said).toBeLessThanOrEqual(4)
        tried++
        if (n < 4) go(next, n + 1, [...way, name])
      }
    }
    go(START, 1, [])
    expect(tried).toBeGreaterThan(5000)
  }, 60_000)

  it('of an arm writes what the other arms ask anew', () => {
    const moved = definitionOf(moveCase(FLOW, { part: 2, n: 0 }, 1))
    expect(arms(moved).map(({ key, is }) => [key, is])).toEqual([['arm:d', 'if'], ['arm:a', 'else-if'], ['arm:e', 'else']])
    expect(at(moved, 'a').step['when']).toEqual({ all: [{ not: { any: [c(2), own] } }, c(3)] })
    const less = definitionOf(removeArm(FLOW, { part: 2, n: 1 }))
    expect(at(less, 'e').step['when']).toEqual({ not: c(3) })
    // the else alone has nothing to be the else of
    const alone = definitionOf(removeArm(definitionOf(removeArm(FLOW, { part: 2, n: 1 })), { part: 2, n: 0 }))
    expect(arms(alone)).toEqual([])
    expect([at(alone, 'e').step['when'], at(alone, 'f').step['when']]).toEqual([undefined, own])
    const made = definitionOf(addBranch({ steps: [] }, 0, c(1)))
    expect(stepsIn(made)).toEqual([{ stepId: 'step', when: c(1) }, { stepId: 'step_2', when: { not: c(1) } }])
    const noElse = definitionOf(removeArm(FLOW, { part: 2, n: 2 }))
    expect(arms(noElse).map(({ hasElse }) => hasElse)).toEqual([false, false])
    expect(arms(definitionOf(addElse(noElse, 2)))).toHaveLength(3)
  })

  it('never leaves an arm empty, and puts a step first that is still to be said where the next asks for more', () => {
    const gone = definitionOf(removeStep(FLOW, at(FLOW, 'a').index))
    expect(inArm(gone, 0)).toEqual(['step', 'b'])
    const empty = definitionOf(removeStep(FLOW, at(FLOW, 'd').index))
    expect(inArm(empty, 1)).toEqual(['step'])
  })

  it('that would be read as something else, or comes too deep, is not made, and says why', () => {
    const [one] = itemsIn(FLOW)?.slice(3) ?? []
    expect(one !== undefined && 'here' in one && one.here.key).toBe('last')
    expect(setWhen(FLOW, at(FLOW, 'last').index, { not: c(3) })).toEqual({ why: expect.stringContaining('part of the “if” beside it') as unknown })
    const deep = { all: [{ any: [c(1), { all: [c(2), c(3)] }] }] }
    expect(depthOf(deep)).toBe(3)
    expect(setCase(FLOW, { part: 2, n: 0 }, deep)).toEqual({ why: expect.stringContaining('four levels deep') as unknown })
    // (the box says so before it is put there)
    expect([nests(FLOW, { to: 'case', key: 'arm:a' }, deep), nests(FLOW, { to: 'case', key: 'arm:a' }, { any: [c(1), { not: c(2) }] })]).toEqual([false, true])
    expect([nests(FLOW, { to: 'branch', part: 0 }, deep), nests(FLOW, { to: 'branch', part: 0 }, { not: deep })]).toEqual([true, false])
    expect([nests(FLOW, { to: 'when', key: 'f' }, { any: [c(1), { all: [c(2), {}] }] }), nests(FLOW, { to: 'when', key: 'f' }, { any: [{ not: { any: [{ not: c(1) }] } }] })]).toEqual([true, false])
    expect([nests(FLOW, { to: 'when', key: 'last' }, { not: deep }), nests(FLOW, { to: 'when', key: 'last' }, { not: { not: deep } })]).toEqual([true, false])
    expect(nests(FLOW, { to: 'else-if', part: 2 }, deep)).toBe(false)
  })
})

describe('the steps of a definition', () => {
  it('are known by their names, and by their numbers where two have one', () => {
    const twice = { steps: [call('a'), call('a'), { operationId: 'x' }, call('b')] }
    expect(heres(twice).map(({ key }) => key)).toEqual(['#0', '#1', '#2', 'b'])
    expect(itemsIn({ steps: {} })).toBeUndefined()
    expect(itemsIn([])).toBeUndefined()
  })

  it('have a name of letters that every place takes, and none that is there', () => {
    expect(['Chờ duyệt', 'Đã gửi', '  2 tables ', '已批准', 'x'.repeat(50)].map(nameOfWords)).toEqual(['cho_duyet', 'da_gui', 'tables', '', 'x'.repeat(40)])
    expect([freeName(FLOW, 'Ask'), freeName(FLOW, 'One'), freeName(FLOW, 'undo'), freeName(FLOW, 'New')]).toEqual(['ask_2', 'one_2', 'undo_2', 'new'])
    expect([isGiven('step_3', ''), isGiven('cancel_invoice_2', 'Cancel invoice'), isGiven('late', 'Cancel invoice'), isGiven('stepping_2', '')]).toEqual([true, true, false, false])
  })

  it('are named to whoever takes away what they read', () => {
    expect(readersOf(FLOW, ['ask'])).toEqual(['b', 'd', 'e', 'f', 'last'])
    expect(readersOf(FLOW, ['ask', 'b', 'd', 'e', 'f'])).toEqual(['last'])
    expect(readersOf(FLOW, ['a'])).toEqual([])
  })
})

it('says of a flow that it may not do something only where no record there is would let it', () => {
  const rule = (...rows: object[]) => ({ rows })
  const line = (effect: string, when?: unknown) => ({ ...(when === undefined ? {} : { when }), then: { effect } })
  const does = (...names: string[]) => ({ field: '$request.action', in: names })
  const flow = { field: '$actor.id', eq: 'f' }
  const refused = (table: unknown, action = 'pay') => isRefusedToFlow(table, 'f', action)
  expect(refused(rule())).toBe(true)
  expect(refused(rule(line('allow', { all: [flow, does('pay')] })))).toBe(false)
  expect(refused(rule(line('allow', { all: [flow, does('get')] })))).toBe(true)
  expect(refused(rule(line('allow', { field: '$actor.owner', eq: true })))).toBe(true)
  expect(refused(rule(line('allow', { field: '$request.kind', ne: 'person' }), line('deny', { all: [{ field: '$request.kind', ne: 'person' }, { not: flow }] })))).toBe(false)
  expect(refused(rule(line('allow'), line('deny', { field: '$request.kind', ne: 'person' })))).toBe(true)
  // what hangs on the record, or on what nobody knows here, is no certain refusal
  for (const when of [{ field: 'amount', gt: 3 }, { field: '$input.n', lt: 1 }, { field: '$actor.id', in: [{ flow: 'late' }] }, { strange: 1 }]) {
    expect(refused(rule(line('allow', when))), JSON.stringify(when)).toBe(false)
    expect(refused(rule(line('allow'), line('deny', when))), JSON.stringify(when)).toBe(false)
  }
})
