// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page finds beside a line and what it says it does not know; that the line which is made there is of the answers and of nothing that it read; and what it is called.
// (e2e/offered.test.ts has the service judge the lines.)
import { describe, expect, it } from 'vitest'
import { type Json, isObject } from '../__fixtures__/grammar'
import { documents } from '../__fixtures__/shipped'
import { canonicalJson, parseJson } from '../sdk'
import type { Operation } from './catalogue'
import type { Name } from './condition'
import { type Naming, nameOfLine, renamed } from './line-names'
import { type Answers, type Asked, SIGHT, beginBeside, byState, linesOf } from './questions'
import { blindIn, fieldsIn, freeIn, isInPerson, leftBehind, limitOf, madeWith, mayMake, namedIn, refusesAI, undoneIn, unseenIn, withRole, withoutLines } from './rule-also'
import { isUnsaid, literalAt, ofLine, partsOfLine, putAt, waitsIn } from './rule-edit'
import { type Terms, rowsIn } from './words'

const [BOB, KIM] = ['1a2b3c4d-0000-4000-8000-000000000000', '2a2b3c4d-0000-4000-8000-000000000000']
const ACTIONS = ['approve', 'cancel', 'get', 'list', 'create', 'patch']
const asks = (...names: string[]) => ({ field: '$request.action', in: names })
const is = (...ids: string[]) => ({ field: '$actor.id', ...(ids.length === 1 ? { eq: ids[0] } : { in: ids }) })
const SELF = { set: [{ ref: '$actor.id' }, { ref: '$actor.via' }] }
const WROTE = { field: '$request.writers', intersects: SELF }
const MADE = { field: 'created_by', eq: { ref: '$actor.id' } }
const OWNER = { field: '$actor.owner', eq: true }
const PERSON = { field: '$request.kind', eq: 'person' }
const VOTES = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }] } } } }
const PEOPLE = { name: 'people', value: { count: { resource: 'member', where: { field: 'account_id', eq: { ref: '$actor.id' } } } } }
const WAITS = { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }
const table = (...rows: readonly (readonly [string, readonly unknown[]])[]): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', inputs: [VOTES, PEOPLE], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: rows.map(([effect, all], i) => ({ key: `row-${String(i)}`, ...(all.length === 0 ? {} : { when: { all } }), then: { effect } })) }))

describe('a line by which somebody sees what they may take a step on', () => {
  const step = [asks('approve'), is(BOB), { field: 'amount', lte: 100 }, { field: '$old.status', eq: 'new' }, { not: WROTE }]
  const finds = (...sees: readonly unknown[]) => unseenIn(table(['allow', step], ['allow', sees]), 0, ACTIONS)
  it('is found where all that it asks follows from the line, whatever its words are', () => {
    for (const sees of [[], [asks('get')], [asks('get', 'list'), is(KIM, BOB)], [{ field: '$request.action', not_in: ['approve'] }], [{ field: 'amount', lt: 200 }], [{ field: 'amount', lte: 100 }, { field: '$actor.present', eq: true }], [{ field: 'status', in: ['new', 'approved'] }], [{ field: 'status', ne: 'approved' }], [{ field: 'amount', ne: null }], [{ any: [OWNER, is(BOB)] }], [{ field: '$request.kind', in: ['person', 'agent'] }]]) expect(finds(...sees), JSON.stringify(sees)).toBeUndefined()
  })
  it('is said to be missing only where every condition of the lines that allow it is read, and nothing is said of a line that needs none', () => {
    for (const sees of [[asks('list')], [{ field: '$request.action', not_in: ['get'] }], [is(KIM)], [{ field: 'amount', lte: 99 }], [{ field: 'amount', lt: 100 }], [{ field: 'amount', gte: 1 }], [{ field: 'status', eq: 'approved' }], [{ field: '$request.kind', eq: 'agent' }]]) expect(finds(...sees), JSON.stringify(sees)).toBe('none')
    for (const sees of [[MADE], [OWNER], [{ any: [is(KIM), { field: 'amount', gt: 5 }] }], [{ any: [asks('get'), OWNER] }], [{ field: '$input.votes', gte: 1 }], [{ field: 'name', gt: 'a' }], [is(BOB), { field: '$request.token', eq: 'session' }]]) expect(finds(...sees), JSON.stringify(sees)).toBe('unsure')
    expect(unseenIn(table(['allow', step], ['deny', []]), 0, ACTIONS)).toBe('none')
    expect([unseenIn(table(['allow', [asks('create', 'get'), is(BOB)]]), 0, ACTIONS), unseenIn(table(['deny', step]), 0, ACTIONS), unseenIn(table(['allow', step]), 0, ['approve'])]).toEqual([undefined, undefined, undefined])
  })
})

