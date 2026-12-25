// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is different between two versions of a rule, row by row. A row is known by its key, so one that is moved is the same row, and a row reads otherwise when
// an input it reads is another one.
import { t } from '../i18n'
import { type Doc, canonicalJson } from '../sdk'
import type { Names } from './actors'
import { member, textOf } from './fields'
import { hides } from './hides'
import { look, reveal } from './looks'
import { type Pair, sideOf } from './shown'
import { type IdPart, type Note, type Phrase, type RowWords, type TableWords, type Terms, inputNamed, inputsIn, inputsOf, outputsOf, plain, rowWords, rowsIn, tableWords } from './words'

interface Changed {
  readonly key: string
  /** The row as it is now, and as it would be; one of them is absent of a row that is new or gone. */
  readonly before?: RowWords | undefined
  readonly after?: RowWords | undefined
  /** Where a new row stands, in a table where that matters: "before Large". */
  readonly place?: string | undefined
  /** Something in it is not the same, and reads as if it were. */
  readonly hidden: boolean
}

/** What else is another: the order of the rows where it matters, how one is chosen, what a row can give, what there is when none fits, the inputs that no row reads, and what no words were found for. */
interface Rest {
  readonly what: 'order' | 'hit' | 'outputs' | 'default' | 'unread' | 'other'
  readonly before: Phrase
  readonly after: Phrase
  /** As of a row. */
  readonly hidden: boolean
}

export interface TableChange {
  readonly rows: readonly Changed[]
  /** How many rows stay as they are. */
  readonly same: number
  readonly rest: readonly Rest[]
}

/** A row and every input it reads, as one text that is the same for two that say the same. */
function signs(table: unknown): ReadonlyMap<string, string> {
  const inputs = inputsIn(table)
  return new Map(rowsIn(table).map((row) => [String(row['key']), canonicalJson({ row, inputs: Object.fromEntries(inputsOf(inputs, row).map((name) => [name, inputs.get(name)])) })]))
}

const partOf = (table: unknown, name: string): unknown => (typeof table === 'object' && table !== null ? member(table, name) : undefined)
const isOther = (a: unknown, b: unknown): boolean => canonicalJson(a ?? null) !== canonicalJson(b ?? null)
const NONE: Phrase = []
const raw = (value: unknown): Phrase => (value === undefined ? NONE : [{ kind: 'raw', text: reveal(JSON.stringify(value)) }])

/** What of a table no comparison below looks at: what has another member than a table has, and rows that are none or have a key twice. */
function odd(table: unknown): unknown {
  const [rows, all] = [partOf(table, 'rows'), rowsIn(table)]
  const more = typeof table === 'object' && table !== null ? Object.entries(table).filter(([name]) => !['hit', 'inputs', 'outputs', 'default', 'rows'].includes(name)) : [['', table ?? null] as const]
  const strange = (Array.isArray(rows) ? rows.length : 0) !== all.length || new Set(all.map((row) => row['key'])).size !== all.length
  return more.length === 0 && !strange ? undefined : [Object.fromEntries(more), strange ? rows : null]
}

/** The inputs of a table that no row reads. */
function unread(table: unknown): ReadonlyMap<string, unknown> {
  const inputs = inputsIn(table)
  const read = new Set(rowsIn(table).flatMap((row) => inputsOf(inputs, row)))
  return new Map([...inputs].filter(([name]) => !read.has(name)))
}

/** Whether two of anything hide something from each other, asked from both sides. */
const hide = (a: unknown, b: unknown, read: (value: unknown) => string, key?: string): boolean => a !== undefined && b !== undefined && (hides(a, b, read, key) || hides(b, a, read, key))

type Row = ReturnType<typeof rowsIn>[number]
/** A row with the inputs of its table. */
interface Held {
  readonly row: Row
  readonly inputs: ReadonlyMap<string, unknown>
}

