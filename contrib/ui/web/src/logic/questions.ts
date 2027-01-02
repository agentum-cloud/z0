// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the cells of a line offer, from the catalogue (the page `view=rule`), and what a new line begins with. A step compares a state as it was before it, and a number that it is
// given as it will be; what the actions of a line cannot read is not offered to it; and a record that has no such number is refused, or needs a yes, unless it is said otherwise.
// A new line is still to be said, and is not saved before it is: nothing is ever wider for what was left out.
import type { FieldDoc } from '../sdk'
import { ALSO_AI, IN_PERSON, MADE, ME, NOT_MADE, NOT_WROTE, type Piece, SIGNED_IN, WROTE, atomOf, comesIn, namedBy, openPiece, orNone, peopleIn, piecesOf, withDoes, withHow, withSubject, withYes, withoutThese } from './cells'
import type { Operation } from './catalogue'
import { type Name, nameOf, namesRead } from './condition'
import { spaced } from './fields'
import { ACTION, BLANK, UNSAID, addCondition, addLine, groupIn, isBlank, literalAt, partsOfLine, putAt, rowAt, sameTable, withFields, withInput } from './rule-edit'
import type { People } from './templates'
import { inputsIn, isObject, rowsIn } from './words'

/** The people in a list, and the fields of it that may be empty: a record that names nobody is left out. */
export interface Listed extends People {
  readonly empty: readonly string[]
}

/** What the service says of the resource that a line is of. */
export interface Asked {
  readonly names: readonly Name[]
  /** All that a line may name, and which of them are steps. */
  readonly actions: readonly string[]
  readonly steps: readonly string[]
  readonly operations: ReadonlyMap<string, Operation>
  /** The sign-in does not say whether somebody is a person. */
  readonly unknown: boolean
}

const WRITERS = '$request.writers'
/** What opens a record, by itself and among others. */
export const SIGHT = ['get', 'list']
/** Who wrote a record is told of a change of it alone: a save takes such a line of what only opens it, or makes it, and it is then never so. */
const HAS_NO_WRITERS: ReadonlySet<string> = new Set([...SIGHT, 'create'])
/** Whether the lines of an action can do nothing with a name. */
export const isRefused = ({ field, refused }: Name, action: string): boolean => refused.includes(action) || (field === WRITERS && HAS_NO_WRITERS.has(action))
const NUMBERS: ReadonlySet<string> = new Set(['int', 'decimal'])

// ---- The conditions that a line is offered

/** One of them, with the name it reads. `node` is the condition as it begins: a value of it is still to be said. */
export interface Offer {
  readonly key: string
  readonly is: 'own' | 'not-own' | 'state' | 'number'
  readonly name: Name
  readonly node: unknown
  /** The actions of the line that cannot read it: it is then not to be had. */
  readonly refused: readonly string[]
  /** A step among others is given this number: no one limit is of all of them. */
  readonly isGiven?: true
}

