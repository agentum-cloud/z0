// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Each value of a sentence knows its place in the table, whatever the shape of the condition; and one that is changed there leaves every other byte as it was.
import { describe, expect, it } from 'vitest'
import { INPUTS, type Json, generator } from '../__fixtures__/grammar'
import { documents } from '../__fixtures__/shipped'
import { canonicalJson, parseJson } from '../sdk'
import { numberText, spaced, words } from './fields'
import { BLANK, UNSAID, addCondition, addLine, changedLines, copyCondition, copyLine, foundIn, groupIn, heldOf, insertAt, isTooDeep, isUnsaid, linesAt, literalAt, mayNest, partsOfLine, piecesIn, putAt, regroupAt, sameTable, saysWho, settled, spotsIn, spotsOf, stillSaid, takeAt, taken, unfinishedIn, withActions, withEffect, withFields, withInput, withoutBlanks, wrapAt } from './rule-edit'
import { type Phrase, type Spot, type Terms, placesOf, seconds, duration, tableWords } from './words'

const FIELDS = [{ name: 'status', type: 'string', options: ['draft', 'approved'] }, { name: 'amount', type: 'decimal' }, { name: 'customer_id', type: 'ref', options: { href: '/customers', value: 'id' } }, { name: 'due_at', type: 'time' }, { name: 'day', type: 'date' }, { name: 'text', type: 'string' }, { name: 'open', type: 'bool' }]
const terms: Terms = { one: 'invoice', oneOf: spaced, fieldsOf: (name) => (name === 'invoice' ? FIELDS : []), many: (name) => `${spaced(name)}s`, listOf: (name) => `/${name}s`, at: (path) => path.slice(1, -1), acts: (name) => name === 'user' }
const row = (key: string, when: unknown, effect = 'allow') => ({ key, when, then: { effect } })
/** (read from a text, as the page has it: no object is in two places) */
const table = (rows: readonly object[], inputs: readonly object[] = []): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', inputs, outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows }))
const VALUES = '' // (a table that rules no resource)
const said = (of: unknown, resource = 'invoice') => tableWords(of, resource === VALUES ? undefined : resource, terms, placesOf(of))

/** The pieces of these sentences that can be changed, each with what it says. */
const pieces = (phrases: readonly Phrase[]) => phrases.flat().flatMap((part) => (typeof part === 'string' || part.kind === 'input' || part.spot === undefined ? [] : [{ text: part.text, spot: part.spot }]))
const phrasesOf = (of: unknown, resource?: string) => {
  const { rows, otherwise = [] } = said(of, resource)
  return [...rows.flatMap((one) => [one.words, ...one.notes.map((note) => note.words)]), otherwise]
}

/** Whether a piece shows the literal that is at its place. */
function shows(of: unknown, { text, spot: { at, is } }: { readonly text: string; readonly spot: Spot }): boolean {
  const literal = literalAt(of, at)
  switch (is) {
    case 'number':
      return [JSON.stringify(literal), numberText(JSON.stringify(literal))].includes(text)
    case 'who':
    case 'record':
      return text === literal
    case 'yes':
      return text === (literal === true ? 'yes' : 'no')
    case 'seconds':
      return text === seconds(JSON.stringify(literal))
    case 'span':
      return text === duration(String(literal))
    case 'choice':
      return [words(String(literal)), `“${String(literal)}”`].includes(text)
    case 'text':
      return text === `“${String(literal)}”`
    default:
      return typeof literal === 'string' && text !== '' && !Number.isNaN(Date.parse(literal))
  }
}

/** The numbers and the texts of a condition that a person reads as values, those of a formula too. */
function plainOnes(value: unknown): string[] {
  if (Array.isArray(value)) return value.flatMap(plainOnes)
  if (typeof value === 'object' && value !== null) return Object.entries(value).flatMap(([name, one]) => (['field', 'ref', 'now'].includes(name) ? [] : plainOnes(one)))
  return typeof value === 'string' || typeof value === 'number' ? [String(value)] : []
}

const ID = '1a2b3c4d-0000-4000-8000-000000000000'
const ofLines = { field: 'invoice_id', eq: { ref: '$record.id' } }

