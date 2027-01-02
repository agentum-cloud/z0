// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A line of a permission as the four cells of a table: who, whether they may, what, and when. Each condition of the line is in one cell by its place, as a card of a few words
// where that is all it says, and else under "Advanced", which has the whole sentence of it: no line reads as if it said less than it does. Every page that draws a line draws
// these cells, and what is chosen in one of them takes the place of its conditions and of nothing else.
import { t } from '../i18n'
import { type Names, who as whoIs } from './actors'
import { spaced } from './fields'
import type { People } from './templates'
import { ACTION, UNSAID, addCondition, groupIn, isBlank, isYes, literalAt, partsOfLine, putAt, rowAt, sameTable, takeAt, valuesOf, waitsIn, withActions, withEffect, withInput, withoutLeft } from './rule-edit'
import { type Atom, type Phrase, type Place, actionWords, besideOf, bold, edgesOf, extrasIn, fieldWord, inputsIn, isObject, joined, label, notesOf, operand, ownIds, phrase, plain, rowsIn, sentence, shape, wantsIn } from './words'

export const ME = { ref: '$actor.id' }
/** Who asks, with the agents and the apps they act through. */
const SELF = { set: [ME, { ref: '$actor.via' }] }
export const MADE = { field: 'created_by', eq: ME }
export const NOT_MADE = { field: 'created_by', ne: ME }
export const WROTE = { field: '$request.writers', intersects: SELF }
export const NOT_WROTE = { not: WROTE }
export const IN_PERSON = { field: '$request.kind', eq: 'person' }
/** A person, or an AI that works for them. */
export const ALSO_AI = { field: '$request.kind', in: ['person', 'agent'] }
export const SIGNED_IN = { field: '$actor.present', eq: true }

export type Cell = 'who' | 'may' | 'does' | 'when'
/** One condition of a line, by its place. */
export interface Piece {
  readonly at: string
  readonly node: unknown
  readonly cell: Cell
  /**
   * Of the cell of who: whom it names (`subject`), how they come, whom it leaves out (`but`), that they have signed in. Of that of whether they may: the yes it waits for. Of that
   * of what: the actions, or all but some (`except`). Of that of when: a `card`, and that it is their `own` or `not-own`. Of any: still to be said (`open`), or `advanced`.
   */
  readonly is: 'subject' | 'how' | 'but' | 'present' | 'yes' | 'acts' | 'except' | 'card' | 'own' | 'not-own' | 'open' | 'advanced'
}

// ---- Where each condition belongs

const KINDS: ReadonlySet<unknown> = new Set(['person', 'agent', 'service', 'unknown'])
const isLiteral = (value: unknown): boolean => value !== null && !isObject(value) && !Array.isArray(value)
const isId = (value: unknown): boolean => typeof value === 'string' || (isObject(value) && Object.keys(value).length === 1 && typeof value['flow'] === 'string')
const listOf = (value: unknown): readonly unknown[] => (Array.isArray(value) ? (value as unknown[]) : [value])
const isOneWay = (op: string): boolean => ['eq', 'in', 'ne', 'not_in'].includes(op)
const isNot = (op: string): boolean => op === 'ne' || op === 'not_in'

/** A comparison of a field of the record with values that are written out, or still to be: a few words say all of it. */
function isSimple({ slot, op, right }: Atom): boolean {
  if (!['', '$old', '$new'].includes(slot)) return false
  if (op === 'in' || op === 'not_in') return Array.isArray(right) && right.every(isLiteral)
  return right === null ? op === 'eq' || op === 'ne' : ['eq', 'ne', 'gt', 'gte', 'lt', 'lte'].includes(op) && (isLiteral(right) || isBlank(right))
}
export const atomOf = (node: unknown): Atom | undefined => { const one = shape(node); return one !== undefined && 'slot' in one ? one : undefined }

