// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the box of a condition offers, and what it asks of the service. Whatever condition is opened in it and put back untouched is the same; all that it offers has words;
// and what it says of each condition is what the engine's logic of three values gives. That a save takes all that is offered, and that the engine says the same, is asked of
// a real service by e2e/offered.test.ts.
import { describe, expect, it } from 'vitest'
import { INPUTS, type Json, generator, isObject } from '../__fixtures__/grammar'
import { type PermissionAnswer, canonicalJson, parseJson } from '../sdk'
import type { Readable } from './catalogue'
import { type Name, atomWith, beginWith, calledName, comparedIn, emptiesIn, nameOf, nameTurned, namesIn, neverIn, openedOf, otherNames, othersOf, sectionsOf, valueOf, wayTurned, wayWords, waysOf } from './condition'
import { spaced } from './fields'
import { WHOLE, questionOf, soOf, unseenIn } from './is-it-so'
import { isUnsaid, literalAt, piecesIn } from './rule-edit'
import { type Terms, OPPOSITE, conditionWords, placeIn, plain } from './words'

const ID = '1a2b3c4d-0000-4000-8000-000000000000'
const FIELDS = [{ name: 'verdict', type: 'string', options: ['approve', 'reject'] }, { name: 'discount_pct', type: 'decimal', scale: 2 }, { name: 'text', type: 'string' }, { name: 'customer_id', type: 'ref', options: { href: '/customers', value: 'id' } }, { name: 'due_at', type: 'time' }, { name: 'open', type: 'bool', label: 'Open' }]
const terms: Terms = { one: 'invoice', oneOf: spaced, fieldsOf: (name) => (name === 'invoice' ? FIELDS : []), many: (name) => `${spaced(name)}s`, listOf: (name) => `/${name}s`, at: (path) => path.slice(1, -1), acts: (name) => name === 'user' }
const EQ = ['eq', 'ne', 'in', 'not_in', 'intersects', 'subset', 'superset']
const ORDER = ['eq', 'ne', 'gt', 'gte', 'lt', 'lte']
const field = (name: string, kind: string, cmps: readonly string[], more: Partial<Readable> = {}): Readable => ({ name, kind, places: name.startsWith('$') ? [] : ['bare', 'old', 'new'], empty: false, cmps, also: {}, refused: {}, ...more })
const READABLES: readonly Readable[] = [
  field('id', 'ref', EQ.slice(0, 4)),
  field('created_by', 'string', EQ, { empty: true }),
  field('created_kind', 'string', EQ, { empty: true }),
  field('created_via', 'string', EQ, { empty: true }),
  field('verdict', 'string', EQ, { among: ['approve', 'reject'] }),
  field('discount_pct', 'decimal', ORDER, { empty: true, refused: { bare: ['patch'], new: ['patch'] } }),
  field('text', 'string', EQ),
  field('customer_id', 'ref', EQ.slice(0, 4)),
  field('due_at', 'time', ORDER, { empty: true }),
  field('open', 'bool', EQ.slice(0, 4), { empty: true }),
  field('$actor.id', 'string', EQ, { empty: true }),
  field('$actor.owner', 'bool', EQ.slice(0, 4), { empty: true }),
  field('$actor.via', '[]string', ['eq', 'ne', 'has', 'lacks', 'intersects'], { empty: true }),
  field('$request.action', 'string', EQ, { among: ['get', 'approve'] }),
  field('$request.kind', 'string', EQ, { among: ['person', 'agent', 'service', 'unknown'] }),
  field('$request.token', 'string', EQ, { among: ['session', 'run'], empty: true }),
  field('$request.at', 'time', [...ORDER, 'in']),
  field('$request.scopes', '[]string', ['has', 'lacks'], { among: ['invoices:read'] }),
  field('$request.writers', '[]string', ['has', 'lacks', 'intersects'], { empty: true }),
  field('$request.auth_age', 'int', ORDER, { empty: true }),
  field('$request.approval_request', 'ref', ['eq', 'ne'], { empty: true }),
]
const PEOPLE = { name: 'people', value: { values: { resource: 'member', field: 'created_by' } } }
const table = (when: unknown, more: object = {}): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', inputs: [...INPUTS, PEOPLE], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [{ key: 'a', when, then: { effect: 'allow', ...more } }] }))
const names = namesIn(READABLES, table({ field: 'text', eq: 'x' }), terms)
const place = placeIn(table({ field: 'text', eq: 'x' }), 'invoice', terms)
const said = (node: unknown) => plain(conditionWords(table(node), node, 'invoice', terms))
const name = (of: string): Name => nameOf(names, of) ?? expect.fail(of)