/** How a row reads, with the inputs it calls by their names. */
const reads = (row: unknown, inputs: ReadonlyMap<string, unknown>, resource: string | undefined, terms: Terms): string => {
  const said = rowWords(row as Row, inputs, resource, terms)
  return look([said.effect, plain(said.words), ...said.notes.map((note) => `${note.said} ${plain(note.words)}`)].join('\n'))
}

/** Whether a row that is another one has a part, in itself or in an input it reads, that is not the same and reads as if it were: a person who sees another part change would not learn of it. */
function rowHides(a: Held, b: Held, resource: string | undefined, terms: Terms): boolean {
  const [mine, theirs] = [inputsOf(a.inputs, a.row), inputsOf(b.inputs, b.row)]
  const inputs = new Map([...b.inputs, ...mine.map((name) => [name, a.inputs.get(name)] as const)])
  if (hides(a.row, b.row, (row) => reads(row, inputs, resource, terms))) return true
  return mine.some((name) => theirs.includes(name) && hides(a.inputs.get(name), b.inputs.get(name), (value) => reads(a.row, new Map(inputs).set(name, value), resource, terms)))
}

export function changeOf(before: unknown, after: unknown, resource: string | undefined, terms: Terms): TableChange {
  const [was, will] = [signs(before), signs(after)]
  const words = { before: tableWords(before, resource, terms), after: tableWords(after, resource, terms) }
  const row = (table: TableWords, key: string) => table.rows.find((one) => one.key === key)
  const keys = [...new Set([...was.keys(), ...will.keys()])]
  const changed = keys.filter((key) => was.get(key) !== will.get(key))

  // in a permission a refusal wins, wherever it stands; in a table of values the first of the rows that fit gives the answer, or the first of those that rank alike
  const matters = resource === undefined && before !== undefined
  const kept = (all: ReadonlyMap<string, string>) => [...all.keys()].filter((key) => was.has(key) && will.has(key))
  const order = [...will.keys()]
  const nameOf = (key: string | undefined) => (key === undefined ? '' : (row(words.after, key)?.name ?? key))
  const placeOf = (key: string): string | undefined => {
    if (!matters || was.has(key)) return undefined
    const at = order.indexOf(key)
    return at === 0 ? t('rule.place-first') : at === order.length - 1 ? t('rule.place-last') : t('rule.place-between', { before: nameOf(order[at - 1]), after: nameOf(order[at + 1]) })
  }
  const last = order.findLastIndex((key) => was.has(key))
  const moved = matters && (kept(was).join(' ') !== kept(will).join(' ') || order.slice(0, last + 1).some((key) => !was.has(key)))
  const listed = (all: readonly RowWords[]): Phrase => all.flatMap((one, i): Phrase => [`${i === 0 ? '' : ', '}${String(i + 1)}. `, { kind: 'value', text: one.name }])

  const spare = [unread(before), unread(after)] as const
  const others = (inputs: ReadonlyMap<string, unknown>, table: unknown): Phrase => [...inputs.keys()].flatMap((name, i): Phrase => [...(i === 0 ? [] : ['; ']), ...inputNamed(inputsIn(table), name, resource, terms)])
  const spareHides = [...spare[0]].some(([name, value]) => hide(value, spare[1].get(name), (one) => look(plain(inputNamed(new Map([...inputsIn(before), [name, one]]), name, resource, terms)))))
  const differ = (what: Rest['what'], is: boolean, a: Phrase, b: Phrase, hidden = false): Rest[] => (is ? [{ what, before: a, after: b, hidden }] : [])
  const of = (name: 'hit' | 'outputs' | 'default', say: (table: unknown) => Phrase) => {
    const [a, b] = [partOf(before, name), partOf(after, name)]
    return differ(name, isOther(a, b), before === undefined ? NONE : say(before), say(after), hide(a, b, (value) => look(plain(say({ ...(before as object), [name]: value }))), name))
  }
  const held = (table: unknown, key: string): Held | undefined => {
    const found = rowsIn(table).find((one) => String(one['key']) === key)
    return found === undefined ? undefined : { row: found, inputs: inputsIn(table) }
  }
  const isHidden = (key: string): boolean => {
    const [a, b] = [held(before, key), held(after, key)]
    return a !== undefined && b !== undefined && (rowHides(a, b, resource, terms) || rowHides(b, a, resource, terms))
  }
  return {
    rows: changed.map((key) => ({ key, before: row(words.before, key), after: row(words.after, key), place: placeOf(key), hidden: isHidden(key) })),
    same: keys.length - changed.length,
    rest: [
      ...differ('order', moved, listed(words.before.rows), listed(words.after.rows)),
      // (nothing is in force: every row is new, and what else a permission has is the same in all of them)
      ...(before === undefined && resource !== undefined ? [] : [...of('hit', (table) => tableWords(table, resource, terms).pick ?? raw(partOf(table, 'hit'))), ...of('outputs', outputsOf), ...of('default', (table) => tableWords(table, resource, terms).otherwise ?? raw(partOf(table, 'default')))]),
      ...differ('unread', isOther(Object.fromEntries(spare[0]), Object.fromEntries(spare[1])), others(spare[0], before), others(spare[1], after), spareHides),
      ...differ('other', isOther(before === undefined ? undefined : odd(before), odd(after)), before === undefined ? NONE : raw(odd(before)), raw(odd(after))),
    ],
  }
}