/** A comparison of a field that takes what has no value too, "above 1,000, or none": the comparison, and where it stands in the condition. */
export function orNone(node: unknown): { readonly node: unknown; readonly at: string } | undefined {
  const group = groupIn(node)
  if (group?.how !== 'any' || group.of.length !== 2) return undefined
  const k = group.of.findIndex((one) => { const atom = atomOf(one); return atom?.op === 'eq' && atom.right === null })
  const [nothing, is] = [atomOf(group.of[k]), atomOf(group.of[1 - k])]
  return k < 0 || nothing === undefined || is === undefined || is.right === null || !isSimple(is) || nothing.slot !== is.slot || nothing.name !== is.name ? undefined : { node: group.of[1 - k], at: `${group.list}/${String(1 - k)}` }
}

/** The people in a list: a count of the records that name whoever asks, above none. `only`: which of the records, each a comparison that a few words say. */
export function listIn(table: unknown, node: unknown): { readonly resource: string; readonly edge: string; readonly only: readonly Atom[] } | undefined {
  const is = valuesOf(node)
  const read = is?.field.startsWith('$input.') === true && is.op === 'gte' && is.values[0] === 1 ? inputsIn(table).get(is.field.slice('$input.'.length)) : undefined
  const { resource, where, ...more } = isObject(read) && isObject(read['count']) ? read['count'] : {}
  const group = groupIn(where)
  if (typeof resource !== 'string' || !/^\w+$/.test(resource) || where === undefined || Object.keys(more).length > 0 || (group !== undefined && group.how !== 'all')) return undefined
  const all = (group?.of ?? [where]).map(atomOf)
  // (whoever wrote a record is not on a list for it)
  const edges = all.filter((one) => one?.slot === '' && one.op === 'eq' && ownIds(one.right) === 'id' && !/^(created|updated)_by$/.test(one.name))
  const [edge] = edges
  const only = all.filter((one): one is Atom => one !== undefined && one !== edge && !(one.name === edge?.name && one.op === 'ne' && one.right === null))
  return edge === undefined || edges.length > 1 || all.includes(undefined) || !only.every((one) => one.slot === '' && isSimple(one)) ? undefined : { resource, edge: edge.name, only }
}

/** A list as somebody chooses one: all whom it names, or those of one word alone; undefined for one that is said in another way. */
export function peopleIn({ resource, edge, only }: { readonly resource: string; readonly edge: string; readonly only: readonly Atom[] }): People | undefined {
  const [one, ...more] = only
  return one === undefined ? { resource, edge } : more.length > 0 || one.op !== 'eq' || typeof one.right !== 'string' ? undefined : { resource, edge, only: { field: one.name, value: one.right } }
}

/** Whether all that a condition reads is who asks. */
function isOfWho(table: unknown, node: unknown): boolean {
  const fields = [...JSON.stringify(node).matchAll(/"field":"([^"]+)"/g)].map(([, name = '']) => name)
  return fields.length > 0 && fields.every((name) => name.startsWith('$actor.') || name === '$request.kind' || listIn(table, { field: name, gte: 1 }) !== undefined)
}

function sortOf(table: unknown, node: unknown, waits: boolean): Pick<Piece, 'cell' | 'is'> {
  if (isBlank(node)) return { cell: 'when', is: 'open' }
  if (waits && isYes(table, node)) return { cell: 'may', is: 'yes' }
  const atom = atomOf(node)
  const text = JSON.stringify(node)
  const advanced = { cell: text.includes(`"${ACTION}"`) ? 'does' : isOfWho(table, node) ? 'who' : 'when', is: 'advanced' } as const
  if (atom === undefined) return orNone(node) === undefined ? advanced : { cell: 'when', is: 'card' }
  const { slot, name, op, right } = atom
  const values = listOf(right)
  switch (`${slot}.${name}`) {
    case '$actor.id':
      if (op === 'eq' && isBlank(right)) return { cell: 'who', is: 'open' }
      return isOneWay(op) && values.length > 0 && values.every(isId) ? { cell: 'who', is: isNot(op) ? 'but' : 'subject' } : advanced
    case '$actor.owner':
      return typeof right === 'boolean' && (op === 'eq' || op === 'ne') ? { cell: 'who', is: (op === 'eq') === right ? 'subject' : 'but' } : advanced
    case '$actor.present':
      return sameTable(node, SIGNED_IN) ? { cell: 'who', is: 'present' } : advanced
    case '$request.kind':
      return isOneWay(op) && values.length > 0 && values.every((one) => KINDS.has(one)) ? { cell: 'who', is: 'how' } : advanced
    case ACTION:
      return isNot(op) && values.length > 0 && values.every((one) => typeof one === 'string') ? { cell: 'does', is: 'except' } : advanced
    case '$request.writers':
      return (op === 'intersects' || op === 'apart') && ownIds(right) === 'both' ? { cell: 'when', is: op === 'intersects' ? 'own' : 'not-own' } : advanced
    case '.created_by':
      if ((op === 'eq' || op === 'ne') && ownIds(right) === 'id') return { cell: 'when', is: op === 'eq' ? 'own' : 'not-own' }
      return isSimple(atom) ? { cell: 'when', is: 'card' } : advanced
    default:
      if (listIn(table, node) !== undefined) return { cell: 'who', is: 'subject' }
      return isSimple(atom) ? { cell: 'when', is: 'card' } : advanced
  }
}

