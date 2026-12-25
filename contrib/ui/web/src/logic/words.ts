// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule in sentences. A rule is a table of rows (docs/policy-reference.md); each has a condition of one grammar, whoever wrote it, and this module has
// words for every shape of that grammar. It is total: a part it has no words for is given as it is written (`raw`), so nothing of a rule is ever left
// out, and nothing is guessed. A number keeps its digits and its comparison: "above 10" is `gt`, "10 or more" is `gte`. The labels are the documents'; the
// names an application gave (of its actions, inputs, modules) stay its names. The sentences are the catalogue's (locales/en.json, `words.*`).
import { t } from '../i18n'
import type { FieldDoc } from '../sdk'
import { fieldLabel, formatValue, spaced, words } from './fields'

/** A piece of a sentence: a text, a value that is compared with, whoever has an id, the name of an input, or a part that has no words, as it is written. */
export type Part = string | { readonly kind: 'value' | 'id' | 'input' | 'raw'; readonly text: string }
export type Phrase = readonly Part[]

/** What the documents say of the resources a rule speaks of. */
export interface Terms {
  /** What one record of the resource it rules is called; undefined for a table that rules none. */
  readonly one: string | undefined
  /** The fields of a resource, as far as they are known. */
  readonly fieldsOf: (resource: string) => readonly FieldDoc[]
  /** What the records of a resource are called together. */
  readonly many: (resource: string) => string
}

/** One row in words. */
export interface RowWords {
  readonly key: string
  /** The name of the row, which says what it is for. */
  readonly name: string
  readonly effect: 'allow' | 'deny' | 'gives'
  readonly words: Phrase
  /** What each input it reads is, by its name. */
  readonly notes: readonly { readonly name: string; readonly words: Phrase }[]
}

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
const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value) && numberOf(value) === undefined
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

const raw = (value: unknown): Phrase => [{ kind: 'raw', text: JSON.stringify(value) }]
const bold = (text: string): Phrase => [{ kind: 'value', text }]
const input = (name: string): Phrase => [{ kind: 'input', text: spaced(name) }]

/** A sentence of the catalogue with its places filled. */
function phrase(key: string, places: Readonly<Record<string, Phrase | string>> = {}): Phrase {
  return t(key)
    .split(/(\{\w+\})/)
    .flatMap((piece): Phrase => {
      const place = /^\{(\w+)\}$/.exec(piece)?.[1]
      const filled = place === undefined || !Object.hasOwn(places, place) ? piece : (places[place] ?? piece)
      return typeof filled === 'string' ? (filled === '' ? [] : [filled]) : filled
    })
}

/** A sentence as a text, for a place that has no room for its parts. */
export const plain = (of: Phrase): string => of.map((part) => (typeof part === 'string' ? part : part.text)).join('')

/** "a, b or c". */
function joined(items: readonly Phrase[], how: 'and' | 'or'): Phrase {
  const last = items.at(-1)
  if (last === undefined) return []
  if (items.length === 1) return last
  const before = items.slice(0, -1).flatMap((item, i): Phrase => (i === 0 ? item : [', ', ...item]))
  return phrase(`words.${how}`, { before, last })
}

/** The ids of a principal are told by their shape, and by the field that holds one. */
const ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const HOLDS_AN_ID: ReadonlySet<string> = new Set(['id', 'created_by', 'updated_by', 'created_via'])
/** The fields every record has, which z0 names and no document labels. */
const STAMPED: ReadonlySet<string> = new Set(['id', 'version', 'created_at', 'updated_at', 'created_by', 'updated_by', 'created_kind', 'created_via'])

/** What a value is read as: the field it is compared with, and whether it says who. */
interface Beside {
  readonly field?: FieldDoc | undefined
  readonly who?: boolean
  /** The words of a closed list: the kinds of a caller, the kinds of a sign-in, the actions. */
  readonly list?: 'kind' | 'token' | 'action'
}

/** Where a condition stands: on the record the rule judges, or in a count, on the records that are counted. */
interface Place {
  readonly terms: Terms
  /** The resource whose fields a bare name is. */
  readonly resource: string
  readonly counted: boolean
  readonly inputs: ReadonlyMap<string, unknown>
}

