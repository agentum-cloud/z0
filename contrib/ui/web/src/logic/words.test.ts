// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The words of a rule are total and exact: every rule this repository ships is worded, nothing of a rule is left out, and two rules that differ do not
// read the same.
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import en from '../locales/en.json'
import { parseJson } from '../sdk'
import { spaced } from './fields'
import { type RowWords, type Terms, plain, tableWords } from './words'

type Json = Readonly<Record<string, unknown>>
const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value)

const ROOT = new URL('../../../../../', import.meta.url).pathname
/** Every file of JSON of the repository that is written, not made. */
function files(folder: string): string[] {
  return readdirSync(join(ROOT, folder), { withFileTypes: true }).flatMap((entry) => {
    if (['node_modules', 'dist', '__fixtures__', '.git'].includes(entry.name)) return []
    const path = join(folder, entry.name)
    return entry.isDirectory() ? files(path) : entry.name.endsWith('.json') && !entry.name.includes('schema') && !entry.name.includes('openapi') ? [path] : []
  })
}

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

const shipped = ['internal', 'examples', 'contrib', 'docs'].flatMap(files).flatMap((file) => tablesIn(parseJson(readFileSync(join(ROOT, file), 'utf8')), file))

const FIELDS = {
  quote: [{ name: 'status', type: 'string', options: ['draft', 'submitted', 'approved'] }, { name: 'discount_pct', type: 'int', label: 'Discount in %' }, { name: 'customer_id', type: 'ref', options: { href: '/customers', value: 'id' } }, { name: 'due_at', type: 'time' }, { name: 'text', type: 'string' }, { name: 'hold', type: 'bool' }],
}
const terms = (resource: string | undefined): Terms => ({
  one: resource === undefined ? undefined : spaced(resource),
  fieldsOf: (name) => (name === 'quote' ? FIELDS.quote : []),
  many: (name) => `${spaced(name)}s`,
})

const said = (table: unknown, resource: string | undefined) => tableWords(table, resource, terms(resource))
const whole = (row: RowWords): string => [plain(row.words), ...row.notes.map((note) => `${note.name}: ${plain(note.words)}`)].join('\n')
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

describe('a row of a permission', () => {
  it('says who asks to do what with which record, and when', () => {
    const inputs = [{ name: 'staff', value: { count: { resource: 'staff_member', where: { field: 'user_id', eq: { ref: '$actor.id' } } } } }]
    const approves = one({ all: [{ field: '$request.action', in: ['approve', 'reject'] }, { field: '$request.kind', eq: 'person' }, { not: { field: '$actor.via', intersects: { ref: '$actor.via' } } }, { field: '$input.staff', gte: 1 }] }, inputs)
    expect(plain(approves.words)).toBe('a person who acts in person, asks to approve or reject a quote, with at least 1 staff')
    expect(approves.notes.map(({ name, words }) => `${name}: ${plain(words)}`)).toEqual(['staff: how many staff members whose user is the one who asks'])
    expect(says({ all: [{ field: '$request.action', in: ['update', 'patch'] }, { field: '$old.status', ne: 'draft' }] })).toBe('somebody asks to change a quote whose status was not Draft')
    expect(says({ all: [{ field: '$request.action', in: ['get', 'list'] }, { field: '$actor.owner', eq: true }] })).toBe('somebody who is an owner of the app, asks to read a quote')
    expect(says({ all: [{ field: '$request.action', eq: 'approve' }, { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }, { ref: '$actor.via' }] } }] })).toBe('somebody who wrote it (or acts through an agent that did), asks to approve a quote')
    expect(says({ all: [{ field: '$request.handler', eq: 'identity' }, { field: '$request.kind', eq: 'person' }, { field: '$request.action', eq: 'get' }, { field: 'id', eq: { ref: '$actor.id' } }] })).toBe('a person who asks through the module “identity”, asks to open a quote that is their own record')
    expect(says(undefined)).toBe('somebody asks for anything with a quote')
    expect(says({ field: '$request.action', eq: 'get' }, [], { anonymous: true, then: { effect: 'allow', fields: ['status', 'discount_pct'] } })).toBe('somebody asks to open a quote, and so may a visitor who has not signed in, with these fields alone: status and discount in %')
  })

  it('says of the votes how many it wants, once, though a request with none is written apart', () => {
    const inputs = [{ name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }, { not: { field: 'created_by', intersects: { ref: '$request.writers' } } }] } } } }]
    const lacks = (n: number) => ({ all: [{ field: '$request.action', eq: 'approve' }, { field: 'discount_pct', gt: 10 }, { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: n }] }] })
    const needs = one(lacks(1), inputs)
    expect(plain(needs.words)).toBe('somebody asks to approve a quote whose discount in % is above 10, with fewer than 1 votes')
    expect(plain(needs.notes[0]?.words ?? [])).toBe('how many votes on the request for it, that approve, by somebody who neither asked for it nor wrote what it names, by somebody who did not write the record')
    expect(says(lacks(0), inputs)).toContain('either the one who asks has asked nobody to approve it or with fewer than 0 votes') // (fewer than none is never so: the two are not one)
    expect(says({ any: [{ field: '$request.approval_request', eq: null }, { field: '$input.staff', lt: 1 }] }, [{ name: 'staff', value: { count: { resource: 'staff_member' } } }])).toContain('has asked nobody to approve it')
  })
})

