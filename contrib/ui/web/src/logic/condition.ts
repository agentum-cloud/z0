// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the box of a condition offers: the names that a line may read, the comparisons of each, and what stands on the other side. All of it is the catalogue's (its page
// `view=rule`); what the rule works out itself, its inputs, is read here. Nothing is offered that a save refuses. A comparison that cannot be said with what is
// offered is not opened (`openedOf`), and stays as it is written.
import { t } from '../i18n'
import type { Operation, Readable } from './catalogue'
import { formula } from './expression'
import { UUID, spaced, words } from './fields'
import { refOptions } from './refs'
import { NO_TIME, UNSAID, literalAt, partsOfLine, rowAt, sameTable } from './rule-edit'
import { type Atom, type Given, type Kind, type Place, type Spot, type Terms, duration, inputsIn, inputsOf, isObject, label, nameWords, operand, plain, shape } from './words'

/** Where a name comes from: the record, as it is, before the change and after it; whoever asks; the way they ask; what the rule works out; and in a flow the record that started it and what a step gave. */
export const FROM = ['record', 'input', 'old', 'new', 'step', 'who', 'how', 'counted'] as const
/** `judged`: of a count, the record that the rule is asked about, which stands on the other side alone. */
type From = (typeof FROM)[number] | 'judged'
export interface Name {
  /** As the grammar has it, `$old.amount`. */
  readonly field: string
  readonly computed?: boolean
  readonly from: From
  readonly kind: string
  readonly among?: readonly string[] | undefined
  /** There may be no value, and a comparison is then neither so nor not. */
  readonly empty: boolean
  /** The comparisons it takes; none of a list, which stands on the other side alone. */
  readonly cmps: readonly string[]
  /** The actions whose lines cannot read it. */
  readonly refused: readonly string[]
  /** Of a name of a flow: the list of the records that its ids name. */
  readonly list?: string | undefined
}

export const WROTE = /(^|\.)(created|updated)_by$/
const MAKERS = '[]maker'
const PLACES: Readonly<Record<string, readonly [From, string]>> = { bare: ['record', ''], old: ['old', '$old.'], new: ['new', '$new.'] }
const ORDERED = ['eq', 'ne', 'gt', 'gte', 'lt', 'lte']
export const NUMBERS: ReadonlySet<string> = new Set(['int', 'decimal'])
const isOrdered = (kind: string): boolean => NUMBERS.has(kind) || kind === 'time' || kind === 'date'

/** What an input of the rule is, `[]ref` for a list of ids; undefined for one that is not told here. */
function kindOfInput(value: unknown, terms: Terms, kinds: ReadonlyMap<string, string>): string | undefined {
  if (typeof value === 'number' || (typeof value === 'object' && value !== null && /^-?\d/.test(JSON.stringify(value)))) return 'decimal'
  if (typeof value === 'string') return 'string'
  const [[name, of] = [''], more] = isObject(value) ? Object.entries(value) : []
  if (more !== undefined) return undefined
  if (name === 'ref') return kinds.get(String(of).replace(/^\$record\./, ''))
  if (name === 'count') return 'int'
  if (name === 'path') return '[]ref'
  const read = isObject(of) ? { resource: String(of['resource']), field: String(of['field']) } : undefined
  const kind = read === undefined ? undefined : WROTE.test(read.field) ? 'string' : read.field === 'id' ? 'ref' : terms.fieldsOf(read.resource).find((one) => one.name === read.field)?.type
  // (a list of who wrote records goes with ids, though each of them is a text)
  if (name === 'values') return kind === undefined ? undefined : read !== undefined && WROTE.test(read.field) ? MAKERS : `[]${kind}`
  if (['sum', 'mean', 'median'].includes(name) || (read === undefined && ['+', '-', '*', '/', 'round', 'abs', 'length', 'min', 'max', 'size'].includes(name))) return 'decimal'
  return name === 'min' || name === 'max' ? kind : undefined
}