/** What may be said of when a line counts. `isFlow`: the line is for a flow, which acts through whoever began it, and has written the record as often as not. */
export function offersOf(table: unknown, i: number, { names, actions, steps: all, operations }: Asked, isFlow: boolean): readonly Offer[] {
  const { acts } = partsOfLine(table, i)
  const chosen = acts === undefined || acts.names.length === 0 ? undefined : acts.names
  const isAnything = acts === undefined
  const mine = chosen ?? (isAnything ? actions : [])
  const isOfSteps = chosen?.every((name) => all.includes(name)) === true
  const isAllow = literalAt(table, `${rowAt(i)}/then/effect`) === 'allow'
  const offer = (is: Offer['is'], field: string, node: unknown, more: object = {}): readonly Offer[] => {
    const name = nameOf(names, field)
    return name === undefined ? [] : [{ key: `${is} ${field}`, is, name, node, refused: mine.filter((action) => isRefused(name, action)), ...more }]
  }
  const isSaid = piecesOf(table, i).some(({ is }) => is === 'own' || is === 'not-own')
  const writers = nameOf(names, WRITERS)
  const mayReadWriters = writers !== undefined && mine.length > 0 && !mine.some((action) => isRefused(writers, action))
  const own = isFlow || isSaid ? [] : [
    // (a refusal of a step is of all who wrote it, themselves or through an agent, where that is known)
    ...(isOfSteps && !isAllow && writers !== undefined ? offer('own', WRITERS, WROTE) : offer('own', 'created_by', MADE)),
    ...(mayReadWriters || (writers !== undefined && mine.some((name) => all.includes(name))) ? offer('not-own', WRITERS, NOT_WROTE) : offer('not-own', 'created_by', NOT_MADE)),
  ]
  const compared = new Set(piecesOf(table, i).flatMap(({ node }) => namesRead(node, names).map(({ field }) => field)))
  const states = [...new Set([...operations.values()].flatMap(({ sets }) => (sets === undefined ? [] : [sets])))].flatMap((field) => {
    const read = isOfSteps ? `$old.${field}` : field
    return nameOf(names, field)?.among === undefined || compared.has(read) ? [] : offer('state', read, { field: read, in: [] })
  })
  const gives = (field: string) => [...operations.values()].some((one) => all.includes(one.name) && mine.includes(one.name) && one.takes.includes(field))
  const numbers = names.filter(({ field, from, kind, cmps }) => from === 'record' && field !== 'version' && NUMBERS.has(kind) && cmps.includes('lte')).flatMap(({ field, empty }) => {
    const isGiven = gives(field)
    const read = isGiven && isOfSteps ? `$new.${field}` : field
    const is = { field: read, [isAllow ? 'lte' : 'gt']: UNSAID }
    return offer('number', read, empty && !isAllow ? { any: [{ field: read, eq: null }, is] } : is, isGiven && !isOfSteps ? { isGiven: true } : {})
  })
  return [...own, ...states, ...numbers]
}
/** Whether a record may have no such number, or state: before a step and after it there is none as often as there is none of the record. */
export const mayHaveNone = (names: readonly Name[], field: string): boolean => nameOf(names, field.replace(/^\$(?:old|new)\./, ''))?.empty === true

/**
 * The line whose comparison of a number takes one that has none too, or does not: a line that refuses what it cannot tell then says that there has to be one.
 */
export function withNone(table: unknown, i: number, { at, node }: Piece, on: boolean): unknown {
  const inner = orNone(node)?.node ?? node
  const field = isObject(inner) ? inner['field'] : ''
  const filled = { field, ne: null }
  const isAllow = literalAt(table, `${rowAt(i)}/then/effect`) === 'allow'
  const next = putAt(table, at, on ? { any: [{ field, eq: null }, inner] } : inner)
  return on ? withoutThese(next, i, [filled]) : isAllow ? next : addCondition(next, i, filled)
}

/** The line with one more condition, where one is still to be said, else behind the others; and its place. */
export function withOffer(table: unknown, i: number, node: unknown): { readonly table: unknown; readonly at: string } {
  const open = openPiece(piecesOf(table, i), 'when')
  const next = open === undefined ? addCondition(table, i, node) : putAt(table, open.at, node)
  return { table: next, at: open?.at ?? piecesOf(next, i).at(-1)?.at ?? '' }
}

// ---- What a new line begins with

/** What is known of a line that was made on the page and not saved yet: whether it has what its first step brought, and whether somebody said how they come. */
export interface Fresh {
  readonly brought?: true
  readonly how?: true
}

/** The table with an open line behind the others: it allows, and it is still to be said for whom and what. `fields`: those that the other lines show, where they do not show all. */
export function openLine(table: unknown, fields: readonly string[] | undefined): { readonly table: unknown; readonly key: string } {
  return given(addLine(table, { when: { all: [{ field: ACTION, in: [] }, { field: '$actor.id', eq: UNSAID }] }, then: { effect: 'allow' } }), fields)
}
const given = (made: { readonly table: unknown; readonly key: string }, fields: readonly string[] | undefined) => ({ ...made, table: fields === undefined ? made.table : withFields(made.table, rowsIn(made.table).length - 1, fields) })

