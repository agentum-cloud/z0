// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The words of a rule are total and exact: every rule this repository ships is worded, nothing of a rule is left out, and two rules that differ do not
// read the same.
import { describe, expect, it } from 'vitest'
import { FLIP, INPUTS, type Json, atomsIn, generator, isObject, put } from '../__fixtures__/grammar'
import { documents } from '../__fixtures__/shipped'
import en from '../locales/en.json'
import { parseJson } from '../sdk'
import { spaced } from './fields'
import { type RowWords, type Terms, headOf, plain, tableWords } from './words'

interface Shipped {
  readonly name: string
  readonly resource: string | undefined
  readonly table: Json
}

/** Each table in a document, wherever it is in it. */
function tablesIn(value: unknown, file: string): Shipped[] {
  if (Array.isArray(value)) return value.flatMap((one) => tablesIn(one, file))
  if (!isObject(value)) return []
  const { rows, table, name, resource } = value
  const of = typeof resource === 'string' ? resource : undefined
  if (isObject(table)) return [{ name: `${file} ${String(name)}`, resource: of, table }]
  if (Array.isArray(rows) && rows.every((row) => isObject(row) && 'then' in row)) return [{ name: file, resource: of ?? (JSON.stringify(rows).includes('"effect"') ? 'order' : undefined), table: value }]
  return Object.values(value).flatMap((one) => tablesIn(one, file))
}

const shipped = documents.flatMap(({ file, value }) => tablesIn(value, file))

const FIELDS = {
  quote: [{ name: 'status', type: 'string', options: ['draft', 'submitted', 'approved'] }, { name: 'discount_pct', type: 'int', label: 'Discount in %' }, { name: 'customer_id', type: 'ref', options: { href: '/customers', value: 'id' } }, { name: 'due_at', type: 'time' }, { name: 'text', type: 'string' }, { name: 'hold', type: 'bool' }],
  approval: [],
  invoice: [{ name: 'number', type: 'int', title: true }, { name: 'total', type: 'int' }],
}
const terms = (resource: string | undefined): Terms => ({
  one: resource === undefined ? undefined : spaced(resource),
  oneOf: spaced,
  fieldsOf: (name) => (name === 'quote' ? FIELDS.quote : name === 'invoice' ? FIELDS.invoice : []),
  many: (name) => `${spaced(name)}s`,
  listOf: (name) => `/${name}s`,
  at: (path) => path.slice(1, -1),
  acts: (name) => name === 'user',
})

const said = (table: unknown, resource: string | undefined) => tableWords(table, resource, terms(resource))
const whole = (row: RowWords): string => [plain(row.words), ...row.notes.map((note) => `${note.said}: ${plain(note.words)}`)].join('\n')
const raws = (row: RowWords) => [...row.words, ...row.notes.flatMap((note) => note.words)].filter((part) => typeof part !== 'string' && part.kind === 'raw')

/** Every value a condition is compared with, as a person would look for it. */
function literals(value: unknown): string[] {
  if (Array.isArray(value)) return value.flatMap(literals)
  if (isObject(value)) return Object.entries(value).flatMap(([name, one]) => (['resource', 'field', 'ref', 'now', 'edge', 'key'].includes(name) ? [] : literals(one)))
  return typeof value === 'string' || typeof value === 'number' ? [String(value)] : []
}

const row = (when: unknown, more: object = {}) => ({ key: 'a-row', when, then: { effect: 'allow' }, ...more })
const permission = (when: unknown, inputs: readonly object[] = [], more: object = {}) => ({ hit: 'PRIORITY', inputs, outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [row(when, more)] })
const one = (when: unknown, inputs?: readonly object[], more?: object): RowWords => {
  const [first] = said(permission(when, inputs, more), 'quote').rows
  if (first === undefined) throw new Error('no row')
  return first
}
const says = (when: unknown, inputs?: readonly object[], more?: object) => plain(one(when, inputs, more).words)
const about = (when: unknown) => says({ all: [{ field: '$request.action', eq: 'get' }, when] }).replace('somebody asks to open a quote', '')