/** What a cell has one of: another is under "Advanced" of it, for the two together say something else than either. */
const ONE: ReadonlySet<Piece['is']> = new Set(['subject', 'how', 'yes', 'except'])
/** The conditions of a line, each once and by its place: those of an "all" in an "all" each by itself. */
export function piecesOf(table: unknown, i: number): readonly Piece[] {
  const placesIn = (at: string): readonly string[] => { const group = groupIn(literalAt(table, at)); return group?.how === 'all' && group.of.length > 0 ? group.of.flatMap((_, k) => placesIn(`${at}${group.list}/${String(k)}`)) : [at] }
  const when = `${rowAt(i)}/when`
  const { acts } = partsOfLine(table, i)
  const waits = waitsIn(table, i)
  const seen = new Set<Piece['is']>()
  return (literalAt(table, when) === undefined ? [] : placesIn(when)).map((at): Piece => {
    const node = literalAt(table, at)
    if (at === acts?.at) return { at, node, cell: 'does', is: 'acts' }
    const sort = sortOf(table, node, waits)
    const isOneMore = (ONE.has(sort.is) && seen.has(sort.is)) || (sort.is === 'except' && acts !== undefined)
    seen.add(sort.is)
    return { at, node, cell: sort.cell, is: isOneMore ? 'advanced' : sort.is }
  })
}

// ---- What a cell says

/** One thing that a cell says: the words of it, and all of it where the words are short for more. */
export interface Tag {
  readonly key: string
  /** The first of a cell, in the large; what stands small under it; a card; the door to what no card says; and that there is none. */
  readonly look: 'main' | 'small' | 'tag' | 'advanced' | 'none'
  readonly says: Phrase
  readonly full?: Phrase
  /** It is said of a person alone: of these ids, where all of them are flows, it is not. */
  readonly ofPeople?: readonly string[]
}
export type Cells = Readonly<Record<Cell, readonly Tag[]>>
export const CELLS = ['who', 'may', 'does', 'when'] as const satisfies readonly Cell[]

export const capital = (text: string): string => text.charAt(0).toLocaleUpperCase() + text.slice(1)
/** An action as a rule says it: "Open", "Approve". */
export const calledAction = (name: string): string => capital(plain(actionWords([name])[0] ?? [spaced(name)]))
/** The actions of z0 that are one choice where both are there. */
const PAIRS = [['get', 'list'], ['patch', 'update']] as const
/** These actions as the choices that they are: each by itself, and two that are one together, where the first of them stands. */
export const choicesIn = (names: readonly string[]): readonly (readonly string[])[] =>
  names.flatMap((name, i): readonly (readonly string[])[] => {
    const pair = PAIRS.find((both) => both.some((one) => one === name) && both.every((one) => names.includes(one)))
    return pair === undefined ? [[name]] : pair.some((one) => names.indexOf(one) < i) ? [] : [pair]
  })
/** Such a choice: "See" for to open and to list, "Edit" for to edit and to replace. One of the two alone has its own name, and to edit says that it is not both. */
export const calledChoice = ([name = '', more]: readonly string[]): string => (more !== undefined ? t(name === 'get' ? 'cell.see' : 'cell.edit') : name === 'patch' ? t('cell.patch') : calledAction(name))
/** Whose a record is, as a card: who wrote it in any way, or who made it and no more. */
export const calledOwn = (is: 'own' | 'not-own', node: unknown): string => t(`cell.${is}${JSON.stringify(node).includes('"$request.writers"') ? '' : '-made'}`)

