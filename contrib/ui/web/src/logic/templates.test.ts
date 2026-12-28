// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The tables of the ready-made rules, and who may write a list that one of them leans on. That a real application saves each of them, and lets in whom it says, is
// templates_test.go and choice_test.go of contrib/ui.
import { describe, expect, it } from 'vitest'
import tables from '../../../testdata/ready_made_tables.json'
import { TEMPLATES } from './templates'
import { handlersOf, listsOf, nameOfTable as savedName, partsOf as savedParts, writersOf } from './people'

const plain = { has: new Set(['create', 'update', 'patch', 'delete', 'restore']), steps: [] }
const invoice = { ...plain, steps: [{ name: 'approve' }] }

describe('the parts of a record', () => {
  it('recognises the refusal of an earlier table but only calls a part open on a saved answer', () => {
    const value = { count: { resource: 'deed' } }
    const when = { field: '$input.decided_deed', gte: 1 }
    const part = { edge: 'deed_id', whole: 'deed', states: ['approved'], keeper: { input: 'decided_deed', value, when } }
    const kept = { inputs: [{ name: 'decided_deed', value }], rows: [{ key: 'kept', when, then: { effect: 'deny' } }] }
    const open = { rows: [] }
    const choice = { name: 'own', parts: { deed_id: { changes_after: true } } }
    expect(savedParts(part, { ...kept, inputs: [] }, undefined)).toBe('unsure')
    expect(savedParts(part, { ...kept, rows: [{ when, then: { effect: 'allow' } }] }, undefined)).toBe('unsure')
    expect(savedParts(part, undefined, undefined)).toBe('unsure')
    expect(savedParts(part, kept, undefined)).toBe('kept')
    expect(savedParts(part, kept, choice)).toBe('kept')
    expect(savedParts(part, open, undefined)).toBe('unsure')
    expect(savedParts(part, open, choice)).toBe('open')
    expect(savedName(choice)).toBe('Each their own')
    for (const absent of [undefined, {}, { name: 'missing' }]) expect(savedName(absent)).toBeUndefined()
  })
})

describe('handlersOf', () => {
  it('names the parts of the program that a rule has a line for', () => {
    const when = (condition: object) => ({ rows: [{ key: 'a', when: condition, then: { effect: 'allow' } }] })
    expect(handlersOf(when({ all: [{ field: '$request.handler', eq: 'till' }, { field: '$request.action', in: ['create'] }] }))).toEqual(['till'])
    expect(handlersOf(when({ any: [{ field: '$request.handler', in: ['till', 'mail'] }, { field: '$request.handler', eq: '' }] }))).toEqual(['till', 'mail'])
    expect(handlersOf(when({ field: 'name', eq: '$request.handler' }))).toEqual([])
    expect(handlersOf(undefined)).toEqual([])
  })
})

describe('writersOf', () => {
  const allow = (key: string, when?: object) => ({ key, then: { effect: 'allow' }, ...(when === undefined ? {} : { when }) })
  const deny = (key: string, when?: object) => ({ key, then: { effect: 'deny' }, ...(when === undefined ? {} : { when }) })
  const owner = { field: '$actor.owner', eq: true }
  const to = (...names: string[]) => ({ field: '$request.action', in: names })
  const table = (...rows: object[]) => ({ hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows })
  const is = (...rows: object[]) => writersOf(invoice, table(...rows))

  it('says of the ready-made rules who may write what they rule', () => {
    expect(TEMPLATES.map((template) => writersOf(plain, tables[`product-${template}`]))).toEqual(['owners', 'others', 'others', 'owners', 'others'])
    expect(TEMPLATES.map((template) => writersOf(plain, template === 'owners' ? tables['product-owners'] : tables[`managers-${template}`]))).toEqual(['owners', 'unsure', 'unsure', 'owners', 'unsure'])
    expect(writersOf(plain, tables['manager-owners'])).toBe('unsure') // (a manager writes it, and could make another)
    expect(writersOf(invoice, tables['by-others'])).not.toBe('owners')
  })

  it('takes a list for the owners’ only when no line could let in anybody else', () => {
    const owners = allow('owners', owner)
    expect(is(owners)).toBe('owners')
    expect(is(owners, allow('read', to('get', 'list', 'read')))).toBe('owners')
    expect(is(owners, allow('leave', to('delete')))).toBe('owners') // (it lets nobody in)
    expect(is(allow('owners', { all: [{ all: [owner] }, to('create')] }), allow('all', to('list')))).toBe('owners')
    // a line that anybody meets, whatever it is called
    for (const name of ['create', 'update', 'patch', 'restore', 'approve']) expect(is(owners, allow('owners-too', to(name))), name).toBe('others')
    expect(is(allow('everybody'))).toBe('others')
    expect(is(allow('people', { all: [{ field: '$request.kind', in: ['person', 'agent'] }, { field: 'created_by', eq: { ref: '$actor.id' } }] }))).toBe('others')
    // a line of which nobody can say here whom it means: a person by name, a flow or a module, another count, a condition that is one of two, an action by exclusion
    for (const when of [
      { all: [to('create'), { field: '$actor.id', in: ['bob'] }] },
      { all: [to('create'), { field: '$request.handler', eq: 'people' }] },
      { all: [to('patch'), { field: '$input.staff', gte: 1 }] },
      { any: [owner, { field: '$actor.id', eq: 'bob' }] },
      { not: owner },
      { field: '$request.action', not_in: ['get', 'list'] },
      { ...owner, ne: false },
      // an operation that is worked out when somebody asks may be any
      { field: '$request.action', eq: { ref: '$input.a' } },
      { field: '$request.action', eq: { concat: ['cre', 'ate'] } },
      { field: '$request.action', in: [{ ref: '$input.a' }] },
      { field: '$request.action', in: [{ concat: ['cre', 'ate'] }, 'get'] },
      { field: '$actor.owner', in: [true] },
      'nonsense',
    ]) expect(is(owners, allow('some', when as object)), JSON.stringify(when)).toBe('unsure')
    expect(is(owners, allow('open', to('create')), allow('some', { any: [] }))).toBe('others') // (the worst of them is said)
  })

  it('believes a refusal that no owner can be out of, and no other', () => {
    const open = allow('everybody', to('create', 'update', 'patch', 'restore', 'approve', 'get'))
    const noOwner = { field: '$actor.owner', eq: false }
    expect(is(open, deny('only-an-owner', noOwner))).toBe('owners')
    expect(is(open, deny('only-an-owner', { all: [noOwner, to('create', 'update', 'patch', 'restore', 'approve')] }))).toBe('owners')
    expect(is(open, deny('only-an-owner', { all: [noOwner, to('create')] }))).toBe('others')
    expect(is(open, deny('only-an-owner', { all: [noOwner, { field: '$input.deciders', lt: 1 }] }))).toBe('unsure')
    expect(is(open, deny('no-bob', { field: '$actor.id', eq: 'bob' }))).toBe('unsure')
  })

  it('can say nothing of a rule it cannot read, or that is judged in another way', () => {
    expect(writersOf(invoice, undefined)).toBe('unsure')
    expect(writersOf(invoice, { ...table(allow('owners', owner)), default: { effect: 'allow' } })).toBe('unsure')
    expect(writersOf(invoice, { ...table(allow('owners', owner)), outputs: [{ name: 'effect', values: ['allow', 'deny'] }] })).toBe('unsure')
    expect(writersOf(invoice, { ...table(allow('owners', owner)), outputs: [{ name: 'effect', values: ['deny', 'allow'] }, { name: 'fields', type: 'list' }] })).toBe('owners')
  })
})