describe('the rules this repository ships', () => {
  it('are found', () => {
    expect(shipped.length).toBeGreaterThan(80)
    expect(shipped.some(({ name }) => name.includes('decisions.json decisions-access'))).toBe(true)
  })

  for (const { name, resource, table } of shipped) {
    it(`is worded, every row and every input, and nothing of it is left as it is written: ${name}`, () => {
      const { rows, rest, pick } = said(table, resource)
      expect(rows.map(({ key }) => key)).toEqual((table['rows'] as Json[]).map(({ key }) => key))
      expect(rest).toEqual([])
      expect(pick === undefined).toBe(resource !== undefined)
      for (const [i, words] of rows.entries()) {
        const text = whole(words)
        expect(raws(words), `${words.key}: ${text}`).toEqual([])
        expect(text, words.key).not.toMatch(/\{\w+\}|undefined|\[object|words\./)
        const { when } = (table['rows'] as Json[])[i] ?? {}
        for (const literal of literals(when)) {
          if (Object.hasOwn(en, `words.kind-${literal}`) || Object.hasOwn(en, `words.token-${literal}`) || Object.hasOwn(en, `words.action-${literal}`) || /^\d+$/.test(literal)) continue
          expect([literal, spaced(literal)].some((way) => text.toLowerCase().includes(way.toLowerCase())), `${words.key}: ${literal} in ${text}`).toBe(true)
        }
      }
    })
  }
})

const count = (name: string, resource: string, ...parts: readonly unknown[]) => ({ name, value: { count: { resource, ...(parts.length === 0 ? {} : { where: parts.length === 1 ? parts[0] : { all: parts } }) } } })
const ofMe = (field: string) => ({ field, eq: { ref: '$actor.id' } })
const asks = (...names: string[]) => ({ field: '$request.action', in: names })
const notesOf = ({ notes }: RowWords) => notes.map(({ said: name, words }) => `${name}: ${plain(words)}`)
/** What a row says of a quote that is approved, with one more condition. */
const approve = (when: unknown, inputs?: readonly object[]) => says({ all: [asks('approve'), when] }, inputs).replace(/^somebody asks to approve a quote/, '')

describe('a row of a permission', () => {
  const inPerson = [{ field: '$request.kind', eq: 'person' }, { not: { field: '$actor.via', intersects: { ref: '$actor.via' } } }, { field: '$request.token', in: ['session', 'access', 'key', 'oauth'] }]

  it('says who asks to do what with which record, and when', () => {
    expect(says({ all: [asks('update', 'patch'), { field: '$old.status', ne: 'draft' }] })).toBe('somebody asks to change a quote whose status was not Draft')
    expect(says({ all: [asks('get', 'list'), { field: '$actor.owner', eq: true }] })).toBe('an owner of the app asks to read a quote')
    expect(says({ all: [asks('approve'), { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }, { ref: '$actor.via' }] } }, { field: '$request.token', ne: 'run' }] })).toBe('somebody asks to approve a quote that they wrote, or had an agent write, unless a flow does it')
    expect(says({ all: [{ field: '$request.handler', eq: 'identity' }, { field: '$request.kind', eq: 'person' }, asks('get'), { field: 'id', eq: { ref: '$actor.id' } }] })).toBe('a person who asks through the module “identity” asks to open a quote that is their own record')
    expect(says({ all: [asks('get'), { field: 'created_by', eq: { ref: '$actor.id' } }, { field: 'customer_id', eq: { ref: '$actor.id' } }] })).toBe('somebody asks to open a quote that they made, whose customer they are')
    expect(says(undefined)).toBe('somebody asks to do anything with a quote')
    expect(says({ field: '$request.action', eq: 'get' }, [], { anonymous: true, then: { effect: 'allow', fields: ['status', 'discount_pct'] } })).toBe('somebody asks to open a quote, and so may a visitor who has not signed in, and only its status and discount in %')
  })

  it('says of a person who is there themselves nothing of the ways to sign in, and says any other way', () => {
    expect(says({ all: [...inPerson, asks('approve')] })).toBe('a person, themselves, asks to approve a quote')
    expect(says({ all: [...inPerson, asks('approve'), { field: '$input.staff', gte: 1 }] }, [count('staff', 'staff_member', ofMe('user_id'))])).toBe('a person who is one of the staff members, themselves, asks to approve a quote')
    const [person, direct] = inPerson
    expect(says({ all: [person, direct, asks('approve')] })).toBe('a person who acts through no agent or app asks to approve a quote')
    expect(says({ all: [person, direct, { field: '$request.token', in: ['session', 'access', 'key'] }, asks('approve')] })).toContain('signed in with a session of the app, an access token or an API key')
    expect(says({ all: [direct, inPerson[2], asks('approve')] })).toContain('or a connected app')
  })

  it('says a count of records of who asks as what they are, or are of them', () => {
    const staff = [count('staff', 'staff_member', ofMe('user_id'))]
    for (const some of [{ gte: 1 }, { gt: 0 }, { ne: 0 }]) expect(says({ all: [asks('approve'), { field: '$input.staff', ...some }] }, staff)).toBe('somebody who is one of the staff members asks to approve a quote')
    for (const none of [{ lt: 1 }, { eq: 0 }, { lte: 0 }]) expect(says({ all: [asks('approve'), { field: '$input.staff', ...none }] }, staff)).toBe('somebody who is not one of the staff members asks to approve a quote')
    const all = (field: string, some = true) => says({ all: [asks('approve'), { field: '$input.x', ...(some ? { gte: 1 } : { lt: 1 }) }] }, [count('x', 'team', ofMe(field), { field: 'level', gt: 3 })])
    expect(all('lead_id')).toBe('somebody who is the lead of one of the teams whose level is above 3 asks to approve a quote')
    expect(all('lead_id', false)).toBe('somebody who is the lead of none of the teams whose level is above 3 asks to approve a quote')
    expect(all('created_by')).toBe('somebody who made one of the teams whose level is above 3 asks to approve a quote')
    // the field that names them is in the note, so that a complaint about somebody is not taken for what they are
    const named = (field: string) => one({ all: [asks('approve'), { field: '$input.x', gte: 1 }] }, [count('x', 'complaint', ofMe(field))])
    expect(notesOf(named('user_id'))).toEqual(['complaints: those whose user is the one who asks'])
    expect(plain(named('user_id').words)).toBe('somebody who is one of the complaints asks to approve a quote')
    expect(named('lead_id').notes).toEqual([])
    expect(says({ all: [{ field: '$request.kind', in: ['person', 'agent'] }, asks('approve'), { field: '$input.staff', gte: 1 }] }, staff)).toBe('a person or an AI, who is one of the staff members, asks to approve a quote') // (each of the two)
  })

  it('says a count of other records as what there is, and of one record as what it is', () => {
    const of = (op: object, resource: string, ...parts: readonly unknown[]) => approve({ field: '$input.x', ...op }, [count('x', resource, ...parts)])
    const line = { field: 'quote_id', eq: { ref: '$record.id' } }
    expect(of({ lt: 1 }, 'quote_line', line)).toBe(', with no quote line of its own')
    expect(of({ gte: 1 }, 'quote_line', line, { field: 'qty', gt: 5 })).toBe(', with at least one quote line of its own whose qty is above 5')
    expect(of({ gt: 4 }, 'quote_line', line)).toBe(', with more than 4 quote lines of its own')
    expect(of({ lt: 1 }, 'holiday')).toBe(', while there is no holiday')
    expect(of({ gte: 3 }, 'holiday', { field: 'region', eq: { ref: '$record.region' } })).toBe(', while there are at least 3 holidays whose region is the region of the quote')
    const customer = { field: 'id', eq: { ref: '$record.customer_id' } }
    expect(of({ gte: 1 }, 'customer', customer, { field: 'tier', eq: 'vip' })).toBe(', and the tier of its customer is “vip”')
    expect(of({ lt: 1 }, 'customer', customer, { field: 'tier', eq: 'vip' })).toBe(', unless the tier of its customer is “vip”')
    expect(of({ eq: 0 }, 'customer', customer)).toBe(', unless its customer is there')
  })

  it('says of the votes how many it wants and whose, once, though a request with none is written apart', () => {
    const cited = { field: 'approval_request_id', eq: { ref: '$request.approval_request' } }
    const votes = (...more: readonly unknown[]) => [count('votes', 'approval', cited, { field: 'verdict', eq: 'approve' }, ...more)]
    const inputs = votes({ field: 'by_author', eq: false }, { not: { field: 'created_by', intersects: { ref: '$request.writers' } } })
    const lacks = (n: number) => ({ any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: n }] })
    const needs = one({ all: [asks('approve'), { field: 'discount_pct', gt: 10 }, lacks(1)] }, inputs)
    expect(plain(needs.words)).toBe('somebody asks to approve a quote whose discount in % is above 10, with fewer than 1 vote')
    expect(notesOf(needs)).toEqual(['votes: approvals by people who neither asked for it nor wrote the quote'])
    expect(approve(lacks(2), inputs)).toBe(', with fewer than 2 votes')
    expect(approve(lacks(0), inputs)).toBe(', and either the one who asks has asked nobody to approve it or there are fewer than 0 votes') // (fewer than none is never so: the two are not one)
    const noted = (...more: readonly unknown[]) => notesOf(one({ all: [asks('approve'), lacks(1)] }, votes(...more)))
    expect(noted({ field: 'by_author', eq: false })).toEqual(['votes: approvals by people who did not ask for it'])
    expect(noted({ field: 'created_kind', eq: 'person' })).toEqual(['votes: approvals by a person, not by an AI'])
    expect(noted({ field: 'by_author', eq: false }, { field: 'reason', ne: null })).toEqual(['votes: approvals by people who did not ask for it, whose reason is not empty'])
    // a count is none when nobody was asked only when it is of the votes on that request
    for (const input of [count('votes', 'staff_member'), count('votes', 'approval', { field: 'verdict', eq: 'approve' }), count('votes', 'approval', { any: [cited, { field: 'created_by', eq: 'x' }] })]) expect(approve(lacks(1), [input])).toContain('has asked nobody to approve it')
  })

  it('has a heading of its own for a line that waits for the yes of others, and finds one as the service does: by what it reads, in whatever shape', () => {
    const waiting = documents.flatMap(({ file, value }) => tablesIn(value, file)).flatMap(({ name, resource, table }) => (resource === undefined ? [] : tableWords(table, resource, terms(resource)).rows.filter((line) => headOf(line) === 'yes').map(({ key }) => `${name.replace(/^.*\//, '').replace(/ .*/, '')} ${key}`)))
    for (const key of ['decisions.json a-person-confirms', 'ops.json discount-over-20', 'ops.json discount-over-10', 'ops.json legal-review', 'finance.json over-approval-level', 'finance.json agents-over-envelope', 'payroll.json variance-needs-second-approval']) expect(waiting).toContain(key)
    const cited = { field: 'approval_request_id', eq: { ref: '$request.approval_request' } }
    const input = [count('votes', 'approval', cited, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }), count('noes', 'approval', cited, { field: 'verdict', eq: 'reject' }), count('own', 'approval', cited, { field: 'by_author', eq: true }), count('any', 'approval', { field: 'verdict', eq: 'approve' }), count('both', 'approval', cited, { field: 'by_author', eq: false })]
    const head = (when: unknown, effect = 'deny') => headOf(tableWords({ inputs: input, rows: [{ key: 'a', when, then: { effect } }] }, 'quote', terms('quote')).rows[0] as RowWords)
    for (const when of [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 4 }, { not: { field: '$input.votes', gte: 1 } }, { all: [{ field: 'x', gt: 1 }, { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lte: 1 }] }] }]) expect([head(when), head(when, 'allow')], JSON.stringify(when)).toEqual(['yes', 'allow'])
    // (what no yes can lift is refused, though it reads the request too)
    for (const when of [{ field: '$input.noes', gte: 1 }, { field: '$input.noes', lt: 1 }, { field: '$input.own', lt: 1 }, { field: '$input.any', lt: 1 }, { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.both', lt: 1 }] }, { field: '$request.approval_request', ne: null }, { field: '$input.votes', gte: 3 }, { field: '$request.approval_request', ne: 'x' }, { any: [{ field: 'x', gt: 1 }, { field: '$input.votes', lt: 1 }] }]) expect(head(when), JSON.stringify(when)).toBe('deny')
    expect(head({ field: 'discount_pct', eq: '$request.approval_request' })).toBe('deny')
    const waits = tableWords({ inputs: input, rows: [{ key: 'a', when: { all: [asks('approve'), { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }] }, then: { effect: 'deny' } }] }, 'quote', terms('quote'))
    expect(plain(waits.rows[0]?.words ?? [])).toBe('somebody asks to approve a quote, until 1 other person has said yes'.replace('person ', ''))
    expect(notesOf(waits.rows[0] as RowWords)).toEqual(['yes: that of people who did not ask for it'])
  })

  it('marks an action of the application that has the word of one of z0’s', () => {
    expect(says(asks('update', 'patch'))).toBe('somebody asks to change a quote')
    expect(says(asks('change'))).toBe('somebody asks to “change” a quote')
    expect(says(asks('open', 'get'))).toBe('somebody asks to open or “open” a quote')
    // (the word for a pair of z0's own does not swallow the action, nor the action the pair)
    expect(says(asks('update', 'patch', 'change'))).toBe('somebody asks to change or “change” a quote')
    expect(says(asks('update', 'change'))).toBe('somebody asks to replace or “change” a quote')
    expect(says(asks('get', 'list'))).toBe('somebody asks to read a quote')
  })
})

