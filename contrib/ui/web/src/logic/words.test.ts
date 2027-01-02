// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// What is drawn of a rule is all of it: of every rule that this repository ships, and of trees made from the grammar, the page is read back (__fixtures__/reader.ts) and says the tree
// that is written, each comparison and each value once and in its order; and two rules that differ in one place are not drawn alike.
import { describe, expect, it } from 'vitest'
import { FLIP, INPUTS, type Json, atomsIn, generator, isObject, put } from '../__fixtures__/grammar'
import { type Labels, pageOf, readBack, walked } from '../__fixtures__/reader'
import { documents } from '../__fixtures__/shipped'
import { parseJson } from '../sdk'
import { cellsOf, piecesOf } from './cells'
import { spaced, words as titled } from './fields'
import { type Drawn, type RowWords, type Terms, actionNames, calledDrawn, calledIn, headOf, inputDrawn, placeIn, plain, tableWords, treeOf, wordsIn } from './words'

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
  staff: [{ name: 'user_id', type: 'ref', options: { href: '/users', value: 'id' } }, { name: 'position', type: 'string', options: ['manager', 'clerk', 'trainee'] }, { name: 'level', type: 'int' }, { name: 'active', type: 'bool' }],
  invoice: [{ name: 'number', type: 'int', title: true }, { name: 'total', type: 'int' }],
}
const terms = (resource: string | undefined): Terms => ({
  one: resource === undefined ? undefined : spaced(resource),
  oneOf: spaced,
  fieldsOf: (name) => (name === 'quote' || name === 'invoice' || name === 'staff' ? FIELDS[name] : []),
  many: (name) => `${spaced(name)}s`,
  listOf: (name) => `/${name}s`,
  at: (path) => path.slice(1, -1),
  acts: (name) => name === 'user',
})

const said = (table: unknown, resource: string | undefined) => tableWords(table, resource, terms(resource))

const STAMPS: Readonly<Record<string, string>> = { id: 'Id', version: 'Version', created_at: 'Creation time', updated_at: 'Last change', created_by: 'Maker', updated_by: 'Last writer', created_kind: 'Kind of maker', created_via: 'Maker’s agent' }
const SLOTS: Readonly<Record<string, string>> = {
  '$actor.id': 'The one who asks', '$actor.via': 'The agents and apps they act through', '$actor.owner': 'Owner of the app', '$actor.present': 'Signed in', '$request.writers': 'Those who wrote it', '$request.at': 'The time of asking', '$request.kind': 'The kind of the one who asks',
  '$request.action': 'What is asked', '$request.token': 'The kind of their sign-in', '$request.handler': 'The module that asks', '$request.scopes': 'The scopes they hold', '$request.auth_age': 'Time since they signed in', '$request.amr': 'The ways they proved who they are',
  '$request.approval_request': 'The request for approval that is cited', '$request.anonymous': 'Visitor',
}
const KINDS: Readonly<Record<string, string>> = { person: 'a person', agent: 'an AI', service: 'a program', unknown: 'a caller of an unknown kind' }
const TOKENS: Readonly<Record<string, string>> = { session: 'a session of the app', access: 'an access token', key: 'an API key', oauth: 'a connected app', delegation: 'a delegation', run: 'the run of a flow' }
/** What the documents of these tests call things, worked out here by itself. `of`: the resource whose fields a bare name is. */
function labelsOf(resource: string, of = resource): Labels {
  const fieldOf = (from: string, name: string) => terms(from).fieldsOf(from).find((one) => one.name === name)
  const field = (from: string, name: string) => STAMPS[name] ?? fieldOf(from, name)?.label ?? titled(name.replace(/_id$/, ''))
  return {
    name(path) {
      const at = path.lastIndexOf('.')
      const [slot, name] = [path.slice(0, Math.max(at, 0)), path.slice(at + 1)]
      if (slot === '') return field(of, name)
      if (slot === '$old' || slot === '$new') return `${field(resource, name)} ${slot === '$old' ? 'before' : 'after'}`
      if (slot === '$record') return name === 'id' ? `This ${spaced(resource)}` : `This ${spaced(resource)} · ${field(resource, name)}`
      return slot === '$input' ? { input: spaced(name) } : SLOTS[path]
    },
    word(path, value) {
      const [slot, name = ''] = path.startsWith('$') ? path.split('.') : ['', path]
      if (path === '$request.kind' || name === 'created_kind') return KINDS[value]
      if (path === '$request.token') return TOKENS[value]
      if (path === '$request.action') return actionNames([value])[0]
      const options: readonly string[] = ['', '$old', '$new', '$record'].includes(slot ?? '') ? ((fieldOf(slot === '' ? of : resource, name) as { readonly options?: readonly string[] } | undefined)?.options ?? []) : []
      return options.includes(value) ? titled(value) : undefined
    },
  }
}
const READS: Readonly<Record<string, string>> = { count: 'Count', sum: 'Sum', min: 'Lowest', max: 'Highest', mean: 'Average', median: 'Middle value', values: 'Every value', path: 'Chain of records' }
const MEMBERS: Readonly<Record<string, string>> = { resource: 'List', where: 'Only those', field: 'Field', edge: 'By the field', key: 'Named by', down: 'Downwards', from: 'Beginning at' }
/** What an input is, as it is written. */
function walkedInput(value: unknown, resource: string): unknown {
  const [does, of] = (isObject(value) ? Object.entries(value)[0] : undefined) ?? ['', undefined]
  if (isObject(value) && 'type' in value) return [['Given, of the type', { word: value['type'] }]]
  if (READS[does] === undefined || !isObject(of)) return (walked({ field: 'text', eq: value }, labelsOf(resource)) as Json)['eq']
  const from = String(of['resource'])
  return [['Works out', { word: READS[does] }], ...Object.entries(of).map(([name, is]) => [MEMBERS[name], name === 'where' ? walked(is, labelsOf(resource, from)) : name === 'resource' ? { word: `${spaced(from)}s` } : ['field', 'edge', 'key'].includes(name) ? { word: labelsOf(resource, from).name(String(is)) } : (walked({ field: 'text', eq: is }, labelsOf(resource)) as Json)['eq']])]
}
/** What is there, for a page to be made of it. */
const there = (of: Drawn | undefined): Drawn => of ?? expect.fail('nothing is drawn')
const back = (of: Drawn | undefined): unknown => (of === undefined ? undefined : readBack(pageOf(of)))

