// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a list is asked: its filters, its order and its page. The address of the page is the one place they are kept, under the names the API gives
// them, and the `search` control of the list document is the one thing that says which there are (docs/hypermedia.md section 6.1). Everything here is
// a function of the two: an address is read against the control before any call, and what the control does not offer never leaves the browser.
import { t } from '../i18n'
import { type Control, type FieldDoc, type RefOptions, isWrite, searchHref } from '../sdk'
import { type Day, addDays, dayOf, instant, isMidnight, startOf } from './days'
import { UUID, fieldLabel, formatValue, isEnum, isNumber, systemField, words } from './fields'
import { refOptions } from './refs'

// The tests a filter can make, and what each adds to the name of its field (section 6.1).
const SUFFIX = { eq: '', ne: '_ne', null: '_null', gt: '_gt', gte: '_gte', lt: '_lt', lte: '_lte', in: '_in', contains: '_contains' } as const
export type Op = keyof typeof SUFFIX
const OPS = Object.keys(SUFFIX) as readonly Op[]

/** How a person sets the filter of a field: `none` is a filter the address may hold and no control here makes (the id, a Ref whose target the person cannot list). */
export type Kind = 'enum' | 'ref' | 'day' | 'bool' | 'number' | 'text' | 'none'

/** The filters of one field. */
export interface Facet {
  readonly name: string
  readonly label: string
  readonly kind: Kind
  /** The parameter of each test there is, as the control describes it. */
  readonly ops: ReadonlyMap<Op, FieldDoc>
  /** The least a number of the field may be, where it has one. */
  readonly minimum?: number
  /** The field is what its record is called. */
  readonly title?: true
}

/** What the address asks: each filter by the name of its parameter, the order, and the cursor of the page. */
export interface Query {
  readonly filters: ReadonlyMap<string, string>
  readonly sort?: string
  readonly cursor?: string
}

/** What a list can be asked, read from its document once. */
export interface Searchable {
  readonly control: Control<'GET'> | undefined
  readonly facets: readonly Facet[]
  /** The `sort` parameter: its `options` and its `default`. */
  readonly sort: FieldDoc | undefined
}

export const NOTHING: Query = { filters: new Map() }

const NUMBERS: ReadonlySet<string> = new Set(['int', 'decimal'])
const DAYS: ReadonlySet<string> = new Set(['time', 'date'])

function kindOf(field: FieldDoc, ops: ReadonlyMap<Op, FieldDoc>): Kind {
  const list = ops.get('in')
  if (list !== undefined && isEnum(list)) return 'enum'
  if (list?.type === 'ref') return refOptions(list) === undefined ? 'none' : 'ref'
  if (ops.has('gte') && (ops.has('lt') || ops.has('lte'))) return NUMBERS.has(field.type) ? 'number' : DAYS.has(field.type) ? 'day' : 'none'
  if (!ops.has('eq')) return 'none'
  return field.type === 'bool' ? 'bool' : 'text'
}

/** Reads what a list can be asked from the fields of its document and its `search` control. A filter of a field `_fields` does not name is not one a person can be told of. */
export function searchable(fields: readonly FieldDoc[], control: Control | undefined): Searchable {
  if (control === undefined || isWrite(control)) return { control: undefined, facets: [], sort: undefined }
  const params = new Map((control.fields ?? []).map((param) => [param.name, param]))
  const facets = [...fields, systemField('created_at'), systemField('updated_at'), systemField('id')].flatMap((field): Facet[] => {
    const ops = new Map(OPS.flatMap((op) => {
      const param = params.get(field.name + SUFFIX[op])
      return param === undefined ? [] : [[op, param] as const]
    }))
    return ops.size === 0 ? [] : [{ name: field.name, label: fieldLabel(field), kind: kindOf(field, ops), ops, ...(field.minimum === undefined ? {} : { minimum: field.minimum }), ...(field.title === true ? { title: true } : {}) }]
  })
  return { control, facets, sort: params.get('sort') }
}

const INSTANT = /^\d{4}-\d\d-\d\d[Tt]\d\d:\d\d:\d\d(?:\.\d{1,9})?(?:[Zz]|[+-]\d\d:\d\d)$/
// What the API refuses in a text: control characters, and the marks that turn the direction of what follows.
// eslint-disable-next-line no-control-regex -- the control characters are what this pattern refuses
const UNREADABLE = /[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]/
/** The most bytes of a text that is searched for, and the most characters an input takes for one: 85 characters are never more bytes than that. */
const MAX_SEARCH_BYTES = 256
export const MAX_TYPED = 85