describe('a set', () => {
  const amr = (op: string, ...members: string[]) => says({ field: '$request.amr', [op]: { set: members } })
  it('is any of its members, or all of them, as the comparison has it', () => {
    expect(['intersects', 'superset', 'subset', 'eq', 'ne'].map((op) => amr(op, 'pwd', 'otp').replace('somebody asks to do anything with a quote, and the ways they proved who they are ', ''))).toEqual([
      'includes at least one of “pwd” or “otp”',
      'includes all of “pwd” and “otp”',
      'includes nothing but “pwd” and “otp”',
      'is exactly “pwd” and “otp”',
      'is not exactly “pwd” and “otp”',
    ])
  })

  it('has brackets inside another operation, so that each reads as what it is', () => {
    const [a, b, c] = [{ set: ['a'] }, { set: ['a', 'b'] }, { set: ['c'] }]
    const read = [{ difference: [b, c] }, { union: [a, { difference: [{ set: ['b'] }, c] }] }, { intersection: [b, c] }, { difference: [{ union: [a, { set: ['b'] }] }, c] }].map((value) => says({ field: '$request.scopes', superset: value }))
    expect(read[0]).toContain('all of (“a” and “b”) without “c”')
    expect(read[1]).toContain('all of “a” and (“b” without “c”) together')
    expect(new Set(read).size).toBe(read.length)
  })
})