const row = (when: unknown, more: object = {}) => ({ key: 'a-row', when, then: { effect: 'allow' }, ...more })
const permission = (when: unknown, inputs: readonly object[] = [], more: object = {}) => ({ hit: 'PRIORITY', inputs, outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [row(when, more)] })
const one = (when: unknown, inputs?: readonly object[], more?: object): RowWords => {
  const [first] = said(permission(when, inputs, more), 'quote').rows
  if (first === undefined) throw new Error('no row')
  return first
}
/** All that the page shows of a condition. */
const text = (when: unknown, inputs?: readonly object[]): string => { const { when: tree } = one(when, inputs); return tree === undefined ? '' : pageOf(tree).textContent }
/** The page as it is marked too: two things that differ in a mark alone are not alike. */
const look = (when: unknown, inputs?: readonly object[]): string => { const { when: tree } = one(when, inputs); return tree === undefined ? '' : pageOf(tree).innerHTML }

describe('the rules this repository ships', () => {
  it('are found', () => {
    expect(shipped.length).toBeGreaterThan(80)
    expect(shipped.some(({ name }) => name.includes('decisions.json decisions-access'))).toBe(true)
  })

  it.each(shipped)('are drawn whole: $name', ({ resource, table }) => {
    const { rows, rest, pick, otherwise } = said(table, resource)
    const written = table['rows'] as Json[]
    expect(rows.map(({ key }) => key)).toEqual(written.map(({ key }) => key))
    expect(rest).toEqual([])
    const inputs = new Map((Array.isArray(table['inputs']) ? (table['inputs'] as Json[]) : []).map((input) => [String(input['name']), 'type' in input ? input : input['value']]))
    for (const [i, drawn] of rows.entries()) {
      const { when, then } = written[i] ?? {}
      expect(back(drawn.when), drawn.key).toEqual(when === undefined ? undefined : walked(when, labelsOf(resource ?? '')))
      // each input that the line reads stands once beside it, whole
      for (const note of drawn.notes) expect(back(note.drawn), `${drawn.key} ${note.name}`).toEqual(walkedInput(inputs.get(note.name), resource ?? ''))
      expect(new Set(drawn.notes.map(({ name }) => name)).size).toBe(drawn.notes.length)
      const read = new Set<string>()
      const visit = (node: unknown) => { for (const [, name = ''] of JSON.stringify(node ?? null).matchAll(/"\$input\.(\w+)"/g)) if (!read.has(name)) { read.add(name); visit(inputs.get(name)) } }
      visit([when, resource === undefined ? then : null])
      expect(new Set(drawn.notes.map(({ name }) => name))).toEqual(read)
      if (resource === undefined) expect(back(drawn.gives), drawn.key).toEqual(Object.entries(then as Json).map(([name, value]) => [titled(name), (walked({ field: 'text', eq: value }, labelsOf('')) as Json)['eq']]))
    }
    expect([pick, otherwise].map((of) => of === undefined)).toEqual([resource !== undefined, resource !== undefined])
  })
})