describe('listsOf', () => {
  it('finds the lists of people of any rule, and not a count of what somebody made', () => {
    const count = (resource: string, where: object) => ({ name: resource, value: { count: { resource, where } } })
    const me = { ref: '$actor.id' }
    const inputs = [
      count('member', { field: 'account_id', eq: me }),
      count('seat', { all: [{ any: [{ field: 'actor', in: [me] }] }, { field: 'org_id', eq: { ref: '$record.org_id' } }] }),
      count('claim', { all: [{ field: 'created_by', eq: me }, { field: 'status', eq: 'open' }] }),
      count('line', { field: 'invoice_id', eq: { ref: '$record.id' } }),
      { name: 'folders', value: { values: { resource: 'grant', field: 'folder_id', where: { field: 'user', eq: me } } } },
    ]
    expect(listsOf({ inputs, rows: [] })).toEqual(['member', 'seat', 'grant'])
    expect(listsOf(tables['managers-own'])).toEqual(['member'])
    for (const no of [undefined, 3, {}, { inputs: 'no' }]) expect(listsOf(no)).toEqual([])
  })

  it('finds a list that is read by its ids, wherever who asks is compared with them', () => {
    const me = { ref: '$actor.id' }
    const ids = { name: 'approvers', value: { values: { resource: 'member', field: 'account_id', where: { field: 'position', eq: 'manager' } } } }
    const line = (when: object) => ({ key: 'x', when, then: { effect: 'allow' } })
    expect(listsOf({ inputs: [ids], rows: [line({ all: [{ field: '$request.action', in: ['approve'] }, { any: [{ field: '$actor.id', in: { ref: '$input.approvers' } }] }] })] })).toEqual(['member'])
    expect(listsOf({ inputs: [ids], rows: [line({ not: { field: '$actor.via', intersects: { ref: '$input.approvers' } } })] })).toEqual(['member'])
    expect(listsOf({ inputs: [ids], rows: [line({ field: 'created_by', in: { ref: '$input.approvers' } })] })).toEqual([]) // (it says whose record, and not who asks)
    // through another read: the folders of who asks, and what is under them; and a tree that begins at who asks
    const mine = { name: 'mine', value: { values: { resource: 'grant', field: 'folder_id', where: { field: 'user_id', eq: me } } } }
    const down = { name: 'down', value: { path: { resource: 'folder', edge: 'parent_id', down: true, from: { ref: '$input.mine' } } } }
    expect(listsOf({ inputs: [mine, down], rows: [line({ field: 'folder_id', in: { ref: '$input.down' } })] })).toEqual(['grant', 'folder'])
    expect(listsOf({ inputs: [{ name: 'team', value: { path: { resource: 'seat', edge: 'manager_id', from: me } } }], rows: [] })).toEqual(['seat'])
    const some = { name: 'some', value: { count: { resource: 'team', where: { field: 'lead_id', in: { ref: '$input.approvers' } } } } }
    expect(listsOf({ inputs: [ids, some], rows: [line({ field: '$input.some', gte: 1 })] })).toEqual([])
    // what somebody made themselves is no list, by a sum either
    expect(listsOf({ inputs: [{ name: 'spent', value: { sum: { resource: 'claim', field: 'amount', where: { field: 'created_by', eq: me } } } }], rows: [] })).toEqual([])
  })
})