describe('the place of a value', () => {
  it('holds the literal that is shown there, in every shape of the grammar, and each value that is written out has one', () => {
    for (let seed = 1; seed <= 400; seed++) {
      const when = generator(seed).condition(3)
      for (const of of [table([row('a', when)], INPUTS), ...['approval', 'staff_member'].map((resource) => table([row('a', { field: '$input.kept', gte: 1 })], [...INPUTS, { name: 'kept', value: { count: { resource, where: when } } }]))]) {
        const found = pieces(phrasesOf(of))
        for (const one of found) expect(shows(of, one), `${JSON.stringify(one)} in ${JSON.stringify(when)}`).toBe(true)
        const shown = new Set(found.map(({ spot }) => String(literalAt(of, spot.at))))
        // (somebody who is no UUID is known by no list)
        const byName = JSON.stringify(when).includes('$actor.') || JSON.stringify(when).includes('created_') || JSON.stringify(when).includes('$request.writers') || JSON.stringify(when).includes('"id"')
        if (!byName) for (const literal of plainOnes(when)) expect(shown.has(literal), `${literal} of ${JSON.stringify(when)}`).toBe(true)
      }
    }
  })

  it('is right in every rule that this repository ships', () => {
    const tablesIn = (value: unknown): Json[] => (Array.isArray(value) ? value.flatMap(tablesIn) : typeof value === 'object' && value !== null ? ('rows' in value && 'outputs' in value ? [value] : Object.values(value).flatMap(tablesIn)) : [])
    const all = documents.flatMap(({ value }) => tablesIn(value))
    expect(all.length).toBeGreaterThan(50)
    for (const shipped of all) {
      const of = parseJson(JSON.stringify(shipped))
      for (const one of pieces(phrasesOf(of, JSON.stringify(shipped['outputs']).includes('"effect"') ? 'invoice' : VALUES))) expect(shows(of, one), JSON.stringify(one)).toBe(true)
    }
  })

  it('tells two equal numbers of one sentence apart, and one that a not is over', () => {
    const of = table([row('a', { all: [{ field: 'amount', gte: 100 }, { not: { field: '$old.amount', gt: 100 } }] })])
    const [first, second] = pieces(phrasesOf(of))
    expect([first?.spot.at, second?.spot.at]).toEqual(['/rows/0/when/all/0/gte', '/rows/0/when/all/1/not/gt'])
    const next = putAt(of, second?.spot.at ?? '', 200)
    expect(canonicalJson(next)).toBe(canonicalJson(of).replace('"gt":100', '"gt":200'))
  })

  it('says of what kind a value is, and of what', () => {
    const of = table([row('a', { all: [{ field: 'status', in: ['draft', 'approved'] }, { field: 'customer_id', eq: ID }, { field: 'created_by', ne: ID }, { field: 'due_at', lt: { now: '-72h' } }, { field: 'due_at', gt: '2026-12-25T07:00:00Z' }, { field: 'day', eq: '2026-12-25' }, { field: '$request.auth_age', lte: 300 }, { field: '$request.scopes', has: 'invoices:read' }, { field: '$request.amr', intersects: { set: ['otp', 'pwd'] } }] })])
    expect(pieces(phrasesOf(of)).map(({ spot: { is, at, of: what = '' } }) => [is, at.replace('/rows/0/when/all/', ''), what]).toSorted()).toEqual([
      ['choice', '0/in/0', 'status'],
      ['choice', '0/in/1', 'status'],
      ['date', '5/eq', 'day'],
      ['record', '1/eq', 'customer'],
      ['seconds', '6/lte', ''],
      ['span', '3/lt/now', 'due at'],
      ['text', '7/has', ''],
      ['text', '8/intersects/set/0', ''],
      ['text', '8/intersects/set/1', ''],
      ['time', '4/gt', 'due at'],
      ['who', '2/ne', ''],
    ].toSorted())
  })

  it('is none of a word that stands for no value, of a text of a formula, of an id that no list has, and of a text of two lines', () => {
    const inputs = [{ name: 'staff', value: { count: { resource: 'staff_member', where: { field: 'user_id', eq: { ref: '$actor.id' } } } } }]
    for (const when of [{ field: '$actor.owner', eq: true }, { field: '$input.staff', gte: 1 }, { field: 'open', eq: true }, { field: '$request.kind', eq: 'person' }, { field: '$request.action', in: ['approve'] }, { field: 'text', eq: { concat: [{ ref: '$old.text' }, 'x'] } }, { field: '$actor.via', has: 'my-assistant' }, { field: 'text', eq: 'a\nb' }, { field: 'text', sounds_like: 'x' }])
      expect(pieces(phrasesOf(table([row('a', when)], inputs))), JSON.stringify(when)).toEqual([])
    expect(spotsIn(tableWords(table([row('a', { field: 'amount', gt: 1 })]), 'invoice', terms).rows.map((one) => one.words))).toEqual([]) // (a page that changes nothing asks for no places)
  })

  it('is told of an input under the line that names it, and it counts in every line that reads it', () => {
    const inputs = [{ name: 'limit', value: 100 }, { name: 'twice', value: { '*': [{ ref: '$input.limit' }, 2] } }, { name: 'lines', value: { count: { resource: 'invoice_line', where: { all: [ofLines, { field: 'qty', gt: 100 }] } } } }]
    const over = (key: string, field: string, input: string) => row(key, { field, gt: { ref: `$input.${input}` } })
    const of = table([over('a', 'amount', 'limit'), over('b', '$old.amount', 'twice'), row('c', { all: [{ field: 'amount', lt: { ref: '$input.limit' } }, { field: '$input.lines', gt: 3 }] }), row('d', { field: 'amount', gt: 100 })], inputs)
    const rows = said(of).rows.map((one) => spotsOf(one).map(({ at }) => at))
    expect(rows).toEqual([['/inputs/0/value'], ['/inputs/1/value/*/1', '/inputs/0/value'], ['/rows/2/when/all/1/gt', '/inputs/2/value/count/where/all/1/gt', '/inputs/0/value'], ['/rows/3/when/gt']])
    expect(linesAt(of, '/inputs/0/value')).toEqual(['a', 'b', 'c'])
    expect(linesAt(of, '/inputs/2/value/count/where/all/1/gt')).toEqual(['c'])
    expect(linesAt(of, '/rows/3/when/gt')).toEqual(['d'])
    expect([...changedLines(of, putAt(of, '/inputs/0/value', 200))]).toEqual(['a', 'b', 'c'])
  })

  it('is told of a table of values: a text, a number, one of a closed list, a yes, and what there is when no line fits', () => {
    const values = parseJson(JSON.stringify({ hit: 'FIRST', inputs: [{ name: 'n', type: 'int' }], outputs: [{ name: 'risk', values: ['high', 'low'] }, { name: 'fee', type: 'decimal' }, { name: 'note', type: 'string' }, { name: 'ask', type: 'bool' }], default: { risk: 'low', fee: 1, note: 'x', ask: false }, rows: [{ key: 'a', when: { field: '$input.n', gte: 10 }, then: { risk: 'high', fee: { '*': [{ ref: '$input.n' }, 2] }, note: 'y', ask: true } }] }))
    expect(pieces(phrasesOf(values, VALUES)).map(({ spot: { at, is, among } }) => [at, is, among])).toEqual([
      ['/rows/0/then/risk', 'choice', ['high', 'low']],
      ['/rows/0/then/fee/*/1', 'number', undefined], // (a number of a formula)
      ['/rows/0/then/note', 'text', undefined],
      ['/rows/0/then/ask', 'yes', undefined],
      ['/rows/0/when/gte', 'number', undefined],
      ['/default/risk', 'choice', ['high', 'low']],
      ['/default/fee', 'number', undefined],
      ['/default/note', 'text', undefined],
      ['/default/ask', 'yes', undefined],
    ])
  })
})