/** A page of each part of a card that has several, as of the comparison it is. */
function partsOf(page: Element): readonly Element[] {
  const parts: HTMLElement[] = []
  const begin = () => { const [part, is] = [document.createElement('div'), document.createElement('span')]; is.dataset['is'] = ''; part.append(is); parts.push(part); return is }
  let now = begin()
  for (const node of page.childNodes) {
    const [first, ...more] = node.nodeType === Node.TEXT_NODE ? (node.textContent ?? '').split(' · ') : []
    now.append(first ?? node.cloneNode(true))
    for (const text_ of more) { now = begin(); now.append(text_) }
  }
  return parts
}

describe('the short words of a cell', () => {
  const people = (...only: readonly unknown[]) => ({ name: 'people', value: { count: { resource: 'staff', where: { all: [{ field: 'user_id', eq: { ref: '$actor.id' } }, ...only] } } } })
  const VOTES = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { not: { field: 'by_author', eq: true } }] } } } }
  const [BOB, KIM] = ['1a2b3c4d-0000-4000-8000-000000000000', '2a2b3c4d-0000-4000-8000-000000000000']
  /** What each tag of a line says, against the condition in its place as it is written. */
  const check = (table: unknown, i: number, resource: string) => {
    const place = placeIn(table, resource, terms(resource))
    const tags = new Map(Object.values(cellsOf(table, i, place)).flat().map((tag) => [tag.key, tag]))
    const inputs = new Map((((table as Json)['inputs'] ?? []) as readonly Json[]).map((one_) => [String(one_['name']), one_['value']]))
    const labels = labelsOf(resource)
    for (const { at, node, is } of piecesOf(table, i)) {
      if (is === 'acts' || is === 'open' || is === 'except' || JSON.stringify(node).includes('{"flow":')) continue
      const tag = tags.get(at) ?? expect.fail(at)
      const [page, what] = [pageOf(tag.says), JSON.stringify([node, [...inputs.values()]])]
      const words_ = page.textContent
      const meant = walked(node, labels) as Json
      if (tag.full !== undefined) expect(back(tag.full), what).toEqual(meant)
      if (is === 'advanced') expect(words_, what).toBe('any' in meant || 'none' in meant || 'all' in meant ? `${'any' in meant ? 'Any' : 'none' in meant ? 'None' : 'All'} of ${String((Object.values(meant)[0] as unknown[]).length)}` : 'Advanced')
      else if (is === 'card') {
        const [kept = words_, none] = words_.split(/, or none$/)
        const others = (node as { readonly any?: readonly unknown[] }).any?.filter((one_) => (walked(one_, labels) as Json)['eq'] !== null) ?? []
        // (that a comparison is read back from its page is asked above, of every one)
        expect(none === undefined ? [back(tag.says)] : others.map((one_) => pageOf(treeOf(place, one_)).textContent), what).toEqual([none === undefined ? meant : kept])
      } else if (is === 'yes') expect(words_, what).toMatch(new RegExp(`^${/"(?:lt|gte)":(\d+)/.exec(JSON.stringify(node))?.[1] ?? '?'} yes(es)?$`))
      else if (is === 'subject' && words_.startsWith('People in ')) {
        const { resource: of, where } = (inputs.get(/\$input\.(\w+)/.exec(JSON.stringify(node))?.[1] ?? '') as { count: { resource: string; where: Json } }).count
        const all = (Array.isArray(where['all']) ? (where['all'] as unknown[]) : [where]).filter((one_) => !JSON.stringify(one_).includes('"$actor.id"') && !/"user_id","ne":null/.test(JSON.stringify(one_)))
        const [, ...only] = partsOf(page)
        if (of === 'staff') expect(only.map(readBack), what).toEqual(all.map((one_) => walked(one_, labelsOf(resource, 'staff'))))
        else expect(only.filter((one_) => !one_.textContent.startsWith('by ')).length, what).toBe(all.length)
      } else if (meant['field'] === SLOTS['$actor.id'] && /[0-9a-f-]{36}/.test(JSON.stringify(node))) {
        const isOut = 'ne' in meant || 'not_in' in meant
        expect([isOut, words_.replace(/^Except: /, '').split(/, | or /)], what).toEqual([words_.startsWith('Except: '), (JSON.stringify(node).match(/[0-9a-f-]{36}/g) ?? []).map((id) => `#${id}`)])
      } else if (meant['field'] === SLOTS['$actor.owner']) expect(words_, what).toBe(('eq' in meant) === (Object.values(meant)[1] === true) ? 'Owners' : 'But no owner')
    }
  }
  it('of a list, a yes and a card say what is written, with a “not” at every place', () => {
    for (let seed = 1; seed <= 1500; seed++) {
      const { next, pick } = generator(seed)
      const not = (node: unknown): unknown => (next(3) === 0 ? { not: next(4) === 0 ? { not: node } : node } : node)
      const filter = () => not(pick([{ field: 'position', [pick(['eq', 'ne'])]: pick(['manager', 'trainee']) }, { field: 'position', [pick(['in', 'not_in'])]: pick([['manager', 'clerk'], ['trainee']]) }, { field: 'level', [pick(['eq', 'ne', 'gt', 'gte', 'lt', 'lte'])]: next(9) }, { field: 'active', eq: pick([true, false]) }, { field: 'level', [pick(['eq', 'ne'])]: null }]))
      const amount = () => not({ field: pick(['discount_pct', '$old.discount_pct', '$new.discount_pct']), [pick(['eq', 'ne', 'gt', 'lte'])]: next(50) })
      const loose = { field: 'discount_pct', gt: next(50) }
      const when = { all: [
        pick([{ field: '$input.people', gte: 1 }, { not: { field: '$input.people', lt: 1 } }, not({ field: '$actor.id', in: [BOB, KIM] }), not({ field: '$actor.owner', eq: pick([true, false]) })]), not({ field: '$actor.id', eq: BOB }),
        pick([{ any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 2 }] }, { any: [{ not: { field: '$input.votes', gte: 3 } }, { not: { field: '$request.approval_request', ne: null } }] }]),
        amount(), { any: [not(loose), { field: 'discount_pct', eq: null }] }, not({ [pick(['any', 'all'])]: [amount(), not({ field: 'status', in: ['draft', 'approved'] })] }),
      ] }
      check({ inputs: [people(...Array.from({ length: next(3) }, filter)), VOTES], rows: [{ key: 'a-row', when, then: { effect: pick(['allow', 'deny']) } }] }, 0, 'quote')
    }
  }, 60_000)
  it('say what is written in every permission that this repository ships', () => {
    for (const { resource, table } of shipped) if (resource !== undefined) for (const [i] of (table['rows'] as unknown[]).entries()) check(table, i, resource)
  })
})

