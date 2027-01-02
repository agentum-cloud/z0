// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is different between two versions of a rule, line by line: the exact list of what changes (exact.ts), each part of it under the line it is of, beside
// that line as it is drawn. A row is known by its key, so one that is moved is the same row, and a row changes when an input it reads is another one.
import { t } from '../i18n'
import { type Doc, canonicalJson } from '../sdk'
import type { Names } from './actors'
import { isTold, member, textOf } from './fields'
import { type Cells, CELLS, cellsOf, saidOf, spelled } from './cells'
import { type Leaf, exactly } from './exact'
import { type Pair, sideOf } from './shown'
import { type Drawn, type IdPart, type Note, type RowWords, type TableWords, type Terms, type Words, inputNamed, inputsIn, inputsOf, isObject, outputsOf, placeIn, raw, rowsIn, says, tableWords, wordsIn } from './words'

export interface Changed {
  readonly key: string
  /** The row as it is now, and as it would be; one of them is absent of a row that is new or gone. */
  readonly before?: RowWords | undefined
  readonly after?: RowWords | undefined
  /** Of a line of a permission, the same as the cells of the table. */
  readonly cells?: { readonly before?: Cells | undefined; readonly after?: Cells | undefined } | undefined
  /** Where a new row stands, in a table where that matters: "before Large". */
  readonly place?: string | undefined
  /** What changes in it, from the row on, and in the inputs it reads. */
  readonly leaves: readonly Leaf[]
}

/** What else is another: the order of the rows where it matters, how one is chosen, what a row can give, what there is when none fits, the inputs that no row reads, and what has no place of its own. */
interface Rest {
  readonly what: 'order' | 'hit' | 'outputs' | 'default' | 'unread' | 'other'
  readonly before: Drawn | undefined
  readonly after: Drawn | undefined
  readonly leaves: readonly Leaf[]
}

export interface TableChange {
  readonly rows: readonly Changed[]
  /** How many rows stay as they are. */
  readonly same: number
  readonly rest: readonly Rest[]
  /** What stands in another order where the order says nothing: the rows of a permission, the inputs. */
  readonly turned: readonly Leaf[]
}

const partOf = (table: unknown, name: string): unknown => (typeof table === 'object' && table !== null ? member(table, name) : undefined)
const asWritten = (value: unknown): Drawn | undefined => (value === undefined ? undefined : says(...raw(value)))
const isOther = (a: unknown, b: unknown): boolean => canonicalJson(a ?? null) !== canonicalJson(b ?? null)
const NONE_OF: readonly Leaf[] = []

/** What there is before the first version of a rule: a permission refuses everything, and a table of values has nothing. */
const BARE = { hit: 'PRIORITY', inputs: [], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [] }
const EMPTY = { inputs: [], rows: [] }

/** A table that leaves its inputs out has none, and says the same as one with an empty list of them. */
const withInputs = (table: unknown): unknown => (isObject(table) && !Object.hasOwn(table, 'inputs') ? { ...table, inputs: [] } : table)

/** The rows of a table by their keys, each with the names of the inputs it reads. */
function readsOf(table: unknown): ReadonlyMap<string, readonly string[]> {
  const inputs = inputsIn(table)
  return new Map(rowsIn(table).map((row) => [String(row['key']), inputsOf(inputs, row)]))
}

/** Where one that is new stands among the others, in a list whose order counts; undefined for one that was there before. */
export function placesIn(was: readonly string[], will: readonly string[], nameOf: (key: string) => string, of: 'rule' | 'flow' = 'rule'): (key: string) => string | undefined {
  const called = (key: string | undefined) => (key === undefined ? '' : nameOf(key))
  return (key) => {
    const at = will.indexOf(key)
    if (at < 0 || was.includes(key)) return undefined
    return at === 0 ? t(`${of}.place-first`) : at === will.length - 1 ? t(`${of}.place-last`) : t(`${of}.place-between`, { before: called(will[at - 1]), after: called(will[at + 1]) })
  }
}
/** Rows in their order, by their names. */
export const inOrder = (all: readonly RowWords[]): Drawn => says(...all.flatMap((one, i): Words => [`${i === 0 ? '' : ', '}${String(i + 1)}. `, { kind: 'value', text: one.name }]))

