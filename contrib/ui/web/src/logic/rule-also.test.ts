// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page finds beside a line, what it says it does not find, and the lines it makes there: none speaks of a record or of somebody that the line it is for does not speak of.
// (e2e/offered.test.ts has the service judge those of every line that the questions make.)
import { describe, expect, it } from 'vitest'
import { parseJson } from '../sdk'
import { type Beside, type Ruled, alsoDo, alsoSee, mayMake, putAsks, putGives, putHears, refusesAI, toSee, undoneIn, unseenIn } from './rule-also'
import { literalAt } from './rule-edit'
import { rowsIn } from './words'

const [BOB, KIM] = ['1a2b3c4d-0000-4000-8000-000000000000', '2a2b3c4d-0000-4000-8000-000000000000']
const RULED: Ruled = { actions: ['approve', 'cancel', 'grant', 'get', 'list', 'create', 'patch'], maker: true, writers: true, unknown: false, writes: (action, field) => action === 'patch' || (action === 'grant' && field === 'credit') }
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
const made = (beside: Beside | undefined): unknown => (typeof beside === 'object' ? (literalAt(rowsIn(beside.table).find(({ key }) => key === beside.key), '/when/all') as unknown[]).slice(1) : beside)

describe('a line by which somebody sees what they may take a step on', () => {
  const step = [asks('approve'), is(BOB), { field: 'amount', lte: 100 }, { field: '$old.status', eq: 'new' }, { not: WROTE }]
  const found = (...sees: readonly unknown[]) => unseenIn(table(['allow', step], ['allow', sees]), 0, RULED).length === 0
  it('is found where all that it asks follows from the line, whatever its words are', () => {
    for (const sees of [[], [asks('get')], [asks('get', 'list'), is(KIM, BOB)], [{ field: '$request.action', not_in: ['approve'] }], [{ field: 'amount', lt: 200 }], [{ field: 'amount', lte: 100 }, { field: '$actor.present', eq: true }], [{ field: 'status', in: ['new', 'approved'] }], [{ field: '$request.kind', in: ['person', 'agent'] }]]) expect(found(...sees), JSON.stringify(sees)).toBe(true)
  })
  it('is not found where it asks for more, and nothing is said of a line that needs none', () => {
    for (const sees of [[asks('list')], [{ field: '$request.action', not_in: ['get'] }], [is(KIM)], [{ field: 'amount', lte: 99 }], [{ field: 'amount', lt: 100 }], [{ field: 'amount', gte: 1 }], [{ field: 'status', eq: 'approved' }], [MADE], [OWNER], [{ any: [is(BOB), { field: 'amount', gt: 5 }] }], [{ field: '$request.kind', eq: 'agent' }], [{ field: '$input.votes', gte: 1 }]]) expect(found(...sees), JSON.stringify(sees)).toBe(false)
    expect(unseenIn(table(['allow', step], ['deny', []]), 0, RULED)).toEqual(['approve'])
    expect([unseenIn(table(['allow', [asks('create', 'get'), is(BOB)]]), 0, RULED), unseenIn(table(['deny', step]), 0, RULED), unseenIn(table(['allow', step]), 0, { ...RULED, actions: ['approve'] })]).toEqual([[], [], []])
  })
  const sees = (...all: readonly unknown[]) => made(alsoSee(table(['allow', [asks('approve'), ...all]]), 0, RULED, 'x'))
  it('lets in the same people to the same records, as they are', () => {
    expect(sees(...step.slice(1))).toEqual([is(BOB), { field: 'amount', lte: 100 }, { field: 'status', eq: 'new' }])
    // what they wrote is what they made, and never everything
    expect(sees(PERSON, WROTE)).toEqual([PERSON, MADE])
    expect(sees(is(BOB), { any: [WROTE, { field: '$old.amount', gt: 5 }] })).toEqual([is(BOB), { any: [MADE, { field: 'amount', gt: 5 }] }])
    expect(made(alsoSee(table(['allow', [asks('grant'), is(BOB), { field: '$new.credit', lte: 100 }, { field: '$new.amount', lte: 7 }]]), 0, RULED, 'x'))).toEqual([is(BOB), { field: 'amount', lte: 7 }])
  })
  it('is not made where a part of it cannot be said of a record that is only opened', () => {
    for (const node of [{ any: [{ not: WROTE }, { field: 'amount', gt: 5 }] }, { not: { any: [WROTE, { field: 'amount', gt: 5 }] } }, { field: '$request.writers', has: KIM }, { field: '$request.writers', intersects: { set: [{ ref: '$actor.via' }] } }, { field: '$input.votes', gte: 1 }, { any: [{ field: '$new.credit', lte: 5 }, { field: 'amount', gt: 5 }] }]) {
      expect(alsoSee(table(['allow', [asks('grant'), is(BOB), node]]), 0, RULED, 'x'), JSON.stringify(node)).toBe('unsaid')
    }
    expect(alsoSee(table(['allow', [asks('approve'), WROTE]]), 0, { ...RULED, maker: false }, 'x')).toBe('unsaid')
  })
})

