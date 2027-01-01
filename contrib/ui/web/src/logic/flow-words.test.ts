// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The words of a flow are total: every flow this repository ships is worded, no step and no condition of one is left out, and two flows that differ in one
// place do not read the same.
import { describe, expect, it } from 'vitest'
import { type Json, generator, isObject, neighbours } from '../__fixtures__/grammar'
import { documents } from '../__fixtures__/shipped'
import { textOfPlace } from './exact'
import { changeOfFlow } from './flow-change'
import { type FlowTerms, type StepWords, flat, flowWords, stepsOf } from './flow-words'
import { spaced } from './fields'
import { type TableChange, pairOf, pairOfRest } from './rule'
import { isVague, shownOf } from './shown'
import { type Note, plain } from './words'

/** Each definition in a document, wherever it is in it. */
function flowsIn(value: unknown, file: string): { readonly name: string; readonly definition: Json }[] {
  if (Array.isArray(value)) return value.flatMap((one) => flowsIn(one, file))
  if (!isObject(value)) return []
  if (isObject(value['definition']) && Array.isArray(value['definition']['steps'])) return [{ name: `${file} ${String(value['name'])}`, definition: value['definition'] }]
  return Object.values(value).flatMap((one) => flowsIn(one, file))
}
const shipped = documents.flatMap(({ file, value }) => flowsIn(value, file))

const OPS = ['get', 'list', 'create', 'update', 'patch', 'delete', 'restore', 'erase']
/** An operation is its name and the name of its resource, which these flows write in the singular, but for a list. */
function operationOf(id: string) {
  const own = OPS.find((op) => id.startsWith(`${op}_`))
  const [name, ...rest] = own === undefined ? id.split('_') : [own, ...id.slice(own.length + 1).split('_')]
  const resource = rest.join('_')
  return { name: name ?? '', resource: own === 'list' ? resource.replace(/s$/, '') : resource }
}
const FIELDS = [{ name: 'status', type: 'string', options: ['draft', 'approved', 'open'] }, { name: 'due_at', type: 'time' }, { name: 'discount_pct', type: 'int', label: 'Discount in %' }]
const TERMS: FlowTerms = { one: undefined, oneOf: spaced, fieldsOf: () => FIELDS, many: (name) => `${spaced(name)}s`, listOf: (name) => `/${name}s`, at: () => undefined, acts: () => false, operationOf }

const noteText = (note: Note) => `${note.said}: ${plain(note.words)}`
const stepText = ({ name, title, notes, steps }: StepWords): string => [`${plain(title)} [${name}]`, ...notes.map(noteText), ...steps.map(stepText)].join('\n')
function whole(definition: unknown, terms = TERMS): string {
  const { starts, notes, steps, rest } = flowWords(definition, terms)
  return [plain(starts), ...notes.map(noteText), ...steps.map(stepText), ...rest.map((one) => plain(one))].join('\n')
}
const raws = (definition: unknown) => {
  const { starts, notes, steps, rest } = flowWords(definition, TERMS)
  const of = (step: StepWords): StepWords[] => [step, ...step.steps]
  return [starts, ...notes.map(({ words }) => words), ...steps.flatMap(of).flatMap((step) => [step.title, ...step.notes.map(({ words }) => words)]), ...rest].flat().filter((part) => typeof part !== 'string' && part.kind === 'raw')
}