describe('a line that waits for a yes', () => {
  const ABOVE = { field: 'amount', gt: 500 }
  const undone = (line: readonly unknown[], ...rows: readonly (readonly [string, readonly unknown[]])[]) => undoneIn(table(['deny', [asks('approve'), ...line, WAITS]], ...rows), 0)
  it('lets nobody in by itself: what the page knows of the other lines is said, and no more', () => {
    const none = { names: ['approve'], finds: 'none' }
    expect(undone([is(BOB), ABOVE])).toEqual(none)
    expect(undone([is(BOB), ABOVE], ['allow', [asks('approve'), is(BOB), { field: 'amount', lte: 100 }]], ['allow', [asks('approve'), is(KIM)]])).toEqual(none)
    for (const other of [[OWNER], [asks('approve'), { field: '$input.people', gte: 1 }], [{ any: [asks('approve'), OWNER] }]]) expect(undone([is(BOB), ABOVE], ['allow', other]), JSON.stringify(other)).toEqual({ ...none, finds: 'unsure' })
    for (const other of [[asks('approve'), is(BOB), PERSON, { not: WROTE }], [{ field: '$request.action', not_in: ['cancel'] }], [asks('approve'), ABOVE]]) expect(undone([is(BOB), ABOVE], ['allow', other]), JSON.stringify(other)).toBeUndefined()
    expect(undone([ABOVE])).toBeUndefined() // (it names nobody)
  })
  it('has whoever says yes see what it is about', () => {
    const waits = ['deny', [asks('approve'), is(BOB), ABOVE, WAITS]] as const
    const blind = (...sees: readonly unknown[]) => blindIn(table(waits, ['allow', sees]), 0, KIM, ACTIONS)
    expect([blind(asks('get'), is(KIM), ABOVE), blind(asks('get'), is(KIM)), blind(asks('get'), is(BOB)), blind(OWNER)]).toEqual([undefined, undefined, 'none', 'unsure'])
  })
  it('says what else it does, in an “all” of an “all” too, and a piece that says both stays', () => {
    const of = (...all: readonly unknown[]) => ofLine(table(['deny', [asks('approve'), ...all]]), 0)
    expect(of(is(BOB), { all: [ABOVE, WAITS] })).toEqual([is(BOB), ABOVE])
    const both = { any: [{ all: [{ field: '$request.approval_request', eq: null }, ABOVE] }, { field: '$input.votes', lt: 1 }] }
    expect(of(is(BOB), both)).toEqual([is(BOB), both])
  })
  it('is asked for and given by lines of its one operation, and each is put there once', () => {
    const owners = table(['allow', [asks('get', 'list', 'create', 'cancel'), OWNER]])
    expect(mayMake(owners, ['approve_invoice'])).toBe('owners')
    const { table: next, key } = withRole(owners, 'asks', BOB, ['approve_invoice'], 'x')
    expect(withRole(next, 'asks', BOB, ['approve_invoice'], 'x')).toEqual({ table: next, key })
    expect(rowsIn(next)[1]?.['when']).toEqual({ all: [asks('get', 'list', 'create', 'cancel'), is(BOB), { field: 'operation', eq: 'approve_invoice' }, MADE] })
    // (somebody else may ask for that one, and for no other; and the same of a yes, whose operation is that of its request)
    expect([mayMake(next, ['approve_invoice']), mayMake(next, ['cancel_invoice'])]).toEqual(['others', 'owners'])
    const { table: votes } = withRole(owners, 'gives', KIM, ['approve_invoice'], 'x')
    expect([mayMake(votes, ['approve_invoice']), mayMake(votes, ['cancel_invoice'])]).toEqual(['others', 'owners'])
    const request = { field: 'id', eq: { ref: '$record.approval_request_id' } }
    expect([literalAt(votes, '/rows/1/when'), literalAt(votes, '/inputs/2')]).toEqual([{ all: [asks('get', 'list', 'create', 'delete'), is(KIM), { field: '$input.asked_for', gte: 1 }, MADE] }, { name: 'asked_for', value: { count: { resource: 'approval_request', where: { all: [request, { field: 'operation', eq: 'approve_invoice' }] } } } }])
    const { table: hears } = withRole(owners, 'hears', BOB, ['approve_invoice'], 'x')
    expect([literalAt(hears, '/rows/1/when'), literalAt(hears, '/inputs/2/value/count/where')]).toEqual([{ all: [asks('get', 'list'), is(BOB), { field: '$input.asked_by_them', gte: 1 }] }, { all: [request, { field: 'operation', eq: 'approve_invoice' }, MADE] }])
  })
})