/** More comparisons, which the box has boxes for. */
const MORE = [
  (pick: <T>(from: readonly T[]) => T): Json => ({ field: pick(['', '$old.', '$new.']) + pick(['discount_pct']), [pick(ORDER)]: pick([1, 2.5, 100, null, { ref: '$old.discount_pct' }, { ref: '$input.n' }]) }),
  (pick: <T>(from: readonly T[]) => T): Json => ({ field: 'created_by', [pick(['eq', 'ne'])]: pick([ID, { ref: '$actor.id' }, null]) }),
  (pick: <T>(from: readonly T[]) => T): Json => ({ field: pick(['$actor.owner', 'open']), eq: pick([true, false]) }),
  (pick: <T>(from: readonly T[]) => T): Json => ({ field: '$actor.via', intersects: { ref: pick(['$actor.via']) } }),
  (): Json => ({ field: '$request.kind', in: ['person', 'agent'] }),
  (): Json => ({ field: 'due_at', lt: { now: '-72h' } }),
]

describe('a condition of whatever shape', () => {
  it('that is opened in the box and put back untouched is the same, and one that is not all said there is not opened', () => {
    let opened = 0
    for (let seed = 1; seed <= 600; seed++) {
      const when = parseJson(JSON.stringify(generator(seed, MORE).condition(3)))
      for (const { node } of piecesIn(when, '')) {
        const one = openedOf(node, names, place)
        if (one === undefined) continue
        opened++
        const back = atomWith(one.name.field, one.way.op, one.right)
        // (a `not` over a comparison is opened as its opposite, which is unknown where it is)
        if (!(isObject(node) && 'not' in node)) expect(canonicalJson(back)).toBe(canonicalJson(node))
        expect(said(back), JSON.stringify(node)).toBe(said(node))
        // what the choice of comparisons says is in the sentence of it
        const words = wayWords(place, one.name, one.way).split('…').map((text) => text.trim())
        const isOwn = /created_by|\$actor|\$request|\$input|open/.test(one.name.field) || (Array.isArray(one.right) && one.right.length === 1)
        if (!isOwn) for (const text of words) expect(said(node)).toContain(text)
      }
    }
    expect(opened).toBeGreaterThan(400)
  })

  it('is not opened where the box would leave something of it out', () => {
    for (const node of [
      { field: 'discount_pct', gt: { '+': [1, 2] } },
      { field: 'discount_pct', gt: { ref: '$old.text' } },
      { field: 'text', eq: 'a\nb' },
      { field: 'text', sounds_like: 'x' },
      { field: 'verdict', eq: 'maybe' },
      { field: 'created_by', eq: 'auth0|x' },
      { field: 'created_via', intersects: { set: ['a'] } },
      { field: '$actor.owner', ne: true },
      { field: '$nowhere.at', eq: 1 },
      { field: 'discount_pct', in: { ref: '$input.people' } },
      { field: 'due_at', gt: { now: '0h' } },
      { not: { all: [{ field: 'text', eq: 'a' }] } },
    ])
      expect(openedOf(node, names, place), JSON.stringify(node)).toBeUndefined()
  })
})