describe('a value that is changed', () => {
  const EXACT = '{"default":{"effect":"deny"},"hit":"PRIORITY","inputs":[{"name":"big","value":123456789012345678901234567890}],"outputs":[],"rows":[{"key":"a","then":{"effect":"allow"},"when":{"all":[{"any":[{"field":"amount","lte":100},{"field":"amount","gt":{"ref":"$input.big"}}]},{"field":"text","sounds_like":100}],"~a/b":{"":[1]}}}],"unheard_of":{"100":100}}'
  it('leaves the rest of the table byte for byte: a member nobody knows, a group in a group and a number of 30 digits', () => {
    const of = parseJson(EXACT)
    expect(canonicalJson(of)).toBe(EXACT)
    expect(canonicalJson(putAt(of, '/rows/0/when/all/0/any/0/lte', parseJson('200')))).toBe(EXACT.replace('"lte":100', '"lte":200'))
    expect(canonicalJson(putAt(of, '/inputs/0/value', parseJson('123456789012345678901234567891')))).toBe(EXACT.replace('567890}', '567891}'))
    expect(canonicalJson(putAt(of, '/rows/0/when/~0a~1b/', 'x'))).toBe(EXACT.replace('{"":[1]}', '{"":"x"}'))
    expect(canonicalJson(of)).toBe(EXACT)
  })

  it('changes nothing at a place that is not there, and takes a member away', () => {
    const of = parseJson(EXACT)
    for (const at of ['/rows/7/when', '/rows/x', '/nowhere/at/all', '/hit/0']) expect(canonicalJson(putAt(of, at, 1)), at).toBe(EXACT)
    const titled = putAt(of, '/rows/0/title', 'Đến 100')
    expect(literalAt(titled, '/rows/0/title')).toBe('Đến 100')
    expect(canonicalJson(putAt(titled, '/rows/0/title', undefined))).toBe(EXACT)
  })

  const got = (spot: Omit<Spot, 'at'>, held: string, literal: unknown) => {
    const one = taken({ at: '', ...spot }, held, literal)
    return 'fault' in one ? one.fault : JSON.stringify(one.value)
  }
  it('is read as its kind, and stays of it', () => {
    expect(got({ is: 'number' }, '200', 100)).toBe('200')
    expect(got({ is: 'number' }, '1,250.50', 100)).toBe('1250.5')
    expect(got({ is: 'number', type: 'int' }, '9223372036854775807', 100)).toBe('9223372036854775807')
    for (const wide of ['9223372036854775808', '-9223372036854775809']) expect(got({ is: 'number', type: 'int' }, wide, 100), wide).toMatch(/^Not (more|less) than/) // (no field holds it)
    expect(got({ is: 'time' }, '0000-12-31T23:59', '2026-12-25T07:00:00Z')).toMatch(/whole day/)
    expect(got({ is: 'number', type: 'int' }, '1.5', 100)).toMatch(/whole/)
    expect(got({ is: 'number' }, '1.234', 100)).toBe('1.234')
    for (const wrong of ['', 'ten', '1e3']) expect(got({ is: 'number' }, wrong, 100), wrong).toMatch(/\D\s/)
    expect(got({ is: 'text' }, '200', '100')).toBe('"200"')
    expect(got({ is: 'choice', among: ['a', 'b'] }, 'b', 'a')).toBe('"b"')
    expect(got({ is: 'yes' }, 'false', true)).toBe('false')
    expect(got({ is: 'date' }, '2026-12-31', '2026-12-25')).toBe('"2026-12-31"')
    expect(got({ is: 'span' }, String(5 * 86_400_000), '-72h')).toBe('"-120h"')
    expect(got({ is: 'span' }, String(90_000), '1h')).toBe('"1m30s"')
    for (const wrong of ['', '0', 'x']) expect(got({ is: 'span' }, wrong, '-72h'), wrong).toMatch(/whole/)
    expect(got({ is: 'seconds' }, '600000', 300)).toBe('600')
  })
  it('is the literal that was there when nothing was typed, to its last digit', () => {
    const exact = parseJson('12345678901234567890.123')
    expect(heldOf({ at: '', is: 'number' }, exact)).toBe('12345678901234567890.123')
    const same: readonly (readonly [Omit<Spot, 'at'>, unknown])[] = [[{ is: 'number' }, exact], [{ is: 'time' }, '2026-12-25T07:00:59.5Z'], [{ is: 'span' }, '-72h'], [{ is: 'text' }, ' a ']]
    for (const [spot, literal] of same) {
      expect(taken({ at: '', ...spot }, heldOf({ at: '', ...spot }, literal), literal)).toEqual({ value: literal })
    }
    expect(heldOf({ at: '', is: 'span' }, '-72h')).toBe(String(3 * 86_400_000))
  })
})