it('the lines that refuse steps to whoever is no person are found with those that each refuses, and no other', () => {
  const noPerson = { field: '$request.kind', ne: 'person' }
  const refused = (...rows: readonly (readonly [string, readonly unknown[]])[]) => refusesAI(table(...rows), ['approve', 'cancel'])
  expect(refused(['deny', [asks('approve', 'patch'), noPerson]])).toEqual([{ key: 'row-0', names: ['approve'] }])
  expect(refused(['deny', [asks('approve'), noPerson]], ['deny', [noPerson]])).toEqual([{ key: 'row-0', names: ['approve'] }, { key: 'row-1', names: ['cancel'] }])
  for (const line of [['allow', [asks('approve'), noPerson]], ['deny', [asks('patch'), noPerson]], ['deny', [asks('approve'), noPerson, OWNER]], ['deny', [asks('approve'), { field: '$request.kind', eq: 'service' }]]] as const) expect(refused(line)).toEqual([])
})

/** Every table of a permission that this repository ships. */
const shipped = (value: unknown): Json[] => (Array.isArray(value) ? value.flatMap(shipped) : !isObject(value) ? [] : Array.isArray(value['rows']) && JSON.stringify(value['rows']).includes('"effect"') ? [value] : Object.values(value).flatMap(shipped))
const TERMS: Terms = { one: 'invoice', oneOf: (name) => name, fieldsOf: () => [{ name: 'amount', type: 'decimal' }, { name: 'status', type: 'string', options: ['new', 'approved'] }], many: (name) => `${name}s`, listOf: () => undefined, at: () => undefined, acts: () => false }
const named = (field: string, kind: string, cmps: readonly string[], among?: readonly string[]): Name => ({ field, from: field.startsWith('$') ? 'how' : 'record', kind, among, empty: false, cmps, refused: [] })
const NAMES: readonly Name[] = [named('amount', 'decimal', ['eq', 'lte', 'gt']), named('status', 'string', ['eq', 'in'], ['new', 'approved']), named('created_by', 'uuid', ['eq', 'ne']), named('$request.writers', 'set', ['intersects'])]
const step = (name: string): Operation => ({ id: `${name}_invoice`, name, sets: 'status', from: ['new'], takes: [] }) as unknown as Operation