const count = (name: string, resource: string, ...parts: readonly unknown[]) => ({ name, value: { count: { resource, ...(parts.length === 0 ? {} : { where: parts.length === 1 ? parts[0] : { all: parts } }) } } })

describe('a tree of the grammar', () => {
  it('is read back from its page as it is written: every comparison, every group, every value, in its order', () => {
    for (let seed = 1; seed <= 500; seed++) {
      const when = generator(seed).condition(3)
      const drawn = one(when, INPUTS)
      expect(back(drawn.when), JSON.stringify(when)).toEqual(walked(when, labelsOf('quote')))
      for (const note of drawn.notes) expect(back(note.drawn), JSON.stringify(when)).toEqual(walkedInput(INPUTS.find(({ name }) => name === note.name)?.value, 'quote'))
      // the same as what a count keeps
      for (const resource of ['approval', 'staff_member']) expect(back(inputDrawn(placeIn(permission(when, INPUTS), 'quote', terms('quote')), { count: { resource, where: when } })), JSON.stringify(when)).toEqual(walkedInput({ count: { resource, where: when } }, 'quote'))
    }
  }, 60_000)

  it('looks otherwise when anything of it is otherwise: another comparison, another value, one condition less, another group', () => {
    for (let seed = 1; seed <= 300; seed++) {
      const { condition, next } = generator(seed)
      const when = condition(3)
      const all = atomsIn(when)
      const before = look(when, INPUTS)
      const found = all[next(all.length)]
      if (found === undefined) continue
      const { field, ...rest } = found.atom
      const [op = ''] = Object.keys(rest)
      const right = rest[op]
      const isSame = (other: unknown) => JSON.stringify(other) === JSON.stringify(right)
      const others = [...(FLIP[op] ?? []).filter((flipped) => right !== null || ['eq', 'ne'].includes(flipped)).map((flipped) => ({ field, [flipped]: right })), ...(typeof right === 'number' ? [{ field, [op]: right + 1 }, { field, [op]: String(right) }] : []), ...['another', null, true, 7, { ref: '$old.text' }, { ref: '$new.text' }, { ref: '$record.text' }, { now: '1h' }].filter((other) => !isSame(other) && (other !== null || op === 'eq' || op === 'ne')).map((other) => ({ field, [op]: other })), ...['$old.verdict', '$new.verdict', 'verdict'].filter((other) => other !== field).map((other) => ({ field: other, [op]: right }))]
      for (const other of others) {
        const changed = put(when, found.path, other)
        expect(look(changed, INPUTS), `${JSON.stringify(when)} and ${JSON.stringify(changed)}`).not.toBe(before)
      }
      for (const [i, step] of found.path.entries()) {
        if (step !== 'all' && step !== 'any') continue
        const at = found.path.slice(0, i)
        const group = at.reduce<unknown>((node, one_) => (node as Json)[one_], when) as Json
        expect(look(put(when, at, { [step === 'all' ? 'any' : 'all']: group[step] }), INPUTS), JSON.stringify(when)).not.toBe(before)
        const of = group[step] as unknown[]
        if (of.length > 1) expect(look(put(when, at, { [step]: of.slice(1) }), INPUTS), JSON.stringify(when)).not.toBe(before)
      }
    }
  }, 60_000)

  it('has the brackets and the order of a formula', () => {
    const [a, b] = [{ ref: '$record.total' }, { ref: '$record.floor' }]
    const all = [{ '-': [{ '-': [a, b] }, 1] }, { '-': [a, { '-': [b, 1] }] }, { '-': [{ '-': [b, a] }, 1] }, { '*': [{ '+': [a, 1] }, 2] }, { '+': [a, { '*': [1, 2] }] }, { min: [a, b] }, { max: [a, b] }, { max: [b, a] }, { round: [{ '/': [a, 3] }, 2] }]
    const drawn = all.map((gt) => text({ field: 'discount_pct', gt }))
    expect(drawn[0]).toBe('Discount in % > This quote · Total − This quote · Floor − 1')
    expect(drawn[1]).toBe('Discount in % > This quote · Total − (This quote · Floor − 1)')
    expect(drawn[8]).toBe('Discount in % > round(This quote · Total ÷ 3, 2)')
    expect(text({ field: 'text', eq: { concat: ['a', ' b'] } })).toContain('“ b”')
    expect(new Set(drawn).size).toBe(all.length)
    for (const gt of all) expect(back(one({ field: 'discount_pct', gt }).when)).toEqual(walked({ field: 'discount_pct', gt }, labelsOf('quote')))
  })

  it('has the brackets of a set, and a list apart from one value', () => {
    const all = [{ difference: [{ set: ['a', 'b'] }, { set: ['c'] }] }, { union: [{ set: ['a'] }, { difference: [{ set: ['b'] }, { set: ['c'] }] }] }, { difference: [{ union: [{ set: ['a'] }, { set: ['b'] }] }, { set: ['c'] }] }, { set: ['a', 'b'] }, { set: [] }]
    const drawn = all.map((superset) => text({ field: '$request.scopes', superset }))
    expect(drawn).toEqual(['difference((“a”, “b”), (“c”))', 'union((“a”), difference((“b”), (“c”)))', 'difference(union((“a”), (“b”)), (“c”))', '(“a”, “b”)', 'an empty list'].map((set) => `The scopes they hold: includes all of ${set}`))
    expect([{ eq: 'x' }, { in: ['x'] }, { in: ['x', 'y'] }, { not_in: ['x'] }, { not_in: ['x', 'y'] }, { in: [] }].map((way) => text({ field: 'text', ...way }))).toEqual(['Text: “x”', 'Text: one of “x”', 'Text: “x” or “y”', 'Text: none of “x”', 'Text: none of “x” or “y”', 'Text: one of an empty list'])
  })
})