describe('what the box offers', () => {
  it('has words for all of it, and never for what an action is, which is chosen on the line', () => {
    const offered = comparedIn(names, place)
    expect(offered.map((one) => one.field)).not.toContain('$request.action')
    for (const one of offered) {
      expect(calledName(place, one), one.field).not.toMatch(/^\$|read\.|_/)
      const node = nameTurned({}, one, names, place)
      expect(openedOf(node, names, place)?.name.field, one.field).toBe(one.field)
      for (const way of waysOf(one, names, place)) {
        expect(wayWords(place, one, way), `${one.field} ${way.op}`).not.toMatch(/words\.|[{}]/)
        const turned = wayTurned({ name: one, way: { op: 'eq' }, right: {} }, way, names, place)
        expect(openedOf(turned, names, place)?.way.op, `${one.field} ${way.op}`).toBe(way.op)
        for (const other of 'whole' in way ? [] : othersOf(one, way.op, names, place)) expect(openedOf(atomWith(one.field, way.op, beginWith(one, way.op, other, names, place)), names, place)?.way.op).toBe(way.op)
      }
    }
  })

  it('keeps how a name is compared and with what where the next one is of its kind, and begins anew where it is not', () => {
    const was = { field: 'discount_pct', lte: 500 }
    expect(nameTurned(was, name('$old.discount_pct'), names, place)).toEqual({ field: '$old.discount_pct', lte: 500 })
    expect(isUnsaid(nameTurned(was, name('text'), names, place))).toBe(true)
    expect(nameTurned(was, name('$actor.owner'), names, place)).toEqual({ field: '$actor.owner', eq: true })
    const opened = openedOf({ field: 'verdict', eq: 'approve' }, names, place) ?? expect.fail('closed')
    expect(wayTurned(opened, { op: 'in' }, names, place)).toEqual({ field: 'verdict', in: ['approve'] })
    expect(wayTurned(opened, { op: 'ne' }, names, place)).toEqual({ field: 'verdict', ne: 'approve' })
  })

  it('finds a name by what it is called and by the grammar, says for which actions it is none, and what may be empty', () => {
    const found = (text: string) => sectionsOf(names, place, text).flatMap((one) => one.names.map((each) => each.field))
    expect(found('owner')).toEqual(['$actor.owner'])
    expect(found('$old.discount')).toEqual(['$old.discount_pct'])
    expect(found('discount pct')).toContain('discount_pct')
    expect(name('discount_pct').refused).toEqual(['patch'])
    expect(name('$old.discount_pct').refused).toEqual([])
    expect(emptiesIn({ field: 'discount_pct', gt: 1 }, names).map((one) => one.field)).toEqual(['discount_pct'])
    expect(emptiesIn({ field: 'discount_pct', eq: null }, names)).toEqual([])
    expect(emptiesIn({ field: 'text', eq: 'x' }, names)).toEqual([])
    expect(valueOf(name('discount_pct'), place)).toEqual({ is: 'number', type: 'decimal', scale: 2 })
  })
})

describe('a comparison that is never so', () => {
  const steps = new Map([['approve', { id: 'a', name: 'approve', resource: 'invoice', path: '/x', fields: [], takes: [], flow: [], sets: 'verdict', to: 'approve' }], ['choose', { id: 'c', name: 'choose', resource: 'invoice', path: '/x', fields: [], takes: [], flow: [], sets: 'verdict' }], ['scan', { id: 's', name: 'scan', resource: 'invoice', path: '/x', fields: [], takes: [], flow: [], op: 'get' }]])
  const never = (node: Json, actions: readonly string[], effect = 'allow') => {
    const of = parseJson(JSON.stringify({ rows: [{ key: 'a', when: { all: [{ field: '$request.action', in: actions }, node] }, then: { effect } }] }))
    return neverIn(literalAt(of, '/rows/0/when/all/1'), of, 0, ['get', 'approve', 'choose'], steps)
  }
  it('is told where a step writes the field that it compares, and only where that is certain', () => {
    const was = { field: 'verdict', eq: 'reject' }
    expect(never(was, ['approve'])).toEqual({ field: 'verdict', steps: [{ name: 'approve', to: 'approve' }], before: { field: '$old.verdict', eq: 'reject' } })
    expect(never(was, ['get', 'approve'])).toEqual({ field: 'verdict', steps: [{ name: 'approve', to: 'approve' }] }) // (a read has no record before)
    for (const node of [{ field: 'verdict', in: ['reject', 'later'] }, { field: 'verdict', ne: 'approve' }, { field: 'verdict', not_in: ['approve', 'x'] }, { not: { field: 'verdict', eq: 'approve' } }, { field: 'verdict', eq: null }]) expect(never(node, ['approve']), JSON.stringify(node)).toBeDefined()
    for (const node of [{ field: 'verdict', eq: 'approve' }, { field: 'verdict', in: ['reject', 'approve'] }, { field: 'verdict', ne: 'reject' }, { field: '$old.verdict', eq: 'reject' }, { field: 'text', eq: 'x' }, { field: 'verdict', eq: { ref: '$old.verdict' } }, { any: [was] }]) expect(never(node, ['approve']), JSON.stringify(node)).toBeUndefined()
    expect(never(was, ['approve', 'scan'])?.before).toBeUndefined() // (nor has a step that only reads)
    expect(never(was, ['choose'])).toBeUndefined() // (nobody knows what it writes)
    expect(never(was, ['get'])).toBeUndefined()
    expect(never(was, ['approve'], 'deny')).toBeUndefined() // (a line that refuses does so where one of the two records fits)
  })
})