describe('the conditions of a line', () => {
  const act = (...names: string[]) => ({ field: '$request.action', in: names })
  const [small, mine, open] = [{ field: 'amount', lte: 100 }, { field: 'created_by', eq: { ref: '$actor.id' } }, { field: 'open', eq: true }]
  const whenOf = (of: unknown, i = 0) => literalAt(of, `/rows/${String(i)}/when`)
  const WHEN = '/rows/0/when'

  it('are added, taken away, copied and put together, and whatever stands beside them is as it was', () => {
    const of = table([row('a', { all: [act('get'), small] }), row('b', open)])
    expect(whenOf(addCondition(of, 0, mine))).toEqual({ all: [act('get'), small, mine] })
    expect(whenOf(addCondition(of, 1, mine), 1)).toEqual({ all: [open, mine] })
    expect(whenOf(addCondition(table([{ key: 'a', then: {} }]), 0, mine))).toEqual(mine)
    expect(whenOf(copyCondition(of, 0, `${WHEN}/all/1`))).toEqual({ all: [act('get'), small, small] })
    expect(whenOf(copyCondition(of, 1, '/rows/1/when'), 1)).toEqual({ all: [open, open] })
    expect(whenOf(wrapAt(of, `${WHEN}/all/1`))).toEqual({ all: [act('get'), { any: [small, BLANK] }] })
    expect(whenOf(insertAt(of, `${WHEN}/all`, 1, mine))).toEqual({ all: [act('get'), mine, small] })
    const any = table([row('a', { all: [act('get'), { any: [small, mine] }] })])
    expect(whenOf(regroupAt(any, `${WHEN}/all/1`, 'none'))).toEqual({ all: [act('get'), { not: { any: [small, mine] } }] })
    expect(sameTable(regroupAt(regroupAt(any, `${WHEN}/all/1`, 'none'), `${WHEN}/all/1`, 'any'), any)).toBe(true)
    expect(whenOf(regroupAt(any, `${WHEN}/all/1`, 'all'))).toEqual({ all: [act('get'), { all: [small, mine] }] })
    // (no object is in two places, or the words would not know which of them is pressed)
    const twice = copyCondition(of, 0, `${WHEN}/all/1`)
    expect(literalAt(twice, `${WHEN}/all/1`)).not.toBe(literalAt(twice, `${WHEN}/all/2`))
  })

  it('leave a group with one member as it is, and take one that is left empty with them', () => {
    const of = table([row('a', { all: [act('get'), { not: { any: [small, mine] } }] })])
    const one = takeAt(of, `${WHEN}/all/1/not/any/0`)
    expect(whenOf(one)).toEqual({ all: [act('get'), { not: { any: [mine] } }] })
    expect(whenOf(takeAt(one, `${WHEN}/all/1/not/any/0`))).toEqual({ all: [act('get')] })
    expect(whenOf(takeAt(takeAt(one, `${WHEN}/all/1/not/any/0`), `${WHEN}/all/0`))).toBeUndefined()
    expect(canonicalJson(takeAt(table([row('a', small), row('b', open)]), '/rows/0'))).toBe(canonicalJson(table([row('b', open)])))
    expect(literalAt(takeAt(table([row('a', small)]), '/rows/0'), '/rows')).toEqual([])
  })

  it('are what they were where only something that nobody has written came and went, and alone with no group around them', () => {
    for (const when of [undefined, small, { any: [small, mine] }, { all: [act('get'), small] }, { all: [small] }]) {
      const of = table([{ key: 'a', ...(when === undefined ? {} : { when }), then: {} }])
      const more = addCondition(of, 0)
      const at = partsOfLine(more, 0).conditions.at(-1) ?? ''
      for (const left of [more, takeAt(more, at), of, ...partsOfLine(of, 0).conditions.slice(0, 1).map((one) => wrapAt(of, one))]) expect(canonicalJson(settled(left, of, 0)), JSON.stringify(when)).toBe(canonicalJson(of))
    }
    const alone = table([row('a', small)])
    expect(whenOf(settled(putAt(takeAt(addCondition(alone, 0), `${WHEN}/all/1`), `${WHEN}/all/0`, mine), alone, 0))).toEqual(mine)
    expect(whenOf(settled(addCondition(alone, 0, mine), alone, 0))).toEqual({ all: [small, mine] })
  })

  it('that nobody has written yet are told, and go when nothing was written', () => {
    const of = table([row('a', { all: [act('get'), { any: [small, BLANK] }, BLANK] })])
    expect(isUnsaid(whenOf(of))).toBe(true)
    expect(whenOf(withoutBlanks(of, 0))).toEqual({ all: [act('get'), { any: [small] }] })
    for (const node of [{ field: 'amount', lte: {} }, { field: 'status', in: [] }, { not: { field: 'text', eq: {} } }, { field: 'due_at', lt: { now: '-' } }]) expect(isUnsaid(node), JSON.stringify(node)).toBe(true)
    for (const node of [small, { field: '$request.writers', eq: { set: [] } }, { field: 'text', eq: '' }, { field: 'text', eq: null }, { field: 'due_at', lt: { now: '-1h' } }]) expect(isUnsaid(node), JSON.stringify(node)).toBe(false)
  })

  it('lose nothing and gain nothing, whatever is done beside them: a member nobody knows, a group in a group, a number of 30 digits', () => {
    const digits = parseJson('123456789012345678901234567890')
    for (let seed = 1; seed <= 300; seed++) {
      const { condition, next } = generator(seed)
      const strange = { field: 'amount', sounds_like: digits, '~a/b': { '': [1] } }
      const of = parseJson(JSON.stringify({ hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], rows: [row('a', { all: [act('get', 'approve'), { not: { all: [{ any: [strange, condition(1)] }] } }, condition(2)] }), row('b', condition(2))], unheard_of: 1 }))
      const texts = (value: unknown) => piecesIn(literalAt(value, WHEN), WHEN).filter(({ node }) => groupIn(node) === undefined).map(({ node }) => canonicalJson(node))
      const before = texts(of)
      const places = partsOfLine(of, 0).conditions.flatMap((at) => piecesIn(literalAt(of, at), at))
      const { at, node } = places[next(places.length)] ?? expect.fail('no condition')
      const gone = piecesIn(node, at).filter((one) => groupIn(one.node) === undefined).map((one) => canonicalJson(one.node))
      const kept = [...before]
      for (const one of gone) kept.splice(kept.indexOf(one), 1)
      expect(texts(takeAt(of, at)).toSorted()).toEqual(kept.toSorted())
      expect(texts(copyCondition(of, 0, at)).toSorted()).toEqual([...before, ...gone].toSorted())
      expect(texts(wrapAt(of, at)).toSorted()).toEqual([...before, '{}'].toSorted())
      for (const how of ['all', 'any', 'none'] as const) expect(texts(regroupAt(of, at, how))).toEqual(before)
      for (const changed of [takeAt(of, at), copyCondition(of, 0, at), wrapAt(of, at), regroupAt(of, at, 'none')]) expect(partsOfLine(changed, 0).acts?.names).toEqual(['get', 'approve'])
      const fewer = withActions(of, 0, ['get'])
      expect(texts(fewer).slice(1)).toEqual(before.slice(1))
      for (const changed of [takeAt(of, at), copyCondition(of, 0, at), wrapAt(of, at), regroupAt(of, at, 'none'), fewer]) expect(canonicalJson(putAt(changed, WHEN, 0))).toBe(canonicalJson(putAt(of, WHEN, 0)))
    }
  })
})