export function changeOf(now: unknown, then: unknown, resource: string | undefined, terms: Terms): TableChange {
  const [before, after] = [withInputs(now), withInputs(then)]
  const first = before ?? (resource === undefined ? EMPTY : BARE)
  const leaves = exactly(first, after)
  const told = new Set<Leaf>()
  /** The part of the list that is said in one place. What no place takes is said at the end, so nothing of it is left out. */
  const take = (is: (leaf: Leaf) => boolean): readonly Leaf[] => {
    const mine = leaves.filter(is)
    for (const leaf of mine) told.add(leaf)
    return mine
  }
  const [was, will] = [readsOf(first), readsOf(after)]
  const words = { before: tableWords(first, resource, terms), after: tableWords(after, resource, terms) }
  const row = (table: TableWords, key: string) => table.rows.find((one) => one.key === key)
  const keys = [...new Set([...was.keys(), ...will.keys()])]
  const cells = (table: unknown, key: string): Cells | undefined => { const i = rowsIn(table).findIndex((one) => one['key'] === key); return i < 0 ? undefined : cellsOf(table, i, placeIn(table, resource, terms)) }
  const changed = keys.flatMap((key) => {
    const reads: ReadonlySet<unknown> = new Set([...(was.get(key) ?? []), ...(will.get(key) ?? [])])
    const mine = [...take(({ at }) => at[0] === 'rows' && at[1] === key).map((leaf) => ({ ...leaf, at: leaf.at.slice(2) })), ...take(({ at }) => at[0] === 'inputs' && reads.has(at[1]))]
    return mine.length === 0 ? [] : [{ key, leaves: mine }]
  })

  // in a permission a refusal wins, wherever it stands; in a table of values the first of the rows that fit gives the answer, or the first of those that rank alike
  const matters = resource === undefined && before !== undefined
  const placeOf = placesIn([...was.keys()], [...will.keys()], (key) => row(words.after, key)?.name ?? key)
  const unread = (table: unknown): Drawn | undefined => {
    const [inputs, read] = [inputsIn(table), new Set([...readsOf(table).values()].flat())]
    const of = [...inputs.keys()].filter((name) => !read.has(name)).map((name) => inputNamed(inputs, name, resource, terms))
    return of.length === 0 ? undefined : { kind: 'list', of }
  }
  const isOrder = (of: string) => ({ at, order: is }: Leaf) => is === true && at.length === 1 && at[0] === of
  const differ = (what: Rest['what'], mine: readonly Leaf[], a: Drawn | undefined, b: Drawn | undefined): Rest[] => (mine.length === 0 ? [] : [{ what, before: a, after: b, leaves: mine }])
  const of = (name: 'hit' | 'outputs' | 'default', say: (table: unknown) => Drawn | undefined) => differ(name, take(({ at }) => at[0] === name), first === EMPTY ? undefined : say(first), say(after))
  const moved = matters ? take(isOrder('rows')) : NONE_OF
  const turned = take((leaf) => isOrder('inputs')(leaf) || (!matters && isOrder('rows')(leaf)))
  const rest = [
    ...differ('order', moved, inOrder(words.before.rows), inOrder(words.after.rows)),
    ...of('hit', (table) => tableWords(table, resource, terms).pick ?? asWritten(partOf(table, 'hit'))),
    ...of('outputs', outputsOf),
    ...of('default', (table) => tableWords(table, resource, terms).otherwise ?? asWritten(partOf(table, 'default'))),
    ...differ('unread', take((leaf) => leaf.at[0] === 'inputs' && typeof leaf.at[1] === 'string' && !told.has(leaf)), unread(first), unread(after)),
  ]
  const other = leaves.filter((leaf) => !told.has(leaf))
  return {
    rows: changed.map(({ key, leaves: mine }) => ({ key, before: row(words.before, key), after: row(words.after, key), ...(resource === undefined ? {} : { cells: { before: cells(first, key), after: cells(after, key) } }), place: matters ? placeOf(key) : undefined, leaves: mine })),
    // (rows that have no key each cannot be told apart, and what changes in them is among the rest)
    same: other.some(({ at }) => at[0] === 'rows') ? 0 : keys.length - changed.length,
    rest: [...rest, ...differ('other', other, undefined, undefined)],
    turned,
  }
}