describe('a line that is made from the questions beside another', () => {
  const asked: Asked = { resource: 'invoice', names: NAMES, actions: ACTIONS, steps: ['approve', 'cancel'], operations: new Map([step('approve'), step('cancel')].map((one) => [one.name, one])), unknown: false, lists: false, flows: false }
  const added = (answers: Answers, before: unknown) => { const { table: now, keys } = linesOf(answers, asked, before, 2); return rowsIn(now).filter(({ key }) => keys.includes(String(key))) }
  const bare = (rows: readonly Json[]) => rows.map((row) => canonicalJson({ ...row, key: '' }))
  it('is of the answers alone, whatever that one says, and is not finished before it is said of which records and up to how much', () => {
    const empty = table()
    const whiches: readonly Partial<Answers>[] = [{ which: 'all' }, { which: 'own' }, { which: byState('status'), states: ['new'] }]
    let many = 0
    for (const of of documents.flatMap(({ value }) => shipped(value))) for (const [i, row] of rowsIn(of).entries()) {
      // (each line with one of the answers, in turn: what stands beside it is of no matter to the next)
      const steps = (partsOfLine(of, i).acts?.names ?? []).filter((name) => asked.steps.includes(name))
      const first = beginBeside(String(row['key']), i % 2 === 0 ? SIGHT : steps.length > 0 ? steps : ['approve'], i % 3 === 0 ? [KIM] : namedIn(of, i))
      const [which, most] = [whiches[many % 3] ?? {}, many % 2 === 0 ? { unlimited: true } : { most: '5' }]
      const answers: Answers = { ...first, ...which, ...most, who: first.who ?? 'owners' }
      for (const open of [first, { ...answers, which: '' }, { ...answers, most: '', unlimited: false }]) expect(added(open, of).some(({ when }) => isUnsaid(when))).toBe(true)
      const made = added(answers, of)
      expect(made.some(({ when }) => isUnsaid(when))).toBe(false)
      expect(bare(made)).toEqual(bare(added(answers, empty)))
      many++
    }
    expect(many).toBeGreaterThan(100)
  })
})

describe('what the questions ask of the lines that are there', () => {
  const asked: Asked = { resource: 'invoice', names: NAMES, actions: ACTIONS, steps: ['approve', 'cancel'], operations: new Map([['approve', step('approve')], ['cancel', step('cancel')]]), unknown: false, lists: false, flows: false }
  const ABOVE = { field: 'amount', gt: 500 }
  const waits = (...all: readonly unknown[]) => table(['deny', [asks('approve'), is(BOB), ...all, WAITS]])
  const answers: Answers = { ...beginBeside('row-0', ['approve'], [BOB]), which: 'all', unlimited: true }
  const free = (of: unknown, some: Partial<Answers>) => { const { table: now, keys } = linesOf({ ...answers, ...some }, asked, of); return freeIn(now, 0, keys, ['approve']) }
  it('is where a yes is needed, of a line whose one limit is an amount, and what goes without one', () => {
    const limit = limitOf(waits(ABOVE), 0, answers, asked)
    expect(limit).toMatchObject({ n: 500, answer: { number: 'amount', most: '500', above: true } })
    expect(free(waits(ABOVE), limit?.answer ?? {})).toBeUndefined()
    expect([free(waits(ABOVE), {}), free(waits(ABOVE), { most: '100', unlimited: undefined }), free(waits(ABOVE), { which: 'box' }), free(waits(ABOVE), { which: '' }), free(waits(ABOVE), { people: [KIM] }), free(waits(ABOVE), { unlimited: undefined })]).toEqual([{ n: 500 }, { n: 100 }, 'rest', 'rest', 'rest', undefined])
    expect(free(waits(), {})).toBeUndefined()
    for (const all of [[ABOVE, { field: 'status', eq: 'new' }], [{ field: 'amount', gte: 500 }], [{ field: 'amount', lte: 5 }], [ABOVE, { field: 'amount', gt: 7 }], []]) expect(limitOf(waits(...all), 0, answers, asked), JSON.stringify(all)).toBeUndefined()
    expect([free(waits(ABOVE, { field: 'status', eq: 'new' }), {}), free(waits({ field: 'amount', gte: 500 }), {})]).toEqual(['rest', 'rest'])
    expect(limitOf(waits(ABOVE), 0, { ...answers, people: [KIM] }, asked)).toBeUndefined()
    // an AI of theirs is held by no line that is of a person
    expect([free(waits(PERSON, ABOVE), limit?.answer ?? {}), free(waits(PERSON, ABOVE), { ...limit?.answer, alone: false }), limitOf(waits(PERSON, ABOVE), 0, { ...answers, alone: false }, asked)]).toEqual([undefined, 'rest', undefined])
  })
  it('is the most that any of the lines lets go without one, where the answers make two', () => {
    const mayBeNone: Asked = { ...asked, names: NAMES.map((one) => (one.field === 'amount' ? { ...one, empty: true } : one)), fields: ['amount'] }
    const two = (most: string, ...all: readonly unknown[]) => { const { table: now, keys } = linesOf({ ...answers, unlimited: undefined, most, none: true }, mayBeNone, waits(...all)); return [keys.length, freeIn(now, 0, keys, ['approve'])] }
    expect([two('100', ABOVE), two('900', ABOVE), two('100', { any: [{ field: 'amount', eq: null }, ABOVE] })]).toEqual([[4, { n: 100 }], [4, { n: 500 }], [4, { n: 100 }]])
  })
  it('is which fields, as the line gives them that lets the most people see, and every line that is made gives the same', () => {
    const lists = (...rows: readonly (readonly [readonly unknown[], readonly string[]])[]) => rows.reduce<unknown>((of, [, fields], i) => putAt(of, `/rows/${String(i)}/then/fields`, fields), table(...rows.map(([all]) => ['allow', all] as const)))
    const every = ['amount', 'status', 'note']
    const of = lists([[asks('get'), is(BOB)], ['amount', 'note']], [[asks('get', 'list'), is(BOB, KIM)], ['status']], [[asks('approve')], ['amount', 'status', 'note', 'secret']])
    expect(fieldsIn(of, [...every, 'secret'])).toEqual({ key: 'row-1', fields: ['status'], more: ['amount', 'note', 'secret'] })
    expect(fieldsIn(lists([[asks('get'), is(BOB, KIM)], ['status']], [[asks('get')], ['amount']]), every)).toEqual({ key: 'row-1', fields: ['amount'], more: ['status', 'note'] })
    // (together they show every one, and no line does)
    expect(fieldsIn(lists([[asks('get'), is(BOB)], ['amount', 'status']], [[asks('get'), is(KIM)], ['note']]), every)).toEqual({ key: 'row-0', fields: ['amount', 'status'], more: ['note'] })
    expect([fieldsIn(table(['allow', [asks('get')]]), every), fieldsIn(lists([[asks('get')], every]), every)]).toEqual([undefined, undefined])
    const fields = (some: Partial<Answers>) => rowsIn(linesOf({ ...answers, ...some }, { ...asked, fields: ['amount'] }, table()).table).map(({ then }) => then)
    expect(fields({})).toEqual([{ effect: 'allow', fields: ['amount'] }, { effect: 'allow', fields: ['amount'] }])
    expect([fields({ every: true })[1], fields({ does: 'deny' })]).toEqual([{ effect: 'allow' }, [{ effect: 'deny' }]])
  })
})