/** One value of a filter, as the API takes it, or undefined when it is none of that type. */
function one(param: FieldDoc, op: Op, value: string): string | undefined {
  if (value === '') return undefined
  const ok = (is: boolean) => (is ? value : undefined)
  const fixed: readonly unknown[] | undefined = Array.isArray(param.options) ? param.options : undefined
  if (fixed !== undefined) return ok(fixed.includes(value))
  switch (param.type) {
    case 'ref':
      return UUID.test(value.toLowerCase()) ? value.toLowerCase() : undefined
    case 'bool':
      return ok(value === 'true' || value === 'false')
    case 'int':
      return ok(/^-?\d+$/.test(value) && Number.isSafeInteger(Number(value)))
    case 'decimal':
      return ok(/^-?\d{1,200}(?:\.\d{1,200})?$/.test(value))
    case 'date':
      return ok(startOf(value) !== undefined)
    case 'time':
      return ok(INSTANT.test(value) && startOf(value.slice(0, 10)) !== undefined && !Number.isNaN(Date.parse(value)))
    default:
      return ok(!UNREADABLE.test(value) && (op !== 'contains' || new TextEncoder().encode(value).length <= MAX_SEARCH_BYTES) && value.length <= (param.maxLength ?? 4000))
  }
}

/** The value a parameter of the address is read as; `whole` is false when a part of it, or all of it, was left out. */
function read(param: FieldDoc, op: Op, value: string): { readonly value: string | undefined; readonly whole: boolean } {
  if (param.list !== true) {
    const good = one(param, op, value)
    return { value: good, whole: good !== undefined }
  }
  const given = value.split(',')
  const good = [...new Set(given.flatMap((item) => one(param, op, item) ?? []))].slice(0, param.maxItems)
  return { value: good.length === 0 ? undefined : good.join(','), whole: good.length === given.length }
}

/** Whether a text can be a value of this filter, for an editor to say so before anything is asked. */
export const accepts = (facet: Facet, op: Op, value: string): boolean => {
  const param = facet.ops.get(op)
  return param !== undefined && one(param, op, value) !== undefined
}

const CURSOR = /^[\w-]{1,4000}$/

/** The query of an address: all that is after its first question mark. A second one is a letter of the value it stands in. */
export function queryOf(address: string): string {
  const at = address.indexOf('?')
  return at < 0 ? '' : address.slice(at + 1)
}

/**
 * What the address asks, checked against the control: a name it does not offer, a name given twice, a value that is none of its type, one value of a
 * field beside a list of them (the API wants both, and a chip that says "New, Paid" means either). Each is left out and named in `dropped`, which the
 * screen says. (`limit`, `expand` and `include_deleted` are the control's too, and no part of this screen.)
 */
export function readAddress(can: Searchable, address: URLSearchParams): { readonly query: Query; readonly dropped: readonly string[] } {
  const known = new Map(can.facets.flatMap((facet) => [...facet.ops].map(([op, param]) => [param.name, { op, param }] as const)))
  const given = new Map<string, string>()
  const dropped = new Set<string>()
  let [sort, cursor]: (string | undefined)[] = []
  for (const [name, value] of address) {
    const at = known.get(name)
    if (given.has(name) || (name === 'sort' && sort !== undefined) || (name === 'cursor' && cursor !== undefined)) dropped.add(name)
    else if (name === 'sort' && sortKeys(can).some((key) => value === key || value === `-${key}`)) sort = value
    else if (name === 'cursor' && CURSOR.test(value)) cursor = value
    else if (at === undefined) dropped.add(name)
    else {
      const got = read(at.param, at.op, value)
      if (got.value !== undefined) given.set(name, got.value)
      if (!got.whole) dropped.add(name)
    }
  }
  for (const { ops } of can.facets) {
    const [single, list] = [ops.get('eq')?.name, ops.get('in')?.name]
    if (single !== undefined && list !== undefined && given.has(list) && given.delete(single)) dropped.add(single)
  }
  // in the order of the control, whatever the order of the address: one list has one address
  const filters = new Map([...known.keys()].flatMap((name) => (given.has(name) ? [[name, given.get(name) ?? ''] as const] : [])))
  return { query: make(filters, sort === usualSort(can) ? undefined : sort, cursor), dropped: [...dropped] }
}