describe('what stands beside an id', () => {
  const lists = [{ name: 'texts', value: { values: { resource: 'invoice', field: 'text' } } }, { name: 'ids', value: { values: { resource: 'invoice', field: 'customer_id' } } }, { name: 'own', value: { values: { resource: 'invoice', field: 'id' } } }, { name: 'people', value: { values: { resource: 'invoice', field: 'created_by' } } }]
  const all = namesIn(READABLES, parseJson(JSON.stringify({ inputs: lists, rows: [] })), terms)
  it.each(['id', 'customer_id', 'created_by'])('is a list of ids, or of who wrote records, and no list of texts: %s', (of) => {
    expect(otherNames(nameOf(all, of) ?? expect.fail(of), 'in', all, place).map((one) => one.field)).toEqual(['$input.ids', '$input.own', '$input.people'])
  })
})

type Tri = boolean | undefined
/** A condition in the three values of the engine, each comparison by a draw that its opposite shares. */
function judge(node: unknown, draw: (atom: string) => Tri): Tri {
  if (!isObject(node)) return undefined
  if (Array.isArray(node['all'])) { const all = node['all'].map((one) => judge(one, draw)); return all.includes(false) ? false : all.includes(undefined) ? undefined : true }
  if (Array.isArray(node['any'])) { const any = node['any'].map((one) => judge(one, draw)); return any.includes(true) ? true : any.includes(undefined) ? undefined : false }
  if ('not' in node) { const is = judge(node['not'], draw); return is === undefined ? undefined : !is }
  const { field: of, ...rest } = node
  const [first] = Object.entries(rest)
  const [op, right] = first ?? ['']
  if (of === '$request.at' && canonicalJson(right) === '{"now":"1h"}') return false
  if (of === 'version' && canonicalJson(right) === '{"ref":"$old.version"}') return draw('isBefore')
  if (of === '$request.action') return true
  const turned = ['ne', 'gt', 'gte', 'not_in', 'lacks'].includes(op)
  const is = draw(canonicalJson([of, turned ? OPPOSITE[op] : op, right]))
  return is === undefined || !turned ? is : !is
}