/** Whether a line that was there before has another title, which is then said on each side. */
export const isRenamed = (before: RowWords | undefined, after: RowWords | undefined): boolean => before !== undefined && after !== undefined && before.title !== after.title

/** The cells of a line that do not say the same on both sides, as they are drawn. */
export const changedCells = ({ cells }: Changed, names: Names): ReadonlySet<string> => {
  const text = (of: Cells, cell: (typeof CELLS)[number]) => sideOf(saidOf(of[cell], names).map((tag) => wordsIn(spelled(tag))), names).text
  const { before, after } = cells ?? {}
  return new Set(before === undefined || after === undefined ? [] : CELLS.filter((cell) => text(before, cell) !== text(after, cell)))
}

/** What a line that changes says, side by side, for the one place that knows whether a person has been shown it (shown.ts): the row, and what each input in it is. */
export function pairOf({ before, after, cells, place, leaves }: Changed, names: Names): Pair {
  const titled = isRenamed(before, after)
  const said = (row: RowWords, of: Cells | undefined): readonly Words[] => (of === undefined ? [wordsIn(row.gives), wordsIn(row.when)] : CELLS.flatMap((cell) => saidOf(of[cell], names).map((tag) => wordsIn(spelled(tag)))))
  const side = (row: RowWords | undefined, of: Cells | undefined, more: readonly Words[] = []) => (row === undefined ? undefined : sideOf([[row.effect], ...(titled ? [[row.title ?? '']] : []), ...said(row, of), ...more, ...row.notes.map((note) => [note.said, ': ', ...wordsIn(note.drawn)])], names))
  return { now: side(before, cells?.before), after: side(after, cells?.after, place === undefined ? [] : [[place]]), leaves }
}
/** The same of one of the rest. */
export const pairOfRest = ({ before, after, leaves }: Rest, names: Names): Pair => ({ now: sideOf([wordsIn(before)], names), after: sideOf([wordsIn(after)], names), leaves })

/** The inputs that both sides call by their name and that are not the same in them. */
function differing(before: RowWords | undefined, after: RowWords | undefined): readonly (readonly [Note, Note])[] {
  return (before?.notes ?? []).flatMap((a) => {
    const b = after?.notes.find(({ name }) => name === a.name)
    return b === undefined || !isOther(a.is, b.is) ? [] : [[a, b] as const]
  })
}

/** The notes of a row that is not the same: those that differ, or that one side alone has a need of, under their side, and those of both once. */
export function notesOfChange({ before, after }: Changed): { readonly before: readonly Note[]; readonly after: readonly Note[]; readonly both: readonly Note[] } {
  const [was, will] = [before?.notes ?? [], after?.notes ?? []]
  const other = new Set(differing(before, after).map(([a]) => a.name))
  const isShared = ({ name }: Note) => !other.has(name) && was.some((one) => one.name === name) && will.some((one) => one.name === name)
  return { before: was.filter((note) => !isShared(note)), after: will.filter((note) => !isShared(note)), both: was.filter(isShared) }
}

/** The notes of each row that no row before it had: what an input is is said once on a page. */
export function once(rows: readonly (readonly Note[])[]): readonly (readonly Note[])[] {
  const told = new Set<string>()
  return rows.map((notes) =>
    notes.filter((note) => {
      const key = `${note.name} ${canonicalJson(note.is ?? null)}`
      if (told.has(key)) return false
      told.add(key)
      return true
    }),
  )
}