/** What a person calls a parameter of the address that was left out: the label of its field, or the name itself when the list has no such filter. */
export function paramLabel(can: Searchable, name: string): string {
  if (name === 'sort') return t('list.left-out-sort')
  if (name === 'cursor') return t('list.left-out-cursor')
  return can.facets.find(({ ops }) => [...ops.values()].some((param) => param.name === name))?.label ?? name
}

function make(filters: ReadonlyMap<string, string>, sort: string | undefined, cursor?: string): Query {
  return { filters, ...(sort === undefined ? {} : { sort }), ...(cursor === undefined ? {} : { cursor }) }
}

/** The address of a query as the API writes one, a path of the app. The usual order is not in it. */
export function writeAddress(path: string, query: Query): string {
  const out = new URLSearchParams([...query.filters])
  if (query.sort !== undefined) out.set('sort', query.sort)
  if (query.cursor !== undefined) out.set('cursor', query.cursor)
  const text = out.toString()
  return text === '' ? path : `${path}?${text}`
}

/** What the API is asked, by the `search` control of the list; its order is said each time. */
export function requestHref(control: Control<'GET'>, can: Searchable, query: Query): string {
  const href = searchHref(control, { ...Object.fromEntries(query.filters), sort: query.sort ?? usualSort(can) })
  // the cursor is no field of the control: the API gives it in `next` alone, and it goes back as it came
  return query.cursor === undefined ? href : `${href}${href.includes('?') ? '&' : '?'}${new URLSearchParams({ cursor: query.cursor }).toString()}`
}

// Every change below leaves the cursor out: the place in a list is a place among its filters and in its order.

/** The tests of a field that are set, by the test. */
export function testsOf(facet: Facet, query: Query): ReadonlyMap<Op, string> {
  return new Map([...facet.ops].flatMap(([op, param]) => (query.filters.has(param.name) ? [[op, query.filters.get(param.name) ?? ''] as const] : [])))
}

/** The query with the tests of one field replaced by these; an empty value is none. */
export function setTests(query: Query, facet: Facet, tests: Partial<Record<Op, string>>): Query {
  const filters = new Map(query.filters)
  for (const [op, param] of facet.ops) {
    const value = tests[op] ?? ''
    if (value === '') filters.delete(param.name)
    else filters.set(param.name, value)
  }
  return make(filters, query.sort)
}

export const setSort = (query: Query, sort: string | undefined): Query => make(query.filters, sort)
export const setCursor = (query: Query, cursor: string | undefined): Query => make(query.filters, query.sort, cursor)

/** The ids or the words a list filter has chosen: `status_in=new,paid`, or `status=new`, which says the same of one (an address never has both, `readAddress`). */
export function chosen(facet: Facet, query: Query): readonly string[] {
  const tests = testsOf(facet, query)
  const single = tests.get('eq')
  return tests.get('in')?.split(',') ?? (single === undefined ? [] : [single])
}

/** The keys a list can be sorted by. */
export function sortKeys(can: Searchable): readonly string[] {
  const options = can.sort?.options
  return Array.isArray(options) ? (options as readonly unknown[]).filter((key) => typeof key === 'string').filter((key) => !key.startsWith('-')) : []
}

export const NEWEST = '-created_at'

/** The order of a list whose address names none: the newest record first where the API offers it, because that is the one looked for; else the API's own. */
export function usualSort(can: Searchable): string | undefined {
  const { options, default: own } = can.sort ?? {}
  if (Array.isArray(options) && (options as readonly unknown[]).includes(NEWEST)) return NEWEST
  return typeof own === 'string' ? own : undefined
}

/** The order of the rows now: what the address says, else the usual one. */
export function sorting(can: Searchable, query: Query): { readonly key: string; readonly down: boolean } | undefined {
  const sort = query.sort ?? usualSort(can)
  return sort === undefined ? undefined : { key: sort.replace(/^-/, ''), down: sort.startsWith('-') }
}