/** All that a line of this table may read. The actions are none of it: they are chosen on the line itself. */
export function namesIn(readables: readonly Readable[], table: unknown, terms: Terms): readonly Name[] {
  const ofRequest = readables.flatMap((one): Name[] => {
    if (!one.name.startsWith('$')) return one.places.flatMap((place): Name[] => {
      const [from, slot] = PLACES[place] ?? []
      return from === undefined ? [] : [{ field: `${slot ?? ''}${one.name}`, from, kind: one.kind, among: one.among, empty: one.empty || from !== 'record', cmps: [...one.cmps, ...(one.also[place] ?? [])], refused: one.refused[place] ?? [] }]
    })
    return one.name === '$request.action' ? [] : [{ field: one.name, from: one.name.startsWith('$actor.') ? 'who' : 'how', kind: one.kind, among: one.among, empty: one.empty, cmps: one.cmps, refused: [] }]
  })
  const kinds = new Map(ofRequest.map(({ field, kind }) => [field, kind]))
  const inputs = inputsIn(table)
  const refused = (name: string) => [...new Set(ofRequest.filter((one) => one.refused.length > 0 && JSON.stringify([...inputsOf(inputs, { ref: `$input.${name}` })].map((read) => inputs.get(read))).includes(`"$${one.from}.${one.field.replace(/^\$\w+\./, '')}"`)).flatMap((one) => one.refused))]
  const counted: Name[] = []
  for (const [name, value] of inputs) {
    const kind = kindOfInput(value, terms, kinds)
    if (kind === undefined) continue
    kinds.set(`$input.${name}`, kind)
    const cmps = isOrdered(kind) ? ORDERED : kind === 'string' ? ['eq', 'ne'] : []
    counted.push({ field: `$input.${name}`, from: 'counted', kind, empty: !(isObject(value) && 'count' in value) && typeof value !== 'number', cmps, refused: refused(name) })
  }
  return [...ofRequest, ...counted]
}
/**
 * What the conditions of a count may read: a field of the records that are counted, and on the other side whoever asks and a field of the record that the rule is asked
 * about. `ruled` is what the lines of the rule may read, and `counted` what those of the rule of the list may.
 */
export function countedNames(counted: readonly Readable[], ruled: readonly Readable[]): readonly Name[] {
  const bare = (all: readonly Readable[]) => all.filter(({ name, places }) => !name.startsWith('$') && places.includes('bare'))
  const aside = { cmps: [], refused: [] }
  return [
    ...bare(counted).map(({ name, kind, among, empty, cmps, also }): Name => ({ field: name, from: 'record', kind, among, empty, cmps: [...cmps, ...(also['bare'] ?? [])], refused: [] })),
    ...ruled.filter(({ name }) => name === '$actor.id').map(({ name, kind, empty }): Name => ({ field: name, from: 'who', kind, empty, ...aside })),
    ...bare(ruled).map(({ name, kind, among, empty }): Name => ({ field: `$record.${name}`, from: 'judged', kind, among, empty, ...aside })),
  ]
}
export const nameOf = (names: readonly Name[], field: string): Name | undefined => names.find((one) => one.field === field)

/** The names that the conditions of a line read, on either side. */
export const namesRead = (node: unknown, names: readonly Name[]): readonly Name[] => {
  const text = JSON.stringify(node ?? null)
  return names.filter(({ field }) => text.includes(`"field":"${field}"`) || text.includes(`"ref":"${field}"`))
}

// ---- What a name is called

/** What a name is called by itself, "Amount". */
export function calledName(place: Place, { field, from, computed }: Name): string {
  const [slot = '', name = ''] = field.includes('.') ? field.split('.') : ['', field]
  if (from === 'counted') return words(name)
  const given = from === 'input' || from === 'step' || place.flow !== undefined ? nameInFlow(place, field) : undefined
  if (given !== undefined) return computed !== true && ENDED.test(field) ? t('read.ended', { step: given.step ?? '' }) : given.said
  if (from === 'who' || from === 'how') {
    const key = `read.${slot.slice(1)}-${name.replaceAll('_', '-')}`
    const said = t(key)
    return said === key ? words(name) : said
  }
  return label(place, place.resource, name)
}
/** How a step of a flow ended: it is empty where it went through. */
const ENDED = /^\$steps\.\w+\.code$/
export const nameInFlow = (place: Place, field: string): Given | undefined => { const [, slot = '', name = ''] = /^(\$steps\.\w+|\$\w+)\.(\w+)$/.exec(field) ?? []; return place.flow?.named(slot, name) }
/** What a name of a flow is called under the heading of what gives it: "Amount". */
export function calledUnder(place: Place, name: Name): string {
  const given = nameInFlow(place, name.field)
  return given === undefined || given.resource === '' || given.name === '' || given.name === 'id' ? calledName(place, name) : label(place, given.resource, given.name)
}
/** The same where no heading stands over it: "Amount, before the change". */
export const calledAlone = (place: Place, name: Name): string => (name.from === 'old' || name.from === 'new' ? t(`read.in-${name.from}`, { name: calledName(place, name) }) : calledName(place, name))
/** What it is called on the other side, where it is beside other things: "Amount", "The one who asks". */
export function saidName(place: Place, { field }: Name): string {
  const [, slot = '', name = ''] = /^(?:(\$steps\.\w+|\$\w+)\.)?(\w+)$/.exec(field) ?? []
  return plain(nameWords(place, slot, name))
}