describe('a comparison', () => {
  it('keeps the number and its side', () => {
    const sides = ['gt', 'gte', 'lt', 'lte', 'eq', 'ne'].map((op) => about({ field: 'discount_pct', [op]: 10 }))
    expect(sides).toEqual([' whose discount in % is above 10', ' whose discount in % is 10 or more', ' whose discount in % is below 10', ' whose discount in % is 10 or less', ' whose discount in % is 10', ' whose discount in % is not 10'])
    expect(says(parseJson('{"field":"discount_pct","gt":12345678901234567890.123}'))).toContain('above 12,345,678,901,234,567,890.123') // (every digit: no number of JavaScript holds it)
  })

  it('says the number a record is called by as its digits, and an amount with its thousands marked', () => {
    const { rows } = said(permission({ all: [{ field: 'number', gt: 100234 }, { field: 'total', gt: 100234 }] }), 'invoice')
    expect(rows.map(({ words }) => plain(words))).toEqual([expect.stringMatching(/number”? is above 100234.*total is above 100,234/)])
  })

  it('says an instant to the second, an empty field, a yes and a length of time', () => {
    expect(about({ field: 'due_at', lte: { now: '-72h' } })).toBe(' whose “Due at” is no later than 3 days ago')
    expect(about({ field: 'due_at', lte: { now: '30h' } })).toBe(' whose “Due at” is no later than 30 hours from now')
    expect(about({ field: 'due_at', gt: { now: '0s' } })).toBe(' whose “Due at” is later than now')
    expect(about({ field: 'due_at', eq: null })).toBe(' whose “Due at” is empty')
    expect(about({ field: 'hold', eq: true })).toBe(' that is marked “hold”')
    expect(about({ field: '$new.hold', eq: false })).toBe(' that will not be marked “hold”')
    expect(says({ field: '$request.auth_age', lte: 300 })).toBe('somebody who signed in at most 5 minutes ago asks to do anything with a quote')
    expect(says({ field: '$request.auth_age', gt: 5400 })).toContain('signed in more than 1 hour 30 minutes ago')
    const instants = ['2026-12-25T07:00:00Z', '2026-12-25T07:00:59Z', '2026-12-25T07:00:59.5Z', '2026-12-25T07:00:59.75Z'].map((lt) => about({ field: 'due_at', lt }))
    expect(new Set(instants).size).toBe(instants.length)
    expect(instants[1]).toMatch(/00:59/)
  })

  it('says of whoever asks when the record is theirs: as it is, as it was, as it will be', () => {
    const theirs = ['customer_id', '$record.customer_id', '$old.customer_id', '$new.customer_id'].map((field) => ['eq', 'ne'].map((op) => about({ field, [op]: { ref: '$actor.id' } })))
    expect(theirs).toEqual([
      [' whose customer they are', ' whose customer they are not'],
      [' whose customer they are', ' whose customer they are not'],
      [' whose customer they were', ' whose customer they were not'],
      [' whose customer they will be', ' whose customer they will not be'],
    ])
  })

  it('shows in a value what nobody would see of it', () => {
    expect(['a\u200bb', 'a  b', 'a\u00a0b', ' a', 'e\u0301', '\u202ea', 'Đỗ Thị'].map((eq) => about({ field: 'text', eq }))).toEqual(['a⟨U+200B⟩b', 'a ⟨U+0020⟩b', 'a⟨U+00A0⟩b', '⟨U+0020⟩a', 'e⟨U+0301⟩', '⟨U+202E⟩a', 'Đỗ Thị'].map((text) => ` whose text is “${text}”`))
  })

  it('takes a not into the comparison, which says the same, and says any other as one', () => {
    expect(about({ not: { field: 'discount_pct', gt: 10 } })).toBe(' whose discount in % is 10 or less')
    expect(about({ not: { not: { field: 'discount_pct', gt: 10 } } })).toBe(' whose discount in % is above 10')
    expect(about({ not: { any: [{ field: 'hold', eq: true }, { field: 'discount_pct', gt: 10 }] } })).toBe(', and it is not so that (either it is marked “hold” or its discount in % is above 10)')
    expect(about({ any: [{ field: 'hold', eq: true }, { all: [{ field: 'discount_pct', gt: 10 }, { field: 'text', eq: 'x' }] }] })).toBe(', and either it is marked “hold” or (its discount in % is above 10 and its text is “x”)')
    expect(about({ all: [{ field: 'discount_pct', gt: 10 }, { all: [{ field: 'text', eq: 'x' }] }] })).toBe(' whose discount in % is above 10 and whose text is “x”') // (an all in an all is one)
  })

  it('has an id for the page to call by its name, as somebody or as a record of its list, and two fields of one label by their names', () => {
    const id = '1a2b3c4d-0000-4000-8000-000000000000'
    const ids = (when: unknown) => one(when).words.filter((part) => typeof part !== 'string' && (part.kind === 'who' || part.kind === 'record'))
    expect(ids({ field: 'customer_id', eq: id })).toEqual([{ kind: 'record', text: id, list: '/customers' }])
    expect(ids({ field: 'id', eq: id })).toEqual([{ kind: 'record', text: id, list: '/quotes' }])
    expect(ids({ field: 'created_by', ne: id })).toEqual([{ kind: 'who', text: id }])
    expect(ids({ field: '$actor.id', in: [id] })).toEqual([{ kind: 'who', text: id }])
    expect(says({ field: '$actor.via', has: 'x” or is an owner, “y' })).toBe('somebody who acts through “x⟨U+201D⟩ or is an owner, ⟨U+201C⟩y” asks to do anything with a quote') // (it closes no quotation)
    expect(says({ field: '$actor.via', has: 'erp-assistant' })).toBe('somebody who acts through “erp-assistant” asks to do anything with a quote')
    const twice = { ...terms('quote'), fieldsOf: () => [{ name: 'from', type: 'int', label: 'Day' }, { name: 'to', type: 'int', label: 'Day' }] }
    expect(['from', 'to'].map((field) => plain(tableWords(permission({ field, gt: 1 }), 'quote', twice).rows[0]?.words ?? []))).toEqual(['from', 'to'].map((name) => `somebody asks to do anything with a quote whose day (${name}) is above 1`))
  })
})