/** The ids in what is drawn. */
export const idsIn = (...drawn: readonly (Drawn | undefined)[]): readonly IdPart[] => drawn.flatMap(wordsIn).flatMap((part) => (typeof part !== 'string' && (part.kind === 'who' || part.kind === 'record') ? [part] : []))
const drawnIn = (row: RowWords | undefined): readonly (Drawn | undefined)[] => (row === undefined ? [] : [row.gives, row.when, ...row.notes.map((note) => note.drawn)])

export const idsOfNotes = (notes: readonly Note[]): readonly IdPart[] => idsIn(...notes.map(({ drawn }) => drawn))
export const idsOfTable = ({ rows, otherwise }: TableWords): readonly IdPart[] => idsIn(...rows.flatMap(drawnIn), otherwise)
export const idsOfChange = ({ rows, rest }: TableChange): readonly IdPart[] => idsIn(...rows.flatMap(({ before, after }) => [...drawnIn(before), ...drawnIn(after)]), ...rest.flatMap(({ before, after }) => [before, after]))

/** A version of a rule, and which one it is. */
export interface Version {
  readonly id: string
  readonly doc: Doc
  /** 1 for the first that was made; undefined when there are more than were read. */
  readonly number?: number
}

const madeAt = (doc: Doc): string => textOf(doc, 'created_at')

/**
 * The versions that wait to be put in force: those that are newer than the one that is, or all of them where none is. `docs` are the newest of the rule, the newest
 * first. One that was in force and was left does not wait, as far as the trail tells which those are (`left`). None where the rule does not tell which is in force.
 */
export function waitingOf(rule: Doc, docs: readonly Doc[], left: ReadonlySet<string>): readonly Doc[] {
  if (!isTold(rule, 'active_version_id')) return []
  const at = docs.findIndex((doc) => textOf(doc, 'id') === textOf(rule, 'active_version_id'))
  return (at < 0 ? docs : docs.slice(0, at)).filter((doc) => !left.has(textOf(doc, 'id')))
}

/** The versions of a rule, the newest first. `more`: there are older ones that were not read, so nobody can say which number each has. */
export function versionsOf(docs: readonly Doc[], more: boolean): readonly Version[] {
  const all = docs.toSorted((a, b) => (madeAt(a) < madeAt(b) ? 1 : madeAt(a) > madeAt(b) ? -1 : 0))
  return all.map((doc, i) => ({ id: textOf(doc, 'id'), doc, ...(more ? {} : { number: all.length - i }) }))
}

/** Something the save found in a table that it kept. */
export interface Warning {
  readonly detail: string
  /** The key of the row it is of, when it is of one. */
  readonly row?: string | undefined
  /** Of an allow row that opens nothing: the rows that refuse what it would allow, and those that allow it already. */
  readonly idle?: { readonly denied: readonly string[]; readonly allowed: readonly string[] }
}

export function warningsOf(version: object): readonly Warning[] {
  const all = member(version, 'warnings')
  const rows = rowsIn(member(version, 'table'))
  return (Array.isArray(all) ? (all as unknown[]) : []).flatMap((one) => {
    if (typeof one !== 'object' || one === null || !('detail' in one)) return []
    const at = /^\/rows\/(\d+)/.exec('field' in one ? String(one.field) : '')?.[1]
    const key = at === undefined ? undefined : rows[Number(at)]?.['key']
    const by = 'by' in one && Array.isArray(one.by) ? (one.by as unknown[]).map(String) : []
    const refuses = (name: string) => rows.some((row) => row['key'] === name && textOf(isObject(row['then']) ? row['then'] : {}, 'effect') === 'deny')
    const idle = 'code' in one && one.code === 'row_idle' ? { idle: { denied: by.filter(refuses), allowed: by.filter((name) => !refuses(name)) } } : {}
    return [{ detail: String(one.detail), ...(typeof key === 'string' ? { row: key } : {}), ...idle }]
  })
}