// ---- The comparisons

/** A comparison of a name. `whole` is the right side that it has already: "is empty", "is an owner of the app". */
export interface Way {
  readonly op: string
  readonly whole?: unknown
}
const [ME, VIA] = [{ ref: '$actor.id' }, { ref: '$actor.via' }]
const EMPTY: readonly Way[] = [{ op: 'eq', whole: null }, { op: 'ne', whole: null }]
const YES: readonly Way[] = [{ op: 'eq', whole: true }, { op: 'eq', whole: false }]
/** What is asked of a name that no value is typed for. */
const OWN: Readonly<Record<string, readonly Way[]>> = {
  '$actor.via': [{ op: 'apart', whole: VIA }, { op: 'intersects', whole: VIA }],
  '$request.writers': [{ op: 'has', whole: ME }, { op: 'lacks', whole: ME }, { op: 'intersects', whole: { set: [ME, VIA] } }],
  '$request.approval_request': EMPTY,
}
/** The comparisons that the page has words for, in the order in which they are offered; those between two sets are read and not made here. */
const SAID = ['eq', 'ne', 'lte', 'lt', 'gte', 'gt', 'in', 'not_in']

function everyWay({ field, from, kind, empty, cmps, computed }: Name): readonly Way[] {
  const own = OWN[field]
  if (own !== undefined) return own
  if (computed !== true && (/(^|\.)created_via$/.test(field) || ENDED.test(field))) return EMPTY
  if (kind === 'bool') return [...YES, ...(empty && from !== 'who' ? EMPTY : [])]
  // (a set is held against one value, and an age has words for more and for less alone)
  const all = kind.startsWith('[]') ? ['has', 'lacks'] : field === '$request.auth_age' ? ['lte', 'lt', 'gte', 'gt'] : SAID
  const some = all.filter((op) => cmps.includes(op))
  return [...some.map((op) => ({ op })), ...(empty && !kind.startsWith('[]') ? EMPTY : [])]
}
/** The comparisons of a name that there is something to compare with. */
export const waysOf = (name: Name, names: readonly Name[], place: Place): readonly Way[] => everyWay(name).filter((way) => 'whole' in way || othersOf(name, way.op, names, place).length > 0)
/** The names that a condition may compare. */
export const comparedIn = (names: readonly Name[], place: Place): readonly Name[] => names.filter((name) => name.cmps.length > 0 && waysOf(name, names, place).length > 0)
export const isSameWay = (a: Way, b: Way): boolean => a.op === b.op && 'whole' in a === 'whole' in b && sameTable(a.whole, b.whole)

const isList = (op: string): boolean => op === 'in' || op === 'not_in'
/** What a comparison is called, for a choice of them. */
export function wayWords({ field, kind, computed }: Name, { op, ...way }: Way): string {
  const isLater = (kind === 'time' || kind === 'date') && /^[gl]t/.test(op)
  if (!('whole' in way)) return t(`way.${isLater ? 'time-' : ''}${op.replace('_', '-')}`)
  const { whole } = way
  if (computed !== true && ENDED.test(field)) return t(op === 'eq' ? 'way.went' : 'way.went-not')
  if (whole === null) return t(op === 'eq' ? 'way.empty' : 'way.filled')
  return typeof whole === 'boolean' ? t(whole ? 'value.yes' : 'value.no') : t(`way.${field === '$actor.via' ? '' : sameTable(whole, ME) ? 'wrote-' : 'wrote-both-'}${op}`)
}

// ---- The other side

/** What stands on the other side: a value, several of them, another name, or a moment that is so long ago or from now. */
export type Other = 'value' | 'values' | 'name' | 'ago' | 'ahead'