/** The two orders of a key, the highest or the newest first, in words; none for a key the document does not describe, which nobody can be told of. */
export function sortChoices(fields: readonly FieldDoc[], key: string): readonly { readonly value: string; readonly label: string }[] {
  const field = fields.find(({ name }) => name === key) ?? (key === 'created_at' || key === 'updated_at' ? systemField(key) : undefined)
  if (field === undefined) return []
  const [down, up] = isNumber(field) ? ['sort.highest', 'sort.lowest'] : ['sort.newest', 'sort.oldest']
  return [{ value: `-${key}`, label: t(down, { field: fieldLabel(field) }) }, { value: key, label: t(up, { field: fieldLabel(field) }) }]
}

/** The order of the rows now, in words. */
export function sortText(can: Searchable, fields: readonly FieldDoc[], query: Query): string | undefined {
  const sort = query.sort ?? usualSort(can)
  if (sort === NEWEST) return t('list.newest')
  return sortChoices(fields, sort?.replace(/^-/, '') ?? '').find(({ value }) => value === sort)?.label
}

/** The order after a press on the header of a field: down, up, then off; a step that would change nothing (the usual order) is passed over. */
export function nextSort(can: Searchable, query: Query, field: FieldDoc): string | undefined {
  const usual = usualSort(can)
  const now = query.sort ?? usual
  const steps = [`-${field.name}`, field.name, undefined]
  const at = query.sort === undefined ? -1 : steps.indexOf(query.sort)
  for (let i = at + 1; i <= at + steps.length; i++) {
    const step = steps[i % steps.length]
    if ((step ?? usual) !== now) return step === usual ? undefined : step
  }
  return undefined
}

/** Filters in the order a person looks for them: fixed words, then names, then days; what the service stamps is last. */
const RANK: readonly Kind[] = ['enum', 'ref', 'day', 'bool', 'number', 'text']
const isStamp = (facet: Facet): boolean => facet.name === 'created_at' || facet.name === 'updated_at'
/** The most filters that stand in the toolbar before they are used. */
const MAX_FIRST = 3

/**
 * The filters a toolbar offers: `first`, the few most useful, stand in it, and `more` are under "Add filter". `held` are the fields the rows of the list
 * hold. A required field that no row holds is hidden from this person (a record always has it): a filter of it would find nothing, so there is none. One
 * that may be empty and is empty in every row is not among the first.
 */
export function offered(can: Searchable, fields: readonly FieldDoc[], held: ReadonlySet<string>): { readonly first: readonly Facet[]; readonly more: readonly Facet[] } {
  const hidden = new Set(fields.filter((field) => field.required === true && !held.has(field.name)).map((field) => field.name))
  const all = can.facets.filter((facet) => facet.kind !== 'none' && !hidden.has(facet.name))
  const place = (facet: Facet) => (isStamp(facet) ? RANK.length : RANK.indexOf(facet.kind))
  const ranked = [...all].sort((a, b) => place(a) - place(b)) // a stable sort: the order of the declaration within a kind
  const first = ranked.filter((facet) => held.has(facet.name) && !isStamp(facet) && facet.kind !== 'text').slice(0, MAX_FIRST)
  // a text that is searched has the search box: "is exactly" beside it would be a second way to say the same
  return { first, more: ranked.filter((facet) => !first.includes(facet) && !(facet.kind === 'text' && facet.ops.has('contains'))) }
}

/** The fields a list is searched by any part of, the one that names a record first. */
export function searchFacets(can: Searchable, fields: readonly FieldDoc[]): readonly Facet[] {
  const title = fields.find((field) => field.title === true)?.name
  const found = can.facets.filter((facet) => facet.ops.has('contains'))
  return [...found.filter((facet) => facet.name === title), ...found.filter((facet) => facet.name !== title)]
}

export const searchOf = (facet: Facet, query: Query): string => testsOf(facet, query).get('contains') ?? ''