/** A comparison as a card: "Amount > 1,000", "Status before: New". What is still to be said is left open. */
function cardWords(place: Place, { slot, name, op, right }: Atom): Phrase {
  const bare = capital(label(place, place.resource, name, true))
  const field = slot === '' ? bare : t(`cell.in-${slot.slice(1)}`, { field: bare })
  if (right === null) return [t(op === 'eq' ? 'cell.empty' : 'cell.filled', { field })]
  const values = listOf(right).filter((one) => !isBlank(one))
  const value = values.length === 0 ? [t('cell.open')] : joined(values.map((one) => operand(place, place.resource, one, besideOf(place, place.resource, name))), 'or')
  return phrase(`cell.${op === 'in' ? 'eq' : op === 'not_in' ? 'ne' : op}`, { field, value })
}

const kindsOf = (values: readonly unknown[]): Phrase => joined(values.map((kind) => phrase(`words.kind-${String(kind)}`)), 'or')
const ids = (node: unknown): readonly string[] => valuesIn(node).filter((one) => typeof one === 'string')
const valuesIn = (node: unknown): readonly unknown[] => listOf(atomOf(node)?.right)
/** The ids of whom a line names, in the one condition that says for whom it is. */
export const namedBy = (pieces: readonly Piece[]): readonly string[] => pieces.flatMap(({ node, is }) => (is === 'subject' && atomOf(node)?.name === 'id' ? ids(node) : []))
/** The ids of whom a line leaves out. */
export const leftOutBy = (pieces: readonly Piece[]): readonly string[] => pieces.flatMap(({ node, is }) => (is === 'but' && atomOf(node)?.name === 'id' ? ids(node) : []))

function whoWords(place: Place, table: unknown, { node, is }: Piece): Phrase {
  const atom = atomOf(node)
  if (is === 'present') return [t('cell.signed-in')]
  const list = is === 'subject' ? listIn(table, node) : undefined
  if (list !== undefined) {
    const inside = { ...place, resource: list.resource, counted: true }
    const isPlain = list.edge === 'id' || edgesOf(inside, list.resource).filter(({ to }) => place.terms.acts(to)).length === 1
    return joinedBy([[t('name.list', { list: place.terms.many(list.resource) })], ...(isPlain ? [] : [[t('cell.by', { field: label(inside, list.resource, list.edge, true) })]]), ...list.only.map((one) => cardWords(inside, one))])
  }
  if (atom?.name === 'owner') return [t(is === 'subject' ? 'name.owners' : 'cell.no-owner')]
  const named = joined(valuesIn(node).map((one) => operand(place, place.resource, one, { who: true })), 'or')
  return is === 'but' ? phrase('cell.but', { who: named }) : named
}
const joinedBy = (all: readonly Phrase[]): Phrase => all.flatMap((one, k): Phrase => (k === 0 ? one : [' · ', ...one]))