describe('whether each condition is so', () => {
  it('is read from an answer for the record as it is and one for what a change leaves: each by itself, as the engine has it on both', () => {
    let seen = 0
    const kinds = new Set<string>()
    for (let seed = 1; seed <= 400; seed++) {
      const { condition, next } = generator(seed)
      const when = { all: [{ field: '$request.action', in: ['get', 'approve'] }, condition(2), condition(2)] }
      const draws = new Map<string, Tri>()
      // (a bare name is another on each record; `isBefore`: the record that is there has the version that it had)
      const drawOn = (side: 'before' | 'after') => (atom: string): Tri => { const mark = atom.startsWith('["$') ? atom : `${side} ${atom}`; if (atom === 'isBefore') return side === 'before'; if (!draws.has(mark)) draws.set(mark, [true, false, undefined][next(3)]); return draws.get(mark) }
      const of = table(when)
      const action = seed % 2 === 0 ? 'approve' : 'get'
      const question = questionOf(of, 0, action, new Set()) ?? expect.fail('nothing to ask')
      expect(Object.keys(question.tables)).toEqual(action === 'get' ? ['before'] : ['before', 'after'])
      /** As the engine answers: of the first record on which the line fails, the one that is there and then the one that is left. */
      const answer = (asked: Json | undefined): PermissionAnswer => {
        const [{ when: { all } } = { when: { all: [] } }] = (asked?.['rows'] ?? []) as { when: { all: unknown[] } }[]
        const on = (side: 'before' | 'after') => all.flatMap((one, i) => (judge(one, drawOn(side)) === true ? [] : [`/rows/0/when/all/${String(i)}`]))
        const failed = on('before').length > 0 ? on('before') : on('after')
        expect(failed, 'one always fails, so that there is always a line that is near').toContain('/rows/0/when/all/1')
        return { effect: 'deny', row: 'default', fields: [], near: { row: 'line', failed } }
      }
      const so = soOf(question, { before: answer(question.tables.before), ...(action === 'get' ? {} : { after: answer(question.tables.after) }) })
      for (const at of [WHOLE, ...['/rows/0/when/all/1', '/rows/0/when/all/2'].flatMap((root) => piecesIn(literalAt(of, root), root).map((piece) => piece.at))]) {
        const node = at === WHOLE ? { all: when.all.slice(1) } : literalAt(of, at)
        const [was, will] = [judge(node, drawOn('before')), action === 'get' ? judge(node, drawOn('before')) : judge(node, drawOn('after'))]
        const is = was === will ? (was === undefined ? 'unknown' : was ? 'yes' : 'no') : was === undefined || will === undefined ? 'unknown' : was ? 'before' : 'after'
        expect(so.get(at), `${JSON.stringify(node)} in ${JSON.stringify(when)}`).toBe(is)
        kinds.add(is)
        seen++
      }
    }
    expect(seen).toBeGreaterThan(1200)
    expect(kinds.size).toBe(5)
  })

  it('asks nothing of what is still to be said, nor of what may not be seen, and the rest all the same', () => {
    const of = table({ all: [{ field: 'text', eq: {} }, { any: [{ field: 'verdict', eq: 'approve' }, { field: 'discount_pct', gt: 1 }] }, { field: 'open', eq: true }] })
    const first = questionOf(of, 0, 'get', new Set()) ?? expect.fail('nothing to ask')
    expect(first.asked.map(({ at }) => at).toSorted()).toEqual(['/rows/0/when/all/1', '/rows/0/when/all/1/any/0', '/rows/0/when/all/1/any/1', '/rows/0/when/all/2'])
    const hides = first.asked.find(({ at }) => at.endsWith('/any/1')) ?? expect.fail('not asked')
    const mark = unseenIn(first, of, `/rows/0/when/all/${String(hides.is[0])}`) ?? expect.fail('no mark')
    const again = questionOf(of, 0, 'get', new Set([mark])) ?? expect.fail('nothing to ask')
    expect(again.asked.map(({ at }) => at).toSorted()).toEqual(['/rows/0/when/all/1/any/0', '/rows/0/when/all/2'])
    const so = soOf(again, { before: { effect: 'deny', row: 'default', fields: [], near: { row: 'line', failed: [] } } })
    expect([so.get('/rows/0/when/all/1'), so.get('/rows/0/when/all/1/any/1'), so.get('/rows/0/when/all/2')]).toEqual(['hidden', 'hidden', 'yes'])
    expect(questionOf(table({ field: '$request.action', eq: 'get' }), 0, 'get', new Set())).toBeUndefined()
    // (where all that there is reads what may not be seen, that is said, and nothing is asked)
    const secret = { field: 'discount_pct', gt: 1 }
    const none = questionOf(table(secret), 0, 'approve', new Set([JSON.stringify(secret)])) ?? expect.fail('nothing to say')
    expect([none.tables, soOf(none, {}).get(WHOLE)]).toEqual([{}, 'hidden'])
  })

  it('nests no deeper than a change may be asked about, whatever the condition, and an answer that names no line tells nothing', () => {
    const deep = [{ not: { any: [{ field: 'text', eq: 'a' }, { field: 'text', eq: 'b' }] } }, { any: [{ all: [{ field: 'text', eq: 'a' }, { field: 'open', eq: true }] }, { field: 'text', eq: 'b' }] }]
    for (const node of deep) {
      const question = questionOf(table(node), 0, 'approve', new Set()) ?? expect.fail('nothing to ask')
      const [line] = (question.tables.after?.['rows'] ?? []) as { when: { all: Json[] } }[]
      expect(line).toBeDefined()
      for (const one of line?.when.all ?? []) expect((Array.isArray(one['any']) ? (one['any'] as Json[]) : [one]).every((atom) => 'field' in atom), JSON.stringify(one)).toBe(true)
      const untold = { effect: 'deny', row: 'default', fields: [] } as const
      expect(soOf(question, { before: untold, after: untold }).get(WHOLE)).toBe('unknown')
    }
  })

  it('says of a change that writes nothing what it says of the one record there is, and nothing before both answers are there', () => {
    const question = questionOf(table({ field: 'text', eq: 'x' }), 0, 'approve', new Set()) ?? expect.fail('nothing to ask')
    const near = { effect: 'deny', row: 'default', fields: [], near: { row: 'line', failed: ['/rows/0/when/all/1', '/rows/0/when/all/3'] } } as const
    expect(soOf(question, { before: near }).size).toBe(0)
    expect(soOf(question, { before: near, after: { effect: 'allow', row: 'line', fields: [] } }).get(WHOLE)).toBe('yes')
  })

  it('takes the inputs along that the conditions read, and no other', () => {
    const of = table({ field: '$input.n', gt: 1 })
    const { tables } = questionOf(of, 0, 'get', new Set()) ?? expect.fail('nothing to ask')
    expect(tables.before?.['inputs']).toMatchObject([{ name: 'n' }])
  })
})