/** What a step brings in a new line: that they come in person, and that it is not of their own. Each only where the line says nothing of that yet, and can. */
function broughtTo(table: unknown, i: number, asked: Asked): readonly unknown[] {
  const pieces = piecesOf(table, i)
  const notOwn = offersOf(table, i, asked, false).find((one) => one.is === 'not-own' && one.refused.length === 0)
  const has = (...some: readonly string[]) => pieces.some(({ is }) => some.includes(is))
  return [...(asked.unknown || has('how') ? [] : [IN_PERSON]), ...(notOwn === undefined || has('own', 'not-own') ? [] : [notOwn.node])]
}
/**
 * A new line after something was chosen in it. The first step brings what it brings, and opens nothing to an AI, whoever was chosen before it. Where the line refuses by now, or is for
 * a flow, what nobody asked for goes again: a refusal would be narrower for it than it says. How they come is left alone once somebody has said it.
 */
export function freshened(table: unknown, i: number, fresh: Fresh, asked: Asked, isFlow: boolean): { readonly table: unknown; readonly fresh: Fresh } {
  const { acts } = partsOfLine(table, i)
  const isAllow = literalAt(table, `${rowAt(i)}/then/effect`) === 'allow'
  const { brought, ...rest } = fresh
  const isMine = fresh.how !== true && comesIn(table, i) !== 'other'
  if (!isAllow || isFlow) {
    const bare = isMine ? withoutThese(table, i, [IN_PERSON, ALSO_AI, SIGNED_IN]) : table
    return { table: brought === true ? withoutThese(bare, i, [NOT_WROTE, NOT_MADE]) : bare, fresh: rest }
  }
  const hasStep = acts === undefined ? asked.steps.length > 0 : acts.names.some((name) => asked.steps.includes(name))
  if (hasStep && brought !== true) {
    const alone = isMine && !asked.unknown ? withHow(table, i, true) : table
    return { table: broughtTo(alone, i, asked).reduce((next, node) => addCondition(next, i, node), alone), fresh: { ...fresh, brought: true } }
  }
  const isEverybody = piecesOf(table, i).every(({ cell }) => cell !== 'who')
  return { table: isMine && isEverybody ? withSubject(table, i, 'all', asked.unknown) : table, fresh }
}

/**
 * The line by which the same people see the record that the `i`th line lets them take a step on, or `whom` in their place. `which`: of which records, which is still to be said
 * without it. Where that line names nobody it is to be said for whom, too; and where it lists its fields they see no others.
 */
export function sightBeside(table: unknown, i: number, actions: readonly string[], fields: readonly string[] | undefined, whom?: string, which: readonly unknown[] = [BLANK]): { readonly table: unknown; readonly key: string } {
  const pieces = piecesOf(table, i).filter(({ cell, is }) => cell === 'who' && is !== 'open')
  const own = literalAt(table, `${rowAt(i)}/then/fields`)
  const isNamed = pieces.some(({ is }) => is === 'subject' || is === 'advanced')
  const who = whom !== undefined ? [{ field: '$actor.id', eq: whom }, IN_PERSON] : [...(isNamed ? [] : [{ field: '$actor.id', eq: UNSAID }]), ...pieces.map(({ node }) => node)]
  return given(addLine(table, { when: { all: [{ field: ACTION, in: SIGHT.filter((name) => actions.includes(name)) }, ...who, ...which] }, then: { effect: 'allow' } }), Array.isArray(own) ? own.map(String) : fields)
}
/**
 * Which records a line is of, as whoever only sees one can be asked it too: its cards, each of the record as it is. Undefined where something of it cannot be: these are then not the
 * same records. That a step is not their own says nothing of what they see; and what is their own is not that of somebody else (`isOther`).
 */
