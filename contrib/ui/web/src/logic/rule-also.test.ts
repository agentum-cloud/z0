// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page finds beside a line, and what it says it does not find: a line that is found where there is none would keep a hole from whoever writes the rule.
import { describe, expect, it } from 'vitest'
import { parseJson } from '../sdk'
import { alsoSee, mayMake, putAsks, putGives, toSee, undoneIn, unseenIn } from './rule-also'
import { literalAt } from './rule-edit'
import { rowsIn } from './words'

const [BOB, KIM] = ['1a2b3c4d-0000-4000-8000-000000000000', '2a2b3c4d-0000-4000-8000-000000000000']
const asks = (...names: string[]) => ({ field: '$request.action', in: names })
const is = (...ids: string[]) => ({ field: '$actor.id', ...(ids.length === 1 ? { eq: ids[0] } : { in: ids }) })
const VOTES = { name: 'votes', value: { count: { resource: 'approval', where: { field: 'approval_request_id', eq: { ref: '$request.approval_request' } } } } }
const WAITS = { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }
const table = (...rows: readonly (readonly [string, readonly unknown[]])[]): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', inputs: [VOTES], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: rows.map(([effect, all], i) => ({ key: `row-${String(i)}`, ...(all.length === 0 ? {} : { when: { all } }), then: { effect } })) }))

describe('a line by which somebody sees what they may take a step on', () => {
  const step = [asks('approve'), is(BOB), { field: 'amount', lte: 100 }, { field: '$old.status', eq: 'new' }, { not: { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }] } } }]
  const found = (...sees: readonly unknown[]) => unseenIn(table(['allow', step], ['allow', sees]), 0, true).length === 0
  it('is found where all that it asks follows from the line, whatever its words are', () => {
    for (const sees of [[], [asks('get')], [asks('get', 'list'), is(KIM, BOB)], [{ field: 'amount', lt: 200 }], [{ field: 'amount', lte: 100 }, { field: '$actor.present', eq: true }], [{ field: 'status', in: ['new', 'approved'] }], [{ field: '$request.kind', in: ['person', 'agent'] }]]) expect(found(...sees), JSON.stringify(sees)).toBe(true)
  })
  it('is not found where it asks for more, and nothing is said of a line that needs none', () => {
    for (const sees of [[asks('list')], [is(KIM)], [{ field: 'amount', lte: 99 }], [{ field: 'amount', lt: 100 }], [{ field: 'amount', gte: 1 }], [{ field: 'status', eq: 'approved' }], [{ field: 'created_by', eq: { ref: '$actor.id' } }], [{ field: '$actor.owner', eq: true }], [{ any: [is(BOB), { field: 'amount', gt: 5 }] }], [{ field: '$request.kind', eq: 'agent' }]]) expect(found(...sees), JSON.stringify(sees)).toBe(false)
    expect(unseenIn(table(['allow', step], ['deny', []]), 0, true)).toEqual(['approve'])
    expect([unseenIn(table(['allow', [asks('create', 'get'), is(BOB)]]), 0, true), unseenIn(table(['deny', step]), 0, true), unseenIn(table(['allow', step]), 0, false)]).toEqual([[], [], []])
  })
  it('lets in the same people to the same records, as they are', () => {
    const { table: next } = alsoSee(table(['allow', step]), 0, ['get', 'list'])
    expect(literalAt(next, '/rows/1/when')).toEqual({ all: [asks('get', 'list'), is(BOB), { field: 'amount', lte: 100 }, { field: 'status', eq: 'new' }] })
    expect(unseenIn(next, 0, true)).toEqual([])
  })
})

describe('a line that waits for a yes', () => {
  const waits = ['deny', [asks('approve'), is(BOB), { field: 'amount', gt: 500 }, WAITS]] as const
  it('lets nobody in by itself, which is said of whoever it names where no other line does', () => {
    expect(undoneIn(table(waits), 0)).toEqual(['approve'])
    expect(undoneIn(table(waits, ['allow', [asks('approve'), is(BOB), { field: 'amount', lte: 100 }]]), 0)).toEqual(['approve'])
    expect(undoneIn(table(waits, ['allow', [asks('approve'), is(BOB), { field: '$request.kind', eq: 'person' }, { not: { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }] } } }]]), 0)).toEqual([])
    expect(undoneIn(table(['deny', [asks('approve'), { field: 'amount', gt: 500 }, WAITS]]), 0)).toEqual([])
  })
  it('has whoever says yes see what it is about, and not by the name of whoever it holds back', () => {
    const made = toSee(table(waits), 0, KIM, ['get', 'list'])
    expect(literalAt(made?.table, '/rows/1/when')).toEqual({ all: [asks('get', 'list'), is(KIM), { field: 'amount', gt: 500 }] })
    expect(toSee(made?.table, 0, KIM, ['get', 'list'])).toBeUndefined()
  })
  it('is asked for and given by lines of its one operation, and each is put there once', () => {
    const owners = table(['allow', [asks('get', 'list', 'create', 'cancel'), { field: '$actor.owner', eq: true }]])
    expect(mayMake(owners, ['approve_invoice'])).toBe('owners')
    const line = putAsks(BOB, ['approve_invoice'], 'x')
    const { table: next, key } = line(owners)
    expect(line(next)).toEqual({ table: next, key })
    expect(rowsIn(next)[1]?.['when']).toEqual({ all: [asks('get', 'list', 'create', 'cancel'), is(BOB), { field: 'operation', eq: 'approve_invoice' }, { field: 'created_by', eq: { ref: '$actor.id' } }] })
    // (somebody else may ask for that one, and for no other)
    expect([mayMake(next, ['approve_invoice']), mayMake(next, ['cancel_invoice'])]).toEqual(['unsure', 'owners'])
    const gives = putGives(KIM, ['approve_invoice'], 'x')
    const { table: votes } = gives(table())
    expect([literalAt(votes, '/rows/0/when'), literalAt(votes, '/inputs/1')]).toEqual([{ all: [asks('get', 'list', 'create', 'delete'), is(KIM), { field: '$input.asked_for', gte: 1 }, { field: 'created_by', eq: { ref: '$actor.id' } }] }, { name: 'asked_for', value: { count: { resource: 'approval_request', where: { all: [{ field: 'id', eq: { ref: '$record.approval_request_id' } }, { field: 'operation', eq: 'approve_invoice' }] } } } }])
  })
})