describe('what a line is about', () => {
  const actions = (when: unknown) => partsOfLine(table([row('a', when)]), 0)
  const small = { field: 'amount', lte: 100 }
  it('is the one place that names its actions, and any other way to name them is a condition', () => {
    expect(actions({ all: [small, { field: '$request.action', eq: 'get' }] })).toEqual({ acts: { at: '/rows/0/when/all/1', names: ['get'] }, elsewhere: false, conditions: ['/rows/0/when/all/0'] })
    expect(actions({ field: '$request.action', in: ['get', 'list'] })).toEqual({ acts: { at: '/rows/0/when', names: ['get', 'list'] }, elsewhere: false, conditions: [] })
    expect(actions(undefined)).toEqual({ elsewhere: false, conditions: [] })
    for (const when of [{ not: { field: '$request.action', eq: 'delete' } }, { field: '$request.action', ne: 'delete' }, { any: [{ field: '$request.action', eq: 'get' }, small] }, { all: [{ field: '$request.action', eq: 'get' }, { field: '$request.action', in: ['get', 'list'] }] }])
      expect([actions(when).acts, actions(when).elsewhere, actions(when).conditions.length > 0], JSON.stringify(when)).toEqual([undefined, true, true])
    expect(actions({ all: [{ field: '$request.action', in: ['get'] }, { not: { field: '$request.action', eq: 'list' } }] })).toMatchObject({ acts: { names: ['get'] }, elsewhere: true })
  })

  it('is changed there, and the others of it stay; anything is no list of them', () => {
    const of = table([row('a', { all: [{ field: '$request.action', in: ['get', 'list', 'approve'] }, small] })])
    const when = (value: unknown) => literalAt(value, '/rows/0/when')
    expect(when(withActions(of, 0, ['get', 'list']))).toEqual({ all: [{ field: '$request.action', in: ['get', 'list'] }, small] })
    const any = withActions(of, 0, undefined)
    expect(when(any)).toEqual({ all: [small] })
    expect(when(withActions(any, 0, ['approve']))).toEqual({ all: [{ field: '$request.action', eq: 'approve' }, small] })
    expect(when(withActions(table([row('a', small)]), 0, ['get', 'list']))).toEqual({ all: [{ field: '$request.action', in: ['get', 'list'] }, small] })
    expect(when(withActions(table([row('a', { field: '$request.action', eq: 'get' })]), 0, undefined))).toBeUndefined()
    expect(when(withActions(table([row('a', { field: '$request.action', eq: 'get' })]), 0, ['get', 'list']))).toEqual({ field: '$request.action', in: ['get', 'list'] })
  })
})