/** The days a filter of a day field spans, both within it; an end it does not have, or that is not the edge of a day, is absent. */
export function daysOf(facet: Facet, query: Query): { readonly from?: Day; readonly to?: Day } {
  const tests = testsOf(facet, query)
  const day = (op: Op, shift: number): Day | undefined => {
    const value = tests.get(op)
    if (value === undefined) return undefined
    if (facet.ops.get(op)?.type === 'date') {
      const date = startOf(value)
      return date === undefined ? undefined : dayOf(addDays(date, shift))
    }
    const date = new Date(value)
    return isMidnight(date) ? dayOf(addDays(date, shift)) : undefined
  }
  const date = facet.ops.get('gte')?.type === 'date'
  const from = day('gte', 0) ?? (date ? day('gt', 1) : undefined)
  const to = day('lt', -1) ?? (date ? day('lte', 0) : undefined)
  return { ...(from === undefined ? {} : { from }), ...(to === undefined ? {} : { to }) }
}

/** The tests of a span of days, both ends within it: a Date is compared as it is, a Time with the instants the days begin at on the clock of the person. */
export function dayTests(facet: Facet, from: Day | undefined, to: Day | undefined): Partial<Record<Op, string>> {
  const date = facet.ops.get('gte')?.type === 'date'
  const begin = (day: Day | undefined, shift: number): string => {
    const at = day === undefined ? undefined : startOf(day)
    if (at === undefined) return ''
    return date ? dayOf(addDays(at, shift)) : instant(addDays(at, shift))
  }
  return { gte: begin(from, 0), ...(facet.ops.has('lt') ? { lt: begin(to, 1) } : { lte: date ? begin(to, 0) : begin(to, 1) }) }
}

const dayText = (day: Day): string => formatValue({ name: '', type: 'date' }, day)

/** What a filter says, in words: "New, Paid", "from 1 Dec 2026", "100 to 200", "not empty". `nameOf` gives the name of a record by its id. */
export function describe(facet: Facet, query: Query, nameOf: (facet: Facet, id: string) => string): string {
  const tests = testsOf(facet, query)
  const value = (op: Op, text: string): string => {
    if (facet.kind === 'ref') return nameOf(facet, text)
    const param = facet.ops.get(op) ?? facet.ops.get('eq')
    if (param === undefined) return text
    if (isEnum(param)) return words(text)
    return param.type === 'bool' ? t(text === 'true' ? 'value.yes' : 'value.no') : formatValue({ ...param, title: facet.title === true }, text)
  }
  const end = (op: Op): string | undefined => {
    const text = tests.get(op)
    return text === undefined ? undefined : value(op, text)
  }
  const span = (from: string | undefined, to: string | undefined): string[] =>
    from === undefined && to === undefined ? [] : [from === undefined ? t('filter.to', { value: to ?? '' }) : to === undefined ? t('filter.from', { value: from }) : from === to ? from : t('filter.between', { from, to })]
  const say = (op: Op, key: string): string[] => {
    const text = tests.get(op)
    return text === undefined ? [] : [t(key, { value: value(op, text) })]
  }
  const picked = chosen(facet, query)
  const isDay = facet.kind === 'day'
  const days = isDay ? daysOf(facet, query) : {}
  const [from, to] = isDay ? [days.from, days.to].map((day) => (day === undefined ? undefined : dayText(day))) : [end('gte'), end('lte')]
  const empty = tests.get('null')
  return [
    ...(picked.length === 0 ? [] : [facet.kind === 'none' || picked.length > (facet.kind === 'ref' ? 1 : 2) ? t('filter.chosen', { count: picked.length }) : picked.map((item) => value('in', item)).join(', ')]),
    ...span(from, to),
    // the tests this screen does not make itself, and an instant that is not the edge of a day: what the days above already say is not said twice
    ...(isDay && days.from === undefined ? say('gte', 'filter.from') : []),
    ...(isDay && (days.to === undefined || tests.has('lt')) ? say('lte', 'filter.to') : []),
    ...(isDay && days.from !== undefined && !tests.has('gte') ? [] : say('gt', isDay ? 'filter.after' : 'filter.over')),
    ...(isDay && days.to !== undefined ? [] : say('lt', isDay ? 'filter.before' : 'filter.under')),
    ...say('ne', 'filter.not'),
    ...say('contains', 'filter.contains'),
    ...(empty === undefined ? [] : [t(empty === 'true' ? 'filter.empty' : 'filter.not-empty')]),
  ].join(', ')
}

/** The choices of a Ref filter. */
export function refChoices(facet: Facet): RefOptions | undefined {
  const param = facet.ops.get('in')
  return param === undefined ? undefined : refOptions(param)
}