describe('a line that waits for a yes', () => {
  const ABOVE = { field: 'amount', gt: 500 }
  const waits = ['deny', [asks('approve'), is(BOB), ABOVE, WAITS]] as const
  const undone = (line: readonly unknown[], ...rows: readonly (readonly [string, readonly unknown[]])[]) => undoneIn(table(['deny', [asks('approve'), ...line, WAITS]], ...rows), 0)
  it('lets nobody in by itself, which is said of whoever it names where no other line does, or could', () => {
    const none = { names: ['approve'], owners: false, mayAdd: true }
    expect(undone([is(BOB), ABOVE])).toEqual(none)
    expect(undone([is(BOB), ABOVE], ['allow', [asks('approve'), is(BOB), { field: 'amount', lte: 100 }]], ['allow', [asks('approve'), is(KIM)]])).toEqual(none)
    expect(undone([is(BOB), ABOVE], ['allow', [OWNER]])).toEqual({ ...none, owners: true })
    expect(undone([{ field: '$input.people', gte: 1 }, ABOVE])).toEqual(none)
    for (const other of [[asks('approve'), is(BOB), PERSON, { not: WROTE }], [asks('approve'), { field: '$input.people', gte: 1 }], [asks('approve'), PERSON, { field: 'amount', lte: 900 }], [{ field: '$request.action', not_in: ['cancel'] }], [{ any: [asks('approve'), OWNER] }]]) expect(undone([is(BOB), ABOVE], ['allow', other]), JSON.stringify(other)).toBeUndefined()
    // an owner's agent is let in by the line of the owners, whatever kind of caller is asked for
    expect(undone([{ any: [{ field: '$request.kind', in: ['agent', 'service'] }, { field: '$actor.via', intersects: { ref: '$actor.via' } }, { field: '$actor.present', eq: false }] }], ['allow', [OWNER]])).toBeUndefined()
    expect(undone([ABOVE])).toBeUndefined()
    // of "whoever made it" no line is made: it is for everybody
    expect(undone([WROTE])).toEqual({ ...none, mayAdd: false })
  })
  it('has the same people do the same with a yes, and not on what they wrote unless that is what it is about', () => {
    const does = (...line: readonly unknown[]) => made(alsoDo(table(['deny', [asks('approve'), ...line, WAITS]]), 0, RULED, 'x'))
    expect(does(is(BOB), ABOVE)).toEqual([PERSON, is(BOB), ABOVE, { not: WROTE }])
    expect(does(is(BOB), WROTE)).toEqual([PERSON, is(BOB), WROTE])
    expect(does({ field: '$request.kind', ne: 'person' }, OWNER)).toEqual([{ field: '$request.kind', ne: 'person' }, OWNER, { not: WROTE }])
  })
  it('has whoever says yes see what it is about, of the people it names, and nothing else', () => {
    const sees = (...line: readonly unknown[]) => made(toSee(table(['deny', [asks('approve'), ...line, WAITS]]), 0, KIM, RULED, 'x'))
    expect(sees(is(BOB), ABOVE)).toEqual([is(KIM), ABOVE])
    expect(sees(is(BOB), WROTE, ABOVE)).toEqual([is(KIM), { field: 'created_by', eq: BOB }, ABOVE])
    expect(sees(is(BOB, KIM), { field: 'agent_id', eq: { ref: '$actor.id' } })).toEqual([is(KIM), { field: 'agent_id', in: [BOB, KIM] }])
    expect([sees(WROTE), sees(MADE), sees({ field: 'agent_id', eq: { ref: '$actor.id' } })]).toEqual([[is(KIM)], [is(KIM)], [is(KIM), { field: 'agent_id', ne: null }]])
    for (const line of [[OWNER, MADE], [PERSON, WROTE], [is(BOB), { not: WROTE }], [is(BOB), { any: [MADE, ABOVE] }]]) expect(sees(...line), JSON.stringify(line)).toBe('unsaid')
    expect(toSee(table(waits, ['allow', [asks('get'), is(KIM), ABOVE]]), 0, KIM, RULED, 'x')).toBeUndefined()
  })
  it('is asked for and given by lines of its one operation, and each is put there once', () => {
    const owners = table(['allow', [asks('get', 'list', 'create', 'cancel'), OWNER]])
    expect(mayMake(owners, ['approve_invoice'])).toBe('owners')
    const line = putAsks(BOB, ['approve_invoice'], 'x')
    const { table: next, key } = line(owners)
    expect(line(next)).toEqual({ table: next, key })
    expect(rowsIn(next)[1]?.['when']).toEqual({ all: [asks('get', 'list', 'create', 'cancel'), is(BOB), { field: 'operation', eq: 'approve_invoice' }, MADE] })
    // (somebody else may ask for that one, and for no other; and the same of a yes, whose operation is that of its request)
    expect([mayMake(next, ['approve_invoice']), mayMake(next, ['cancel_invoice'])]).toEqual(['others', 'owners'])
    const { table: votes } = putGives(KIM, ['approve_invoice'], 'x')(owners)
    expect([mayMake(votes, ['approve_invoice']), mayMake(votes, ['cancel_invoice'])]).toEqual(['others', 'owners'])
    const request = { field: 'id', eq: { ref: '$record.approval_request_id' } }
    expect([literalAt(votes, '/rows/1/when'), literalAt(votes, '/inputs/2')]).toEqual([{ all: [asks('get', 'list', 'create', 'delete'), is(KIM), { field: '$input.asked_for', gte: 1 }, MADE] }, { name: 'asked_for', value: { count: { resource: 'approval_request', where: { all: [request, { field: 'operation', eq: 'approve_invoice' }] } } } }])
    const { table: hears } = putHears(BOB, ['approve_invoice'], 'x')(owners)
    expect([literalAt(hears, '/rows/1/when'), literalAt(hears, '/inputs/2/value/count/where')]).toEqual([{ all: [asks('get', 'list'), is(BOB), { field: '$input.asked_by_them', gte: 1 }] }, { all: [request, { field: 'operation', eq: 'approve_invoice' }, MADE] }])
  })
})

it('a line that refuses a step to whoever is no person is found, and no other', () => {
  const noPerson = { field: '$request.kind', ne: 'person' }
  expect(refusesAI(table(['deny', [asks('approve', 'cancel'), noPerson]]), ['approve'])).toBe('row-0')
  for (const line of [['allow', [asks('approve'), noPerson]], ['deny', [asks('cancel'), noPerson]], ['deny', [asks('approve'), noPerson, OWNER]], ['deny', [asks('approve'), { field: '$request.kind', eq: 'service' }]]] as const) expect(refusesAI(table(line), ['approve'])).toBeUndefined()
})