/** The name of a field without its place. */
export const bareOf = (field: string): string => field.replace(/^\$(old|new|record)\./, '')
/** The comparisons that take a field of the record that the rule is asked about (docs/policy-reference.md, "Inputs and aggregates"). */
const FROM_JUDGED: ReadonlySet<string> = new Set(['eq', 'gt', 'gte', 'lt', 'lte'])
/** Two edges that name records of one list. */
const isOneList = (a: Name, b: Name, place: Place): boolean => {
  const [one, other] = [a, b].map((name) => { const list = valueOf(name, place)?.list; return list?.slice(list.lastIndexOf('/')) })
  return one !== undefined && one === other
}
/** The names that may stand on the other side of a comparison: of numbers and days any other of the kind; of the rest the same field in another place, and whoever asks. */
export function otherNames(name: Name, op: string, names: readonly Name[], place: Place): readonly Name[] {
  if (isList(op)) return name.kind === 'ref' || WROTE.test(name.field) ? names.filter(({ from, kind }) => from === 'counted' && (kind === '[]ref' || kind === MAKERS)) : []
  if (name.kind.startsWith('[]')) return []
  // (a flow compares two of the same kind, and ids of one list)
  if (place.flow !== undefined) return names.filter((one) => one.from !== 'record' && one.field !== name.field && one.kind === name.kind && one.list === name.list && sameTable(one.among ?? null, name.among ?? null) && (one.computed === true || !ENDED.test(one.field)))
  return names.filter((one) => {
    if (one.from === 'judged') return FROM_JUDGED.has(op) && one.kind === name.kind && (isOrdered(name.kind) || (name.kind === 'ref' ? isOneList(name, one, place) : bareOf(one.field) === name.field))
    if (one.from === 'record' || one.field === name.field || one.from === 'how') return false
    if (one.from === 'counted' || name.from === 'counted') return one.kind === name.kind || (NUMBERS.has(one.kind) && NUMBERS.has(name.kind))
    if (one.kind === name.kind && isOrdered(name.kind)) return true
    return (one.kind === name.kind && one.from !== 'who' && bareOf(one.field) === bareOf(name.field)) || (one.field === '$actor.id' && (name.kind === 'ref' || (name.kind === 'string' && name.among === undefined && name.from !== 'how')))
  })
}

/** What a value of a name is, for its box: undefined where nobody can say which there are. */
export function valueOf(name: Name, place: Place): (Omit<Spot, 'at'> & { readonly list?: string | undefined }) | undefined {
  const { field, among, kind } = name
  if (field === '$actor.id' || field === '$actor.via' || (!name.computed && WROTE.test(field))) return { is: 'who' }
  if (bareOf(field) === 'created_kind') return { is: 'choice', among: ['person', 'agent', 'service'] }
  if (among !== undefined) return { is: 'choice', among }
  if (field === '$request.auth_age') return { is: 'seconds' }
  const given = nameInFlow(place, field)
  const of = given?.resource ?? (name.from === 'judged' ? place.ruled : place.resource)
  const doc = name.from === 'who' || name.from === 'how' || name.from === 'counted' ? undefined : place.terms.fieldsOf(of).find((one) => one.name === (given?.name ?? bareOf(field)))
  if (kind === 'ref') {
    const list = name.list ?? (bareOf(field) === 'id' ? place.terms.listOf(of) : doc === undefined ? undefined : refOptions(doc)?.href)
    return list === undefined ? undefined : { is: 'record', list }
  }
  if (NUMBERS.has(kind)) return { is: 'number', type: kind, scale: doc?.scale }
  const is: Kind = kind === 'date' || kind === 'time' ? kind : 'text'
  return { is, type: kind }
}

export function canCalculate(kind: string, name?: Name): boolean {
  if (name && (name.among || name.from === 'who' || name.from === 'how' || (!name.computed && WROTE.test(name.field)))) return false
  return NUMBERS.has(kind) || kind === 'string' || kind === 'time' || kind === 'date'
}

export function othersOf(name: Name, op: string, names: readonly Name[], place: Place): readonly Other[] {
  const named = otherNames(name, op, names, place).length > 0 ? (['name'] as const) : []
  const value = valueOf(name, place) === undefined ? [] : isList(op) ? (['values'] as const) : (['value'] as const)
  return [...value, ...(name.kind === 'time' && !isList(op) && place.still !== true ? (['ago', 'ahead'] as const) : []), ...named]
}