const TENSES: Readonly<Record<string, string>> = { $old: 'was', $new: 'will' }
const SIDES: ReadonlySet<string> = new Set(['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'in', 'not_in', 'has', 'lacks', 'intersects', 'subset', 'superset'])
/** The other way round of a comparison, for a `not` over one: both are unknown together. */
const OPPOSITE: Readonly<Record<string, string>> = { eq: 'ne', ne: 'eq', gt: 'lte', lte: 'gt', lt: 'gte', gte: 'lt', in: 'not_in', not_in: 'in', has: 'lacks', lacks: 'has', intersects: 'apart', subset: 'not-subset', superset: 'not-superset' }

interface Atom {
  readonly slot: string
  readonly name: string
  readonly op: string
  readonly right: unknown
}

/** A comparison, when the node is one and has nothing else in it. */
function atomOf(node: Json): Atom | undefined {
  const [op, more] = Object.keys(node).filter((member) => member !== 'field')
  if (op === undefined || more !== undefined || typeof node['field'] !== 'string' || !SIDES.has(op)) return undefined
  const [, slot = '', name] = /^(?:(\$\w+)\.)?(\w+)$/.exec(node['field']) ?? []
  return name === undefined ? undefined : { slot, name, op, right: node[op] }
}

const refOf = (value: unknown): string | undefined => (isObject(value) && Object.keys(value).length === 1 && typeof value['ref'] === 'string' ? value['ref'] : undefined)

/** A duration of the grammar, "-72h", "1h30m", in words; undefined when it is none. */
function duration(text: string): string | undefined {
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
function seconds(count: string): string {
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

/** The label of a field of a record of `resource`. */
function label(place: Place, resource: string, name: string): string {
  if (STAMPED.has(name)) return t(`words.field-${name}`)
  const field = place.terms.fieldsOf(resource).find((one) => one.name === name)
  const said = field === undefined ? words(name.replace(/_id$/, '')) : fieldLabel(field)
  return said.charAt(0).toLocaleLowerCase() + said.slice(1)
}

/** A field of the record that is judged, from where it is spoken of: "its amount", or, in a count, "the amount of the quote". */
function ofRecord(place: Place, resource: string, name: string): string {
  const field = label(place, resource, name)
  return place.counted ? t('words.of-record', { field, one: place.terms.one ?? t('form.one') }) : t('words.its', { field })
}

/** A name that a rule reads ($slot.name) on the right of a comparison. */
function reference(place: Place, resource: string, ref: string): Phrase {
  const [, slot = '', name = ''] = /^\$(\w+)\.(\w+)$/.exec(ref) ?? []
  switch (slot) {
    case 'input':
      return input(name)
    case 'record':
      return name === 'id' ? phrase('words.this-record', { one: place.terms.one ?? t('form.one') }) : [ofRecord(place, resource, name)]
    case 'old':
    case 'new':
      return phrase(`words.${slot}`, { field: ofRecord(place, resource, name) })
    case 'actor':
      return ['id', 'via'].includes(name) ? phrase(`words.actor-${name}`) : raw({ ref })
    case 'request':
      return ['writers', 'at', 'approval_request', 'kind', 'action', 'token', 'handler', 'scopes', 'auth_age', 'amr'].includes(name) ? phrase(`words.request-${name}`) : raw({ ref })
    default:
      return raw({ ref })
  }
}

/** A value of the grammar, beside the field it is compared with. */
function operand(place: Place, resource: string, value: unknown, beside: Beside = {}): Phrase {
  const number = numberOf(value)
  if (number !== undefined) return bold(number)
  if (typeof value === 'string') {
    if (beside.list !== undefined) return KNOWN[beside.list].has(value) ? phrase(`words.${beside.list}-${value}`) : bold(value)
    if (beside.who === true || ID.test(value)) return [{ kind: 'id', text: value }]
    const { field } = beside
    if (field !== undefined && Array.isArray(field.options)) return bold(words(value))
    return bold(field?.type === 'time' || field?.type === 'date' ? formatValue(field, value) : `“${value}”`)
  }
  if (typeof value === 'boolean') return bold(t(value ? 'value.yes' : 'value.no').toLocaleLowerCase())
  if (value === null) return phrase('words.nothing')
  if (!isObject(value)) return raw(value)
  const member = memberOf(value)
  const ref = refOf(value)
  const each = (one: unknown) => operand(place, resource, one, beside)
  if (member === undefined) return raw(value)
  const [name, of] = member
  if (name === 'flow' && typeof of === 'string') return phrase('words.the-flow', { name: bold(`“${of}”`) })
  if (ref !== undefined) return reference(place, resource, ref)
  if (name === 'now' && typeof of === 'string') {
    const far = duration(of)
    if (far === undefined) return raw(value)
    return far === '' ? phrase('words.now') : phrase(of.startsWith('-') ? 'words.ago' : 'words.from-now', { far: bold(far) })
  }
  const args = listOf(of)
  const [a, b, c] = args
  if (SUMS[name] !== undefined && args.length === 2) return phrase('words.sum', { a: operand(place, resource, a), sign: SUMS[name], b: operand(place, resource, b) })
  if (FUNCTIONS.has(name) && Array.isArray(of) && args.length > 0 && args.length < 4) {
    return phrase(`words.fn-${name}`, { a: operand(place, resource, a), b: operand(place, resource, b ?? null), c: operand(place, resource, c ?? null) })
  }
  if (name === 'set' && Array.isArray(of)) return of.length === 0 ? phrase('words.set-empty') : joined(args.map(each), 'or')
  if (['union', 'intersection', 'difference'].includes(name) && args.length === 2) return phrase(`words.set-${name}`, { a: each(a), b: each(b) })
  if (name === 'size') return phrase('words.set-size', { a: each(of) })
  return raw(value)
}

const KNOWN: Readonly<Record<'kind' | 'token' | 'action', ReadonlySet<string>>> = {
  kind: new Set(['person', 'agent', 'service', 'unknown']),
  token: new Set(['session', 'access', 'key', 'oauth', 'delegation', 'run']),
  action: new Set(['get', 'list', 'create', 'update', 'patch', 'delete', 'restore', 'erase', 'evaluate']),
}

/** What is on the right of a comparison, as one text of its sentence. */
function rightSide(place: Place, resource: string, { op, right }: Atom, beside: Beside): Phrase {
  if ((op === 'in' || op === 'not_in') && Array.isArray(right)) return joined(right.map((one) => operand(place, resource, one, beside)), 'or')
  return operand(place, resource, right, beside)
}

/** `left op right` as a sentence, `is` being the tense of the verb. */
function compared(place: Place, resource: string, left: Phrase, atom: Atom, beside: Beside, tense = 'is'): Phrase {
  const { op, right } = atom
  const tensed = { is: t(`words.${tense}`), has: t(`words.${tense}-has`), lacks: t(`words.${tense}-lacks`) }
  if (right === null && (op === 'eq' || op === 'ne')) return phrase(op === 'eq' ? 'words.op-empty' : 'words.op-filled', { left, ...tensed })
  const spans = beside.field?.type === 'time' || beside.field?.type === 'date' || (isObject(right) && 'now' in right)
  const among = (op === 'in' || op === 'not_in') && !Array.isArray(right)
  const key = among ? (op === 'in' ? 'among' : 'not-among') : spans && ['gt', 'gte', 'lt', 'lte'].includes(op) ? `${op}-time` : op.replace('_', '-')
  return phrase(`words.op-${key}`, { left, right: rightSide(place, resource, atom, beside), ...tensed })
}

/** A set that is compared with itself has something in it. */
const withItself = ({ slot, name, op, right }: Atom): boolean => ['intersects', 'apart'].includes(op) && refOf(right) === `${slot}.${name}`

/** The caller's own ids: who asks, and what they act through. */
function ownIds(right: unknown): 'id' | 'both' | undefined {
  if (refOf(right) === '$actor.id') return 'id'
  const set = isObject(right) && Object.keys(right).length === 1 ? listOf(right['set']).map(refOf) : []
  return set.length === 2 && set.includes('$actor.id') && set.includes('$actor.via') ? 'both' : set.length === 1 && set[0] === '$actor.id' ? 'id' : undefined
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
      return plainOnes && right !== null ? says(yes ? 'token' : 'no-token', { what: side({ list: 'token' }) }) : undefined
    case '$request.auth_age':
      return ['gt', 'gte', 'lt', 'lte'].includes(op) && numberOf(right) !== undefined ? says(`auth-${op}`, { far: bold(seconds(numberOf(right) ?? '')) }) : undefined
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
      const own = ownIds(right)
      if (own === undefined || !['has', 'lacks', 'intersects', 'apart'].includes(op)) return undefined
      return says(yes ? `wrote-${own}` : `not-wrote-${own}`)
    }
    default:
      return undefined
  }
}

/** The fields of a vote (core's own resource), said as a person says them; undefined for a comparison that is not one a rule on votes is made of. */
function ofVote(atom: Atom): Phrase | undefined {
  const { slot, name, op, right } = atom
  if (slot !== '') return undefined
  if (name === 'approval_request_id' && op === 'eq' && refOf(right) === '$request.approval_request') return phrase('words.vote-cited')
  if (name === 'verdict' && op === 'eq' && (right === 'approve' || right === 'reject')) return phrase(`words.vote-${right}`)
  if (name === 'by_author' && op === 'eq' && typeof right === 'boolean') return phrase(right ? 'words.vote-by-author' : 'words.vote-by-other')
  if (name === 'created_kind' && op === 'eq' && right === 'person') return phrase('words.vote-by-person')
  if (name === 'created_by' && op === 'apart' && refOf(right) === '$request.writers') return phrase('words.vote-by-no-writer')
  return undefined
}

/** A count that is compared with a number: "at least 2 votes". */
function ofCount(place: Place, { slot, name, op, right }: Atom): Phrase | undefined {
  const of = slot === '$input' ? place.inputs.get(name) : undefined
  const number = numberOf(right)
  if (!isObject(of) || !('count' in of) || number === undefined || !['eq', 'ne', 'gt', 'gte', 'lt', 'lte'].includes(op)) return undefined
  return phrase(`words.count-${op}`, { n: bold(number), what: input(name) })
}

/** A comparison: a sentence that stands alone, and what is said of the record itself, after "whose", or after "that is" when it says which record it is. */
interface Clause {
  readonly alone: Phrase
  readonly whose?: Phrase
  readonly that?: Phrase
}

function clause(place: Place, atom: Atom): Clause {
  const { slot, name } = atom
  if (place.counted && place.resource === 'approval') {
    const vote = ofVote(atom)
    if (vote !== undefined) return { alone: vote }
  }
  const caller = ofCaller(place, place.resource, atom)
  if (caller !== undefined) return { alone: phrase('words.who', { what: caller }) }
  const count = ofCount(place, atom)
  if (count !== undefined) return { alone: count }
  if (slot === '$input') return { alone: compared(place, place.resource, input(name), atom, {}) }
  if (slot === '$request' || slot === '$actor') {
    const left = reference(place, place.resource, `${slot}.${name}`)
    if (left.some((part) => typeof part !== 'string')) return { alone: raw({ field: `${slot}.${name}`, [atom.op]: atom.right }) }
    return { alone: compared(place, place.resource, left, atom, { who: name === 'writers' }) }
  }
  if (slot !== '' && slot !== '$record' && slot !== '$old' && slot !== '$new') return { alone: raw({ field: `${slot}.${name}`, [atom.op]: atom.right }) }
  const field = ['created_at', 'updated_at'].includes(name) ? { name, type: 'time' } : place.terms.fieldsOf(place.resource).find((one) => one.name === name)
  const beside: Beside = name === 'created_kind' ? { list: 'kind' } : { field, who: HOLDS_AN_ID.has(name) || field?.type === 'ref' }
  const tense = TENSES[slot] ?? 'is'
  const outer = place.counted && slot !== '' // a field of the record that is judged, beside the records that are counted
  const own = label(place, place.resource, name)
  const alone = compared(place, place.resource, [outer ? ofRecord(place, place.resource, name) : place.counted ? own : t('words.its', { field: own })], atom, beside, tense)
  if (slot === '' && name === 'id' && atom.op === 'eq' && atom.right !== null) return { alone, that: refOf(atom.right) === '$actor.id' ? phrase('words.themselves') : rightSide(place, place.resource, atom, beside) }
  return outer ? { alone } : { alone, whose: compared(place, place.resource, [own], atom, beside, tense) }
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
function shape(node: unknown): Atom | Group | undefined {
  if (!isObject(node)) return undefined
  const group = groupOf(node)
  if (group?.op !== 'not') return group ?? atomOf(node)
  const inside = shape(group.of[0])
  if (inside === undefined || !('slot' in inside)) return group
  const op = OPPOSITE[inside.op]
  return op === undefined ? group : { ...inside, op }
}

/** "It has fewer than n votes, or nobody was asked": a count of votes is none when nobody was asked, so the count alone says both. */
function votesOrNone(place: Place, { op, of }: Group): Phrase | undefined {
  if (op !== 'any' || of.length !== 2) return undefined
  const atoms = of.map(shape)
  const asked = atoms.find((one) => one !== undefined && 'slot' in one && `${one.slot}.${one.name}` === '$request.approval_request' && one.op === 'eq' && one.right === null)
  const count = atoms.find((one): one is Atom => one !== undefined && one !== asked && 'slot' in one && one.slot === '$input' && one.op === 'lt' && Number(numberOf(one.right)) >= 1)
  const read = count === undefined ? undefined : place.inputs.get(count.name)
  return asked === undefined || count === undefined || !JSON.stringify(read ?? null).includes('"$request.approval_request"') ? undefined : ofCount(place, count)
}

/** A condition as a sentence that stands alone; what is inside another group stands in brackets. */
function sentence(place: Place, node: unknown, nested = false): Phrase {
  const one = shape(node)
  if (one === undefined) return raw(node)
  if ('slot' in one) return clause(place, one).alone
  const merged = votesOrNone(place, one)
  if (merged !== undefined) return merged
  const inside = one.of.map((part) => sentence(place, part, true))
  const said = one.op === 'not' ? phrase('words.not', { what: inside[0] ?? [] }) : one.op === 'any' ? phrase('words.either', { what: joined(inside, 'or') }) : joined(inside, 'and')
  return nested && one.op !== 'not' && one.of.length > 1 ? phrase('words.brackets', { what: said }) : said
}

/** The records a read keeps: "quotes whose status is Draft and …". */
function kept(place: Place, resource: string, where: unknown): Phrase {
  const inside: Place = { ...place, resource, counted: true }
  const many: Phrase = [resource === 'approval' ? t('words.votes') : place.terms.many(resource)]
  if (where === undefined) return many
  const one = shape(where)
  const parts = one !== undefined && !('slot' in one) && one.op === 'all' ? one.of : [where]
  const [that, whose, others]: [Phrase[], Phrase[], Phrase[]] = [[], [], []]
  for (const part of parts) {
    const atom = shape(part)
    const said: Clause = atom !== undefined && 'slot' in atom ? clause(inside, atom) : { alone: sentence(inside, part, true) }
    if (said.that !== undefined) that.push(phrase('words.that-are', { what: said.that }))
    else if (said.whose === undefined) others.push(said.alone)
    else whose.push(said.whose)
  }
  if (resource === 'approval') return [...many, ...that.flat(), ...others.flatMap((said, i): Phrase => (i === 0 ? [' ', ...said] : [', ', ...said])), ...whose.flatMap((said): Phrase => phrase('words.also-whose', { what: said }))]
  return [...many, ...(whose.length > 0 ? phrase('words.whose', { what: joined(whose, 'and') }) : []), ...that.flat(), ...others.flatMap((said): Phrase => phrase('words.where', { what: said }))]
}

/** What an input of a rule is. */
function inputWords(place: Place, value: unknown): Phrase {
  if (!isObject(value)) return operand(place, place.resource, value)
  if (typeof value['name'] === 'string' && typeof value['type'] === 'string' && isName(value['type']) && Object.keys(value).length === 2) return phrase('words.input-given', { type: value['type'] })
  const [name, of] = memberOf(value) ?? ['']
  if (!isObject(of) || typeof of['resource'] !== 'string') return operand(place, place.resource, value)
  const { resource, where, field, edge, key, down, from, ...rest } = of
  const what = typeof resource === 'string' ? resource : ''
  if (Object.keys(rest).length > 0 || ![what, field ?? what, edge ?? what, key ?? what].every(isName)) return raw(value)
  const read = typeof field === 'string' ? label(place, what, field) : ''
  if (AGGREGATES.has(name)) return phrase(`words.input-${name}`, { field: read, what: kept(place, what, where) })
  if (name === 'values') return phrase('words.input-values', { field: read, what: kept(place, what, where) })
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

export function inputsIn(table: unknown): ReadonlyMap<string, unknown> {
  const all = isObject(table) ? listOf(table['inputs']) : []
  return new Map(all.flatMap((one) => (isObject(one) && typeof one['name'] === 'string' ? [[one['name'], 'type' in one ? one : one['value']] as const] : [])))
}

export function rowsIn(table: unknown): readonly Json[] {
  return (isObject(table) ? listOf(table['rows']) : []).filter(isObject)
}

/** What a request does, of the actions it may be: "read", "create or change", "approve or reject"; those of the application by their own names. */
function verbs(op: string, right: unknown): Phrase | undefined {
  const names = Array.isArray(right) ? (right as unknown[]) : [right]
  if (!['eq', 'ne', 'in', 'not_in'].includes(op) || names.length === 0 || !names.every((name) => typeof name === 'string')) return undefined
  const all = new Set(names)
  for (const [a, b, one] of [['get', 'list', 'read'], ['update', 'patch', 'change']] as const) if (all.has(a) && all.has(b) && all.delete(a) && all.delete(b)) all.add(one)
  const own = ORDER.filter((name) => all.delete(name)).map((name) => t(`words.action-${name}`))
  return joined([...own, ...[...all].map(spaced)].map(bold), 'or')
}
/** The operations every resource has, and the two that are said of a pair of them, in the order a person thinks of them. */
const ORDER = ['read', 'get', 'list', 'create', 'change', 'update', 'patch', 'delete', 'restore', 'erase', 'evaluate'] as const

/** Whoever a comparison names, for the beginning of a sentence: "a person", "the flow …", "the module …". */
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
    default:
      return undefined
  }
}

const VOWEL = /^[aeio]/i

/** The condition of a row of a permission: who asks to do what with which record, and when. */
function request(place: Place, when: unknown): Phrase {
  const one = place.terms.one ?? t('form.one')
  const record: Phrase = phrase(VOWEL.test(one) ? 'words.an' : 'words.a', { one })
  const top = when === undefined ? undefined : shape(when)
  const parts = when === undefined ? [] : top !== undefined && !('slot' in top) && top.op === 'all' ? top.of : [when]
  // the sentence begins with whoever a comparison names: a kind of caller before an id, and an id before a module, which may act for a person
  const names = parts.flatMap((part) => {
    const atom = shape(part)
    const noun = atom !== undefined && 'slot' in atom ? named(place, atom) : undefined
    return noun === undefined || atom === undefined || !('slot' in atom) ? [] : [{ part, noun, rank: ['$request.kind', '$actor.id', '$request.handler'].indexOf(`${atom.slot}.${atom.name}`) }]
  })
  const { part: subject, noun: who } = names.sort((a, b) => a.rank - b.rank)[0] ?? { part: undefined, noun: undefined }
  let does: Phrase | undefined
  const [callers, that, whose, others]: [Phrase[], Phrase[], Phrase[], Phrase[]] = [[], [], [], []]
  for (const part of parts) {
    const atom = shape(part)
    if (atom === undefined || !('slot' in atom)) {
      const votes = atom === undefined ? undefined : votesOrNone(place, atom)
      others.push(phrase(votes === undefined ? 'words.and-so' : 'words.with', { what: votes ?? sentence(place, part) }))
      continue
    }
    const name = `${atom.slot}.${atom.name}`
    const verb = name === '$request.action' && does === undefined ? verbs(atom.op, atom.right) : undefined
    if (verb !== undefined) {
      does = phrase(atom.op === 'eq' || atom.op === 'in' ? 'words.does' : 'words.does-other', { verb, record })
      continue
    }
    const caller = ofCaller(place, place.resource, atom)
    if (caller !== undefined) {
      if (part !== subject) callers.push(caller)
    }
    else {
      const said = clause(place, atom)
      if (said.that !== undefined) that.push(phrase('words.that-is', { what: said.that }))
      else if (said.whose === undefined) others.push(phrase(ofCount(place, atom) === undefined ? 'words.and-so' : 'words.with', { what: said.alone }))
      else whose.push(said.whose)
    }
  }
  return [
    ...(who ?? phrase('words.somebody')),
    ...(callers.length > 0 ? phrase('words.who-does', { what: joined(callers, 'and') }) : []),
    ...(does ?? phrase('words.does-any', { record })),
    ...that.flat(),
    ...(whose.length > 0 ? phrase('words.whose', { what: joined(whose, 'and') }) : []),
    ...others.flat(),
  ]
}

/** Every row of a rule in words, with what the inputs it reads are. The order of the rows of a permission says nothing: a refusal wins. */
export function tableWords(table: unknown, resource: string | undefined, terms: Terms): TableWords {
  const inputs = inputsIn(table)
  const place: Place = { terms, resource: resource ?? '', counted: false, inputs }
  const given = resource === undefined ? outputsWords(place, table) : undefined
  const rows = rowsIn(table).map((row): RowWords => {
    const { key, when, then, anonymous, ...rest } = row
    const text = typeof key === 'string' ? key : JSON.stringify(key ?? null)
    const effect = isObject(then) && resource !== undefined && (then['effect'] === 'allow' || then['effect'] === 'deny') ? then['effect'] : 'gives'
    const said = effect === 'gives' ? [...outputs(place, then), ...(when === undefined ? phrase('words.always') : phrase('words.when', { what: sentence(place, when) }))] : request(place, when)
    const only = effect === 'gives' || !isObject(then) ? undefined : then['fields']
    const more = effect === 'gives' || !isObject(then) ? {} : Object.fromEntries(Object.entries(then).filter(([name]) => name !== 'effect' && name !== 'fields'))
    return {
      key: text,
      name: words(text.replaceAll('-', '_')),
      effect,
      words: [
        ...said,
        ...(anonymous === true ? phrase('words.visitor-too') : []),
        ...(only === undefined ? [] : Array.isArray(only) ? phrase('words.only-fields', { what: joined(only.map((name): Phrase => bold(label(place, place.resource, String(name)))), 'and') }) : raw(only)),
        ...(Object.keys(more).length > 0 ? raw(more) : []),
        ...(Object.keys(rest).length > 0 ? raw(rest) : []),
      ],
      notes: inputsOf(inputs, [when, then]).map((name) => ({ name: spaced(name), words: inputs.has(name) ? inputWords(place, inputs.get(name)) : raw(`$input.${name}`) })),
    }
  })
  return { rows, ...given, rest: isObject(table) ? [] : [raw(table)] }
}

/** What a row of a table of values gives. */
function outputs(place: Place, then: unknown): Phrase {
  if (!isObject(then) || !Object.keys(then).every(isName)) return raw(then)
  return joined(Object.entries(then).map(([name, value]): Phrase => phrase('words.gives', { name: spaced(name), value: operand(place, place.resource, value) })), 'and')
}

function outputsWords(place: Place, table: unknown): Pick<TableWords, 'pick' | 'otherwise'> {
  if (!isObject(table)) return {}
  return {
    pick: table['hit'] === 'FIRST' ? phrase('words.pick-first') : table['hit'] === 'PRIORITY' ? phrase('words.pick-priority', { what: joined(ranked(table).map((value) => bold(value)), 'and') }) : raw(table['hit'] ?? null),
    otherwise: table['default'] === undefined ? phrase('words.otherwise-none') : phrase('words.otherwise', { what: outputs(place, table['default']) }),
  }
}

/** The values of the output that ranks the rows, first first. */
function ranked(table: Json): readonly string[] {
  const [first] = listOf(table['outputs'])
  return isObject(first) ? listOf(first['values']).filter((value) => typeof value === 'string') : []
}