describe('the name that the page gives a line', () => {
  const NAMING: Naming = { terms: TERMS, states: new Set(['status']), called: (id) => ({ [BOB]: 'Bob', [KIM]: 'Kim', ann: 'ann@example.test' })[id] }
  const LIMIT = { field: 'amount', lte: 100 }
  const name = (effect: string, ...all: readonly unknown[]) => nameOfLine(table([effect, all]), 0, NAMING)
  it('is of a line that the answers can make, and of no other, for it could be false', () => {
    expect([name('allow', asks('approve'), PERSON, is(BOB), { not: WROTE }, LIMIT), name('allow', asks('get', 'list'), is(BOB, KIM), { field: 'status', eq: 'new' }), name('allow', asks('approve'), MADE), name('allow', asks('approve'), { field: '$input.people', gte: 1 })]).toEqual(['Bob: approve up to 100', 'Bob and Kim see, when New', 'Whoever made it: approve', 'People in members: approve'])
    // (whoever is refused reads the name, so nothing of the line is left out)
    expect([name('deny', asks('patch'), { field: 'status', in: ['approved', 'new'] }), name('deny', asks('approve'), is(BOB), WROTE), name('deny', asks('approve'), { any: [{ field: 'amount', eq: null }, { field: 'amount', gt: 5 }] }), name('deny', asks('approve'), is(BOB), PERSON)]).toEqual(['Everybody: may not edit, when Approved or New', 'Bob: may not approve, if they wrote it', 'Everybody: may not approve above 5 or with no amount', undefined])
    expect(name('allow', asks('approve'), is('ann'))).toBe('ann@example.test: approve')
    expect([name('deny', asks('approve'), { field: 'amount', gt: 500 }, WAITS), name('deny', is(BOB), asks('approve'), WAITS), name('deny', asks('approve'), OWNER)]).toEqual(['Above 500 somebody else says yes', 'Bob: somebody else says yes to approve', 'Owners: may not approve'])
    for (const all of [[asks('get'), { field: '$actor.org_role', eq: 'admin' }], [asks('get'), is(BOB), { field: 'name', eq: 'x' }], [asks('get'), { any: [OWNER, LIMIT] }], [asks('approve'), { field: '$input.people', lt: 1 }], [asks('get'), is(BOB), LIMIT, { field: '$new.amount', gt: 5 }], [asks('get'), is('3a2b3c4d-0000-4000-8000-000000000000')], [is(BOB), { field: '$request.action', ne: 'get' }, asks('get')]]) expect(name('allow', ...all), JSON.stringify(all)).toBeUndefined()
    expect(name('deny', asks('approve'), is(BOB), { all: [{ field: 'amount', gt: 500 }, WAITS] })).toBeUndefined()
    const sees = withRole(table(), 'gives', KIM, ['approve_invoice']).table
    expect([waitsIn(sees, 0), nameOfLine(sees, 0, NAMING)]).toEqual([false, 'Kim says yes: approve invoice'])
  })
  it('follows its line, goes where the line is none of the questions, and one that somebody typed stays', () => {
    const first = putAt(table(['allow', [asks('get'), is(BOB), LIMIT]]), '/rows/0/title', 'Bob sees up to 100')
    const change = (now: unknown, at: string, value: unknown, owned = renamed(first, first, new Map(), NAMING).owned, naming = NAMING) => renamed(putAt(now, `/rows/0/${at}`, value), first, owned, naming)
    const title = (of: unknown) => literalAt(of, '/rows/0/title')
    expect(title(change(first, 'when/all/2/lte', 200).table)).toBe('Bob sees up to 200')
    expect(title(renamed(putAt(first, '/rows/0/when/all/2/lte', 200), table(), renamed(first, table(), new Map(), NAMING).owned, NAMING).table)).toBe('Bob sees up to 200') // (one that was never saved too)
    // somebody whose name is not known yet: no name, until it is
    const unknown = change(first, 'when/all/1/eq', KIM, undefined, { ...NAMING, called: (id) => (id === BOB ? 'Bob' : undefined) })
    expect(title(unknown.table)).toBeUndefined()
    expect(title(renamed(unknown.table, first, unknown.owned, NAMING).table)).toBe('Kim sees up to 100')
    const other = change(first, 'when/all/2', { field: 'name', eq: 'x' })
    expect(title(other.table)).toBeUndefined()
    expect(title(change(other.table, 'when/all/2', { field: 'amount', lte: 7 }, other.owned).table)).toBe('Bob sees up to 7')
    const typed = change(first, 'title', 'The first')
    expect(title(change(typed.table, 'when/all/2/lte', 200, typed.owned).table)).toBe('The first')
    const cleared = change(first, 'title', undefined)
    expect(title(change(cleared.table, 'when/all/2/lte', 200, cleared.owned).table)).toBeUndefined()
    // (a line that nobody changed is left as it is, by whatever name)
    const old = table(['allow', [asks('get'), is(BOB)]])
    expect(renamed(old, old, new Map(), NAMING).table).toBe(old)
  })
})