/** What stands on the other side by now; undefined for what the box has no place for. */
function otherOf(name: Name, op: string, right: unknown, names: readonly Name[], place: Place): Other | undefined {
  const all = othersOf(name, op, names, place)
  const [word, of] = isObject(right) ? (Object.entries(right)[0] ?? []) : []
  const found = ((): Other | undefined => {
    if (word === 'ref') return otherNames(name, op, names, place).some(({ field }) => field === of) ? 'name' : undefined
    if (word === 'now' && typeof of === 'string' && duration(of) === '' && !place.still && !place.counted && name.kind === 'time') return 'value'
    if (word === 'now') return typeof of !== 'string' || (duration(of) === '' || (duration(of) === undefined && !NO_TIME.test(of))) ? undefined : of.startsWith('-') ? 'ago' : 'ahead'
    if (!place.counted && word !== undefined && formula(right) && !isList(op) && canCalculate(name.kind, name)) return 'value'
    const held = Array.isArray(right) ? (right as unknown[]) : [right]
    const spot = valueOf(name, place)
    const fits = (one: unknown) => {
      if (one === UNSAID || (isObject(one) && Object.keys(one).length === 0)) return true
      if (spot === undefined || one === null || typeof one === 'boolean' || isObject(one) || Array.isArray(one)) return false
      if (spot.is === 'number' || spot.is === 'seconds') return typeof one !== 'string'
      return typeof one === 'string' && !/[\r\n]/.test(one) && (spot.is === 'who' || spot.is === 'record' ? UUID.test(one) : spot.is !== 'choice' || spot.among?.includes(one) === true)
    }
    return held.every(fits) ? (Array.isArray(right) ? 'values' : 'value') : undefined
  })()
  return found !== undefined && all.includes(found) ? found : undefined
}

// ---- A comparison that is open

export interface Opened {
  readonly name: Name
  readonly way: Way
  /** Undefined where the comparison has its right side already. */
  readonly other?: Other
  readonly right: unknown
}
const fieldOf = ({ slot, name }: Atom): string => (slot === '' ? name : `${slot}.${name}`)

/** A comparison as the box has it; undefined for one that is not all said by what the box offers, which then stays as it is written. */
export function openedOf(node: unknown, names: readonly Name[], place: Place): Opened | undefined {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom)) return undefined
  const name = nameOf(names, fieldOf(atom))
  if (name === undefined) return undefined
  const ways = waysOf(name, names, place).filter(({ op }) => op === atom.op)
  const whole = ways.find((way) => 'whole' in way && sameTable(way.whole, atom.right) && typeof way.whole === typeof atom.right)
  if (whole !== undefined) return { name, way: whole, right: atom.right }
  const way = ways.find((one) => !('whole' in one))
  const other = way === undefined ? undefined : otherOf(name, atom.op, atom.right, names, place)
  return way === undefined || other === undefined ? undefined : { name, way, other, right: atom.right }
}

/** A comparison as the grammar has it. */
export const atomWith = (field: string, op: string, right: unknown): unknown => (op === 'apart' ? { not: { field, intersects: right } } : { field, [op]: right })

/** What stands on the other side when nobody has said it yet: of a name the first that there is, which the box shows. */
export function beginWith(name: Name, op: string, other: Other | undefined, names: readonly Name[], place: Place): unknown {
  if (other === 'name') return { ref: otherNames(name, op, names, place)[0]?.field ?? '' }
  if (other === 'ago' || other === 'ahead') return { now: other === 'ago' ? '-24h' : '24h' }
  return other === 'values' ? [] : UNSAID
}

/** The comparison with another way to compare. What stood on the other side stays where it can. */
export function wayTurned({ name, way: { op: was }, right }: Pick<Opened, 'name' | 'way' | 'right'>, way: Way, names: readonly Name[], place: Place): unknown {
  if ('whole' in way) return atomWith(name.field, way.op, way.whole)
  const values: readonly unknown[] = Array.isArray(right) ? (right as unknown[]) : [right]
  const one = values[0]
  const kept = isList(way.op) === isList(was) ? right : isList(way.op) ? (isObject(right) ? [] : values) : (one ?? UNSAID)
  return atomWith(name.field, way.op, otherOf(name, way.op, kept, names, place) === undefined ? beginWith(name, way.op, othersOf(name, way.op, names, place)[0], names, place) : kept)
}

