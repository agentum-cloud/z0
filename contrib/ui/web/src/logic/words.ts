// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a screen draws of a rule and of a flow: the tree that is written, as cards in cards (components/drawn.tsx), and no text that says it again. A comparison is a field, how it
// is compared and a value; a group has its members in order; a count, a line of a table of values and a step of a flow are lists of what they have, each by its name. It is total:
// a part of the grammar (docs/policy-reference.md) that has no label here is given as it is written (`raw`), so nothing is left out and nothing is guessed. The labels of the
// fields are the documents'; the names an application gave (of its actions, inputs, modules) stay its names.
import { listParts, t } from '../i18n'
import { type FieldDoc, pointer } from '../sdk'
import { exactValue, fieldLabel, isNumberOfRecord, numberText, spaced, words } from './fields'
import { look, quote, reveal } from './looks'
import { refOptions } from './refs'

/** What a value of a rule is, for the box it is changed in: a number, a text, one of a closed list, somebody, a record of a list, a day, an instant, a length of time as the grammar writes it or in seconds, a yes or no. */
export type Kind = 'number' | 'text' | 'choice' | 'who' | 'record' | 'date' | 'time' | 'span' | 'seconds' | 'yes'
/** The literal that a value was made from: its place in the table, a JSON Pointer, and what it takes. */
export interface Spot {
  readonly at: string
  readonly is: Kind
  /** What it is a value of, "Amount". */
  readonly of?: string | undefined
  /** The type of the field it is compared with, and how many digits that has after the point. */
  readonly type?: string | undefined
  readonly scale?: number | undefined
  /** The values of the closed list. */
  readonly among?: readonly string[] | undefined
}

/** An id, which a person reads as a name (actors.ts): of whoever acts, or of a record, with the list that its name is read from when the documents say which. */
export interface IdPart {
  readonly kind: 'who' | 'record'
  readonly text: string
  readonly list?: string | undefined
  readonly spot?: Spot
}
/**
 * A piece of a label or of a value: a text, a value that is compared with, an id, an input by its name, or a part that is given as it is written. `spot` is the literal that a value
 * or an id stands for, when the table's places were asked for (`placesOf`) and it can be changed by itself.
 */
export type Part = string | { readonly kind: 'value' | 'raw'; readonly text: string; readonly spot?: Spot } | { readonly kind: 'input'; readonly text: string; readonly name: string } | IdPart
export type Words = readonly Part[]

/** What is drawn: a value or a fixed text by itself, a comparison, a group of several, or a list of what something has. */
export type Drawn =
  | { readonly kind: 'says'; readonly words: Words }
  /** `isWhose`: of a count, it is what says whose the counted records are. */
  | { readonly kind: 'is'; readonly field: Words; readonly sign: string; readonly value: Words; readonly isWhose?: boolean }
  | { readonly kind: 'group'; readonly how: 'all' | 'any' | 'none'; readonly of: readonly Drawn[] }
  | { readonly kind: 'list'; readonly of: readonly Note[] }
export const says = (...of: Words): Drawn => ({ kind: 'says', words: of })

/** Something by its name: an input that a condition reads, a result of a line, what a step sends. */
export interface Note {
  readonly name: string
  readonly said: string
  readonly drawn: Drawn
  /** The same as it is written. */
  readonly is: unknown
}

/** What the documents say of the resources a rule speaks of. */
export interface Terms {
  /** What one record of the resource it rules is called; undefined for a table that rules none. */
  readonly one: string | undefined
  /** What one record of any resource is called. */
  readonly oneOf: (resource: string) => string
  /** The fields of a resource, as far as they are known. */
  readonly fieldsOf: (resource: string) => readonly FieldDoc[]
  /** What the records of a resource are called together. */
  readonly many: (resource: string) => string
  /** The path of the list of a resource: `/orders`. */
  readonly listOf: (resource: string) => string | undefined
  /** The resource whose list has this path, by which an edge says what it names. */
  readonly at: (path: string) => string | undefined
  /** Whether the records of a resource act: they are people, flows, keys. */
  readonly acts: (resource: string) => boolean
}

/** One line of a table, or a step of a flow. */
export interface RowWords {
  readonly key: string
  /** What its key says, or "Line 3" where that says nothing: by where it is drawn. */
  readonly name: string
  /** What its writer calls it, with what nobody would see of it. It may say anything, so it stands beside what is drawn and never in its place. */
  readonly title?: string
  readonly effect: 'allow' | 'deny' | 'gives' | 'step'
  /** It refuses until others have said yes: it reads the request for an approval that a write cites. */
  readonly waits?: true
  /** Of a line of a table of values what it gives, and of a step what it does. */
  readonly gives?: Drawn
  /** Its condition; absent where it always holds. */
  readonly when?: Drawn
  /** What each input is that it reads, itself and through another, each once; of a step all that it has. */
  readonly notes: readonly Note[]
}

/** The heading that a row stands under, in the order in which a page has them: what refuses, what needs the yes of others, what allows, what a table of values gives. */
export const HEADS = ['deny', 'yes', 'allow', 'gives'] as const
export type Head = (typeof HEADS)[number]
export const headOf = ({ effect, waits }: Pick<RowWords, 'effect' | 'waits'>): Head | 'step' => (waits === true ? 'yes' : effect)

/** A table as it is drawn. */
export interface TableWords {
  readonly rows: readonly RowWords[]
  /** Of a table of values: how one row is chosen, and what it gives when none fits. */
  readonly pick?: Drawn
  readonly otherwise?: Drawn
  /** What of the table has no form here. */
  readonly rest: readonly Drawn[]
}

type Json = Readonly<Record<string, unknown>>
/** A JSON object, and not a number that was kept as its text. */
export const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value) && numberOf(value) === undefined
const listOf = (value: unknown): readonly unknown[] => (Array.isArray(value) ? value : [])

/** The digits of a number as the rule has them; a number JavaScript cannot hold is an object that is written as it was (the SDK's `parseJson`). */
function numberOf(value: unknown): string | undefined {
  if (typeof value === 'number') return String(value)
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return undefined
  const text = JSON.stringify(value)
  return /^-?\d/.test(text) ? text : undefined
}