describe('the words of a flow', () => {
  it('has the flows of the repository', () => { expect(shipped.length).toBeGreaterThan(24) })

  it.each(shipped)('says $name with nothing as it is written', ({ definition }) => {
    expect(raws(definition)).toEqual([])
    expect(whole(definition)).not.toMatch(/\{\w+\}|\bflow\.|\bwords\.|undefined|\$/)
  })

  it.each(shipped)('names every step of $name', ({ definition }) => {
    const { steps } = flowWords(definition, TERMS)
    expect(steps.flatMap((step) => [step.id, ...step.steps.map(({ id }) => id)])).toEqual(flat(stepsOf(definition)).map(({ id }) => id))
  })

  it('reads as a person says it', () => {
    const quote = { trigger: { type: 'quote.submit' }, steps: [{ stepId: 'approve', when: { field: '$input.discount_pct', lte: 10 }, operationId: 'approve_quote', parameters: { id: '$input.id' } }] }
    expect(whole(quote)).toBe('Starts after “Submit” of a quote\nApprove quote [Approve]\nonly when: the discount in % of the quote is 10 or less\nwhich one: the quote')
    const pay = {
      trigger: { at: { resource: 'invoice', field: 'due_at', offset: '-72h' }, criteria: { field: '$input.status', eq: 'open' } },
      steps: [
        { stepId: 'hold', operationId: 'create_payout', requestBody: { note: 'x', invoice_id: '$input.id' }, outputs: { pid: '$response.body#/id' }, compensate: { operationId: 'delete_payout', parameters: { id: '$steps.hold.pid' } } },
        { stepId: 'yes', wait: { record: { resource: 'payout', id: '$steps.hold.pid' }, until: { field: 'status', eq: 'approved' }, timeout: '72h' }, expect: ['wait_timeout'] },
        { stepId: 'tell', when: { field: '$steps.yes.code', ne: null }, each: { operationId: 'list_managers', parameters: { due_at_lt: { now: '1h' } } }, steps: [{ stepId: 'mail', operationId: 'create_mail', requestBody: { to: '$item.email' } }] },
      ],
    }
    expect(whole(pay).split('\n')).toEqual([
      'Starts 3 days before the “Due at” of each invoice',
      'only when: the status of the invoice is Open',
      'Create payout [Hold]',
      'note: “x”',
      'invoice: the invoice',
      'it keeps: id, as “pid”',
      'undone by: Delete payout: the payout that “Hold” gave',
      'Wait for the payout [Yes]',
      'which one: the payout that “Hold” gave',
      'until: its status is Approved',
      'at most: 3 days',
      'the flow goes on also when: the time runs out',
      'For each manager [Tell]',
      'only when: the time of “Yes” ran out',
      'only those where: its “Due at” is earlier than 1 hour from now',
      'Create mail [Mail]',
      'to: the email of this manager',
    ])
  })

  it('shows as it is written what it has no words for, and leaves out none of it', () => {
    const odd = { trigger: { type: 'quote.submit', moon: 'full' }, colour: 'red', steps: [{ stepId: 'a', operationId: 'approve_quote', parameters: { id: ['x'] }, sing: true }, { stepId: 'b', wait: { record: { resource: 'quote', id: '$steps.nobody.id' }, until: { field: 'status', sounds: 'like' }, mood: 1 } }, { stepId: 'c', delay: 'soon' }] }
    const text = whole(odd)
    for (const part of ['{"moon":"full"}', '{"colour":"red"}', '["x"]', '{"sing":true}', '{"ref":"$steps.nobody.id"}', '{"field":"status","sounds":"like"}', '{"wait":{"mood":1}}', '"soon"']) expect(text).toContain(part)
    expect(whole('nothing')).toContain('"nothing"')
    expect(whole({ steps: 'many' })).toContain('{"steps":"many"}')
  })

  it('says the value before the event and the one after it apart, on either side', () => {
    const of = (ref: string) => whole({ trigger: { type: 'quote.update', criteria: { field: '$input.floor', lt: { ref } } }, steps: [] })
    expect(of('$old.total')).toContain('the floor of the quote is below the total of the quote as it was')
    expect(of('$new.total')).toContain('the floor of the quote is below the total of the quote as it will be')
    expect(of('$input.total')).toMatch(/below the total of the quote$/)
  })

  it('has the id beside the name of two steps that read alike, wherever it speaks of them', () => {
    const [mail, alike] = [{ stepId: 'send_mail', operationId: 'create_mail', outputs: { id: '$response.body#/id' } }, { stepId: 'sendMail', operationId: 'create_mail', outputs: { id: '$response.body#/id' } }]
    const last = { stepId: 'end', operationId: 'delete_mail', parameters: { id: '$steps.sendMail.id' } }
    expect(whole({ steps: [mail, last] })).toContain('[Send mail]')
    expect(whole({ steps: [mail, { ...alike, stepId: 'send__mail' }, { ...last, parameters: { id: '$steps.send__mail.id' } }] })).toMatch(/\[Send mail \(send_mail\)\][^]*\[Send +mail \(send__mail\)\][^]*the mail that “Send +mail” \(send__mail\) gave/)
  })

  it.each([
    ['0 9 * * 4', 'Starts every Thursday at 09:00, by the clock of Europe/Paris'],
    ['30 7 * * 1-3', 'Starts every Monday, Tuesday and Wednesday at 07:30, by the clock of Europe/Paris'],
    ['5 0 1 * *', 'Starts on day 1 of each month at 00:05, by the clock of Europe/Paris'],
    ['0 6 * * *', 'Starts every day at 06:00, by the clock of Europe/Paris'],
    ['*/5 * * * *', 'Starts "*/5 * * * *", by the clock of Europe/Paris'],
    ['0 9 1 * 1', 'Starts "0 9 1 * 1", by the clock of Europe/Paris'],
  ])('says the times of %s, or shows them as they are written', (cron, text) => {
    expect(whole({ trigger: { schedule: { cron, tz: 'Europe/Paris' } }, steps: [] })).toBe(text)
  })
})