/** The cells of the `i`th line. `place`: of the lines of the table. */
export function cellsOf(table: unknown, i: number, place: Place): Cells {
  const row = rowsIn(table)[i] ?? {}
  const then = isObject(row['then']) ? row['then'] : {}
  const pieces = piecesOf(table, i)
  const of = (...some: readonly Piece['is'][]) => pieces.filter(({ is }) => some.includes(is))
  const advanced = (cell: Cell): readonly Tag[] => pieces.filter((one) => one.cell === cell && one.is === 'advanced').map(({ at, node }) => ({ key: at, look: 'advanced', says: [t('cell.advanced')], full: sentence(place, node) }))
  const isAllow = then['effect'] === 'allow'
  const open = (at: string, key = 'cell.still'): Tag => ({ key: at, look: 'none', says: [t(key)] })

  // who: whom it names, else all of a kind, else everybody; and never "everybody" alone where something else of it is under "Advanced"
  const [subject, how, nobody] = [of('subject')[0], of('how')[0], pieces.find(({ cell, is }) => cell === 'who' && is === 'open')]
  const kinds = atomOf(how?.node)
  const some = kinds === undefined ? [] : valuesIn(how?.node)
  const isUsual = comesIn(table, i) !== 'other'
  const ofKind = kinds === undefined ? [] : phrase(isNot(kinds.op) ? 'cell.no-kind' : 'cell.of-kind', { kinds: kindsOf(some) })
  const hidden = advanced('who')
  const first: readonly Tag[] = nobody !== undefined ? [open(nobody.at)]
    : subject !== undefined ? [{ key: subject.at, look: 'main', says: whoWords(place, table, subject), ...(listIn(table, subject.node) === undefined ? {} : { full: sentence(place, subject.node) }) }]
      : !isUsual && how !== undefined ? [{ key: how.at, look: 'main', says: ofKind }]
        : hidden.length > 0 ? [] : [{ key: 'everybody', look: 'main', says: [t('name.everybody')] }]
  const ofPeople = subject === undefined ? [] : namedBy([subject])
  const comes: readonly Tag[] = how === undefined
    ? !isAllow || nobody !== undefined ? [] : [{ key: 'how', look: 'small', says: [t('cell.any-kind')], ofPeople }]
    : isUsual ? [{ key: how.at, look: 'small', says: [t(sameTable(how.node, IN_PERSON) ? 'cell.in-person' : 'cell.also-ai')] }]
      : first[0]?.key === how.at ? [] : [{ key: how.at, look: 'small', says: ofKind }]
  const who = [...first, ...of('but', 'present').map((one): Tag => ({ key: one.at, look: 'small', says: whoWords(place, table, one) })), ...comes, ...(row['anonymous'] === true ? [{ key: 'anonymous', look: 'small', says: [t('cell.visitors')] } as const] : []), ...hidden]

  const waits = waitsIn(table, i)
  const [yes] = of('yes')
  const n = yes === undefined ? undefined : wantsIn(place, yes.node)
  const may: readonly Tag[] = [
    { key: 'effect', look: 'main', says: [t(waits ? 'cell.yes' : isAllow ? 'cell.allow' : 'cell.deny')] },
    ...(yes === undefined ? [] : [n === undefined ? { key: yes.at, look: 'advanced', says: [t('cell.advanced')], full: sentence(place, yes.node) } as const : { key: yes.at, look: 'small', says: [t(n === '1' ? 'cell.one-yes' : 'cell.several-yes', { n })], full: sentence(place, yes.node) } as const]),
    ...advanced('may'),
  ]

  const { acts } = partsOfLine(table, i)
  const [except] = of('except')
  const [named, below] = [acts?.names ?? [], advanced('does')]
  const fields = then['fields']
  const does: readonly Tag[] = [
    ...(acts !== undefined && named.length === 0 ? [open(acts.at)] : []),
    ...choicesIn(named).map((names): Tag => ({ key: `does ${names.join(' ')}`, look: 'tag', says: bold(calledChoice(names)) })),
    ...(acts !== undefined ? [] : except !== undefined ? [{ key: except.at, look: 'tag', says: phrase('cell.anything-but', { actions: joined(choicesIn(valuesIn(except.node).map(String)).map((names) => bold(calledChoice(names))), 'or') }) } as const] : below.length > 0 ? [] : [{ key: 'anything', look: 'tag', says: bold(t('line.anything')) } as const]),
    ...(Array.isArray(fields) ? [{ key: 'fields', look: 'small', says: phrase('cell.fields', { fields: joined(fields.map((name) => [fieldWord(place.terms.fieldsOf(place.ruled), String(name))]), 'and') }) } as const] : []),
    ...below,
  ]

  const cards = pieces.filter(({ cell, is }) => cell === 'when' && is !== 'advanced').map(({ at, node, is }): Tag => {
    if (is === 'open') return open(at, 'line.open-which')
    if (is === 'own' || is === 'not-own') return { key: at, look: 'tag', says: bold(calledOwn(is, node)), full: sentence(place, node) }
    const none = orNone(node)
    const atom = atomOf(none?.node ?? node)
    return { key: at, look: 'tag', says: atom === undefined ? sentence(place, node) : none === undefined ? cardWords(place, atom) : phrase('cell.or-none', { what: cardWords(place, atom) }) }
  })
  const rest = [...cards, ...advanced('when'), ...extrasIn(row).map((full, k): Tag => ({ key: `extra ${String(k)}`, look: 'advanced', says: [t('cell.advanced')], full }))]
  return { who, may, does, when: rest.length === 0 ? [{ key: 'always', look: 'none', says: [t('cell.always')] }] : rest }
}