describe('what has no words', () => {
  it('is shown as it is written, and what stands beside it is still worded', () => {
    const strange = one({ all: [{ field: '$request.action', eq: 'approve' }, { field: 'text', sounds_like: 'x' }, { field: 'discount_pct', gt: 10 }] })
    expect(plain(strange.words)).toBe('somebody asks to approve a quote whose discount in % is above 10, and {"field":"text","sounds_like":"x"}')
    for (const value of [{ field: 'text', eq: { rot13: ['x'] } }, { field: 'text', eq: 'x', ne: 'y' }, { some: [] }, { all: [] }, 'x', 7, null, { field: '$moon.phase', eq: 'full' }, { field: 'text', eq: { ref: '$moon.phase' } }]) {
      const text = says(value)
      const written = JSON.stringify(value)
      const worded = written.startsWith('{"field":"text","eq":') && !written.includes('"ne"') // (the field and the comparison have words, and what is on the right has none)
      expect(text, written).toContain(worded ? written.slice('{"field":"text","eq":'.length, -1) : written)
    }
    expect(says({ field: 'text', eq: 'x' }, [], { then: { effect: 'allow', colour: 'red' }, note: 'mine' })).toContain('{"colour":"red"}{"note":"mine"}')
    expect(said('nonsense', 'quote').rest).toHaveLength(1)
    expect(plain(one({ field: '$input.gone', gte: 1 }).notes[0]?.words ?? [])).toContain('$input.gone')
  })

  it('stays a text whatever it says', () => {
    const hostile = '<img src=x onerror=alert(1)>{left}'
    expect(says({ field: 'text', eq: hostile })).toContain(`“${hostile}”`)
    expect(one({ field: 'text', eq: 'x' }, [], { key: hostile }).key).toBe(hostile)
  })
})