/** The names a condition of a flow may have, in place of those of a rule. */
const names: Readonly<Record<string, string>> = { id: '$input.id', verdict: '$input.status', discount_pct: '$input.discount_pct', text: '$steps.first.name', '$old.text': '$old.text', '$new.text': '$new.text', '$record.text': '$input.text', '$input.n': '$input.amount', '$input.sum': '$steps.first.total', created_by: '$input.created_by', created_via: '$steps.pick.ids' }
function ofFlow(node: unknown): unknown {
  if (Array.isArray(node)) return node.map(ofFlow)
  if (typeof node === 'string') return names[node] ?? (node.startsWith('$') ? '$input.text' : node)
  return isObject(node) ? Object.fromEntries(Object.entries(node).map(([name, value]) => [name, ofFlow(value)])) : node
}
const flowWith = (when: unknown): Json => ({
  trigger: { type: 'quote.submit', criteria: when },
  steps: [
    { stepId: 'pick', operationId: 'list_reps', parameters: {} },
    { stepId: 'first', operationId: 'create_payout', outputs: { name: '$response.body#/name', total: '$response.body#/total' } },
    { stepId: 'then_', when, operationId: 'approve_quote', parameters: { id: '$input.id' } },
  ],
})
const names_ = ({ text }: { readonly text: string }) => ({ state: 'known' as const, text, start: text })
const change = (a: unknown, b: unknown) => changeOfFlow(a, b, TERMS)
const pairsOf = ({ rows, rest }: TableChange) => [...rows.map((one) => pairOf(one, names_)), ...rest.map((one) => pairOfRest(one, names_))]
/** Every place of a difference, as a person reads it. */
const placesOf = ({ rows, rest }: TableChange) => [...rows, ...rest].flatMap(({ leaves }) => leaves).map(({ at, before, after }) => [textOfPlace(at), before, after])