export function sameFor(table: unknown, i: number, names: readonly Name[], isOther = false): readonly unknown[] | undefined {
  const all = piecesOf(table, i).filter(({ cell, is }) => cell === 'when' && is !== 'not-own').map(({ node, is }) => {
    const [text, bare] = [JSON.stringify(node), turned(node)]
    const read = namesRead(bare, names)
    return (is !== 'card' && (is !== 'own' || isOther)) || /"\$(?:new|request)\./.test(text) || read.length === 0 || read.some(({ refused }) => refused.some((name) => SIGHT.includes(name))) ? undefined : bare
  })
  return all.includes(undefined) ? undefined : all
}
/** A condition of the record as it is, whatever time it speaks of. */
const turned = (node: unknown): unknown => (Array.isArray(node) ? node.map(turned) : isObject(node) ? Object.fromEntries(Object.entries(node).map(([name, value]) => [name, name === 'field' ? String(value).replace(/^\$old\./, '') : turned(value)])) : node)

/**
 * The line of a step that is not their own, and beside it one of what cannot be asked who wrote it (`offer`), to open a record or to make one: of the same people and the same
 * records, so that it lets nobody do more than the line did.
 */
export function parted(table: unknown, i: number, { node, refused }: Offer): { readonly table: unknown; readonly key: string } {
  const row = rowsIn(table)[i] ?? {}
  const more = Object.fromEntries(Object.entries(row).filter(([name]) => name !== 'key' && name !== 'title'))
  const rest = partsOfLine(table, i).acts?.names.filter((name) => !refused.includes(name))
  const made = addLine(addCondition(withDoes(table, i, rest), i, node), { ...more, when: row['when'], then: isObject(row['then']) ? row['then'] : {} })
  return { ...made, table: withDoes(made.table, rowsIn(made.table).length - 1, refused) }
}

/** The line by which whoever the `i`th holds back does it once somebody has said yes: the same conditions, so that it lets nobody do what that one does not hold. */
export function throughYes(table: unknown, i: number, names: readonly string[], asked: Asked, fields: readonly string[] | undefined): { readonly table: unknown; readonly key: string } {
  const same = piecesOf(table, i).filter(({ is }) => is !== 'yes' && is !== 'acts' && is !== 'except').map(({ node }) => node)
  const made = given(addLine(table, { when: { all: [{ field: ACTION, ...(names.length === 1 ? { eq: names[0] } : { in: names }) }, ...same] }, then: { effect: 'allow' } }), fields)
  const at = rowsIn(made.table).length - 1
  return { ...made, table: broughtTo(made.table, at, asked).reduce((next, node) => addCondition(next, at, node), made.table) }
}

// ---- Whose yes counts

/** The fields of a list that may be empty, as far as its form says it: a default may be taken away, but where only a step changes the field. */
export const mayBeEmpty = (field: FieldDoc): boolean => field.required !== true && (field.strict !== true || field.default === undefined)
const filled = (empty: readonly string[], field: string, is: unknown): readonly unknown[] => (empty.includes(field) ? [{ field, ne: null }, is] : [is])
const together = (all: readonly unknown[]): unknown => (all.length === 1 ? all[0] : { all })
/** The count of the records of a list that name whoever asks: above none, they are in it. */
export const countOf = ({ resource, edge, only, empty }: Listed): unknown => ({ count: { resource, where: together([...filled(empty, edge, { field: edge, eq: ME }), ...(only === undefined ? [] : filled(empty, only.field, { field: only.field, eq: only.value }))]) } })
/** The ids that a list names. */
export function idsOf({ resource, edge, only, empty }: Listed): unknown {
  const where = [...(empty.includes(edge) ? [{ field: edge, ne: null }] : []), ...(only === undefined ? [] : filled(empty, only.field, { field: only.field, eq: only.value }))]
  return { values: { resource, field: edge, ...(where.length === 0 ? {} : { where: together(where) }) } }
}