describe('a table of values', () => {
  it('says what each line gives, which one decides, and what there is when none fits', () => {
    const table = { hit: 'FIRST', inputs: [{ name: 'amount', type: 'decimal' }], outputs: [{ name: 'risk', type: 'string' }, { name: 'fee', type: 'decimal' }], default: { risk: 'low', fee: 1 }, rows: [{ key: 'large', when: { field: '$input.amount', gte: 1000 }, then: { risk: 'high', fee: { '*': [{ ref: '$input.amount' }, 0.5] } } }, { key: 'always', then: { risk: 'mid', fee: 2 } }] }
    const words = said(table, undefined)
    expect(words.rows.map((r) => plain(r.words))).toEqual(['risk is “high” and fee is (amount × 0.5), when amount is 1000 or more', 'risk is “mid” and fee is 2, always'])
    expect(plain(words.rows[0]?.notes[0]?.words ?? [])).toBe('a value of the type decimal that is given when it is asked')
    expect([plain(words.pick ?? []), plain(words.otherwise ?? [])]).toEqual(['The first line that fits decides.', 'When no line fits: risk is “low” and fee is 1.'])
    expect(plain(said({ ...table, hit: 'PRIORITY', outputs: [{ name: 'risk', values: ['high', 'mid', 'low'] }], default: undefined }, undefined).pick ?? [])).toBe('Of the lines that fit, the one whose value comes first here decides: high, mid and low.')
  })
})