describe('a line', () => {
  const of = table([{ ...row('a', { field: 'amount', lte: 100 }), anonymous: true, title: 'A' }, row('b', { field: 'open', eq: true })])
  it('that turns to a refusal has no list of fields and no visitor, and the first list of a table says that there may be one', () => {
    const some = withFields(of, 0, ['amount'])
    expect(literalAt(some, '/outputs')).toEqual([{ name: 'effect', values: ['deny', 'allow'] }, { name: 'fields', type: 'list' }])
    expect(literalAt(withFields(some, 1, ['text']), '/outputs')).toEqual(literalAt(some, '/outputs'))
    expect(literalAt(some, '/rows/0/then')).toEqual({ effect: 'allow', fields: ['amount'] })
    expect(literalAt(withFields(some, 0, undefined), '/rows/0/then')).toEqual({ effect: 'allow' })
    const denies = withEffect(some, 0, 'deny')
    expect(literalAt(denies, '/rows/0')).toEqual({ key: 'a', title: 'A', when: { field: 'amount', lte: 100 }, then: { effect: 'deny' } })
    expect(literalAt(withEffect(denies, 0, 'allow'), '/rows/0/then')).toEqual({ effect: 'allow' })
  })

  it('allows again just what it allowed before it refused, and never a field more', () => {
    const [first, some] = [of, withFields(of, 0, ['amount'])]
    const denies = withEffect(some, 0, 'deny')
    expect(literalAt(withEffect(denies, 0, 'allow', [some, first]), '/rows/0')).toEqual(literalAt(some, '/rows/0'))
    expect(literalAt(withEffect(withEffect(first, 0, 'deny'), 0, 'allow', [first, some]), '/rows/0')).toEqual(literalAt(first, '/rows/0')) // (the last there was)
    const other = putAt(denies, '/rows/0/title', 'B')
    expect(literalAt(withEffect(other, 0, 'allow', [some, first]), '/rows/0')).toEqual({ ...(literalAt(some, '/rows/0') as Json), title: 'B' }) // (its name follows what it says)
    // one that says another thing by now gives no field more than it did
    expect(literalAt(withEffect(putAt(denies, '/rows/0/when', { field: 'amount', gt: 7 }), 0, 'allow', [some, first]), '/rows/0/then')).toEqual({ effect: 'allow', fields: ['amount'] })
    expect(literalAt(withEffect(takeAt(denies, '/rows/1'), 0, 'allow', [putAt(some, '/rows/0/key', 'z')]), '/rows/0/then')).toEqual({ effect: 'allow' })
  })

  it('of which something is open is not finished, and says what: who, what they do, which records, and the rest', () => {
    const line = (...all: readonly unknown[]) => addLine(of, { title: 'New line', when: { all }, then: { effect: 'allow' } })
    const { table: next, key } = line({ field: '$request.action', in: [] }, { field: '$actor.id', eq: UNSAID })
    expect(unfinishedIn(next)).toEqual([{ key, needs: ['who', 'does'] }])
    expect(partsOfLine(next, 2)).toMatchObject({ acts: { names: [] }, conditions: ['/rows/2/when/all/1'] })
    const does = withActions(next, 2, ['get'])
    expect(unfinishedIn(does)).toEqual([{ key, needs: ['who'] }])
    expect(unfinishedIn(putAt(does, '/rows/2/when/all/1/eq', ID))).toEqual([])
    expect(unfinishedIn(line({ field: '$actor.id', eq: ID }, BLANK, { field: 'amount', lte: UNSAID }).table)[0]?.needs).toEqual(['which', 'rest'])
    expect(saysWho(next, 2)).toBe(true)
  })

  it('that waits for the yes of others is for everybody where it names nobody, whoever gives that yes', () => {
    const votes = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { not: { field: 'created_by', intersects: { ref: '$request.writers' } } }] } } } }
    const waits = { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }
    const says = (...all: readonly unknown[]) => saysWho(table([{ key: 'a', when: { all: [...all, waits] }, then: { effect: 'deny' } }], [votes]), 0)
    expect([says({ field: 'amount', gt: 5 }), says({ field: '$actor.id', eq: ID })]).toEqual([false, true])
  })

  it('reads an input that is there where it has the same value, and else one more under a name that is free', () => {
    const count = (resource: string) => ({ count: { resource } })
    const [first, name] = withInput(of, count('a'), ['votes', 'other_votes'])
    expect(withInput(first, count('a'), ['votes'])).toEqual([first, name])
    const [second, other] = withInput(first, count('b'), ['votes', 'other_votes'])
    const [third, more] = withInput(second, count('c'), ['votes', 'other_votes'])
    expect([name, other, more, withInput(third, count('d'), ['votes', 'other_votes'])[1]]).toEqual(['votes', 'other_votes', 'votes_2', 'votes_3'])
  })

  it('says who it is for by whoever asks, by who wrote it and by what it counts, and else it is for everybody', () => {
    const mine = { name: 'mine', value: { count: { resource: 'team', where: { field: 'user_id', eq: { ref: '$actor.id' } } } } }
    const says = (when: unknown) => saysWho(table([{ key: 'a', ...(when === undefined ? {} : { when }), then: { effect: 'allow' } }], [mine]), 0)
    for (const when of [{ field: '$actor.id', eq: ID }, { field: 'created_by', eq: { ref: '$actor.id' } }, { any: [{ field: '$actor.owner', eq: true }, { all: [{ field: 'amount', gt: 1 }, { field: '$actor.id', eq: ID }] }] }, { not: { any: [{ field: 'amount', gt: 1 }, { field: '$actor.id', eq: ID }] } }, { field: '$input.mine', gte: 1 }]) expect(says(when), JSON.stringify(when)).toBe(true)
    for (const when of [undefined, { field: '$request.kind', eq: 'person' }, { field: '$actor.present', eq: true }, { any: [{ field: 'amount', eq: 5 }, { field: '$actor.owner', eq: true }] }, { not: { all: [{ field: 'amount', eq: 5 }, { field: '$actor.id', eq: ID }] } }, { field: '$request.action', eq: 'get' }, { field: 'amount', gt: 1 }, { field: '$request.at', gt: { now: '-1h' } }]) expect(says(when), JSON.stringify(when)).toBe(false)
  })

  it('is copied behind itself under a key that says nothing, and the key of the first stays', () => {
    const { table: next, key } = copyLine(of, 0, 'A (copy)')
    expect(key).toMatch(/^line-[bcdfghjkmnpqrstvwxz]{6}$/)
    expect((literalAt(next, '/rows') as Json[]).map((one) => one['key'])).toEqual(['a', key, 'b'])
    expect(literalAt(next, '/rows/1')).toEqual({ ...(literalAt(of, '/rows/0') as Json), key, title: 'A (copy)' })
    expect(literalAt(next, '/rows/1/when')).not.toBe(literalAt(next, '/rows/0/when'))
    expect([...changedLines(of, takeAt(of, '/rows/0'))]).toEqual(['a'])
  })

  it('nests as deep as a save takes it beside other lines, and one level less where it lists fields', () => {
    const deep = table([row('a', { all: [{ any: [{ field: 'amount', lte: 1 }, { field: 'open', eq: true }] }] })])
    expect(isTooDeep(deep, 0)).toBe(false)
    expect(isTooDeep(withFields(deep, 0, ['amount']), 0)).toBe(true)
    expect(mayNest(deep, wrapAt(deep, '/rows/0/when/all/0/any/0'), 0)).toBe(false)
    const deeper = wrapAt(deep, '/rows/0/when/all/0/any/0')
    expect(mayNest(deeper, takeAt(deeper, '/rows/0/when/all/0/any/1'), 0)).toBe(true) // (one that is there already is not made worse)
  })
})