describe('a group', () => {
  const [hold, large, x] = [{ field: 'hold', eq: true }, { field: 'discount_pct', gt: 10 }, { field: 'text', eq: 'x' }]
  it('has its name, its members in it, and the end of it', () => {
    const page = pageOf(there(one({ any: [hold, { all: [large, { not: { any: [x, hold] } }] }, x] }).when))
    const [any, all, none] = [...page.querySelectorAll('fieldset')]
    expect([any, all, none].map((of) => of?.querySelector(`[id="${of.getAttribute('aria-labelledby') ?? ''}"]`)?.textContent)).toEqual(['Any of these', 'All of these', 'None of these'])
    expect([all?.parentElement?.closest('fieldset') === any, none?.parentElement?.closest('fieldset') === all]).toEqual([true, true])
    expect(any?.querySelectorAll(':scope > ul > li')).toHaveLength(3)
  })
  it('is taken apart from the other way round of a comparison, and a not over a not is none', () => {
    expect(text({ not: large })).toBe('Discount in % ≤ 10')
    expect(text({ not: { not: large } })).toBe('Discount in % > 10')
    expect(back(one({ not: { all: [large, x] } }).when)).toEqual(walked({ not: { all: [large, x] } }, labelsOf('quote')))
    expect(look({ not: { all: [large, x] } })).not.toBe(look({ not: { any: [large, x] } }))
  })
  it('is called by its kind and how many it has, and a comparison by its field, how it is compared and its value', () => {
    const place = placeIn({}, 'quote', terms('quote'))
    expect([{ any: [hold, x] }, { not: { any: [hold] } }, large, { field: '$new.status', ne: 'approved' }].map((node) => calledDrawn(treeOf(place, node)))).toEqual(['Any of these (2)', 'None of these (1)', 'Discount in % > 10', 'Status after: not Approved'])
  })
})