describe('the lines that were made with another', () => {
  const ABOVE = { field: 'amount', gt: 500 }
  const UP_TO = (n: number) => ({ field: 'amount', lte: n })
  const WAITING = ['deny', [asks('approve'), is(BOB), ABOVE, WAITS]] as const
  const DOES = ['allow', [asks('approve'), PERSON, is(BOB), { not: WROTE }, ABOVE]] as const
  const SEES = ['allow', [asks('get', 'list'), PERSON, is(BOB), ABOVE]] as const

  it('are told when it is taken away: what it held back, and what opens the record for it alone', () => {
    const all = table(WAITING, DOES, SEES, ['allow', [OWNER]], ['allow', [asks('approve'), is(KIM), ABOVE]])
    expect([madeWith(all, 0), madeWith(all, 1), madeWith(all, 2), madeWith(all, 3)]).toEqual([['row-1', 'row-2'], ['row-2'], [], []])
    expect(rowsIn(withoutLines(all, ['row-0', ...madeWith(all, 0)])).map(({ key }) => key)).toEqual(['row-3', 'row-4'])
    // (a state is compared as it was by the one, and as it is by the other)
    expect(madeWith(table(['allow', [asks('approve'), is(BOB), { field: '$old.status', eq: 'new' }]], ['allow', [asks('get'), is(BOB), { field: 'status', eq: 'new' }]]), 0)).toEqual(['row-1'])
    // one that another step needs too, one of more people or of other records, and one that refuses
    for (const more of [[DOES, SEES, ['allow', [asks('cancel'), is(BOB), ABOVE]]], [DOES, ['allow', [asks('get'), is(BOB, KIM), ABOVE]]], [DOES, ['allow', [asks('get'), is(BOB), UP_TO(5)]]], [DOES, ['allow', [asks('get')]]], [DOES, ['deny', [asks('get'), is(BOB), ABOVE]]]] as const) expect(madeWith(table(...more), 0), JSON.stringify(more)).toEqual([])
    expect(madeWith(table(WAITING, ['allow', [asks('cancel'), is(BOB), ABOVE]]), 0)).toEqual([])
  })

  it('are changed with it, where a value of it was: by one press, and only what was the same', () => {
    const before = table(['allow', [asks('approve'), PERSON, is(BOB), { not: WROTE }, UP_TO(100), { field: '$old.status', eq: 'new' }]], ['allow', [asks('get', 'list'), PERSON, is(BOB), UP_TO(100), { field: 'status', eq: 'new' }]])
    const raised = putAt(before, '/rows/0/when/all/4/lte', 200)
    const left = leftBehind(raised, 0, [before])
    expect([left?.key, JSON.stringify(left?.table)]).toEqual(['row-1', JSON.stringify(putAt(raised, '/rows/1/when/all/3/lte', 200))])
    const later = putAt(raised, '/rows/0/when/all/5/eq', 'approved')
    expect(JSON.stringify(leftBehind(later, 0, [raised, before])?.table)).toBe(JSON.stringify(putAt(putAt(later, '/rows/1/when/all/3/lte', 200), '/rows/1/when/all/4/eq', 'approved')))
    // (it is left alone once it says the same, where somebody has changed it already, and where a condition went)
    expect([leftBehind(before, 0, [before]), leftBehind(left?.table, 0, [raised, before]), leftBehind(putAt(raised, '/rows/1/when/all/3/lte', 150), 0, [before]), leftBehind(table(['allow', [asks('approve'), is(BOB)]], ['allow', [asks('get'), is(BOB), UP_TO(100)]]), 0, [before])]).toEqual([undefined, undefined, undefined, undefined])
    expect(JSON.stringify(leftBehind(putAt(before, '/rows/0/when/all/2/eq', KIM), 0, [before])?.table)).toContain(`"${KIM}"`)
  })

  it('a line of whoever comes in person has the questions begin so, and one of a step and a delete opens the record before there is a number', () => {
    expect([isInPerson(table(DOES), 0), isInPerson(table(WAITING), 0), isInPerson(table(['allow', [{ field: '$request.kind', in: ['person', 'agent'] }]]), 0)]).toEqual([true, false, false])
    expect([beginBeside('a', ['get'], [BOB], true).alone, beginBeside('a', ['get'], [BOB]).alone]).toEqual([true, undefined])
    const credit: Name = { ...named('credit', 'decimal', ['eq', 'lte', 'gt']), empty: true }
    const grant = { ...step('grant'), sets: undefined, from: undefined, takes: ['credit'] } as unknown as Operation
    const asked: Asked = { resource: 'deed', names: [credit, ...NAMES.slice(2)], actions: ['grant', 'delete', 'get', 'list'], steps: ['grant'], operations: new Map([['grant', grant]]), unknown: false, lists: false, flows: false }
    const { table: made } = linesOf({ ...beginBeside('', ['grant', 'delete'], [BOB]), which: 'all', does: 'yes', same: true, most: '100', unlimited: undefined }, asked, table(), 2)
    const lines = rowsIn(made).map((row, i) => [partsOfLine(made, i).acts?.names, JSON.stringify(row['when']).includes('credit')])
    expect(lines).toEqual([[['grant'], true], [['delete'], true], [['grant'], true], [['delete'], true], [['get', 'list'], false]])
  })
})