/** What a change shows, side by side, for the one place that says whether a person has been shown it (shown.ts): each row, what each input in it is, and the rest. */
export function pairsOf(change: TableChange, names: Names): readonly Pair[] {
  const side = (row: RowWords | undefined, place?: string) => (row === undefined ? undefined : sideOf([[row.effect], row.words, ...(place === undefined ? [] : [[place]]), ...row.notes.flatMap((note) => [[note.said], note.words])], names))
  return [
    ...change.rows.map(({ before, after, place, hidden }) => ({ now: side(before), after: side(after, place), hidden })),
    ...change.rest.map(({ before, after, hidden }) => ({ now: sideOf([before], names), after: sideOf([after], names), hidden })),
  ]
}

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

/** The ids that these sentences name. */
const idsIn = (phrases: readonly Phrase[]): readonly IdPart[] => phrases.flat().flatMap((part) => (typeof part !== 'string' && (part.kind === 'who' || part.kind === 'record') ? [part] : []))
const phrasesOf = (row: RowWords | undefined): readonly Phrase[] => (row === undefined ? [] : [row.words, ...row.notes.map((note) => note.words)])

export const idsOfTable = ({ rows }: TableWords): readonly IdPart[] => idsIn(rows.flatMap(phrasesOf))
export const idsOfChange = ({ rows, rest }: TableChange): readonly IdPart[] => idsIn([...rows.flatMap(({ before, after }) => [...phrasesOf(before), ...phrasesOf(after)]), ...rest.flatMap(({ before, after }) => [before, after])])

/** A version of a rule, and which one it is. */
export interface Version {
  readonly id: string
  readonly doc: Doc
  /** 1 for the first that was made; undefined when there are more than were read. */
  readonly number?: number
}

const madeAt = (doc: Doc): string => textOf(doc, 'created_at')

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
}

export function warningsOf(version: Doc): readonly Warning[] {
  const all = member(version, 'warnings')
  const rows = rowsIn(member(version, 'table'))
  return (Array.isArray(all) ? (all as unknown[]) : []).flatMap((one) => {
    if (typeof one !== 'object' || one === null || !('detail' in one)) return []
    const at = /^\/rows\/(\d+)/.exec('field' in one ? String(one.field) : '')?.[1]
    const key = at === undefined ? undefined : rows[Number(at)]?.['key']
    return [{ detail: String(one.detail), ...(typeof key === 'string' ? { row: key } : {}) }]
  })
}