describe('a value', () => {
  it('keeps its number and its side', () => {
    expect(['gt', 'gte', 'lt', 'lte', 'eq', 'ne'].map((op) => text({ field: 'discount_pct', [op]: 10 }))).toEqual(['>', '≥', '<', '≤', ':', ': not'].map((sign) => `Discount in %${sign.startsWith(':') ? '' : ' '}${sign} 10`))
    expect(text(parseJson('{"field":"discount_pct","gt":12345678901234567890.123}'))).toContain('> 12,345,678,901,234,567,890.123') // (every digit: no number of JavaScript holds it)
  })
  it('is the number a record is called by as its digits, and an amount with its thousands marked', () => {
    const [drawn] = said(permission({ all: [{ field: 'number', gt: 100234 }, { field: 'total', gt: 100234 }] }), 'invoice').rows
    expect(pageOf(there(drawn?.when)).textContent).toBe('All of theseNumber > 100234Total > 100,234')
  })
  it('is an instant to the second, nothing, a yes and a length of time', () => {
    expect([{ lte: { now: '-72h' } }, { lte: { now: '30h' } }, { gt: { now: '0s' } }, { eq: null }, { ne: null }].map((way) => text({ field: 'due_at', ...way }))).toEqual(['Due at ≤ 3 days ago', 'Due at ≤ 30 hours from now', 'Due at > now', 'Due at: empty', 'Due at: not empty'])
    expect([text({ field: 'hold', eq: true }), text({ field: '$new.hold', eq: false }), text({ field: '$request.auth_age', gt: 5400 })]).toEqual(['Hold: yes', 'Hold after: no', 'Time since they signed in > 1 hour 30 minutes'])
    const instants = ['2026-12-25T07:00:00Z', '2026-12-25T07:00:59Z', '2026-12-25T07:00:59.5Z', '2026-12-25T07:00:59.75Z'].map((lt) => text({ field: 'due_at', lt }))
    expect(new Set(instants).size).toBe(instants.length)
    expect(instants[1]).toMatch(/00:59/)
  })
  it('shows what nobody would see of it', () => {
    expect(['a\u200bb', 'a  b', 'a\u00a0b', ' a', 'e\u0301', '\u202ea', 'Đỗ Thị'].map((eq) => text({ field: 'text', eq }))).toEqual(['a⟨U+200B⟩b', 'a ⟨U+0020⟩b', 'a⟨U+00A0⟩b', '⟨U+0020⟩a', 'e⟨U+0301⟩', '⟨U+202E⟩a', 'Đỗ Thị'].map((of) => `Text: “${of}”`))
  })
  it('is an id for the page to call by its name, as somebody or as a record of its list, and two fields of one label have their names', () => {
    const id = '1a2b3c4d-0000-4000-8000-000000000000'
    const ids = (when: unknown) => wordsIn(one(when).when).filter((part) => typeof part !== 'string' && (part.kind === 'who' || part.kind === 'record'))
    expect(ids({ field: 'customer_id', eq: id })).toEqual([{ kind: 'record', text: id, list: '/customers' }])
    expect(ids({ field: 'id', eq: id })).toEqual([{ kind: 'record', text: id, list: '/quotes' }])
    expect(ids({ field: 'created_by', ne: id })).toEqual([{ kind: 'who', text: id }])
    expect(ids({ field: '$actor.id', in: [id] })).toEqual([{ kind: 'who', text: id }])
    expect(text({ field: '$actor.via', has: 'x” or is an owner, “y' })).toContain('“x⟨U+201D⟩ or is an owner, ⟨U+201C⟩y”') // (it closes no quotation)
    const twice = { ...terms('quote'), fieldsOf: () => [{ name: 'from', type: 'int', label: 'Day' }, { name: 'to', type: 'int', label: 'Day' }] }
    expect(['from', 'to'].map((field) => plain(wordsIn(tableWords(permission({ field, gt: 1 }), 'quote', twice).rows[0]?.when)))).toEqual(['Day (from) > 1', 'Day (to) > 1'])
  })
})