/** How many have to say yes, whether that of whoever wrote the record counts, whether that of an AI does, and the ids of those whose yes alone counts (an input), which are still to be said while no list is chosen (`UNSAID`). */
export interface Yes {
  readonly n: number
  readonly writer: boolean
  readonly ai: boolean
  readonly voters?: unknown
}
export const ONE_YES: Yes = { n: 1, writer: false, ai: false }
const CITED = [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }]
const NO_WRITER = { not: { field: 'created_by', intersects: { ref: WRITERS } } }
const BY_PERSON = { field: 'created_kind', eq: 'person' }
/** The names that a count of votes is given, the first that is free: they say what it is and nothing else. */
const VOTES = ['votes', 'other_votes', 'further_votes']

/** The line that waits for these yeses. That of whoever asked never counts, nor that of their agent: both are authors of the request. */
export function waitingFor(table: unknown, i: number, { n, writer, ai, voters }: Yes, { names, unknown }: Pick<Asked, 'names' | 'unknown'>): unknown {
  return withYes(table, i, (bare) => {
    const list = isObject(voters) && isObject(voters['values']) ? String(voters['values']['resource']) : ''
    const [next, ids] = voters === undefined || isBlank(voters) ? [bare, ''] : withInput(bare, voters, [`${spaced(list).replaceAll(' ', '_')}_list`])
    const all = [...CITED, ...(writer || nameOf(names, WRITERS) === undefined ? [] : [NO_WRITER]), ...(ai || unknown ? [] : [BY_PERSON]), ...(voters === undefined ? [] : [{ field: 'created_by', in: isBlank(voters) ? UNSAID : { ref: `$input.${ids}` } }])]
    return withInput(next, { count: { resource: 'approval', where: { all } } }, VOTES)
  }, n)
}
/** The yeses that a line waits for, as the page writes them; undefined for a line that says it in another way. */
export function yesIn(table: unknown, i: number): Yes | undefined {
  const [count] = piecesOf(table, i).filter(({ is }) => is === 'yes').flatMap(({ node }) => { const group = groupIn(node); return group?.how === 'any' && group.of.length === 2 ? group.of.filter((one) => isObject(one) && 'lt' in one) : [] })
  const n = isObject(count) ? Number(JSON.stringify(count['lt'])) : Number.NaN
  const read = isObject(count) ? inputsIn(table).get(String(count['field']).replace('$input.', '')) : undefined
  const where = isObject(read) && isObject(read['count']) ? groupIn(read['count']['where']) : undefined
  if (!Number.isInteger(n) || n < 1 || where?.how !== 'all' || !CITED.every((one) => where.of.some((is) => sameTable(is, one)))) return undefined
  const has = (one: unknown) => where.of.some((is) => sameTable(is, one))
  const among = where.of.find((one) => isObject(one) && one['field'] === 'created_by' && isObject(one['in']))
  const voters = isObject(among) && isBlank(among['in']) ? UNSAID : isObject(among) && isObject(among['in']) ? inputsIn(table).get(String(among['in']['ref']).replace('$input.', '')) : undefined
  const known = CITED.length + Number(has(NO_WRITER)) + Number(has(BY_PERSON)) + Number(voters !== undefined)
  return where.of.length === known ? { n, writer: !has(NO_WRITER), ai: !has(BY_PERSON), ...(voters === undefined ? {} : { voters }) } : undefined
}

/** The list whose people alone say yes, as somebody chooses one; undefined where it is none that is chosen so. */
export function votersIn(voters: unknown): People | undefined {
  const { resource, field, where } = isObject(voters) && isObject(voters['values']) ? voters['values'] : {}
  const group = groupIn(where)
  const all = where === undefined ? [] : (group?.of ?? [where]).map(atomOf)
  const only = all.filter((one) => one !== undefined).filter(({ op, right }) => op !== 'ne' || right !== null)
  return typeof resource !== 'string' || typeof field !== 'string' || all.includes(undefined) || (group !== undefined && group.how !== 'all') ? undefined : peopleIn({ resource, edge: field, only })
}

/** Whether a line is for one flow, or for several: `isFlow` says it of an id. */
export const isOfFlow = (table: unknown, i: number, isFlow: (id: string) => boolean): boolean => { const ids = namedBy(piecesOf(table, i)); return ids.length > 0 && ids.every(isFlow) }