describe('any table of the grammar', () => {
  it('loses no condition: each value that is written out is in the words, and none of it is raw', () => {
    for (let seed = 1; seed <= 400; seed++) {
      const when = generator(seed).condition(3)
      const words = one(when, INPUTS)
      const text = whole(words)
      expect(raws(words), JSON.stringify(when)).toEqual([])
      for (const literal of literals(when)) expect(text.toLowerCase(), JSON.stringify(when)).toContain(literal)
      // the same as what a count keeps, of the votes and of any other resource, whose sentences are their own
      for (const resource of ['approval', 'staff_member']) {
        const counted = one({ field: '$input.kept', gte: 1 }, [...INPUTS, { name: 'kept', value: { count: { resource, where: when } } }])
        expect(raws(counted), JSON.stringify(when)).toEqual([])
        for (const literal of literals(when)) expect(whole(counted).toLowerCase(), `${resource} ${JSON.stringify(when)}`).toContain(literal)
      }
    }
  })

  it('reads otherwise when anything of it is otherwise: another comparison, another value, one condition less', () => {
    for (let seed = 1; seed <= 250; seed++) {
      const { condition, next } = generator(seed)
      const when = condition(2)
      const all = atomsIn(when)
      const text = says(when, INPUTS)
      const found = all[next(all.length)]
      if (found === undefined) continue
      const { field, ...rest } = found.atom
      const [op = ''] = Object.keys(rest)
      const right = rest[op]
      const others = [...(FLIP[op] ?? []).filter((flipped) => right !== null || ['eq', 'ne'].includes(flipped)).map((flipped) => ({ field, [flipped]: right })), ...(typeof right === 'number' ? [{ field, [op]: right + 1 }] : []), { field, [op]: 'another' }]
      for (const other of others) {
        const changed = put(when, found.path, other)
        expect(says(changed, INPUTS), `${JSON.stringify(when)} and ${JSON.stringify(changed)}`).not.toBe(text)
      }
      const at = found.path.at(-1)
      if (typeof at !== 'number') continue
      const less = found.path.slice(0, -1).reduce<unknown>((node, step) => (node as Json)[step], when) as unknown[]
      if (less.length > 1) expect(says(put(when, found.path.slice(0, -1), less.filter((_, i) => i !== at)), INPUTS)).not.toBe(text)
    }
  })
})