describe('the difference of two flows', () => {
  it('misses no condition of a generated flow, and none that is another one', () => {
    for (let seed = 1; seed <= 150; seed++) {
      const made = generator(seed)
      const when = ofFlow(made.condition(3)) as Json
      const text = whole(flowWith(when))
      for (const [, value] of JSON.stringify(when).matchAll(/\b(word\d+|1\d{3})\b/g)) expect(text, `${String(seed)} ${JSON.stringify(when)}`).toContain(value)
      expect(raws(flowWith(when)), JSON.stringify(when)).toEqual([])
      for (const other of neighbours(when, made)) {
        const found = change(flowWith(when), flowWith(other))
        expect(found.rows.map(({ key }) => key), JSON.stringify([when, other])).toEqual(['', 'then_'])
        expect(shownOf(pairsOf(found)), JSON.stringify([when, other])).toEqual({ state: 'shown' })
      }
    }
  }, 60_000) // (a slow machine takes its time over them)

  const base = shipped.find(({ name }) => name.endsWith('ops-order'))?.definition ?? {}
  const steps = base['steps'] as Json[]
  it('has each step that is new, gone, changed or in another place, also one done for each record of a list', () => {
    expect(change(base, base)).toMatchObject({ rows: [], rest: [] })
    const without = change(base, { ...base, steps: steps.slice(1) })
    expect(without.rows.map(({ key, after }) => [key, after])).toEqual([['order', undefined]])
    const inner = change(base, { ...base, steps: steps.map((step) => (step['stepId'] === 'reserve' ? { ...step, steps: [{ ...(step['steps'] as Json[])[0], when: { field: '$item.qty', gt: 3 } }] } : step)) })
    expect(inner.rows.map(({ key }) => key)).toEqual(['hold'])
    const turned = change(base, { ...base, steps: [steps[1], steps[0], ...steps.slice(2)] })
    expect(turned.rows).toEqual([])
    expect(turned.rest.map(({ what }) => what)).toEqual(['order'])
    const added = change(base, { ...base, steps: [...steps.slice(0, 2), { stepId: 'late', delay: '1h' }, ...steps.slice(2)] })
    expect(added.rows.map(({ key, place }) => [key, place])).toEqual([['late', 'It stands after “Hold” and before “Short”.']])
    expect(change(undefined, base).rows).toHaveLength(flat(stepsOf(base)).length + 1)
  })

  it('has a change that hides behind another one in the exact list, which stands open', () => {
    // two operations of one name: the one is changed for the other, and the amount too, which a person sees
    const alike: FlowTerms = { ...TERMS, operationOf: (id) => (id === 'approve_quotes' ? operationOf('approve_quote') : operationOf(id)) }
    const one = (operationId: string, pct: number) => ({ steps: [{ stepId: 'a', operationId, parameters: { id: 'x' }, requestBody: { discount_pct: pct } }] })
    const both = changeOfFlow(one('approve_quote', 1), one('approve_quotes', 2), alike)
    expect(placesOf(both)).toEqual([['operationId', 'approve_quote', 'approve_quotes'], ['requestBody.discount_pct', 1, 2]])
    expect(pairsOf(both).map(isVague)).toEqual([true])
  })

  const step = { stepId: 'a', operationId: 'create_mail', requestBody: { to: '$input.id' } }
  it.each([
    ['a reference and the same text', { requestBody: { to: { literal: '$input.id' } } }, [['requestBody.to', '$input.id', { literal: '$input.id' }]]],
    ['a number and its text', { requestBody: { to: '$input.id', n: '1' } }, [['requestBody.n', 1, '1']]],
    ['nothing and a member that is empty', { when: null }, [['when', undefined, null]]],
    ['a time that is none, and none', { timeout: '0s' }, [['timeout', undefined, '0s']]],
    ['a deadline for a timeout', { wait: { deadline: '1h' } }, [['wait.timeout', '1h', undefined], ['wait.deadline', undefined, '1h']]],
    ['the body of an undo', { compensate: { operationId: 'delete_mail', requestBody: { a: 1 } } }, [['compensate.requestBody', undefined, { a: 1 }]]],
    ['steps on a step that has no list', { steps: [{ stepId: 'b', operationId: 'x' }] }, [['steps.a.steps.b', undefined, { stepId: 'b', operationId: 'x' }]]],
    ['a list that is none', { each: 'all' }, [['each', undefined, 'all']]],
    ['the table that is looked up', { parameters: { id: 'b' } }, [['parameters.id', 'a', 'b']]],
  ])('tells apart, as they are written: %s', (_, more, places) => {
    const [name = ''] = Object.keys(more)
    const base_: Json = { ...step, ...(name === 'requestBody' && 'n' in (more as { requestBody: object }).requestBody ? { requestBody: { to: '$input.id', n: 1 } } : name === 'wait' ? { wait: { timeout: '1h' } } : name === 'compensate' ? { compensate: { operationId: 'delete_mail' } } : name === 'parameters' ? { parameters: { id: 'a' } } : {}) }
    expect(placesOf(change({ steps: [base_] }, { steps: [{ ...base_, ...more }] }))).toEqual(places)
  })

  it('has a step that goes into a list or out of one as a change by itself, with its two places', () => {
    const [mail, each] = [{ stepId: 'mail', operationId: 'create_mail' }, { stepId: 'r', each: { operationId: 'list_reps' } }]
    const stays = { stepId: 'x', operationId: 'create_mail' }
    const into = change({ steps: [mail, { ...each, steps: [stays] }] }, { steps: [{ ...each, steps: [stays, mail] }] })
    expect(into.rows.map(({ key, before, after }) => [key, before === undefined, after === undefined])).toEqual([['mail', false, false]])
    expect(placesOf(into)).toEqual([['steps.mail', mail, undefined], ['steps.r.steps.mail', undefined, mail]])
    expect(pairsOf(into)[0]?.after?.text).toContain('For each rep')
  })

  it('has the order of the steps, and of those inside a list, exactly', () => {
    const each = (...ids: string[]) => ({ steps: [{ stepId: 'r', each: { operationId: 'list_reps' }, steps: ids.map((stepId) => ({ stepId, operationId: 'create_mail' })) }] })
    const turned = change(each('a', 'b'), each('b', 'a'))
    expect(turned.rows).toEqual([])
    expect(turned.rest).toMatchObject([{ what: 'order', leaves: [{ at: ['steps', 'r', 'steps'], before: ['a', 'b'], after: ['b', 'a'], order: true }] }])
  })

  it('has a new step with steps of its own as one line for each of them', () => {
    const each = { stepId: 'r', each: { operationId: 'list_reps' }, steps: [{ stepId: 'mail', operationId: 'create_mail' }] }
    const { steps: inner, ...own } = each
    expect(placesOf(change({ steps: [] }, { steps: [each] }))).toEqual([['', undefined, own], ['', undefined, inner[0]]])
    expect(change({ steps: [] }, { steps: [each] }).rows.map(({ key }) => key)).toEqual(['r', 'mail'])
  })

  it('goes by place where a step has no id, or two have the same', () => {
    const [a, b] = [{ operationId: 'create_mail' }, { operationId: 'create_payout' }]
    for (const id of [{}, { stepId: 'a' }]) {
      const found = change({ steps: [{ ...a, ...id }, { ...a, ...id }] }, { steps: [{ ...a, ...id }, { ...b, ...id }] })
      expect(found).toMatchObject({ rows: [], same: 0, rest: [{ what: 'other' }] })
      expect(placesOf(found)).toEqual([['steps[1].operationId', 'create_mail', 'create_payout']])
    }
  })

  it('says once, where it starts, that the steps speak of another record from then on', () => {
    const on = (type: string, to: string) => ({ trigger: { type }, steps: [{ ...step, requestBody: { to } }] })
    expect(change(on('quote.submit', '$input.id'), on('order.submit', '$input.id'))).toMatchObject({ rows: [{ key: '', place: 'The steps speak of the record that starts the flow. From then on that is another one, in the steps that stay as they are too.' }], same: 1 })
    expect(change(on('quote.submit', '$input.id'), on('quote.approve', '$input.id')).rows[0]?.place).toBeUndefined()
    expect(change(on('quote.submit', 'x'), on('order.submit', 'x')).rows[0]?.place).toBeUndefined()
  })

  it('leaves out nothing that it has no words for', () => {
    expect(placesOf(change(base, { ...base, colour: 'red' }))).toEqual([['colour', undefined, 'red']])
    expect(placesOf(change(base, { ...base, steps: [{ ...steps[0], sing: true }, ...steps.slice(1)] }))).toEqual([['sing', undefined, true]])
    expect(placesOf(change(base, 'nothing'))).toEqual([['', base, 'nothing']])
  })
})
