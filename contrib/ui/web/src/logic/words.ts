// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule in sentences. A rule is a table of rows (docs/policy-reference.md); each has a condition of one grammar, whoever wrote it, and this module has
// words for every shape of that grammar. It is total: a part it has no words for is given as it is written (`raw`), so nothing of a rule is ever left
// out, and nothing is guessed. A number keeps its digits and its comparison: "above 10" is `gt`, "10 or more" is `gte`. The labels are the documents'; the
// names an application gave (of its actions, inputs, modules) stay its names. The sentences are the catalogue's (locales/en.json, `words.*`).
import { t } from '../i18n'
import { type FieldDoc, pointer } from '../sdk'
import { exactValue, fieldLabel, isNumberOfRecord, numberText, spaced, words } from './fields'
import { look, quote, reveal } from './looks'
import { refOptions } from './refs'

/** What a value of a rule is, for the box it is changed in: a number, a text, one of a closed list, somebody, a record of a list, a day, an instant, a length of time as the grammar writes it or in seconds, a yes or no. */
export type Kind = 'number' | 'text' | 'choice' | 'who' | 'record' | 'date' | 'time' | 'span' | 'seconds' | 'yes'
/** The literal that a piece of a sentence was made from: its place in the table, a JSON Pointer, and what it takes. */
export interface Spot {
  readonly at: string
  readonly is: Kind
  /** What it is a value of, "amount", where the sentence says it. */
  readonly of?: string | undefined
  /** The type of the field it is compared with, and how many digits that has after the point. */
  readonly type?: string | undefined
  readonly scale?: number | undefined
  /** The values of the closed list. */
  readonly among?: readonly string[] | undefined
}

/** An id in a sentence, which a person reads as a name (actors.ts): of whoever acts, or of a record, with the list that its name is read from when the documents say which. */
export interface IdPart {
  readonly kind: 'who' | 'record'
  readonly text: string
  readonly list?: string | undefined
  readonly spot?: Spot
}
/**
 * A piece of a sentence: a text, a value that is compared with, an id, an input by its name, or a part that has no words, as it is written. `note` is what an
 * input is, where the sentence has a word of its own for it. `spot` is the literal that a value or an id stands for, when the table's places were asked for
 * (`placesOf`) and it can be changed by itself: a word for something else ("is an owner", "at least one") has none, and neither has a text of a formula.
 */
export type Part = string | { readonly kind: 'value' | 'raw'; readonly text: string; readonly spot?: Spot } | { readonly kind: 'input'; readonly text: string; readonly name: string; readonly note?: Phrase } | IdPart
export type Phrase = readonly Part[]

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

/** What an input is, for a sentence that calls it by its name. */
export interface Note {
  readonly name: string
  readonly said: string
  readonly words: Phrase
  /** The input, as the rule has it. */
  readonly is: unknown
}

/** One row in words. */
export interface RowWords {
  readonly key: string
  /** The key in words, which says what the row is for. */
  readonly name: string
  /** What its writer calls it, with what nobody would see of it. It may say anything, so it stands beside the sentence of the row and never in its place. */
  readonly title?: string
  readonly effect: 'allow' | 'deny' | 'gives' | 'step'
  /** It refuses until others have said yes: it reads the request for an approval that a write cites. */
  readonly waits?: true
  readonly words: Phrase
  /** What each input is that the words call by its name, themselves or in such a note. An input that is said in full has none. */
  readonly notes: readonly Note[]
}

/** The heading that a row stands under, in the order in which a page has them: what refuses, what needs the yes of others, what allows, what a table of values gives. */
export const HEADS = ['deny', 'yes', 'allow', 'gives'] as const
export const headOf = ({ effect, waits }: RowWords): (typeof HEADS)[number] | 'step' => (waits === true ? 'yes' : effect)

/** A rule in words: what refuses, what allows; or, of a table of values, what gives. */
export interface TableWords {
  readonly rows: readonly RowWords[]
  /** Of a table of values: how one row is chosen, and what it gives when none fits. */
  readonly pick?: Phrase
  readonly otherwise?: Phrase
  /** What of the table has no words. */
  readonly rest: readonly Phrase[]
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

export const raw = (value: unknown): Phrase => [{ kind: 'raw', text: reveal(JSON.stringify(value ?? null)) }]
export const bold = (text: string, spot?: Spot): Phrase => [{ kind: 'value', text, ...(spot === undefined ? {} : { spot }) }]
/** A text of the rule in quotation marks, with what nobody would see of it. */
const quoted = (text: string, spot?: Spot): Phrase => bold(quote(text), spot)
const input = (name: string, said = spaced(name)): Phrase => [{ kind: 'input', text: said, name }]

/** A sentence of the catalogue with its places filled. */
export function phrase(key: string, places: Readonly<Record<string, Phrase | string>> = {}): Phrase {
  return t(key)
    .split(/(\{\w+\})/)
    .flatMap((piece): Phrase => {
      const place = /^\{(\w+)\}$/.exec(piece)?.[1]
      const filled = place === undefined || !Object.hasOwn(places, place) ? piece : (places[place] ?? piece)
      return typeof filled === 'string' ? (filled === '' ? [] : [filled]) : filled
    })
}

/** A sentence as a text, each id as `called` has it. */
export const plain = (of: Phrase, called: (id: IdPart) => string = ({ text }) => text): string => of.map((part) => (typeof part === 'string' ? part : part.kind === 'who' || part.kind === 'record' ? called(part) : part.text)).join('')

const brackets = (what: Phrase): Phrase => phrase('words.brackets', { what })

/** Names between quotation marks, in a sentence: “Large” and “Few”. */
export const quotedNames = (names: readonly string[]): string => plain(joined(names.map((name) => [`“${name}”`]), 'and'))

/** "a, b or c". */
export function joined(items: readonly Phrase[], how: 'and' | 'or'): Phrase {
  const last = items.at(-1)
  if (last === undefined) return []
  if (items.length === 1) return last
  const before = items.slice(0, -1).flatMap((item, i): Phrase => (i === 0 ? item : [', ', ...item]))
  return phrase(`words.${how}`, { before, last })
}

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
  /** The words of a closed list: the kinds of a caller, the kinds of a sign-in. */
  readonly list?: 'kind' | 'token'
  /** How the members of a set stand together: any of them, or all. */
  readonly how?: 'and' | 'or'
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
  /** Of a count of one record: what that is called, "its customer". */
  readonly of?: string
  readonly inputs: ReadonlyMap<string, unknown>
  /** The places of the table, for whoever changes a value of it. */
  readonly places?: Places | undefined
  /** In a flow, what the names of its conditions and values are (flow-words.ts); a rule has none. */
  readonly flow?: FlowNames
}

/** A name of a flow in words, the field of a record it is, and when it speaks of that. */
export interface Given {
  readonly said: Phrase
  readonly resource: string
  readonly name: string
  readonly tense?: string
}
export interface FlowNames {
  /** `$input.amount`, `$item.id`, `$steps.pay.id`: the slot, and the name in it. Undefined for a name that is none of the flow. */
  readonly named: (slot: string, name: string) => Given | undefined
  /** A comparison that a flow has a sentence for, such as that a step went through. */
  readonly says: (atom: Atom) => Phrase | undefined
}