describe('a comparison', () => {
  it('keeps the number and its side', () => {
    const sides = ['gt', 'gte', 'lt', 'lte', 'eq', 'ne'].map((op) => about({ field: 'discount_pct', [op]: 10 }))
    expect(sides).toEqual([' whose discount in % is above 10', ' whose discount in % is 10 or more', ' whose discount in % is below 10', ' whose discount in % is 10 or less', ' whose discount in % is 10', ' whose discount in % is not 10'])
    expect(says(parseJson('{"field":"discount_pct","gt":12345678901234567890.123}'))).toContain('above 12345678901234567890.123')
  })

  it('says an instant, an empty field, a yes and a length of time', () => {
    expect(about({ field: 'due_at', lte: { now: '-72h' } })).toBe(' whose due at is at or before 3 days of 24 hours ago')
    expect(about({ field: 'due_at', lte: { now: '30h' } })).toBe(' whose due at is at or before 30 hours from now')
    expect(about({ field: 'due_at', gt: { now: '0s' } })).toBe(' whose due at is after now')
    expect(about({ field: 'due_at', eq: null })).toBe(' whose due at is empty')
    expect(about({ field: 'hold', eq: true })).toBe(' whose hold is yes')
    expect(says({ field: '$request.auth_age', lte: 300 })).toBe('somebody who signed in at most 5 minutes ago, asks for anything with a quote')
    expect(says({ field: '$request.auth_age', gt: 5400 })).toContain('signed in more than 1 hour 30 minutes ago')
  })

  it('takes a not into the comparison, which says the same, and says any other as one', () => {
    expect(about({ not: { field: 'discount_pct', gt: 10 } })).toBe(' whose discount in % is 10 or less')
    expect(about({ not: { not: { field: 'discount_pct', gt: 10 } } })).toBe(' whose discount in % is above 10')
    expect(about({ not: { any: [{ field: 'hold', eq: true }, { field: 'discount_pct', gt: 10 }] } })).toBe(', and it is not so that (either its hold is yes or its discount in % is above 10)')
    expect(about({ any: [{ field: 'hold', eq: true }, { all: [{ field: 'discount_pct', gt: 10 }, { field: 'text', eq: 'x' }] }] })).toBe(', and either its hold is yes or (its discount in % is above 10 and its text is “x”)')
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

// A generated table of the grammar: conditions of every shape, by a seed, so that a failure can be made again.
function generator(seed: number) {
  let state = seed
  const next = (n: number): number => {
    state = (state * 1_103_515_245 + 12_345) % 2_147_483_648
    return state % n
  }
  const pick = <T>(from: readonly T[]): T => from[next(from.length)] as T
  let count = 0
  /** Another number and another text each time, so that each can be looked for. */
  const number = () => 1000 + ++count
  const text = () => `word${String(++count)}`
  const scalar = (): unknown => pick([number, text, () => ({ now: `-${String(1 + next(90))}h` }), () => ({ ref: '$record.text' }), () => ({ '+': [number(), { ref: '$input.n' }] }), () => ({ round: [{ ref: '$input.n' }, 2] }), () => ({ max: [number(), number()] })])()
  const set = (): unknown => pick([() => ({ set: [text(), text()] }), () => ({ union: [{ set: [text()] }, { ref: '$actor.via' }] }), () => ({ ref: '$request.writers' })])()
  const atom = (): Json => {
    const field = pick(['id', 'verdict', 'discount_pct', 'text', '$old.text', '$new.text', '$record.text', '$input.n', '$input.sum', '$request.at', 'created_by', '$request.handler', '$actor.id'])
    return pick([() => ({ field, [pick(['eq', 'ne', 'gt', 'gte', 'lt', 'lte'])]: scalar() }), () => ({ field, [pick(['in', 'not_in'])]: [text(), text(), number()] }), () => ({ field, [pick(['eq', 'ne'])]: null }), () => ({ field: pick(['$request.writers', '$actor.via', 'created_via']), [pick(['intersects', 'subset', 'superset'])]: set() }), () => ({ field: '$request.scopes', [pick(['has', 'lacks'])]: text() })])()
  }
  const condition = (depth: number): Json => (depth === 0 || next(3) === 0 ? atom() : pick([() => ({ all: Array.from({ length: 1 + next(3) }, () => condition(depth - 1)) }), () => ({ any: Array.from({ length: 1 + next(3) }, () => condition(depth - 1)) }), () => ({ not: condition(depth - 1) })])())
  return { condition, next }
}

const INPUTS = [{ name: 'n', value: { count: { resource: 'staff_member' } } }, { name: 'sum', value: { sum: { resource: 'invoice_line', field: 'amount', where: { field: 'quote_id', eq: { ref: '$record.id' } } } } }]

/** The comparisons of a condition, each with the way to it. */
function atomsIn(node: unknown, path: readonly (string | number)[] = []): { readonly path: readonly (string | number)[]; readonly atom: Json }[] {
  if (Array.isArray(node)) return node.flatMap((item, i) => atomsIn(item, [...path, i]))
  if (!isObject(node)) return []
  if ('field' in node) return [{ path, atom: node }]
  return Object.entries(node).flatMap(([name, value]) => atomsIn(value, [...path, name]))
}
function put(node: unknown, [step, ...more]: readonly (string | number)[], value: unknown): unknown {
  if (step === undefined) return value
  if (Array.isArray(node)) return node.map((item, i) => (i === step ? put(item, more, value) : item) as unknown)
  return isObject(node) ? { ...node, [step]: put(node[step], more, value) } : node
}

const FLIP: Readonly<Record<string, readonly string[]>> = { eq: ['ne'], ne: ['eq'], gt: ['gte', 'lt', 'lte'], gte: ['gt', 'lt', 'lte'], lt: ['gt', 'gte', 'lte'], lte: ['gt', 'gte', 'lt'], in: ['not_in'], not_in: ['in'], has: ['lacks'], lacks: ['has'], intersects: ['subset', 'superset'], subset: ['intersects', 'superset'], superset: ['intersects', 'subset'] }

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