/** The one member of an object that has no other. */
function memberOf(value: Json): readonly [name: string, value: unknown] | undefined {
  const [member, more] = Object.entries(value)
  return more === undefined ? member : undefined
}

export const raw = (value: unknown): Words => [{ kind: 'raw', text: reveal(JSON.stringify(value ?? null)) }]
const bold = (text: string, spot?: Spot): Words => [{ kind: 'value', text, ...(spot === undefined ? {} : { spot }) }]
/** A text of the rule in quotation marks, with what nobody would see of it. */
const quoted = (text: string, spot?: Spot): Words => bold(quote(text), spot)

/** Words as a text, each id as `called` has it. */
export const plain = (of: Words, called: (id: IdPart) => string = ({ text }) => text): string => of.map((part) => (typeof part === 'string' ? part : part.kind === 'who' || part.kind === 'record' ? called(part) : part.text)).join('')
const between = (items: readonly Words[], by: string): Words => items.flatMap((item, i): Words => (i === 0 ? item : [by, ...item]))
/** Several values, as a list of names is written. */
export const listed = (items: readonly Words[], how: 'and' | 'or'): Words => listParts(items.length, how).flatMap((part): Words => (typeof part === 'number' ? (items[part] ?? []) : [part]))

/** What a group is called, by its kind. */
export const calledGroup = (how: 'all' | 'any' | 'none'): string => t(`box.${how}`)
/** All that is drawn in one line of words: what two sides are compared by, and the names of the ids and the places of the values in it. No screen shows it. */
export function wordsIn(of: Drawn | undefined): Words {
  switch (of?.kind) {
    case undefined:
      return []
    case 'says':
      return of.words
    case 'is':
      return [...of.field, of.sign, ...(of.value.length === 0 ? [] : [' ', ...of.value])]
    case 'group':
      return [`${calledGroup(of.how)} (`, ...between(of.of.map(wordsIn), '; '), ')']
    case 'list':
      return between(of.of.map(({ said, drawn }) => [`${said}: `, ...wordsIn(drawn)]), '; ')
  }
}
/** What a button about something that is drawn is called by: a comparison by its field, how it is compared and its value, and a group by its kind and how many it has. */
export const calledDrawn = (of: Drawn, called?: (id: IdPart) => string): string => (of.kind === 'group' ? t('box.group-of', { how: calledGroup(of.how), n: of.of.length }) : plain(wordsIn(of), called))

/** An id is told by its shape, and whose it is by the field that holds it. */
const ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const HOLDS_AN_ID: ReadonlySet<string> = new Set(['created_by', 'updated_by', 'created_via'])
/** The fields every record has, which z0 names and no document labels. */
const STAMPED: ReadonlySet<string> = new Set(['id', 'version', 'created_at', 'updated_at', 'created_by', 'updated_by', 'created_kind', 'created_via'])

/** What a value is read as, by the field it is compared with. */
interface Beside {
  readonly field?: FieldDoc | undefined
  /** It says who. */
  readonly who?: boolean
  /** It is the id of a record, of this list when the documents say which. */
  readonly record?: { readonly list?: string | undefined } | undefined
  /** The labels of a closed list: the kinds of a caller, the kinds of a sign-in, the actions. */
  readonly list?: 'kind' | 'token' | 'action'
  /** What it is a value of, for whoever changes it, and the closed list it is of, where no field says it. */
  readonly of?: string
  readonly among?: readonly string[] | undefined
  /** It is the name of an operation, whose words an underscore keeps apart. */
  readonly operation?: boolean
}

/** Where everything of a table is, as JSON Pointers: each object and list of it, and the value of each input by its name. */
export interface Places {
  readonly of: ReadonlyMap<unknown, string>
  readonly inputs: ReadonlyMap<string, string>
}
/** The places of a table that was read from a text: there no object is in two places. */
export function placesOf(table: unknown): Places {
  const of = new Map<unknown, string>()
  const visit = (value: unknown, at: string) => {
    if (!Array.isArray(value) && !isObject(value)) return
    of.set(value, at)
    for (const [name, one] of Object.entries(value)) visit(one, at + pointer(name))
  }
  visit(table, '')
  const inputs = (isObject(table) ? listOf(table['inputs']) : []).flatMap((one, i) => (isObject(one) && typeof one['name'] === 'string' ? [[one['name'], pointer('inputs', String(i), 'value')] as const] : []))
  return { of, inputs: new Map(inputs) }
}

/** Where a condition stands: on the record the rule judges, or in a count, on the records that are counted. */
export interface Place {
  readonly terms: Terms
  /** The resource whose fields a bare name is, and the one the rule is of. */
  readonly resource: string
  readonly ruled: string
  readonly counted: boolean
  readonly inputs: ReadonlyMap<string, unknown>
  /** The places of the table, for whoever changes a value of it. */
  readonly places?: Places | undefined
  /** In a flow, what the names of its conditions and values are (flow-words.ts); a rule has none. */
  readonly flow?: FlowNames
  /** It is asked at more than one moment, or at none that is known, so nothing in it is so long ago or from now: the condition of an arm of a flow, and what a flow waits for. */
  readonly still?: true
}

/** A name of a flow as it is called, the field of a record it is, and when it speaks of that. */
export interface Given {
  readonly said: string
  readonly resource: string
  readonly name: string
  readonly when?: 'old' | 'new'
  /** The step that gave it, as it is called. */
  readonly step?: string
}
export interface FlowNames {
  /** `$input.amount`, `$item.id`, `$steps.pay.id`: the slot, and the name in it. Undefined for a name that is none of the flow. */
  readonly named: (slot: string, name: string) => Given | undefined
  /** What a comparison says that a flow has a fixed text for, such as that a step went through. */
  readonly says: (atom: Atom) => string | undefined
}