const TENSES: Readonly<Record<string, string>> = { $old: 'was', $new: 'will' }
const SIDES: ReadonlySet<string> = new Set(['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'in', 'not_in', 'has', 'lacks', 'intersects', 'subset', 'superset'])
/** The other way round of a comparison, for a `not` over one: both are unknown together. */
export const OPPOSITE: Readonly<Record<string, string>> = { eq: 'ne', ne: 'eq', gt: 'lte', lte: 'gt', lt: 'gte', gte: 'lt', in: 'not_in', not_in: 'in', has: 'lacks', lacks: 'has', intersects: 'apart', subset: 'not-subset', superset: 'not-superset' }

export interface Atom {
  readonly slot: string
  readonly name: string
  readonly op: string
  readonly right: unknown
  /** The comparison as the table has it, and the member of it that holds the right side: a `not` over it is taken into `op`. */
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

const FUNCTIONS: ReadonlySet<string> = new Set(['round', 'trim', 'length', 'abs', 'concat', 'min', 'max', 'split_part', 'fold', 'date'])
const SUMS: Readonly<Record<string, string>> = { '+': '+', '-': '−', '*': '×', '/': '÷' }
const AGGREGATES: ReadonlySet<string> = new Set(['count', 'sum', 'min', 'max', 'mean', 'median'])

/** A name of the grammar, which has nothing in it but letters, digits and underscores. A text that is none is shown as it is written, and never inside a sentence of ours. */
const isName = (value: unknown): boolean => typeof value === 'string' && /^\w+$/.test(value)

/** A label as it is inside a sentence: "discount", and "API key" as it is. */
const lowered = (text: string): string => (/^\S+\p{Lu}/u.test(text) ? text : text.charAt(0).toLocaleLowerCase() + text.slice(1))

/** A name that ends in one of these is no noun: "the ends at of the request" is no sentence, "the “Ends at” of the request" is. */
const NO_NOUN = /_(at|by|for|from|in|of|on|to|until|via|with)$/

/**
 * The label of a field of a record of `resource`; with its name behind it when another field has the same label. `alone` is for one that is not a word of a
 * sentence, or that stands in quotation marks already.
 */
export function label(place: Place, resource: string, name: string, alone = false): string {
  if (STAMPED.has(name)) return t(`words.field-${name}`)
  const fields = place.terms.fieldsOf(resource)
  const field = fields.find((one) => one.name === name)
  const own = field === undefined ? words(name.replace(/_id$/, '')) : fieldLabel(field)
  const said = !alone && NO_NOUN.test(name) && own === words(name) ? `“${own}”` : lowered(own)
  return fields.some((one) => one.name !== name && look(lowered(fieldLabel(one))) === look(lowered(own))) ? `${said} (${name})` : said
}

/** What a rule calls a field of the record it rules. */
export const fieldWord = (fields: readonly FieldDoc[], name: string): string => label({ ...NOWHERE, terms: { ...NOWHERE.terms, fieldsOf: () => fields } }, '', name, true)

/** A field of the record that is judged, from where it is spoken of: "its amount", or, in a count, "the amount of the quote". */
function ofRecord(place: Place, resource: string, name: string): string {
  const field = label(place, resource, name)
  return place.counted ? t('words.of-record', { field, one: oneOf(place) }) : t('words.its', { field })
}

/** What one record of the rule is called. */
const oneOf = (place: Place): string => place.terms.one ?? t('form.one')

/** A name that a rule reads ($slot.name) on the right of a comparison. */
export function reference(place: Place, ref: string): Phrase {
  const [, from = '', of = ''] = /^(\$steps\.\w+|\$\w+)\.(\w+)$/.exec(ref) ?? []
  const given = place.flow?.named(from, of)
  if (given !== undefined) return given.tense === undefined ? given.said : phrase(given.tense === 'was' ? 'words.old' : 'words.new', { field: given.said })
  const [, slot = '', name = ''] = /^\$(\w+)\.(\w+)$/.exec(ref) ?? []
  switch (slot) {
    case 'input':
      return input(name)
    case 'record':
      return name === 'id' ? phrase('words.this-record', { one: oneOf(place) }) : [ofRecord(place, place.ruled, name)]
    case 'old':
    case 'new':
      return phrase(`words.${slot}`, { field: ofRecord(place, place.ruled, name) })
    case 'actor':
      return ['id', 'via'].includes(name) ? phrase(`words.actor-${name}`) : raw({ ref })
    case 'request':
      return ['writers', 'at', 'approval_request', 'kind', 'action', 'token', 'handler', 'scopes', 'auth_age', 'amr'].includes(name) ? phrase(`words.request-${name}`) : raw({ ref })
    default:
      return raw({ ref })
  }
}

/** A value of the grammar, beside the field it is compared with. `at` is its place, when it is one that can be changed. */
export function operand(place: Place, resource: string, value: unknown, beside: Beside = {}, at?: string): Phrase {
  if (isObject(value) && Object.keys(value).length === 0) return [t('cell.open')] // (still to be said, which nothing that is saved holds)
  const { field } = beside
  const spot = (is: Kind, among = beside.among): Spot | undefined => (at === undefined ? undefined : { at, is, ...(beside.of === undefined ? {} : { of: beside.of }), ...(field === undefined ? {} : { type: field.type, ...(field.scale === undefined ? {} : { scale: field.scale }) }), ...(among === undefined ? {} : { among }) })
  const within = (...names: readonly string[]) => (at === undefined ? undefined : at + pointer(...names))
  const number = numberOf(value)
  if (number !== undefined) return bold(field !== undefined && isNumberOfRecord(field) ? number : numberText(number), spot('number')) // (as far as the place says which field it is beside)
  if (typeof value === 'string') {
    if (beside.list !== undefined) return KNOWN[beside.list].has(value) ? phrase(`words.${beside.list}-${value}`) : quoted(value)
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
  if (value === null) return phrase('words.nothing')
  if (!isObject(value)) return raw(value)
  const member = memberOf(value)
  const ref = refOf(value)
  const each = (one: unknown, i: number) => operand(place, resource, one, beside, within('set', String(i)))
  if (member === undefined) return raw(value)
  const [name, of] = member
  if (name === 'flow' && typeof of === 'string') return phrase('words.the-flow', { name: quoted(of) })
  if (ref !== undefined) return reference(place, ref)
  if (name === 'now' && typeof of === 'string') {
    const far = duration(of)
    if (far === undefined) return raw(value)
    return far === '' ? phrase('words.now') : phrase(of.startsWith('-') ? 'words.ago' : 'words.from-now', { far: bold(far, at === undefined ? undefined : { at: at + pointer('now'), is: 'span', ...(beside.of === undefined ? {} : { of: beside.of }) }) })
  }
  const args = listOf(of)
  /** One value of a formula. A number in it is changed by itself. */
  const arg = (i: number) => operand(place, resource, args[i] ?? null, {}, typeof args[i] === 'string' ? undefined : within(name, String(i)))
  if (SUMS[name] !== undefined && args.length === 2) return phrase('words.sum', { a: arg(0), sign: SUMS[name], b: arg(1) })
  if (FUNCTIONS.has(name) && Array.isArray(of) && args.length > 0 && args.length < 4) return phrase(`words.fn-${name}`, { a: arg(0), b: arg(1), c: arg(2) })
  if (name === 'set' && Array.isArray(of)) return of.length === 0 ? phrase('words.set-empty') : joined(args.map(each), beside.how ?? 'and')
  /** A set inside another operation: all of its members, in brackets when there are several or when it is one more operation. */
  const inside = (one: unknown, its: string | undefined): Phrase => {
    const [kind, members] = (isObject(one) ? memberOf(one) : undefined) ?? []
    const said = operand(place, resource, one, { ...beside, how: 'and' }, its)
    return OPERATIONS.has(kind ?? '') || (kind === 'set' && listOf(members).length > 1) ? brackets(said) : said
  }
  if (OPERATIONS.has(name) && args.length === 2) return phrase(`words.set-${name}`, { a: inside(args[0], within(name, '0')), b: inside(args[1], within(name, '1')) })
  if (name === 'size') return phrase('words.set-size', { a: inside(of, within(name)) })
  return raw(value)
}

/** The operations on sets, and the names of the grammar that hold one. */
const OPERATIONS: ReadonlySet<string> = new Set(['union', 'intersection', 'difference'])
const SETS: ReadonlySet<string> = new Set(['$actor.via', '$request.writers', '$request.scopes', '$request.amr'])
const isSet = (value: unknown): boolean => SETS.has(refOf(value) ?? '') || (isObject(value) && ['set', ...OPERATIONS].includes(memberOf(value)?.[0] ?? ''))

const KNOWN: Readonly<Record<'kind' | 'token', ReadonlySet<string>>> = {
  kind: new Set(['person', 'agent', 'service', 'unknown']),
  token: new Set(['session', 'access', 'key', 'oauth', 'delegation', 'run']),
}

/** The comparisons that one member is enough for; every other takes all of them. */
const ANY_OF: ReadonlySet<string> = new Set(['in', 'not_in', 'intersects', 'apart'])

/** What is on the right of a comparison, as one text of its sentence. */
function rightSide(place: Place, resource: string, atom: Atom, beside: Beside): Phrase {
  const { op, right } = atom
  const at = placeOf(place, atom)
  if ((op === 'in' || op === 'not_in') && Array.isArray(right)) return joined(right.map((one, i) => operand(place, resource, one, beside, at === undefined ? undefined : at + pointer(String(i)))), 'or')
  return operand(place, resource, right, { ...beside, how: ANY_OF.has(op) ? 'or' : 'and' }, at)
}

const spotOf = (place: Place, atom: Atom, is: Kind, of?: string): Spot | undefined => {
  const at = placeOf(place, atom)
  return at === undefined ? undefined : { at, is, ...(of === undefined ? {} : { of }) }
}

/** The words of `op`, by what it compares: an instant is "later" than another, a set is "exactly" another. */
function wordsOfOp({ op, right }: Atom, { field }: Beside): string {
  const among = op === 'in' || op === 'not_in'
  if (among && Array.isArray(right) && right.length === 1) return op === 'in' ? 'eq' : 'ne'
  if (among && !Array.isArray(right) && !(isObject(right) && 'set' in right)) return op === 'in' ? 'among' : 'not-among'
  if ((op === 'eq' || op === 'ne') && isSet(right)) return `${op}-set`
  const at = /\.(created|updated)_at$/.test(refOf(right) ?? '')
  const spans = at || field?.type === 'time' || field?.type === 'date' || (isObject(right) && 'now' in right)
  return spans && ['gt', 'gte', 'lt', 'lte'].includes(op) ? `${op}-time` : op.replace('_', '-')
}

/** `left op right` as a sentence, `is` being the tense of the verb. */
function compared(place: Place, resource: string, left: Phrase, atom: Atom, beside: Beside, tense = 'is', side?: Phrase): Phrase {
  const { op, right } = atom
  const tensed = { is: t(`words.${tense}`), isnt: t(`words.${tense}-not`), has: t(`words.${tense}-has`), lacks: t(`words.${tense}-lacks`) }
  if (right === null && (op === 'eq' || op === 'ne')) return phrase(op === 'eq' ? 'words.op-empty' : 'words.op-filled', { left, ...tensed })
  return phrase(`words.op-${wordsOfOp(atom, beside)}`, { left, right: side ?? rightSide(place, resource, atom, beside), ...tensed })
}

/** What a comparison says without what it compares: "is … or less", "is empty", "is an owner of the app". One that has its right side already (`whole`) says that too. `type`: of what is compared. */
export function comparisonWords(place: Place, atom: Atom, type: string, whole: boolean): string {
  const said = whole ? (ofCaller(place, place.resource, atom) ?? ofMark(place, atom)?.alone) : undefined
  return plain(said ?? compared(place, place.resource, [], atom, { field: { name: atom.name, type } }, TENSES[atom.slot], whole ? undefined : ['…'])).trim()
}

/** A set that is compared with itself has something in it. */
const withItself = ({ slot, name, op, right }: Atom): boolean => ['intersects', 'apart'].includes(op) && refOf(right) === `${slot}.${name}`

/** The caller's own ids: who asks, and what they act through. */
export function ownIds(right: unknown): 'id' | 'both' | undefined {
  if (refOf(right) === '$actor.id') return 'id'
  const set = isObject(right) && Object.keys(right).length === 1 ? listOf(right['set']).map(refOf) : []
  return set.length === 2 && set.includes('$actor.id') && set.includes('$actor.via') ? 'both' : set.length === 1 && set[0] === '$actor.id' ? 'id' : undefined
}

/** Whether who asks wrote the record, themselves or through an agent; undefined for a comparison that says something else. */
function wrote({ slot, name, op, right }: Atom): string | undefined {
  const own = `${slot}.${name}` === '$request.writers' && ['has', 'lacks', 'intersects', 'apart'].includes(op) ? ownIds(right) : undefined
  return own === undefined ? undefined : `${op === 'has' || op === 'intersects' ? 'wrote' : 'not-wrote'}-${own}`
}

/**
 * A comparison that speaks of who asks, as what they are or did ("is an owner", "signed in at most 5 minutes ago"); undefined for one of something else.
 */
function ofCaller(place: Place, resource: string, atom: Atom): Phrase | undefined {
  const { slot, name, op, right } = atom
  const says = (key: string, places: Readonly<Record<string, Phrase | string>> = {}) => phrase(`words.who-${key}`, places)
  const side = (beside: Beside = {}) => rightSide(place, resource, atom, beside)
  const yes = ['eq', 'in', 'has', 'intersects'].includes(op)
  const plainOnes = op === 'eq' || op === 'ne' || ((op === 'in' || op === 'not_in') && Array.isArray(right))
  switch (`${slot}.${name}`) {
    case '$request.kind':
      return plainOnes && right !== null ? says(yes ? 'is' : 'is-not', { what: side({ list: 'kind' }) }) : undefined
    case '$actor.id':
      if (right === null) return says(op === 'eq' ? 'not-signed-in' : 'signed-in')
      return op === 'eq' || op === 'ne' || op === 'in' || op === 'not_in' ? says(yes ? 'is' : 'is-not', { what: side({ who: true }) }) : undefined
    case '$actor.owner':
    case '$actor.present':
    case '$request.anonymous': {
      if (typeof right !== 'boolean' || (op !== 'eq' && op !== 'ne')) return undefined
      const is = (op === 'eq') === right
      return says(name === 'owner' ? (is ? 'owner' : 'no-owner') : name === 'present' ? (is ? 'signed-in' : 'not-signed-in') : is ? 'visitor' : 'no-visitor')
    }
    case '$request.action': {
      const verb = verbs(op, right)
      return verb === undefined ? undefined : says(yes ? 'wants' : 'wants-other', { verb })
    }
    case '$request.handler':
      if (right === '') return says(op === 'eq' ? 'no-module' : 'module')
      return plainOnes && right !== null ? says(yes ? 'by-module' : 'by-other', { what: phrase('words.the-module', { name: side() }) }) : undefined
    case '$request.token':
      if (right === 'run' && plainOnes) return says(yes ? 'in-run' : 'not-in-run')
      return plainOnes && right !== null ? says(yes ? 'token' : 'no-token', { what: side({ list: 'token' }) }) : undefined
    case '$request.auth_age':
      return ['gt', 'gte', 'lt', 'lte'].includes(op) && numberOf(right) !== undefined ? says(`auth-${op}`, { far: bold(seconds(numberOf(right) ?? ''), spotOf(place, atom, 'seconds')) }) : undefined
    case '$request.amr':
      return op === 'has' || op === 'lacks' ? says(op === 'has' ? 'proved' : 'not-proved', { what: side() }) : undefined
    case '$request.scopes':
      return op === 'has' || op === 'lacks' ? says(op === 'has' ? 'scope' : 'no-scope', { what: side() }) : undefined
    case '$request.approval_request':
      return right === null && (op === 'eq' || op === 'ne') ? says(op === 'eq' ? 'not-approved' : 'approved') : undefined
    case '$actor.via':
      if (withItself(atom)) return says(op === 'intersects' ? 'through' : 'in-person')
      return op === 'has' || op === 'lacks' ? says(op === 'has' ? 'through-one' : 'not-through-one', { what: side({ who: true }) }) : undefined
    case '$request.writers': {
      const did = wrote(atom)
      return did === undefined ? undefined : says(did)
    }
    default:
      return undefined
  }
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

/** `field eq {ref}` of a counted record. */
const names = (ref: (text: string) => boolean) => ({ slot, op, right }: Atom): boolean => slot === '' && op === 'eq' && ref(refOf(right) ?? '')
/** The vote is on the request that the write cites. */
const onRequest = (atom: Atom): boolean => atom.name === 'approval_request_id' && names((ref) => ref === '$request.approval_request')(atom)

/** The votes that are counted, as a person says it: "approvals by people who neither asked for it nor wrote the quote". */
function votesWords(place: Place, where: readonly unknown[], said: 'votes' | 'yes' = 'votes'): Phrase {
  let parts = where
  const take = (is: (atom: Atom) => boolean): boolean => {
    const found = without(parts, (atom) => atom.slot === '' && is(atom))
    if (found !== undefined) parts = found.others
    return found !== undefined
  }
  const [cited, approves] = [take(onRequest), take(({ name, op, right }) => name === 'verdict' && op === 'eq' && right === 'approve')]
  const rejects = !approves && take(({ name, op, right }) => name === 'verdict' && op === 'eq' && right === 'reject')
  const author = (is: boolean) => take(({ name, op, right }) => name === 'by_author' && ((op === 'eq' && right === is) || (op === 'ne' && right === !is)))
  const other = author(false)
  const own = !other && author(true)
  const noWriter = take(({ name, op, right }) => name === 'created_by' && op === 'apart' && refOf(right) === '$request.writers')
  const among = without(parts, ({ slot, name, op, right }) => slot === '' && name === 'created_by' && op === 'in' && (refOf(right) ?? '').startsWith('$input.'))
  if (among !== undefined) parts = among.others
  const person = take(({ name, op, right }) => name === 'created_kind' && op === 'eq' && right === 'person')
  const of = HOLDS_VERSIONS.has(place.ruled) ? '-version' : ''
  const who = other ? (noWriter ? 'neither' : `not-asked${of}`) : own ? `asked${of}` : noWriter ? 'not-wrote' : undefined
  return [
    said === 'yes' ? t('words.yes-that') : t(approves ? 'words.votes-approve' : rejects ? 'words.votes-reject' : 'words.votes'),
    ...(cited ? [] : phrase('words.votes-any')),
    ...(who === undefined ? (person ? phrase(`words.${said}-person`) : []) : phrase(person ? `words.${said}-person-who` : `words.${said}-who`, { what: phrase(`words.votes-${who}`, { one: oneOf(place) }) })),
    ...(among === undefined ? [] : phrase('words.votes-among', { list: reference(place, refOf(among.found.right) ?? '') })),
    ...(own && noWriter ? phrase(`words.${said}-who`, { what: phrase('words.votes-not-wrote', { one: oneOf(place) }) }) : []),
    ...(parts.length > 0 ? [',', ...relative({ ...place, resource: APPROVAL, counted: true }, parts, true)] : []),
  ]
}
export const APPROVAL = 'approval'
/** The resources of core whose records have versions, one of them in force. */
export const HOLDS_VERSIONS: ReadonlySet<string> = new Set(['decision', 'flow'])

/** Whether a count that is compared so is at least one, or none; undefined when another number matters. */
function some(op: string, n: string): boolean | undefined {
  if ((op === 'gte' && n === '1') || ((op === 'gt' || op === 'ne') && n === '0')) return true
  return (op === 'lt' && n === '1') || ((op === 'eq' || op === 'lte') && n === '0') ? false : undefined
}

/** What a count says when it is compared with a number. */
interface Counted {
  /** Of who asks, behind "who". */
  readonly who?: Phrase
  /** Of whoever made the record, behind "whose": "maker has more than 3 warnings". */
  readonly whose?: Phrase
  /** Behind the record it is about. */
  readonly after: Phrase
  readonly alone: Phrase
  /** Of a count of yeses, how many are wanted, by the name of the input that counts them. */
  readonly wants?: { readonly n: Phrase; readonly isOne: boolean; readonly name: string }
}

/**
 * A count that is compared with a number, in full and not by the name of the input: "is one of the staff members", "with no lines of its own", "the status of its quote is Draft".
 * Undefined for any other input, and for a count inside another, which is called by its name and has a note.
 */
function ofCount(place: Place, atom: Atom): Counted | undefined {
  const { slot, name, op, right } = atom
  const value = slot === '$input' && !place.counted ? place.inputs.get(name) : undefined
  const n = numberOf(right)
  if (n !== undefined && isObject(value) && isObject(value['sum'])) return ofSum(place, atom, value['sum'], n)
  const { resource, where, ...more } = isObject(value) && isObject(value['count']) ? value['count'] : {}
  if (n === undefined || !['eq', 'ne', 'gt', 'gte', 'lt', 'lte'].includes(op) || typeof resource !== 'string' || !isName(resource) || Object.keys(more).length > 0) return undefined
  const counts = (what: Phrase) => phrase(`words.count-${op}`, { n: bold(n, spotOf(place, atom, 'number', spaced(name))), what })
  if (resource === APPROVAL) {
    const said = spaced(name)
    const votes = t('words.votes')
    const isOne = n === '1'
    const what = counts(!isOne ? input(name, said) : said.endsWith(votes) ? input(name, said.slice(0, -votes.length) + t('words.vote')) : phrase('words.of-the', { what: input(name, said) }))
    return { after: phrase('words.with', { what }), alone: phrase('words.there-are', { what }), ...(!countsYes(value) ? {} : { wants: { n: bold(n, spotOf(place, atom, 'number', t('words.yes'))), isOne, name } }) }
  }
  const parts = partsOf(where)
  const any = some(op, n)
  const inside: Place = { ...place, resource, counted: true }
  const many: Phrase = [place.terms.many(resource)]

  // one record, by its id: what is asked of it, as of a part of the record that names it
  const pinned = without(parts, (one) => one.name === 'id' && names((ref) => ref.startsWith('$record.'))(one))
  const is = any ?? (op === 'eq' && n === '1' ? true : undefined)
  if (pinned !== undefined && is !== undefined) {
    const field = (refOf(pinned.found.right) ?? '').replace('$record.', '')
    const of = field === 'id' ? plain(phrase('words.this-record', { one: oneOf(place) })) : ofRecord(place, place.ruled, field)
    const several = pinned.others.length > 1
    const says = (nested: boolean): Phrase => (pinned.others.length === 0 ? phrase('words.is-there', { of }) : joined(pinned.others.map((part) => sentence({ ...inside, of }, part, nested || several)), 'and'))
    return { after: phrase(is ? 'words.and-so' : 'words.unless', { what: says(false) }), alone: !is ? phrase('words.not', { what: says(false) }) : several ? brackets(says(true)) : says(true) }
  }

  // who asks: they are what is counted, or are something of it
  const own = without(parts, names((ref) => ref === '$actor.id'))
  if (own !== undefined && any !== undefined) {
    const { name: field } = own.found
    const as = field === 'id' || place.terms.acts(field.replace(/_id$/, '')) ? 'is' : field === 'created_by' ? 'made' : field === 'updated_by' ? 'changed' : 'of'
    const by = label(place, resource, field)
    // (the short sentence leaves out which field it is that names them, so the word has a note that says it)
    const them: Phrase = as === 'is' && field !== 'id' ? [{ kind: 'input', text: place.terms.many(resource), name: `${resource} ${field}`, note: phrase('words.note-own', { field: by }) }] : many
    const who = phrase(`words.${any ? 'one' : 'none'}-${as}`, { field: by, what: [...them, ...relative(inside, own.others, true)] })
    return { who, after: phrase('words.and-so', { what: phrase('words.who', { what: who }) }), alone: phrase('words.who', { what: who }) }
  }

  // the records that belong to this one, those of somebody or of the same as this one, or any others
  const part = belongs(place, parts)
  const owner = part === undefined ? ownedIn(inside, parts) : undefined
  const does = owner === undefined ? undefined : DOES[owner.is.how]
  const tail = part !== undefined ? phrase('words.of-its-own') : owner === undefined || does !== undefined || owner.is.how === 'same' ? [] : ownerWords(inside, owner.is)
  const rest = relative(inside, (part ?? owner)?.others ?? parts, any === undefined, part === undefined && tail.length > 0)
  const what = any === undefined ? counts([...many, ...tail, ...rest]) : phrase(any ? 'words.some' : 'words.no', { what: [place.terms.oneOf(resource), ...tail, ...rest] })
  const there = any === undefined ? 'are' : 'is'
  if (owner !== undefined && does !== undefined) {
    const has = phrase(does, { what })
    if (owner.is.ref === ASKS) return { who: has, after: phrase('words.and-so', { what: phrase('words.who', { what: has }) }), alone: phrase('words.who', { what: has }) }
    const whose: Phrase = [t('words.field-created_by'), ' ', ...has]
    return { whose, after: phrase('words.and-so', { what: phrase('words.its', { field: whose }) }), alone: phrase('words.its', { field: whose }) }
  }
  if (owner?.is.how === 'same') {
    const has = phrase('words.same-has', { field: label(place, resource, owner.is.field), what })
    return { after: phrase('words.while', { what: has }), alone: has }
  }
  return part === undefined ? { after: phrase(`words.while-there-${there}`, { what }), alone: phrase(`words.there-${there}`, { what }) } : { after: phrase('words.with', { what }), alone: phrase('words.it-has', { what }) }
}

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
export function ownerOf(place: Place, node: unknown): Owner | undefined {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom) || atom.slot !== '' || atom.op !== 'eq') return undefined
  const [field, ref] = [atom.name, refOf(atom.right) ?? '']
  const isSomebody = ref === ASKS || ref === MADE
  if (field === 'created_by' || field === 'updated_by') return isSomebody ? { how: field === 'created_by' ? 'wrote' : 'changed', field, ref } : undefined
  const edges = edgesOf(place, place.resource)
  const edge = edges.find((one) => one.field === field)
  if (edge === undefined || place.ruled === '') return undefined
  const isPlain = edge.called === place.terms.oneOf(edge.to) && edges.filter(({ to }) => to === edge.to).length === 1
  if (isSomebody) return place.terms.acts(edge.to) ? { how: isPlain ? 'has' : 'named', field, ref } : undefined
  if (ref === '$record.id') return edge.to === place.ruled ? { how: isPlain ? 'of' : 'named', field, ref } : undefined
  const other = edgesOf(place, place.ruled).find((one) => `$record.${one.field}` === ref && one.to === edge.to)
  return other === undefined ? undefined : { how: other.called === edge.called ? 'same' : 'named', field, ref }
}
/** That of the conditions of a count, and the others; that its field is not empty is said by it already. */
function ownedIn(inside: Place, parts: readonly unknown[]): { readonly is: Owner; readonly others: readonly unknown[] } | undefined {
  for (const [i, part] of parts.entries()) {
    const is = ownerOf(inside, part)
    if (is !== undefined) return { is, others: parts.filter((one, k) => k !== i && !isFilled(one, is.field)) }
  }
  return undefined
}
const isFilled = (node: unknown, field: string): boolean => { const atom = shape(node); return atom !== undefined && 'slot' in atom && atom.slot === '' && atom.name === field && atom.op === 'ne' && atom.right === null }
const DOES: Readonly<Partial<Record<Owner['how'], string>>> = { has: 'words.does-have', wrote: 'words.does-wrote', changed: 'words.does-changed' }
/** Whose they are, behind what they are called: " of the one who asks", and behind "how many" too: " the one who asks has". */
export function ownerWords(place: Place, { how, field, ref }: Owner, isHowMany = false): Phrase {
  const one = oneOf(place)
  const other = ref.replace('$record.', '')
  const who = ref === ASKS ? phrase('words.actor-id') : ref === MADE ? phrase('words.the-maker', { one }) : ref === '$record.id' ? phrase('words.this-record', { one }) : phrase('words.of-this', { field: label(place, place.ruled, other), one })
  return phrase(`words.owner-${how}${isHowMany && DOES[how] !== undefined ? '-many' : ''}`, { who, one, field: label(place, place.resource, field) })
}
/** The conditions without the one that the field which is worked with is not empty, and whether that was there. */
function withoutEmpty(where: unknown, field: unknown): { readonly parts: readonly unknown[]; readonly note: Phrase } {
  const all = partsOf(where)
  const parts = all.filter((part) => typeof field !== 'string' || !isFilled(part, field))
  return { parts, note: parts.length === all.length ? [] : phrase('words.of-those-with') }
}

/** The same of a sum: "the invoices that the one who asks made add up to more than 500 in amount". */
function ofSum(place: Place, atom: Atom, { resource, field, where, ...more }: Json, n: string): Counted | undefined {
  if (!['eq', 'ne', 'gt', 'gte', 'lt', 'lte'].includes(atom.op) || typeof resource !== 'string' || typeof field !== 'string' || ![resource, field].every(isName) || Object.keys(more).length > 0) return undefined
  const { parts, note } = withoutEmpty(where, field)
  const what: Phrase = [...phrase(`words.sum-${atom.op}`, { what: kept(place, resource, parts, true), n: bold(n, spotOf(place, atom, 'number', spaced(atom.name))), field: label(place, resource, field) }), ...note]
  return { after: phrase('words.and-so', { what }), alone: what }
}

/** The counted records that belong to the record of the rule: an edge that has its name points at it. */
const belongs = (place: Place, parts: readonly unknown[]) => (place.ruled === '' ? undefined : without(parts, (atom) => atom.name === `${place.ruled}_id` && names((ref) => ref === '$record.id')(atom)))

/** Whoever made a record, or changed it last: "that they made"; undefined for a comparison of something else. */
function authored(place: Place, atom: Atom): { readonly that: Phrase; readonly alone: Phrase } | undefined {
  const { slot, name, op, right } = atom
  if ((slot !== '' && (slot !== '$record' || place.counted)) || (name !== 'created_by' && name !== 'updated_by') || right === null || !(op === 'eq' || op === 'ne' || (op === 'in' && Array.isArray(right)))) return undefined
  const did = `${op === 'ne' ? 'not-' : ''}${name === 'created_by' ? 'made' : 'changed'}`
  const who = rightSide(place, place.resource, atom, { who: true })
  return { that: refOf(right) === '$actor.id' && !place.counted ? phrase(`words.that-they-${did}`) : phrase(`words.that-${did}`, { who }), alone: phrase(`words.who-${did}`, { who, it: place.of ?? t('words.it') }) }
}

/** A yes or no of the record: "that is marked “urgent”"; undefined for a comparison of something else. */
function ofMark(place: Place, { slot, name, op, right }: Atom): { readonly alone: Phrase; readonly that?: Phrase; readonly those?: Phrase } | undefined {
  if (typeof right !== 'boolean' || (op !== 'eq' && op !== 'ne')) return undefined
  const outer = place.counted && slot !== ''
  const yes = (op === 'eq') === right ? 'marked' : 'unmarked'
  const field = bold(`“${label(place, outer ? place.ruled : place.resource, name, true)}”`)
  const is = t(`words.${TENSES[slot] ?? 'is'}${yes === 'marked' ? '' : '-not'}`)
  const alone = phrase('words.marked', { it: outer ? phrase('words.the', { one: oneOf(place) }) : (place.of ?? t('words.it')), is, field })
  return outer ? { alone } : { alone, that: phrase('words.that-is-marked', { is, field }), those: phrase(`words.that-are-${yes}`, { field }) }
}

/** A comparison: a sentence that stands alone, and what is said of the record itself, after "whose", or after "that is" when it says which record it is. */
interface Clause {
  readonly alone: Phrase
  readonly whose?: Phrase
  readonly that?: Phrase
  /** The same of several. */
  readonly those?: Phrase
}

function clause(place: Place, atom: Atom): Clause {
  const { slot, name } = atom
  const says = place.flow?.says(atom)
  if (says !== undefined) return { alone: says }
  const given = place.flow?.named(slot, name)
  if (given !== undefined) return { alone: compared(place, given.resource, given.said, atom, besideOf(place, given.resource, given.name), given.tense) }
  const caller = ofCaller(place, place.resource, atom)
  if (caller !== undefined) return { alone: phrase('words.who', { what: caller }) }
  const count = ofCount(place, atom)
  if (count !== undefined) return { alone: count.alone }
  if (slot === '$input') return { alone: compared(place, place.resource, input(name), atom, { of: spaced(name) }) }
  if (slot === '$request' || slot === '$actor') {
    const left = reference(place, `${slot}.${name}`)
    if (left.some((part) => typeof part !== 'string')) return { alone: raw({ field: `${slot}.${name}`, [atom.op]: atom.right }) }
    return { alone: compared(place, place.resource, left, atom, { who: name === 'writers' || name === 'via' || name === 'id' }) }
  }
  if (slot !== '' && slot !== '$record' && slot !== '$old' && slot !== '$new') return { alone: raw({ field: `${slot}.${name}`, [atom.op]: atom.right }) }
  const author = authored(place, atom)
  if (author !== undefined) return author
  const marked = ofMark(place, atom)
  if (marked !== undefined) return marked
  const outer = place.counted && slot !== '' // a field of the record that is judged, beside the records that are counted
  const resource = outer ? place.ruled : place.resource
  const beside = besideOf(place, resource, name)
  const tense = TENSES[slot] ?? 'is'
  const own = label(place, resource, name)
  const whole = outer ? ofRecord(place, resource, name) : place.of !== undefined ? t('words.of-one', { field: own, of: place.of }) : place.counted ? own : t('words.its', { field: own })
  const alone = compared(place, resource, [whole], atom, beside, tense)
  if (slot === '' && name === 'id' && atom.op === 'eq' && atom.right !== null && place.of === undefined) {
    const what = refOf(atom.right) === '$actor.id' && !place.counted ? phrase('words.themselves') : rightSide(place, resource, atom, beside)
    return { alone, that: phrase('words.that-is', { what }), those: phrase('words.that-are', { what }) }
  }
  if (outer) return { alone }
  // (they are who asks: a sentence about the record that is judged has named them)
  const they = !place.counted && refOf(atom.right) === '$actor.id' && (atom.op === 'eq' || atom.op === 'ne')
  return { alone, whose: they ? phrase('words.they-are', { field: own, are: t(`words.${tense}-they${atom.op === 'eq' ? '' : '-not'}`) }) : compared(place, resource, [own], atom, beside, tense) }
}

/** What a value that is compared with a field of a resource is read as. */
export function besideOf(place: Place, resource: string, name: string): Beside {
  const field = ['created_at', 'updated_at'].includes(name) ? { name, type: 'time' } : place.terms.fieldsOf(resource).find((one) => one.name === name)
  return name === 'created_kind' ? { list: 'kind' } : { ...(resource === 'approval_request' && name === 'operation' ? { operation: true } : {}), field, who: HOLDS_AN_ID.has(name), record: recordIn(place, resource, name, field), ...(place.places === undefined ? {} : { of: label(place, resource, name, true) }) }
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

/** "It has fewer than n votes, or nobody was asked": a count of the votes on the request is none when nobody was asked, so the count alone says both. */
function votesOrNone(place: Place, { op, of }: Group): Pick<Counted, 'after' | 'alone' | 'wants'> | undefined {
  if (op !== 'any' || of.length !== 2) return undefined
  const atoms = of.map(shape)
  const asked = atoms.find((one) => one !== undefined && 'slot' in one && `${one.slot}.${one.name}` === '$request.approval_request' && one.op === 'eq' && one.right === null)
  const count = atoms.find((one): one is Atom => one !== undefined && one !== asked && 'slot' in one && one.slot === '$input' && one.op === 'lt' && Number(numberOf(one.right)) >= 1)
  const read = count === undefined ? undefined : place.inputs.get(count.name)
  const votes = isObject(read) && isObject(read['count']) && read['count']['resource'] === APPROVAL ? without(partsOf(read['count']['where']), onRequest) : undefined
  const said = asked === undefined || count === undefined || votes === undefined ? undefined : ofCount(place, count)
  return said?.wants === undefined ? said : { ...said, alone: yesWords(place, 'lacks', said.wants) }
}

/** How many have to say yes before a condition holds no more, where it says that and nothing else; undefined for any other. */
export function wantsIn(place: Place, node: unknown): string | undefined {
  const one = shape(node)
  const wants = one === undefined ? undefined : 'slot' in one ? (one.op === 'lt' ? ofCount(place, one)?.wants : undefined) : votesOrNone(place, one)?.wants
  return wants === undefined ? undefined : plain(wants.n)
}

/** "until 1 other person has said yes", or that they have not yet: whose yes it is stands in a note of that word. */
function yesWords(place: Place, how: 'until' | 'lacks', { n, isOne, name }: NonNullable<Counted['wants']>): Phrase {
  const read = place.inputs.get(name)
  const where = isObject(read) && isObject(read['count']) ? read['count']['where'] : undefined
  const has = (field: string) => without(partsOf(where), (atom) => atom.slot === '' && atom.name === field) !== undefined
  const whose = !has('by_author') ? 'any' : has('created_kind') || how === 'lacks' ? 'other' : 'other-both'
  return phrase(`words.${how}-${whose}_${isOne ? 'one' : 'other'}`, { n, yes: [{ kind: 'input', text: t('words.yes'), name, note: votesWords(place, partsOf(where), 'yes') }] })
}

/** A condition as a sentence that stands alone; what is inside another group stands in brackets. */
export function sentence(place: Place, node: unknown, nested = false): Phrase {
  const one = shape(node)
  if (one === undefined) return raw(node)
  if ('slot' in one) return clause(place, one).alone
  const merged = votesOrNone(place, one)
  if (merged !== undefined) return merged.alone
  const inside = one.of.map((part) => sentence(place, part, true))
  const said = one.op === 'not' ? phrase('words.not', { what: inside[0] ?? [] }) : one.op === 'any' && inside.length > 1 ? phrase('words.either', { what: joined(inside, 'or') }) : joined(inside, 'and')
  return nested && one.op !== 'not' && one.of.length > 1 ? brackets(said) : said
}

/** The place of the conditions of the lines of a table. */
export const placeIn = (table: unknown, resource: string | undefined, terms: Terms, places?: Places): Place => ({ terms, resource: resource ?? '', ruled: resource ?? '', counted: false, inputs: inputsIn(table), places })

/** One condition of a table, or one term of it, as a sentence that stands alone. */
export const conditionWords = (table: unknown, node: unknown, resource: string | undefined, terms: Terms): Phrase => sentence(placeIn(table, resource, terms), node)

/** Which of the records of a resource: " whose status is Draft, where …". `plural`: of several, or of one. `isAfter`: it is said already whose they are. */
export function relative(inside: Place, parts: readonly unknown[], plural: boolean, isAfter = false): Phrase {
  const [that, whose, others]: [Phrase[], Phrase[], Phrase[]] = [[], [], []]
  for (const part of parts) {
    const atom = shape(part)
    const said: Clause = atom !== undefined && 'slot' in atom ? clause(inside, atom) : { alone: sentence(inside, part) }
    if (said.that !== undefined) that.push(plural ? (said.those ?? said.that) : said.that)
    else if (said.whose === undefined) others.push(said.alone)
    else whose.push(said.whose)
  }
  return [...withWhose(that, whose, isAfter), ...others.flatMap((said): Phrase => phrase('words.where', { what: said }))]
}

/** " that they made, whose status is Draft and whose amount is above 10". */
function withWhose(that: readonly Phrase[], whose: readonly Phrase[], isAfter = false): Phrase {
  const [first, ...more] = whose
  const what = first === undefined ? [] : joined([first, ...more.map((one) => phrase('words.and-whose', { what: one }))], 'and')
  return [...(that.length > 0 ? [' ', ...joined(that, 'and')] : []), ...(first === undefined ? [] : phrase(that.length > 0 || isAfter ? 'words.that-whose' : 'words.whose', { what }))]
}

/** The records a read keeps: "quotes whose status is Draft", or "its lines" when they belong to the record. */
function kept(place: Place, resource: string, parts: readonly unknown[], the = false): Phrase {
  if (resource === APPROVAL) return votesWords(place, parts)
  const inside: Place = { ...place, resource, counted: true }
  const part = belongs(place, parts)
  const owner = part === undefined ? ownedIn(inside, parts) : undefined
  const many = place.terms.many(resource)
  return [part !== undefined ? t('words.its', { field: many }) : the ? t('words.the', { one: many }) : many, ...(owner === undefined ? [] : ownerWords(inside, owner.is)), ...relative(inside, (part ?? owner)?.others ?? parts, true, owner !== undefined)]
}

/** What an input of a rule is. */
export function inputWords(place: Place, value: unknown, called = ''): Phrase {
  if (!isObject(value)) return operand(place, place.resource, value, { of: spaced(called) }, place.places?.inputs.get(called))
  if (typeof value['name'] === 'string' && typeof value['type'] === 'string' && isName(value['type']) && Object.keys(value).length === 2) return phrase('words.input-given', { type: value['type'] })
  const [name, of] = memberOf(value) ?? ['']
  if (!isObject(of) || typeof of['resource'] !== 'string') return operand(place, place.resource, value, {}, place.places?.inputs.get(called))
  const { resource, where, field, edge, key, down, from, ...rest } = of
  const what = typeof resource === 'string' ? resource : ''
  if (Object.keys(rest).length > 0 || ![what, field ?? what, edge ?? what, key ?? what].every(isName)) return raw(value)
  const read = typeof field === 'string' ? label(place, what, field) : ''
  // of one record, by its id, every value that is read is the one it has
  const one = without(partsOf(where), (atom) => atom.name === 'id' && names((ref) => ref.startsWith('$record.'))(atom))
  if (one?.others.length === 0 && ['min', 'max', 'mean', 'median', 'values'].includes(name)) return phrase('words.of-one', { field: read, of: operand(place, what, one.found.right) })
  if (name === 'count' && what === APPROVAL) return kept(place, what, partsOf(where))
  const { parts, note } = withoutEmpty(where, field)
  if (AGGREGATES.has(name)) return [...phrase(`words.input-${name}`, { field: read, what: kept(place, what, parts, name !== 'count') }), ...note]
  if (name === 'values') return [...phrase('words.input-values', { field: read, what: kept(place, what, parts, true) }), ...note]
  if (name === 'path' && typeof edge === 'string') {
    return phrase(key !== undefined ? 'words.input-path-by' : down === true ? 'words.input-path-down' : 'words.input-path', {
      from: operand(place, place.resource, from),
      edge: label(place, what, edge),
      key: typeof key === 'string' ? label(place, what, key) : '',
      what: place.terms.many(what),
    })
  }
  return raw(value)
}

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

/** What a request does, of the actions it may be: "read", "create or change", "approve or reject"; those of the application by their own names. */
function verbs(op: string, right: unknown): Phrase | undefined {
  const asked = Array.isArray(right) ? (right as unknown[]) : [right]
  return !['eq', 'ne', 'in', 'not_in'].includes(op) || asked.length === 0 || !asked.every((name) => typeof name === 'string') ? undefined : joined(actionWords(asked), 'or')
}
/** Actions in the words of a rule, each once. `short`: two that are one have the words that go with their card in the table of a rule (`calledChoice`, cells.ts). */
export function actionWords(asked: readonly string[], short = false): readonly Phrase[] {
  const wordOf = (name: string) => t(short && SHORT.has(name) ? `words.short-${name}` : `words.action-${name}`)
  const left = new Set(asked)
  // a pair of z0's own that is said with one word is kept apart from the names: an application may call an action "change" too
  const pairs = new Set<string>(PAIRS.filter(([, ...both]) => both.every((name) => left.has(name)) && both.every((name) => left.delete(name))).map(([one]) => one))
  const own = ORDER.filter((name) => pairs.has(name) || (OPERATION.has(name) && left.delete(name))).map(wordOf)
  // and it may have the word that z0 has for one of its own
  const taken = new Set(ORDER.map(wordOf))
  return [...own.map((one) => bold(one)), ...[...left].map((name) => (taken.has(spaced(name)) || reveal(name) !== name ? quoted(spaced(name)) : bold(spaced(name))))]
}
/** The operations every resource has, and the two that are said of a pair of them, in the order a person thinks of them. */
const SHORT: ReadonlySet<string> = new Set(['read', 'change'])
const PAIRS = [['read', 'get', 'list'], ['change', 'update', 'patch']] as const
const OPERATION: ReadonlySet<string> = new Set(['read', 'get', 'list', 'create', 'update', 'patch', 'delete', 'restore', 'erase', 'evaluate'])
const ORDER = ['read', 'get', 'list', 'create', 'change', 'update', 'patch', 'delete', 'restore', 'erase', 'evaluate'] as const

/** Whoever a comparison names, for the beginning of a sentence: "a person", "the flow …", "the module …", "an owner of the app". The first that a rule has begins it. */
const NAMED = ['$request.kind', '$actor.id', '$request.handler', '$actor.owner']
function named(place: Place, atom: Atom): Phrase | undefined {
  if ((atom.op !== 'eq' && atom.op !== 'in') || atom.right === null || atom.right === '') return undefined
  const side = (beside: Beside) => rightSide(place, place.resource, atom, beside)
  switch (`${atom.slot}.${atom.name}`) {
    case '$request.kind':
      return side({ list: 'kind' })
    case '$actor.id':
      return side({ who: true })
    case '$request.handler':
      return phrase('words.the-module', { name: side({}) })
    case '$actor.owner':
      return atom.right === true ? phrase('words.an-owner') : undefined
    default:
      return undefined
  }
}

/** "a quote", "an invoice". */
export const anyOf = (one: string): Phrase => phrase(/^[aeio]/i.test(one) ? 'words.an' : 'words.a', { one })

/** The ways in which a person signs in. A person who acts for themselves with one of them, and in no other way, is there in person: nothing of tokens is said. */
const OWN_LOGIN: ReadonlySet<unknown> = new Set(['session', 'access', 'key', 'oauth'])
const isOwnLogin = ({ slot, name, op, right }: Atom): boolean => `${slot}.${name}` === '$request.token' && op === 'in' && Array.isArray(right) && new Set(right).size === OWN_LOGIN.size && right.every((one) => OWN_LOGIN.has(one))
const isDirect = (atom: Atom): boolean => `${atom.slot}.${atom.name}` === '$actor.via' && atom.op === 'apart' && withItself(atom)
const isPerson = ({ slot, name, op, right }: Atom): boolean => `${slot}.${name}` === '$request.kind' && op === 'eq' && right === 'person'
const isNoFlow = ({ slot, name, op, right }: Atom): boolean => `${slot}.${name}` === '$request.token' && op === 'ne' && right === 'run'

/** The condition of a row of a permission: who asks to do what with which record, and when. `waits`: the row refuses until others have said yes. */
function request(place: Place, when: unknown, waits: boolean): Phrase {
  const one = oneOf(place)
  const record = anyOf(one)
  let parts = partsOf(when)
  const alone = without(without(parts, isDirect)?.others ?? [], isOwnLogin)
  const themselves = alone !== undefined && without(parts, isPerson) !== undefined
  if (themselves) parts = alone.others
  // (a kind beside a name is no noun: "Bob, in person and not through an AI")
  const kind = without(parts, isPerson)
  const asPerson = kind !== undefined && without(kind.others, ({ slot, name, op, right }) => `${slot}.${name}` === '$actor.id' && (op === 'eq' || op === 'in') && right !== null) !== undefined
  if (asPerson && !themselves) parts = kind.others
  const noFlow = without(parts, isNoFlow)
  if (noFlow !== undefined) parts = noFlow.others
  // the sentence begins with whoever a comparison names: a kind of caller before an id, and an id before a module, which may act for a person
  const nouns = parts.flatMap((part) => {
    const atom = shape(part)
    const noun = atom !== undefined && 'slot' in atom ? named(place, atom) : undefined
    return noun === undefined || atom === undefined || !('slot' in atom) ? [] : [{ part, noun, rank: NAMED.indexOf(`${atom.slot}.${atom.name}`) }]
  })
  const { part: subject, noun: who } = nouns.sort((a, b) => a.rank - b.rank)[0] ?? { part: undefined, noun: undefined }
  const first = shape(subject)
  const several = first !== undefined && 'slot' in first && Array.isArray(first.right) && first.right.length > 1 // (what is said of them is said of each)
  let does: Phrase | undefined
  const [are, counted, that, whose, others]: [Phrase[], Phrase[], Phrase[], Phrase[], Phrase[]] = [[], [], [], [], []]
  for (const part of parts) {
    if (part === subject) continue
    const atom = shape(part)
    if (atom === undefined || !('slot' in atom)) {
      const votes = atom === undefined ? undefined : votesOrNone(place, atom)
      others.push(votes === undefined ? phrase('words.and-so', { what: sentence(place, part) }) : waits && votes.wants !== undefined ? yesWords(place, 'until', votes.wants) : votes.after)
      continue
    }
    const name = `${atom.slot}.${atom.name}`
    const verb = name === '$request.action' && does === undefined ? verbs(atom.op, atom.right) : undefined
    const caller = verb === undefined ? ofCaller(place, place.resource, atom) : undefined
    const count = ofCount(place, atom)
    if (verb !== undefined) does = phrase(atom.op === 'eq' || atom.op === 'in' ? 'words.does' : 'words.does-other', { verb, record })
    else if (wrote(atom) !== undefined) that.push(phrase(`words.that-${wrote(atom) ?? ''}`))
    else if (caller !== undefined) are.push(caller)
    else if (count?.who !== undefined) counted.push(count.who)
    else if (count?.whose !== undefined) whose.push(count.whose)
    else if (count !== undefined) others.push(waits && atom.op === 'lt' && count.wants !== undefined ? yesWords(place, 'until', count.wants) : count.after)
    else {
      const said = clause(place, atom)
      if (said.that !== undefined) that.push(said.that)
      else if (said.whose === undefined) others.push(phrase('words.and-so', { what: said.alone }))
      else whose.push(said.whose)
    }
  }
  const callers = [...are, ...counted] // (what is counted may be long, and what is said behind it would be read as a part of it)
  return [
    ...(who ?? phrase('words.somebody')),
    ...(asPerson && !themselves ? phrase('words.not-by-ai') : []),
    ...(callers.length > 0 ? phrase(several || callers.length > 1 ? 'words.who-does-all' : 'words.who-does', { what: joined(callers, 'and') }) : []),
    ...(themselves ? phrase(callers.length > 1 ? 'words.in-person-after' : 'words.in-person') : []),
    ...(does ?? phrase('words.does-any', { record })),
    ...withWhose(that, whose),
    ...others.flat(),
    ...(noFlow === undefined ? [] : phrase('words.no-flow')),
  ]
}

/** What each input is that the words call by its name, and then those that such a note calls by theirs. */
export function notesOf(place: Place, said: Phrase): readonly Note[] {
  const notes = new Map<string, Note>()
  const visit = (of: Phrase) => {
    for (const part of of) {
      if (typeof part === 'string' || part.kind !== 'input' || notes.has(part.name)) continue
      const { name } = part
      if (part.note !== undefined) {
        notes.set(name, { name, said: part.text, is: place.inputs.get(name) ?? name, words: part.note })
        visit(part.note)
        continue
      }
      const note: Note = { name, said: spaced(name), is: place.inputs.get(name), words: place.inputs.has(name) ? inputWords(place, place.inputs.get(name), name) : raw(`$input.${name}`) }
      notes.set(name, note)
      visit(note.words)
    }
  }
  visit(said)
  return [...notes.values()]
}

/** The letters of a key that the page makes: no vowel, so that nobody reads a word in it. */
export const NEUTRAL = 'bcdfghjkmnpqrstvwxz'
/** A key that the page made says nothing to anybody. */
export const isNeutral = (key: string): boolean => new RegExp(`^line-[${NEUTRAL}]{6}$`).test(key)
/** The key of a line in words. */
const nameOfKey = (key: string): string => (isNeutral(key) ? t('rule.no-name') : words(key.replaceAll('-', '_')))
/** What a line of a table is called by its key: by its title, where it has one. */
export const calledIn = (table: unknown) => (key: string): string => {
  const title = rowsIn(table).find((row) => row['key'] === key)?.['title']
  return typeof title === 'string' && title !== '' ? reveal(title) : nameOfKey(key)
}

/** What a row of a permission has that no word and no cell is for, as it is written. */
export function extrasIn({ title, then, anonymous, ...others }: Json): readonly Phrase[] {
  const but = (of: Json, ...left: readonly string[]): Json => Object.fromEntries(Object.entries(of).filter(([name]) => !left.includes(name)))
  const { fields, ...more } = isObject(then) ? then : {}
  const own = { ...but(others, 'key', 'when'), ...(title === undefined || typeof title === 'string' ? {} : { title }), ...(anonymous === undefined || typeof anonymous === 'boolean' ? {} : { anonymous }) }
  return [...(fields === undefined || Array.isArray(fields) ? [] : [raw(fields)]), ...[but(more, 'effect'), own].flatMap((one) => (Object.keys(one).length > 0 ? [raw(one)] : []))]
}

/** One row of a rule in words, with what the inputs are that it calls by their names. */
function rowWords(row: Json, place: Place, resource: string | undefined, closed: Closed): RowWords {
  const { key, title: called, when, then, anonymous, ...others } = row
  const title = typeof called === 'string' ? called : undefined
  const rest = title === undefined && called !== undefined ? { ...others, title: called } : others
  const text = typeof key === 'string' ? key : JSON.stringify(key ?? null)
  const effect = isObject(then) && resource !== undefined && (then['effect'] === 'allow' || then['effect'] === 'deny') ? then['effect'] : 'gives'
  const waits = effect === 'deny' && isWaiting(place.inputs, when)
  const said = effect === 'gives' ? [...outputs(place, then, closed), ...(when === undefined ? phrase('words.always') : phrase('words.when', { what: sentence(place, when) }))] : request(place, when, waits)
  const only = effect === 'gives' || !isObject(then) ? undefined : then['fields']
  const more = effect === 'gives' || !isObject(then) ? {} : Object.fromEntries(Object.entries(then).filter(([name]) => name !== 'effect' && name !== 'fields'))
  const sentences: Phrase = [
    ...said,
    ...(anonymous === true ? phrase('words.visitor-too') : anonymous === undefined || anonymous === false ? [] : raw({ anonymous })),
    ...(only === undefined ? [] : Array.isArray(only) ? phrase('words.only-fields', { what: joined(only.map((name): Phrase => bold(label(place, place.resource, String(name)))), 'and') }) : raw(only)),
    ...(Object.keys(more).length > 0 ? raw(more) : []),
    ...(Object.keys(rest).length > 0 ? raw(rest) : []),
  ]
  return { key: text, name: nameOfKey(text), ...(title === undefined || title === '' ? {} : { title: reveal(title) }), effect, ...(waits ? { waits } : {}), words: sentences, notes: notesOf(place, sentences) }
}

/** The values that each output of a table can have, of those that have a closed list. */
type Closed = ReadonlyMap<string, readonly string[]>
const closedIn = (table: unknown): Closed => new Map((isObject(table) ? listOf(table['outputs']) : []).flatMap((one) => (isObject(one) && typeof one['name'] === 'string' && Array.isArray(one['values']) ? [[one['name'], one['values'].map(String)] as const] : [])))

/** Every row of a rule in words. The order of the rows of a permission says nothing: a refusal wins. With the `places` of the table, what can be changed says where it is. */
export function tableWords(table: unknown, resource: string | undefined, terms: Terms, places?: Places): TableWords {
  const place = placeIn(table, resource, terms, places)
  const closed = closedIn(table)
  const given = resource === undefined ? outputsWords(place, table, closed) : undefined
  const rows = rowsIn(table).map((row) => rowWords(row, place, resource, closed))
  // (two rows whose names are the same words have their keys behind them)
  const isAlike = (one: RowWords, row: RowWords) => one !== row && one.name === row.name && (!isNeutral(row.key) || (one.title === undefined && row.title === undefined))
  const apart = rows.map((row) => (rows.some((one) => isAlike(one, row)) ? { ...row, name: `${row.name} (${row.key})` } : row))
  return { rows: apart, ...given, rest: isObject(table) ? [] : [raw(table)] }
}

/** What a row of a table of values gives. */
function outputs(place: Place, then: unknown, closed: Closed): Phrase {
  if (!isObject(then) || !Object.keys(then).every(isName)) return raw(then)
  const at = place.places?.of.get(then)
  return joined(Object.entries(then).map(([name, value]): Phrase => phrase('words.gives', { name: spaced(name), value: operand(place, place.resource, value, { of: spaced(name), among: closed.get(name) }, at === undefined ? undefined : at + pointer(name)) })), 'and')
}

function outputsWords(place: Place, table: unknown, closed: Closed): Pick<TableWords, 'pick' | 'otherwise'> {
  if (!isObject(table)) return {}
  return {
    pick: table['hit'] === 'FIRST' ? phrase('words.pick-first') : table['hit'] === 'PRIORITY' ? phrase('words.pick-priority', { what: joined(ranked(table).map((value) => bold(value)), 'and') }) : raw(table['hit'] ?? null),
    otherwise: table['default'] === undefined ? phrase('words.otherwise-none') : phrase('words.otherwise', { what: outputs(place, table['default'], closed) }),
  }
}

/** What an input is, by its name. */
export function inputNamed(inputs: ReadonlyMap<string, unknown>, name: string, resource: string | undefined, terms: Terms): Phrase {
  return [...input(name), ': ', ...inputWords({ ...NOWHERE, terms, resource: resource ?? '', ruled: resource ?? '', inputs }, inputs.get(name))]
}

/** What the lines of a table can give: the name of each output with its type, or with the values it can have. */
export function outputsOf(table: unknown): Phrase {
  const all = isObject(table) ? listOf(table['outputs']) : []
  return joined(
    all.map((one): Phrase => {
      if (!isObject(one) || typeof one['name'] !== 'string' || Object.keys(one).length !== 2) return raw(one)
      if (Array.isArray(one['values'])) return phrase('words.output-values', { name: bold(spaced(one['name'])), what: joined(listOf(one['values']).map((value) => operand(NOWHERE, '', value)), 'or') })
      return isName(one['type']) ? phrase('words.output-type', { name: bold(spaced(one['name'])), type: String(one['type']) }) : raw(one)
    }),
    'and',
  )
}
const NOWHERE: Place = { terms: { one: undefined, oneOf: spaced, fieldsOf: () => [], many: spaced, listOf: () => undefined, at: () => undefined, acts: () => false }, resource: '', ruled: '', counted: false, inputs: new Map() }

/** The values of the output that ranks the rows, first first. */
function ranked(table: Json): readonly string[] {
  const [first] = listOf(table['outputs'])
  return isObject(first) ? listOf(first['values']).filter((value) => typeof value === 'string') : []
}