/** A comparison of another name. How it is compared, and with what, stays where the two are of one kind. */
export function nameTurned(node: unknown, name: Name, names: readonly Name[], place: Place): unknown {
  const before = openedOf(node, names, place)
  if (before !== undefined && before.name.kind === name.kind && sameTable(before.name.among ?? null, name.among ?? null) && sameTable(valueOf(before.name, place) ?? null, valueOf(name, place) ?? null)) {
    const next = atomWith(name.field, before.way.op, before.right)
    if (openedOf(next, names, place) !== undefined) return next
  }
  const [way = { op: 'eq' }] = waysOf(name, names, place)
  return 'whole' in way ? atomWith(name.field, way.op, way.whole) : atomWith(name.field, way.op, beginWith(name, way.op, othersOf(name, way.op, names, place)[0], names, place))
}

/** What a value is called in a choice of them: "Draft", "A person", "A session of the app". */
export function valueWords(place: Place, { field, kind, among }: Name, value: string): string {
  if (field === '$request.scopes' || field === '$request.handler') return value
  const list = field === '$request.token' ? 'token' : field === '$request.kind' || bareOf(field) === 'created_kind' ? 'kind' : undefined
  const said = plain(operand(place, value, list === undefined ? { field: { name: bareOf(field), type: kind, options: among ?? [] } } : { list }))
  return said.charAt(0).toLocaleUpperCase() + said.slice(1)
}

/** The names that may be empty in a comparison, and are not asked whether they are: it is then neither so nor not so. */
export function emptiesIn(node: unknown, names: readonly Name[]): readonly Name[] {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom) || atom.right === null) return []
  const [ref] = isObject(atom.right) ? Object.values(atom.right) : []
  return names.filter((name) => name.empty && ['record', 'input', 'step', 'old', 'new', 'counted', 'judged'].includes(name.from) && (name.computed === true || !ENDED.test(name.field)) && (name.field === fieldOf(atom) || name.field === ref))
}

// ---- What is never so

/** The actions that find no record, or change none: what they are judged on is one record, and not one before and one after. */
const ONE_RECORD: ReadonlySet<string> = new Set(['get', 'list', 'create', 'delete', 'restore', 'erase'])
export const isChange = (action: string): boolean => !ONE_RECORD.has(action)
const HAS_NONE_BEFORE: ReadonlySet<string> = new Set(['get', 'list', 'create'])

/** Why a condition is so for nobody who takes a step: the step writes the very field that it compares. */
export interface Never {
  readonly field: string
  readonly steps: readonly { readonly name: string; readonly to: string }[]
  /** The same comparison with the record before the change; absent where an action of the line has none. */
  readonly before?: unknown
}
/**
 * A write is judged on the record as it is and as it will be, and a field by its bare name has to fit on both. So "status is New" is never so of the step that makes it
 * Approved. Undefined where that is not certain, and of a line that refuses, for which one of the two is enough.
 */
export function neverIn(node: unknown, table: unknown, i: number, actions: readonly string[], operations: ReadonlyMap<string, Operation>): Never | undefined {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom) || atom.slot !== '' || literalAt(table, `${rowAt(i)}/then/effect`) !== 'allow') return undefined
  const { name, op, right } = atom
  const values: readonly unknown[] = Array.isArray(right) ? (right as unknown[]) : [right]
  if (!['eq', 'ne', 'in', 'not_in'].includes(op) || !values.every((one) => typeof one === 'string' || one === null)) return undefined
  const { acts, elsewhere } = partsOfLine(table, i)
  const mine = acts?.names ?? (elsewhere ? [] : actions)
  const steps = [...operations.values()].flatMap((step) => (mine.includes(step.name) && step.sets === name && step.to !== undefined && values.includes(step.to) === (op === 'ne' || op === 'not_in') ? [{ name: step.name, to: step.to }] : []))
  if (steps.length === 0) return undefined
  // (a step that only reads has no record before, either)
  const reads = [...operations.values()].filter(({ op: does }) => does === 'get').map((one) => one.name)
  return { field: name, steps, ...(mine.some((one) => HAS_NONE_BEFORE.has(one) || reads.includes(one)) ? {} : { before: atomWith(`$old.${name}`, op, right) }) }
}

/** The names under their headings, those that have what is looked for in what they are called or in the grammar. */
export function sectionsOf(names: readonly Name[], place: Place, find: string): readonly { readonly from: From; readonly names: readonly Name[] }[] {
  const text = find.trim().toLocaleLowerCase()
  const has = (name: Name) => [calledName(place, name), name.field, spaced(name.field)].some((one) => one.toLocaleLowerCase().includes(text))
  return FROM.map((from) => ({ from, names: comparedIn(names, place).filter((name) => name.from === from && has(name)) })).filter((one) => one.names.length > 0)
}