const SIDES: ReadonlySet<string> = new Set(['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'in', 'not_in', 'has', 'lacks', 'intersects', 'subset', 'superset'])
/** The other way round of a comparison, for a `not` over one: both are unknown together. */
export const OPPOSITE: Readonly<Record<string, string>> = { eq: 'ne', ne: 'eq', gt: 'lte', lte: 'gt', lt: 'gte', gte: 'lt', in: 'not_in', not_in: 'in', has: 'lacks', lacks: 'has', intersects: 'apart', subset: 'not-subset', superset: 'not-superset' }

export interface Atom {
  readonly slot: string
  readonly name: string
  readonly op: string
  readonly right: unknown
  /** The comparison that is written, and the member of it that holds the right side: for the place of its value alone. A `not` over it is in `op` and not here, so what is drawn is the atom. */
  readonly from?: { readonly node: Json; readonly member: string }
}
/** The place of the right side of a comparison. */
function placeOf({ places }: Place, { from }: Atom): string | undefined {
  const at = from === undefined ? undefined : places?.of.get(from.node)
  return from === undefined || at === undefined ? undefined : at + pointer(from.member)
}

/** A comparison, when the node is one and has nothing else in it. */
function atomOf(node: Json): Atom | undefined {
  const [op, more] = Object.keys(node).filter((member) => member !== 'field')
  if (op === undefined || more !== undefined || typeof node['field'] !== 'string' || !SIDES.has(op)) return undefined
  const [, slot = '', name] = /^(?:(\$steps\.\w+|\$\w+)\.)?(\w+)$/.exec(node['field']) ?? []
  return name === undefined ? undefined : { slot, name, op, right: node[op], from: { node, member: op } }
}

const refOf = (value: unknown): string | undefined => (isObject(value) && Object.keys(value).length === 1 && typeof value['ref'] === 'string' ? value['ref'] : undefined)

/** A duration of the grammar, "-72h", "1h30m", in words; undefined when it is none. */
export function duration(text: string): string | undefined {
  const parts = [...text.replace(/^[+-]/, '').matchAll(/(\d+)([hms])/g)]
  if (parts.length === 0 || parts.map(([whole]) => whole).join('') !== text.replace(/^[+-]/, '')) return undefined
  const unit: Readonly<Record<string, string>> = { h: 'hours', m: 'minutes', s: 'seconds' }
  return parts
    .filter(([, n]) => Number(n) !== 0)
    // (a day of a calendar is not always 24 hours, and the grammar has none)
    .map(([, n, u]) => (u === 'h' && Number(n) >= 48 && Number(n) % 24 === 0 ? t('words.days', { count: Number(n) / 24 }) : t(`words.${unit[u ?? ''] ?? ''}`, { count: Number(n) })))
    .join(' ')
}

/** Seconds as a person says them: 300 is "5 minutes". */
export function seconds(count: string): string {
  const n = Number(count)
  if (!Number.isSafeInteger(n) || n < 0) return t('words.seconds', { count: n })
  const [h, m, s] = [Math.floor(n / 3600), Math.floor((n % 3600) / 60), n % 60]
  return duration(`${h > 0 ? `${String(h)}h` : ''}${m > 0 ? `${String(m)}m` : ''}${s > 0 || n === 0 ? `${String(s)}s` : ''}`) || t('words.seconds', { count: 0 })
}

export const SUMS: Readonly<Record<string, string>> = { '+': '+', '-': '−', '*': '×', '/': '÷' }
export const precedence = (op: string): number => op === '+' || op === '-' ? 1 : op === '*' || op === '/' ? 2 : 0
/** The terms of the grammar that take others, by the name the grammar has for them. */
const FUNCTIONS: ReadonlySet<string> = new Set(['round', 'trim', 'length', 'abs', 'concat', 'min', 'max', 'split_part', 'fold', 'date', 'union', 'intersection', 'difference', 'size', 'flow'])

/** A name of the grammar, which has nothing in it but letters, digits and underscores. A text that is none is shown as it is written. */
const isName = (value: unknown): boolean => typeof value === 'string' && /^\w+$/.test(value)

/** The label of a field of a record of `resource`; with its name behind it when another field has the same label. */
export function label(place: Place, resource: string, name: string): string {
  if (STAMPED.has(name)) return t(`words.field-${name}`)
  const fields = place.terms.fieldsOf(resource)
  const field = fields.find((one) => one.name === name)
  const own = field === undefined ? words(name.replace(/_id$/, '')) : fieldLabel(field)
  return fields.some((one) => one.name !== name && look(fieldLabel(one)).toLocaleLowerCase() === look(own).toLocaleLowerCase()) ? `${own} (${name})` : own
}

/** What a rule calls a field of the record it rules. */
export const fieldWord = (fields: readonly FieldDoc[], name: string): string => label({ ...NOWHERE, terms: { ...NOWHERE.terms, fieldsOf: () => fields } }, '', name)

const inTime = (slot: string, field: string): string => (slot === '$old' || slot === '$new' ? t(`cell.in-${slot.slice(1)}`, { field }) : field)
/** What a name of the grammar is called, on either side of a comparison. */
export function nameWords(place: Place, slot: string, name: string): Words {
  const given = place.flow?.named(slot, name)
  if (given !== undefined) return [inTime(`$${given.when ?? ''}`, given.said)]
  switch (slot) {
    case '':
      return [label(place, place.resource, name)]
    case '$old':
    case '$new':
      return [inTime(slot, label(place, place.ruled, name))]
    case '$record': {
      const one = place.terms.one ?? t('form.one')
      return [name === 'id' ? t('words.this-record', { one }) : t('words.of-this', { field: label(place, place.ruled, name), one })]
    }
    case '$input':
      return [{ kind: 'input', text: spaced(name), name }]
    default: {
      const key = `slot.${slot.slice(1)}-${name}`
      const said = t(key)
      return said === key ? raw(`${slot}.${name}`) : [said]
    }
  }
}
/** A name that a rule reads ($slot.name) on the right of a comparison. */
export function reference(place: Place, ref: string): Words {
  const [, slot, name] = /^(\$steps\.\w+|\$\w+)\.(\w+)$/.exec(ref) ?? []
  return slot === undefined || name === undefined ? raw({ ref }) : nameWords(place, slot, name)
}

/** A value of the grammar, beside the field it is compared with. `at` is its place, when it is one that can be changed. */
export function operand(place: Place, value: unknown, beside: Beside = {}, at?: string, priority = 0): Words {
  if (isObject(value) && Object.keys(value).length === 0) return [t('cell.open')] // (still to be said, which nothing that is saved holds)
  const { field } = beside
  const spot = (is: Kind, among = beside.among): Spot | undefined => (at === undefined ? undefined : { at, is, ...(beside.of === undefined ? {} : { of: beside.of }), ...(field === undefined ? {} : { type: field.type, ...(field.scale === undefined ? {} : { scale: field.scale }) }), ...(among === undefined ? {} : { among }) })
  const within = (...names: readonly string[]) => (at === undefined ? undefined : at + pointer(...names))
  const number = numberOf(value)
  if (number !== undefined) return bold(field !== undefined && isNumberOfRecord(field) ? number : numberText(number), spot('number')) // (as far as the place says which field it is beside)
  if (typeof value === 'string') {
    if (beside.list === 'action') return bold(actionNames([value])[0] ?? value)
    if (beside.list !== undefined) return KNOWN[beside.list].has(value) ? bold(t(beside.list === 'kind' ? `words.kind-${value}` : `words.token-${value}`)) : quoted(value)
    if (ID.test(value) && (beside.who === true || beside.record !== undefined)) {
      const is = beside.who === true ? 'who' : 'record'
      const [list, its] = [is === 'who' ? undefined : beside.record?.list, spot(is)]
      return [{ kind: is, text: value, ...(is === 'who' ? {} : { list }), ...(its === undefined || (is === 'record' && list === undefined) ? {} : { spot: its }) }]
    }
    // (an id that no list has, and a text of several lines, which no box of one line holds)
    const text = beside.who === true || beside.record !== undefined || /[\r\n]/.test(value) ? undefined : spot(beside.among === undefined ? 'text' : 'choice')
    const options = field !== undefined && Array.isArray(field.options) ? (field.options as readonly unknown[]) : []
    const choice = options.includes(value) ? spot('choice', options.map(String)) : text
    if (options.includes(value) && !options.some((one) => one !== value && words(String(one)) === words(value))) return bold(words(value), choice)
    if (beside.operation === true) return quoted(spaced(value), choice)
    return (field?.type === 'time' || field?.type === 'date') && !Number.isNaN(Date.parse(value)) ? bold(exactValue(field, value), spot(field.type)) : quoted(value, choice)
  }
  if (typeof value === 'boolean') return bold(t(value ? 'value.yes' : 'value.no').toLocaleLowerCase(), spot('yes'))
  if (value === null) return bold(t('words.nothing'))
  const [name, of] = isObject(value) ? (memberOf(value) ?? []) : []
  if (name === undefined) return raw(value)
  if (name === 'ref' && typeof of === 'string') return reference(place, of)
  if (name === 'now' && typeof of === 'string') {
    const far = duration(of)
    if (far === undefined) return raw(value)
    return far === '' ? bold(t('words.now')) : bold(t(of.startsWith('-') ? 'words.ago' : 'words.from-now', { far }), at === undefined ? undefined : { at: at + pointer('now'), is: 'span', ...(beside.of === undefined ? {} : { of: beside.of }) })
  }
  const args = Array.isArray(of) ? listOf(of) : [of]
  if (name === 'set' && Array.isArray(of)) return args.length === 0 ? bold(t('words.set-empty')) : ['(', ...between(args.map((one, i) => operand(place, one, beside, within('set', String(i)))), ', '), ')']
  const level = precedence(name)
  /** A single leading space between the quotes separates the joined parts. */
  const arg = (one: unknown, i: number) => name === 'concat' && typeof one === 'string' && /^ (?! )/.test(one)
    ? bold(quote(one.slice(1)).replace('“', '“ '))
    : operand(place, one, { ...(isSet(one) ? beside : {}) }, typeof one === 'string' ? undefined : Array.isArray(of) ? within(name, String(i)) : within(name), level && level + i)
  if (level && args.length === 2) {
    const sum = between(args.map(arg), ` ${SUMS[name] ?? name} `)
    return level < priority ? ['(', ...sum, ')'] : sum
  }
  return FUNCTIONS.has(name) && args.length > 0 ? [`${spaced(name)}(`, ...between(args.map(arg), ', '), ')'] : raw(value)
}
const isSet = (value: unknown): boolean => isObject(value) && ['set', 'union', 'intersection', 'difference'].includes(memberOf(value)?.[0] ?? '')

const KNOWN: Readonly<Record<'kind' | 'token', ReadonlySet<string>>> = {
  kind: new Set(['person', 'agent', 'service', 'unknown']),
  token: new Set(['session', 'access', 'key', 'oauth', 'delegation', 'run']),
}

/** What is on the right of a comparison. */
function rightSide(place: Place, atom: Atom, beside: Beside): Words {
  const at = placeOf(place, atom)
  if (!Array.isArray(atom.right)) return operand(place, atom.right, beside, at)
  const all = (atom.right as readonly unknown[]).map((one, i) => operand(place, one, beside, at === undefined ? undefined : at + pointer(String(i))))
  return all.length === 0 ? bold(t('words.set-empty')) : listed(all, 'or')
}

/** What stands between a field and its value. Of a list with several values the "or" between them says that it is one. */
const SYMBOLS: Readonly<Record<string, string>> = { eq: ':', gt: ' >', gte: ' ≥', lt: ' <', lte: ' ≤' }
function signOf({ op, right }: Atom): string {
  if (right === null && (op === 'eq' || op === 'ne')) return `: ${t(`sign.${op === 'eq' ? 'empty' : 'filled'}`)}`
  const one = op === 'in' && Array.isArray(right) && right.length > 1 ? 'eq' : op
  return SYMBOLS[one] ?? `: ${t(`sign.${one.replace('_', '-')}`)}`
}

/** What they act through, compared with itself, says that there is something. */
const isThrough = ({ slot, name, op, right }: Atom): boolean => ['intersects', 'apart'].includes(op) && `${slot}.${name}` === '$actor.via' && refOf(right) === '$actor.via'

/** The caller's own ids: who asks, and what they act through. */
export function ownIds(right: unknown): 'id' | 'both' | undefined {
  if (refOf(right) === '$actor.id') return 'id'
  const set = isObject(right) && Object.keys(right).length === 1 ? listOf(right['set']).map(refOf) : []
  return set.length === 2 && set.includes('$actor.id') && set.includes('$actor.via') ? 'both' : set.length === 1 && set[0] === '$actor.id' ? 'id' : undefined
}

/** What a value is read as by the name that it is compared with. */
function besideName(place: Place, slot: string, name: string): Beside {
  const given = place.flow?.named(slot, name)
  if (given !== undefined) return besideOf(place, given.resource, given.name)
  switch (`${slot}.${name}`) {
    case '$request.kind':
      return { list: 'kind' }
    case '$request.token':
      return { list: 'token' }
    case '$request.action':
      return { list: 'action' }
    case '$actor.id':
    case '$actor.via':
    case '$request.writers':
      return { who: true }
    default:
      return slot === '$input' ? { of: words(name) } : slot === '$actor' || slot === '$request' ? {} : besideOf(place, slot === '' ? place.resource : place.ruled, name)
  }
}
/** A comparison as it is drawn. */
export function comparison(place: Place, atom: Atom): Drawn {
  const { slot, name, op, right } = atom
  const fixed = place.flow?.says(atom) ?? (isThrough(atom) ? t(`way.${op}`) : undefined)
  if (fixed !== undefined) return says(fixed)
  const isEmpty = right === null && (op === 'eq' || op === 'ne')
  const at = placeOf(place, atom)
  // (the age of a sign-in is a number of seconds)
  const age = `${slot}.${name}` === '$request.auth_age' ? numberOf(right) : undefined
  const value = isEmpty ? [] : age !== undefined ? bold(seconds(age), at === undefined ? undefined : { at, is: 'seconds' }) : rightSide(place, atom, besideName(place, slot, name))
  return { kind: 'is', field: nameWords(place, slot, name), sign: signOf(atom), value, ...(place.counted && ownerIn(place, atom) !== undefined ? { isWhose: true } : {}) }
}

/** A condition as it is drawn, whole. A `not` over a comparison is the other way round of it, and a `not` over anything else a group of which none may hold. */
export function treeOf(place: Place, node: unknown): Drawn {
  const one = shape(node)
  if (one === undefined) return says(...(isObject(node) && Object.keys(node).length === 0 ? [t('cell.open')] : raw(node)))
  if ('slot' in one) return comparison(place, one)
  const inner = one.op === 'not' ? shape(one.of[0]) : undefined
  const isNone = inner !== undefined && !('slot' in inner) && inner.op === 'any'
  return { kind: 'group', how: one.op === 'not' ? 'none' : one.op, of: (isNone ? inner.of : one.of).map((part) => treeOf(place, part)) }
}

/** The parts of a condition that have to hold all of them: those of an `all`, of an `all` in it too, and any other condition by itself. */
export function partsOf(when: unknown): readonly unknown[] {
  if (when === undefined) return []
  const one = shape(when)
  return one !== undefined && !('slot' in one) && one.op === 'all' ? one.of.flatMap(partsOf) : [when]
}

/** The parts without the first that is `is`, and that one; undefined when none is. */
function without(parts: readonly unknown[], is: (atom: Atom) => boolean): { readonly found: Atom; readonly others: readonly unknown[] } | undefined {
  for (const [i, part] of parts.entries()) {
    const atom = shape(part)
    if (atom !== undefined && 'slot' in atom && is(atom)) return { found: atom, others: parts.filter((_, at) => at !== i) }
  }
  return undefined
}
/** The vote is on the request that the write cites. */
const onRequest = ({ slot, name, op, right }: Atom): boolean => slot === '' && name === 'approval_request_id' && op === 'eq' && refOf(right) === '$request.approval_request'
export const APPROVAL = 'approval'
/** The resources of core whose records have versions, one of them in force. */
export const HOLDS_VERSIONS: ReadonlySet<string> = new Set(['decision', 'flow'])

// ---- Whose the records are that are counted

/** An edge of a resource: what it names, and what it is called. */
interface Edge {
  readonly field: string
  readonly to: string
  readonly called: string
}
export const edgesOf = (place: Place, resource: string): readonly Edge[] =>
  place.terms.fieldsOf(resource).flatMap((doc) => {
    const href = refOptions(doc)?.href
    const to = href === undefined ? undefined : place.terms.at(href.slice(href.lastIndexOf('/')))
    return to === undefined ? [] : [{ field: doc.name, to, called: label(place, resource, doc.name) }]
  })

export const [ASKS, MADE] = ['$actor.id', '$record.created_by']
/**
 * How the records that are counted belong to somebody, or to the record of the rule: somebody has them, by the one edge of theirs to people, which has the name of what it
 * points at; wrote them, or changed them last; they are of this record, or of the same as it; or an edge of theirs, which has to be named, names them.
 */
export interface Owner {
  readonly how: 'has' | 'wrote' | 'changed' | 'of' | 'same' | 'named'
  readonly field: string
  readonly ref: string
}
/** What a comparison of a counted record says of whose it is; undefined for one that says something else. `place`: of the count. */
export const ownerOf = (place: Place, node: unknown): Owner | undefined => ownerIn(place, shape(node))
function ownerIn(place: Place, atom: Atom | Group | undefined): Owner | undefined {
  if (atom === undefined || !('slot' in atom) || atom.slot !== '' || atom.op !== 'eq') return undefined
  const [field, ref] = [atom.name, refOf(atom.right) ?? '']
  const isSomebody = ref === ASKS || ref === MADE
  if (field === 'created_by' || field === 'updated_by') return isSomebody ? { how: field === 'created_by' ? 'wrote' : 'changed', field, ref } : undefined
  const edges = edgesOf(place, place.resource)
  const edge = edges.find((one) => one.field === field)
  if (edge === undefined || place.ruled === '') return undefined
  const isPlain = edge.called.toLocaleLowerCase() === place.terms.oneOf(edge.to).toLocaleLowerCase() && edges.filter(({ to }) => to === edge.to).length === 1
  if (isSomebody) return place.terms.acts(edge.to) ? { how: isPlain ? 'has' : 'named', field, ref } : undefined
  if (ref === '$record.id') return edge.to === place.ruled ? { how: isPlain ? 'of' : 'named', field, ref } : undefined
  const other = edgesOf(place, place.ruled).find((one) => `$record.${one.field}` === ref && one.to === edge.to)
  return other === undefined ? undefined : { how: other.called === edge.called ? 'same' : 'named', field, ref }
}

/** What a value that is compared with a field of a resource is read as. */
export function besideOf(place: Place, resource: string, name: string): Beside {
  const field = ['created_at', 'updated_at'].includes(name) ? { name, type: 'time' } : place.terms.fieldsOf(resource).find((one) => one.name === name)
  return name === 'created_kind' ? { list: 'kind' } : { ...(resource === 'approval_request' && name === 'operation' ? { operation: true } : {}), field, who: HOLDS_AN_ID.has(name), record: recordIn(place, resource, name, field), ...(place.places === undefined ? {} : { of: label(place, resource, name) }) }
}

/** Whether a field holds the id of a record, and the list that has it: that of its resource for the id itself, that of the edge for an edge. */
function recordIn(place: Place, resource: string, name: string, field: FieldDoc | undefined): Beside['record'] {
  if (name === 'id') return { list: place.terms.listOf(resource) }
  if (field === undefined ? name.endsWith('_id') : field.type === 'ref') return { list: field === undefined ? undefined : refOptions(field)?.href }
  return undefined
}

const OPS = ['all', 'any', 'not'] as const
type Group = { readonly op: (typeof OPS)[number]; readonly of: readonly unknown[] }

function groupOf(node: Json): Group | undefined {
  const [op, more] = Object.keys(node)
  const found = OPS.find((one) => one === op)
  if (found === undefined || more !== undefined) return undefined
  if (found === 'not') return { op: found, of: [node['not']] }
  const of = node[found]
  return Array.isArray(of) && of.length > 0 ? { op: found, of } : undefined
}

/** A condition with its `not` over a comparison taken into it, which says the same. */
export function shape(node: unknown): Atom | Group | undefined {
  if (!isObject(node)) return undefined
  const group = groupOf(node)
  if (group?.op !== 'not') return group ?? atomOf(node)
  const inside = shape(group.of[0])
  if (inside === undefined || !('slot' in inside)) return group
  const op = OPPOSITE[inside.op]
  return op === undefined ? group : { ...inside, op }
}

/** How many have to say yes before a condition holds no more, where it says that and nothing else; undefined for any other. */
export function wantsIn(place: Place, node: unknown): string | undefined {
  const one = shape(node)
  const all = one === undefined ? [] : 'slot' in one ? [one] : one.op === 'any' ? one.of.map(shape) : []
  const isUncited = (atom: Atom | Group | undefined) => atom !== undefined && 'slot' in atom && `${atom.slot}.${atom.name}` === '$request.approval_request' && atom.op === 'eq' && atom.right === null
  const [count, more] = all.length > 2 || (all.length === 2 && !all.some(isUncited)) ? [] : all.filter((atom) => !isUncited(atom))
  return more !== undefined || count === undefined || !('slot' in count) || count.slot !== '$input' || count.op !== 'lt' || !countsYes(place.inputs.get(count.name)) ? undefined : numberOf(count.right)
}

/** The place of the conditions of the lines of a table. */
export const placeIn = (table: unknown, resource: string | undefined, terms: Terms, places?: Places): Place => ({ terms, resource: resource ?? '', ruled: resource ?? '', counted: false, inputs: inputsIn(table), places })

/** What is read of the records of a list: how, of which, and only which of them, each by its name. */
const READS: ReadonlySet<string> = new Set(['count', 'sum', 'min', 'max', 'mean', 'median', 'values', 'path'])
/** What an input of a rule is. */
export function inputDrawn(place: Place, value: unknown, called = ''): Drawn {
  const at = place.places?.inputs.get(called)
  const [does = '', of] = isObject(value) ? (memberOf(value) ?? []) : []
  if (isObject(value) && typeof value['name'] === 'string' && typeof value['type'] === 'string' && Object.keys(value).length === 2) return listOfNotes([['type', t('words.given'), value['type'], says(...bold(value['type']))]])
  if (!READS.has(does) || !isObject(of)) return says(...operand(place, value, isObject(value) ? {} : { of: words(called) }, at))
  const resource = typeof of['resource'] === 'string' ? of['resource'] : ''
  const inside: Place = { ...place, resource, counted: true }
  const member = (name: string, is: unknown): Drawn => {
    if (name === 'where') return treeOf(inside, is)
    if (name === 'resource' && isName(is)) return says(...bold(place.terms.many(resource)))
    if (['field', 'edge', 'key'].includes(name) && isName(is)) return says(...bold(label(place, resource, String(is))))
    return says(...operand(place, is))
  }
  const called_ = (name: string): string => { const key = `words.of-${name}`; const said = t(key); return said === key ? spaced(name) : said }
  return listOfNotes([['', t('words.works-out'), does, says(...bold(t(`words.fn-${does}`)))], ...Object.entries(of).map(([name, is]) => [name, called_(name), is, member(name, is)] as const)])
}
const listOfNotes = (of: readonly (readonly [name: string, said: string, is: unknown, drawn: Drawn])[]): Drawn => ({ kind: 'list', of: of.map(([name, said, is, drawn]) => ({ name, said, is, drawn })) })

/** The inputs a value or a condition reads, each once, in order. */
function readBy(value: unknown): readonly string[] {
  return [...new Set([...JSON.stringify(value ?? null).matchAll(/"\$input\.(\w+)"/g)].flatMap(([, name]) => (name === undefined ? [] : [name])))]
}

/** Every input a row reads, itself and through the inputs it reads. */
export function inputsOf(inputs: ReadonlyMap<string, unknown>, when: unknown): readonly string[] {
  const seen: string[] = []
  const visit = (value: unknown) => {
    for (const name of readBy(value)) {
      if (seen.includes(name)) continue
      seen.push(name)
      visit(inputs.get(name))
    }
  }
  visit(when)
  return seen
}

/** Whether an input counts the yes that others give to the request that a write cites: one more of them makes it larger. (A count of votes of any kind is none of them: a no makes it larger too.) */
export const countsYes = (value: unknown): boolean => {
  const count = isObject(value) && isObject(value['count']) ? value['count'] : {}
  const parts = partsOf(count['where'])
  const isYes = ({ slot, name, op, right }: Atom) => slot === '' && name === 'verdict' && op === 'eq' && right === 'approve'
  const isOfAuthor = ({ slot, name, op, right }: Atom) => slot === '' && name === 'by_author' && !((op === 'eq' && right === false) || (op === 'ne' && right === true))
  return count['resource'] === APPROVAL && without(parts, onRequest) !== undefined && without(parts, isYes) !== undefined && without(parts, isOfAuthor) === undefined
}
/**
 * Whether a condition that refuses holds no more once others have said yes: as the service finds what waits for them, with a request that is cited and as many yeses as are
 * asked for. What only reads the request ("nobody has said no", "no request is cited") is lifted by no yes.
 */
export function isWaiting(inputs: ReadonlyMap<string, unknown>, when: unknown): boolean {
  const after = (node: unknown): boolean | undefined => {
    const one = shape(node)
    if (one === undefined) return undefined
    if (!('slot' in one)) {
      const of = one.of.map(after)
      if (one.op === 'not') return of[0] === undefined ? undefined : !of[0]
      return of.includes(one.op === 'any') ? one.op === 'any' : of.includes(undefined) ? undefined : one.op === 'all'
    }
    const { slot, name, op, right } = one
    if (`${slot}.${name}` === '$request.approval_request') return right === null && (op === 'eq' || op === 'ne') ? op === 'ne' : undefined
    return slot === '$input' && (op === 'lt' || op === 'lte') && numberOf(right) !== undefined && countsYes(inputs.get(name)) ? false : undefined
  }
  return after(when) === false
}

export function inputsIn(table: unknown): ReadonlyMap<string, unknown> {
  const all = isObject(table) ? listOf(table['inputs']) : []
  return new Map(all.flatMap((one) => (isObject(one) && typeof one['name'] === 'string' ? [[one['name'], 'type' in one ? one : one['value']] as const] : [])))
}

export function rowsIn(table: unknown): readonly Json[] {
  return (isObject(table) ? listOf(table['rows']) : []).filter(isObject)
}

/** What actions are called, each once. `short`: two that are one have the words that go with their card in the table of a rule (`calledChoice`, cells.ts). */
export function actionNames(asked: readonly string[], short = false): readonly string[] {
  const wordOf = (name: string) => t(short && SHORT.has(name) ? `words.short-${name}` : `words.action-${name}`)
  const left = new Set(asked)
  // a pair of z0's own that is said with one word is kept apart from the names: an application may call an action "change" too
  const pairs = new Set<string>(PAIRS.filter(([, ...both]) => both.every((name) => left.has(name)) && both.every((name) => left.delete(name))).map(([one]) => one))
  const own = ORDER.filter((name) => pairs.has(name) || (OPERATION.has(name) && left.delete(name))).map(wordOf)
  // and it may have the word that z0 has for one of its own
  const taken = new Set(ORDER.map(wordOf))
  return [...own, ...[...left].map((name) => (taken.has(spaced(name)) || reveal(name) !== name ? quote(spaced(name)) : spaced(name)))]
}
/** The operations every resource has, and the two that are said of a pair of them, in the order a person thinks of them. */
const SHORT: ReadonlySet<string> = new Set(['read', 'change'])
const PAIRS = [['read', 'get', 'list'], ['change', 'update', 'patch']] as const
const OPERATION: ReadonlySet<string> = new Set(['read', 'get', 'list', 'create', 'update', 'patch', 'delete', 'restore', 'erase', 'evaluate'])
const ORDER = ['read', 'get', 'list', 'create', 'change', 'update', 'patch', 'delete', 'restore', 'erase', 'evaluate'] as const

/** What each input is that something which is drawn reads, and then those that such an input reads. */
export function notesOf(place: Place, ...drawn: readonly (Drawn | undefined)[]): readonly Note[] {
  const notes = new Map<string, Note>()
  const visit = (of: Drawn | undefined) => {
    for (const part of wordsIn(of)) {
      if (typeof part === 'string' || part.kind !== 'input' || notes.has(part.name)) continue
      const { name } = part
      const is = place.inputs.get(name)
      const note: Note = { name, said: spaced(name), is, drawn: place.inputs.has(name) ? inputDrawn(place, is, name) : says(...raw(`$input.${name}`)) }
      notes.set(name, note)
      visit(note.drawn)
    }
  }
  for (const one of drawn) visit(one)
  return [...notes.values()]
}

/** The letters of a key that the page makes: no vowel, so that nobody reads a word in it. */
export const NEUTRAL = 'bcdfghjkmnpqrstvwxz'
/** A key that the page made says nothing to anybody. */
export const isNeutral = (key: string): boolean => new RegExp(`^line-[${NEUTRAL}]{6}$`).test(key)
/** What the keys of a table say, and "Line 3" of one that says nothing, by where it is drawn: what refuses first, as a table of a permission has it. `held` is where a line stays while it is open. */
function namesOf(table: unknown, held?: Held): ReadonlyMap<string, string> {
  const inputs = inputsIn(table)
  const heads = rowsIn(table).map((row): readonly [key: string, head: Head] => {
    const key = keyOf(row)
    const effect = isObject(row['then']) ? row['then']['effect'] : undefined
    return [key, held?.key === key ? held.head : effect === 'deny' ? (isWaiting(inputs, row['when']) ? 'yes' : 'deny') : effect === 'allow' ? 'allow' : 'gives']
  })
  const drawn = HEADS.flatMap((head) => heads.filter(([, one]) => one === head)).map(([key]) => key)
  const said = (key: string) => words(key.replaceAll('-', '_'))
  // (two keys that are the same words stand behind them)
  return new Map(drawn.map((key, i) => [key, isNeutral(key) ? t('rule.line', { n: i + 1 }) : drawn.some((other) => other !== key && !isNeutral(other) && said(other) === said(key)) ? `${said(key)} (${key})` : said(key)]))
}
/** A line that stays where it was drawn while it is changed, though it refuses by now what it allowed. */
export interface Held {
  readonly key: string
  readonly head: Head
}
const keyOf = ({ key }: Json): string => (typeof key === 'string' ? key : JSON.stringify(key ?? null))
/** What a line of a table is called by its key: by its title, where it has one. */
export const calledIn = (table: unknown): ((key: string) => string) => {
  const names = namesOf(table)
  return (key) => {
    const title = rowsIn(table).find((row) => row['key'] === key)?.['title']
    return typeof title === 'string' && title !== '' ? reveal(title) : (names.get(key) ?? words(key.replaceAll('-', '_')))
  }
}

/** What a row of a permission has that no cell is for, as it is written. */
export function extrasIn({ title, then, anonymous, ...others }: Json): readonly Words[] {
  const but = (of: Json, ...left: readonly string[]): Json => Object.fromEntries(Object.entries(of).filter(([name]) => !left.includes(name)))
  const { fields, ...more } = isObject(then) ? then : {}
  const own = { ...but(others, 'key', 'when'), ...(title === undefined || typeof title === 'string' ? {} : { title }), ...(anonymous === undefined || typeof anonymous === 'boolean' ? {} : { anonymous }) }
  return [...(fields === undefined || Array.isArray(fields) ? [] : [raw(fields)]), ...[but(more, 'effect'), own].flatMap((one) => (Object.keys(one).length > 0 ? [raw(one)] : []))]
}

/** The values that each output of a table can have, of those that have a closed list. */
type Closed = ReadonlyMap<string, readonly string[]>
const closedIn = (table: unknown): Closed => new Map((isObject(table) ? listOf(table['outputs']) : []).flatMap((one) => (isObject(one) && typeof one['name'] === 'string' && Array.isArray(one['values']) ? [[one['name'], one['values'].map(String)] as const] : [])))

/** Every line of a table as it is drawn. The order of the lines of a permission says nothing: a refusal wins. With the `places` of the table, what can be changed says where it is. */
export function tableWords(table: unknown, resource: string | undefined, terms: Terms, places?: Places, held?: Held): TableWords {
  const place = placeIn(table, resource, terms, places)
  const closed = closedIn(table)
  const names = namesOf(table, held)
  const rows = rowsIn(table).map((row): RowWords => {
    const { title, when: condition, then } = row
    const others = Object.fromEntries(Object.entries(row).filter(([name]) => !['key', 'title', 'when', 'then', 'anonymous'].includes(name)))
    const key = keyOf(row)
    const effect = resource !== undefined && isObject(then) && (then['effect'] === 'allow' || then['effect'] === 'deny') ? then['effect'] : 'gives'
    const more = { ...others, ...(title === undefined || typeof title === 'string' ? {} : { title }) }
    const tree = condition === undefined ? undefined : treeOf(place, condition)
    // (of a permission its cells say the rest)
    const gives = effect !== 'gives' ? undefined : withMore(outputs(place, then, closed), more)
    return { key, name: names.get(key) ?? key, ...(typeof title !== 'string' || title === '' ? {} : { title: reveal(title) }), effect, ...(effect === 'deny' && isWaiting(place.inputs, condition) ? { waits: true } : {}), ...(gives === undefined ? {} : { gives }), ...(tree === undefined ? {} : { when: tree }), notes: notesOf(place, gives, tree) }
  })
  return { rows, ...(resource === undefined && isObject(table) ? { pick: pickOf(table), otherwise: table['default'] === undefined ? says(t('words.otherwise-none')) : outputs(place, table['default'], closed) } : {}), rest: isObject(table) ? [] : [says(...raw(table))] }
}
/** What a list does not say, as it is written, behind it. */
const withMore = (of: Drawn, more: Json): Drawn => (Object.keys(more).length === 0 ? of : { kind: 'list', of: [...(of.kind === 'list' ? of.of : [{ name: '', said: t('rule.gives'), is: null, drawn: of }]), { name: ' more', said: t('flow.also'), is: more, drawn: says(...raw(more)) }] })

/** What a row of a table of values gives. */
function outputs(place: Place, then: unknown, closed: Closed): Drawn {
  if (!isObject(then) || !Object.keys(then).every(isName)) return says(...raw(then))
  const at = place.places?.of.get(then)
  return listOfNotes(Object.entries(then).map(([name, value]) => [name, words(name), value, says(...operand(place, value, { of: words(name), among: closed.get(name) }, at === undefined ? undefined : at + pointer(name)))] as const))
}

/** How one of the lines that fit is chosen. */
function pickOf(table: Json): Drawn {
  if (table['hit'] === 'FIRST') return says(t('words.pick-first'))
  return table['hit'] === 'PRIORITY' ? listOfNotes([['', t('words.pick-priority'), null, says(...between(ranked(table).map((value) => bold(value)), ', '))]]) : says(...raw(table['hit'] ?? null))
}

/** An input by its name, and what it is. */
export const inputNamed = (inputs: ReadonlyMap<string, unknown>, name: string, resource: string | undefined, terms: Terms): Note => ({ name, said: spaced(name), is: inputs.get(name), drawn: inputDrawn({ ...NOWHERE, terms, resource: resource ?? '', ruled: resource ?? '', inputs }, inputs.get(name)) })

/** What the lines of a table can give: the name of each output with its type, or with the values it can have. */
export function outputsOf(table: unknown): Drawn {
  return listOfNotes((isObject(table) ? listOf(table['outputs']) : []).map((one, i) => {
    if (!isObject(one) || typeof one['name'] !== 'string' || Object.keys(one).length !== 2 || !(Array.isArray(one['values']) || isName(one['type']))) return [String(i), t('flow.also'), one, says(...raw(one))] as const
    return [one['name'], words(one['name']), one, says(...(Array.isArray(one['values']) ? between(listOf(one['values']).map((value) => operand(NOWHERE, value)), ', ') : bold(String(one['type']))))] as const
  }))
}
const NOWHERE: Place = { terms: { one: undefined, oneOf: spaced, fieldsOf: () => [], many: spaced, listOf: () => undefined, at: () => undefined, acts: () => false }, resource: '', ruled: '', counted: false, inputs: new Map() }

/** The values of the output that ranks the rows, first first. */
function ranked(table: Json): readonly string[] {
  const [first] = listOf(table['outputs'])
  return isObject(first) ? listOf(first['values']).filter((value) => typeof value === 'string') : []
}