describe('what has no form here', () => {
  it('is drawn as it is written, and what stands beside it as ever', () => {
    expect(text({ all: [{ field: 'text', sounds_like: 'x' }, { field: 'discount_pct', gt: 10 }] })).toBe('All of these{"field":"text","sounds_like":"x"}Discount in % > 10')
    for (const value of [{ field: 'text', eq: 'x', ne: 'y' }, { some: [] }, { all: [] }, 'x', 7, null, { not: 'x' }]) expect(text(value), JSON.stringify(value)).toContain(JSON.stringify(isObject(value) && 'not' in value ? value.not : value))
    expect([{ field: 'text', eq: { rot13: ['x'] } }, { field: '$moon.phase', eq: 'full' }, { field: 'text', eq: { ref: '$moon.phase' } }].map((value) => text(value))).toEqual(['Text: {"rot13":["x"]}', '"$moon.phase": “full”', 'Text: "$moon.phase"'])
    expect(said('nonsense', 'quote').rest).toHaveLength(1)
    expect(plain(wordsIn(one({ field: '$input.gone', gte: 1 }).notes[0]?.drawn))).toContain('$input.gone')
  })
  it('stays a text whatever it says', () => {
    const hostile = '<img src=x onerror=alert(1)>{left}'
    expect(text({ field: 'text', eq: hostile })).toBe(`Text: “${hostile}”`)
    expect(one({ field: 'text', eq: 'x' }, [], { key: hostile }).key).toBe(hostile)
  })
})