describe('a name that says the old number', () => {
  const was = table([row('up-to-100', { all: [{ field: 'amount', lte: 1000 }, { field: '$old.amount', gt: 5 }] })])
  const now = putAt(was, '/rows/0/when/all/0/lte', 2000)
  const spots = said(now).rows.flatMap(spotsOf)
  it('is found by its digits, with or without the mark of its thousands, and never inside another number', () => {
    for (const name of ['Up to 1000', 'Up to 1,000', 'Đến 1.000 đồng', '1000']) expect(stillSaid(name, spots, was, now), name).toBe('1000')
    for (const name of ['Up to 2000', 'Up to 11000', 'Up to 1000.5', 'Up to 10000', 'Over 5']) expect(stillSaid(name, spots, was, now), name).toBeUndefined()
    expect(stillSaid('Up to 1000', spots, was, was)).toBeUndefined()
  })
})

describe('a fault that the service found', () => {
  const of = table([row('a', { all: [{ field: 'amount', gt: { ref: '$input.limit' } }, { field: 'due_at', lt: { now: '-72h' } }] }), row('b', { field: 'amount', gt: 7 })], [{ name: 'limit', value: 100 }])
  const at = (field: string) => foundIn([{ code: 'x', detail: 'd', field, index: 0 }], of, said(of))
  it('leads to the longest place that is there: the value, the line, or the first line that reads the input', () => {
    expect(at('/table/rows/1/when/gt').found).toEqual([{ detail: 'd', line: 'b', spot: '/rows/1/when/gt' }])
    expect(at('/table/rows/0/when/all/1/lt').found).toEqual([{ detail: 'd', line: 'a', spot: '/rows/0/when/all/1/lt/now' }])
    expect(at('/table/rows/0/when/all/0/gt').found).toEqual([{ detail: 'd', line: 'a', spot: undefined, piece: '/rows/0/when/all/0' }])
    expect(at('/table/rows/0').found).toEqual([{ detail: 'd', line: 'a', spot: undefined }])
    expect(at('/table/inputs/0/value').found).toEqual([{ detail: 'd', line: 'a', spot: '/inputs/0/value' }])
    expect(at('/table/hit').found).toEqual([{ detail: 'd', line: undefined, spot: undefined }])
    expect(at('/reason')).toEqual({ found: [], rest: ['d'] })
  })
})