/** What of a cell is said of these people: how somebody comes is not said of a flow. */
export const saidOf = (tags: readonly Tag[], names: Names): readonly Tag[] => tags.filter(({ ofPeople = [] }) => ofPeople.length === 0 || !ofPeople.every((id) => names(whoIs(id)).isFlow === true))
/** What a cell says where nothing of it is behind a press: what is under "Advanced" is spelled out. */
export const spelled = ({ look, says, full }: Tag): Phrase => (look === 'advanced' && full !== undefined ? phrase('cell.advanced-says', { what: full }) : says)
/** What the numbers are that the whole of a tag calls by their names. */
export const notesOfTag = (place: Place, { full }: Tag) => (full === undefined ? [] : notesOf(place, full))

// ---- What is chosen in a cell

/** The table with these conditions in the place of those that `is` says, and nothing else another: what was counted for them alone goes with them. */
function replaced(table: unknown, i: number, is: (piece: Piece) => boolean, nodes: readonly unknown[]): unknown {
  const there = piecesOf(table, i).filter(is)
  const [first, ...more] = there
  const [node, ...others] = nodes
  const taken = more.toReversed().reduce<unknown>((next, { at }) => takeAt(next, at), table)
  const put = first === undefined ? (node === undefined ? taken : addCondition(taken, i, node)) : node === undefined ? takeAt(taken, first.at) : putAt(taken, first.at, node)
  return withoutLeft(others.reduce((next, one) => addCondition(next, i, one), put), there.map((one) => one.node), table)
}

const named = (field: string, some: readonly string[], [one, many]: readonly [string, string] = ['eq', 'in']) => ({ field, ...(some.length > 1 ? { [many]: some } : { [one]: some[0] ?? UNSAID }) })

/** How whoever a line is for comes, where it says it in one of the two usual ways. */
export function comesIn(table: unknown, i: number): 'alone' | 'also' | 'any' | 'other' {
  const how = piecesOf(table, i).find(({ is }) => is === 'how')?.node
  return how === undefined ? 'any' : sameTable(how, IN_PERSON) ? 'alone' : sameTable(how, ALSO_AI) ? 'also' : 'other'
}
/** The line for people in person, where it allows and says nothing of how they come: nobody pressed for an AI. */
const inPerson = (table: unknown, i: number): unknown =>
  literalAt(table, `${rowAt(i)}/then/effect`) !== 'allow' || piecesOf(table, i).some(({ cell, node }) => cell === 'who' && JSON.stringify(node).includes('"$request.kind"')) ? table : addCondition(table, i, IN_PERSON)

/** For whom a line is: these, by their ids; the owners; the people in a list, as the count of them; or everybody. */
export type Subject = { readonly ids: readonly string[]; readonly isFlow?: boolean } | 'owners' | 'all' | { readonly count: unknown }
/**
 * The line for somebody else. How they come, whom it leaves out and what is under "Advanced" stay: none of them makes it wider. For everybody a line that allows says that they are
 * people or an AI of theirs, where the sign-in tells it (`unknown`: it does not). Nobody asks for a yes for a flow, so a line that waits for one is a refusal then. One that was of
 * flows (`isFlow` says it of an id) said nothing of how people come: whoever takes their place comes in person, and so does nobody, until a flow is chosen again.
 */