describe('a count', () => {
  it('has what it works out, of which list, whose, and only which of them', () => {
    const drawn = one({ field: '$input.warnings', gte: 3 }, [count('warnings', 'staff_member', { field: 'created_by', eq: { ref: '$actor.id' } }, { field: 'level', gt: 3 })])
    expect(pageOf(there(drawn.when)).textContent).toBe('warnings ≥ 3')
    const page = pageOf(there(drawn.notes[0]?.drawn))
    expect([...page.querySelectorAll('dt')].map((name) => name.textContent)).toEqual(['Works out', 'List', 'Only those'])
    expect(page.textContent).toBe('Works outCountListstaff membersOnly thoseAll of theseWhoseMaker: The one who asksLevel > 3')
  })
  it('has the input that another one reads too, each once', () => {
    const drawn = one({ all: [{ field: '$input.both', gte: 1 }, { field: '$input.n', gt: 2 }] }, [...INPUTS, { name: 'both', value: { '+': [{ ref: '$input.n' }, { ref: '$input.sum' }] } }])
    expect(drawn.notes.map(({ name }) => name)).toEqual(['both', 'n', 'sum'])
  })
})

describe('the lines of a table', () => {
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
  })

  it('are called by their titles, by the words of their keys, and by where they are drawn', () => {
    const line = (key: string, effect: string, more: object = {}) => ({ key, then: { effect }, ...more })
    const table = { rows: [line('line-bcdfgh', 'allow'), line('owners-do-all', 'allow'), line('line-hgfdcb', 'deny'), line('line-kkkkkk', 'allow', { title: 'Lan pays' }), line('line-zzzzzz', 'allow')] }
    const { rows } = said(table, 'quote')
    expect(rows.map(({ name, title }) => title ?? name)).toEqual(['Line 2', 'Owners do all', 'Line 1', 'Lan pays', 'Line 5'])
    expect(table.rows.map(({ key }) => calledIn(table)(key))).toEqual(['Line 2', 'Owners do all', 'Line 1', 'Lan pays', 'Line 5'])
    // one that is open stays where it stood, and so do the numbers of the others
    const turned = { rows: table.rows.map((one_) => (one_.key === 'line-zzzzzz' ? { ...one_, then: { effect: 'deny' } } : one_)) }
    expect(tableWords(turned, 'quote', terms('quote'), undefined, { key: 'line-zzzzzz', head: 'allow' }).rows.map(({ name }) => name)).toEqual(rows.map(({ name }) => name))
  })
  it('mark an action of the application that has the word of one of z0’s', () => {
    expect([['update', 'patch'], ['change'], ['open', 'get'], ['update', 'patch', 'change'], ['update', 'change'], ['get', 'list']].map((names) => actionNames(names))).toEqual([['change'], ['“change”'], ['open', '“open”'], ['change', '“change”'], ['replace', '“change”'], ['read']])
  })
})

describe('a table of values', () => {
  it('has what each line gives, which one decides, and what there is when none fits', () => {
    const table = { hit: 'FIRST', inputs: [{ name: 'amount', type: 'decimal' }], outputs: [{ name: 'risk', type: 'string' }, { name: 'fee', type: 'decimal' }], default: { risk: 'low', fee: 1 }, rows: [{ key: 'large', when: { field: '$input.amount', gte: 1000 }, then: { risk: 'high', fee: { '*': [{ ref: '$input.amount' }, 0.5] } } }, { key: 'always', then: { risk: 'mid', fee: 2 }, note: 'mine' }] }
    const drawn = said(table, undefined)
    expect(drawn.rows.map(({ gives }) => back(gives))).toEqual([[['Risk', { text: 'high' }], ['Fee', { '×': [{ input: 'amount' }, { number: '0.5' }] }]], [['Risk', { text: 'mid' }], ['Fee', { number: '2' }], ['Also', { raw: '{"note":"mine"}' }]]])
    expect(drawn.rows.map(({ when }) => when === undefined)).toEqual([false, true])
    expect(plain(wordsIn(drawn.rows[0]?.notes[0]?.drawn))).toBe('Given, of the type: decimal')
    expect([plain(wordsIn(drawn.pick)), plain(wordsIn(drawn.otherwise))]).toEqual(['The first line that fits decides.', 'Risk: “low”; Fee: 1'])
    expect(plain(wordsIn(said({ ...table, hit: 'PRIORITY', outputs: [{ name: 'risk', values: ['high', 'mid', 'low'] }], default: undefined }, undefined).pick))).toBe('Of the lines that fit, the one whose value comes first here decides: high, mid, low')
  })
})