export function withSubject(before: unknown, i: number, subject: Subject, unknown = false, isFlow: (id: string) => boolean = () => false): unknown {
  const was = namedBy(piecesOf(before, i))
  const isOfFlow = typeof subject === 'object' && 'ids' in subject && subject.isFlow === true && subject.ids.length > 0
  const table = was.length > 0 && was.every(isFlow) && !unknown && !isOfFlow ? inPerson(before, i) : before
  const isWho = ({ cell, is }: Piece) => cell === 'who' && (is === 'subject' || is === 'open')
  const isAllow = literalAt(table, `${rowAt(i)}/then/effect`) === 'allow'
  if (subject === 'all') {
    const isUsual = ['alone', 'also'].includes(comesIn(table, i))
    const next = replaced(table, i, isWho, [])
    return isAllow && unknown ? (piecesOf(next, i).some(({ is }) => is === 'present') ? next : addCondition(next, i, SIGNED_IN)) : isUsual ? next : replaced(next, i, ({ is }) => is === 'how', isAllow ? [ALSO_AI] : [])
  }
  if (subject === 'owners') return replaced(table, i, isWho, [{ field: '$actor.owner', eq: true }])
  if ('count' in subject) {
    const [next, name] = withInput(table, subject.count, ['people'])
    return replaced(next, i, isWho, [{ field: `$input.${name}`, gte: 1 }])
  }
  const next = replaced(table, i, isWho, [named('$actor.id', subject.ids)])
  return !isOfFlow ? next : replaced(next, i, ({ is }) => is === 'how' || is === 'yes', [])
}
/** The line of whoever comes in person alone, or through an AI too. */
export const withHow = (table: unknown, i: number, isAlone: boolean): unknown => replaced(table, i, ({ is }) => is === 'how', [isAlone ? IN_PERSON : ALSO_AI])
/** The line that leaves these out, and nobody else by their ids. */
export const withLeftOut = (table: unknown, i: number, some: readonly string[]): unknown => replaced(table, i, ({ node, is }) => is === 'but' && atomOf(node)?.name === 'id', some.length === 0 ? [] : [named('$actor.id', some, ['ne', 'not_in'])])

/**
 * The line that allows, or that refuses, whoever says yes. A refusal that is turned says nothing of how they come as often as not: they come then as the line said when it allowed
 * before, and else in person. `isOfPeople`: they are no flow, and the sign-in tells a person.
 */
export function withMay(table: unknown, i: number, effect: 'allow' | 'deny', earlier: readonly unknown[], isOfPeople = true): unknown {
  const next = withEffect(replaced(table, i, ({ is }) => is === 'yes', []), i, effect, earlier)
  if (effect === 'deny' || !isOfPeople || literalAt(table, `${rowAt(i)}/then/effect`) === 'allow') return next
  const line = (of: unknown, k: number) => literalAt(putAt(of, `${rowAt(k)}/title`, undefined), rowAt(k))
  const was = earlier.flatMap((of) => { const k = rowsIn(of).findIndex((row) => row['key'] === rowsIn(table)[i]?.['key']); return literalAt(of, `${rowAt(k)}/then/effect`) === 'allow' ? [{ of, k }] : [] })
  if (was.some(({ of, k }) => sameTable(line(of, k), line(next, i)))) return next
  const [how] = was.flatMap(({ of, k }) => piecesOf(of, k).filter(({ is }) => is === 'how'))
  const said = inPerson(next, i)
  return how === undefined || said === next ? said : replaced(said, i, ({ is }) => is === 'how', [how.node])
}
/** The line that refuses until others have said yes: `votes` is the count of those yeses, and `n` how many it takes. */
export function withYes(table: unknown, i: number, votes: (table: unknown) => readonly [table: unknown, name: string], n: number): unknown {
  const bare = withEffect(replaced(table, i, ({ is }) => is === 'yes', []), i, 'deny')
  const [next, name] = votes(bare)
  return addCondition(next, i, { any: [{ field: '$request.approval_request', eq: null }, { field: `$input.${name}`, lt: n }] })
}
/** The line of these actions; undefined is anything that can be done. */
export const withDoes = (table: unknown, i: number, names: readonly string[] | undefined): unknown => withActions(replaced(table, i, ({ is }) => is === 'except', []), i, names)
/** The line without these conditions, each by what it says. */
export const withoutThese = (table: unknown, i: number, nodes: readonly unknown[]): unknown => replaced(table, i, ({ node }) => nodes.some((one) => sameTable(one, node)), [])
/** What of a line is still to be said of the cell of who or of when. */
export const openPiece = (pieces: readonly Piece[], cell: 'who' | 'when'): Piece | undefined => pieces.find((one) => one.cell === cell && one.is === 'open')
