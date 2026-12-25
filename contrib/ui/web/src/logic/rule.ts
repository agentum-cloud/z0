// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is different between two versions of a rule, row by row. A row is known by its key, so one that is moved is the same row, and a row reads otherwise when
// an input it reads is another one.
import { type Doc, canonicalJson } from '../sdk'
import { member, textOf } from './fields'
import { type RowWords, type TableWords, type Terms, inputsIn, inputsOf, rowsIn, tableWords } from './words'

interface Changed {
  readonly key: string
  /** The row as it is now, and as it would be; one of them is absent of a row that is new or gone. */
  readonly before?: RowWords | undefined
  readonly after?: RowWords | undefined
}

export interface TableChange {
  readonly rows: readonly Changed[]
  /** How many rows stay as they are. */
  readonly same: number
  /** What else is another: the order of the lines of a table of values that takes the first, what it gives when none fits, its outputs. */
  readonly rest: readonly { readonly what: 'order' | 'hit' | 'outputs' | 'default'; readonly before: unknown; readonly after: unknown }[]
  /** Both of them in words. */
  readonly words: { readonly before: TableWords; readonly after: TableWords }
}

/** A row and every input it reads, as one text that is the same for two that say the same. */
function signs(table: unknown): ReadonlyMap<string, string> {
  const inputs = inputsIn(table)
  return new Map(rowsIn(table).map((row) => [String(row['key']), canonicalJson({ row, inputs: Object.fromEntries(inputsOf(inputs, row).map((name) => [name, inputs.get(name)])) })]))
}

const partOf = (table: unknown, name: string): unknown => (typeof table === 'object' && table !== null ? member(table, name) : undefined)

export function changeOf(before: unknown, after: unknown, resource: string | undefined, terms: Terms): TableChange {
  const [was, will] = [signs(before), signs(after)]
  const words = { before: tableWords(before, resource, terms), after: tableWords(after, resource, terms) }
  const row = (table: TableWords, key: string) => table.rows.find((one) => one.key === key)
  const keys = [...new Set([...was.keys(), ...will.keys()])]
  const changed = keys.filter((key) => was.get(key) !== will.get(key))
  const first = resource === undefined && partOf(after, 'hit') === 'FIRST' // (in a permission a refusal wins, wherever it stands)
  const kept = (all: ReadonlyMap<string, string>) => [...all.keys()].filter((key) => was.has(key) && will.has(key))
  const rest = (['hit', 'outputs', 'default'] as const).map((what) => ({ what, before: partOf(before, what), after: partOf(after, what) })).filter((one) => canonicalJson(one.before ?? null) !== canonicalJson(one.after ?? null))
  return {
    rows: changed.map((key) => ({ key, before: row(words.before, key), after: row(words.after, key) })),
    same: keys.length - changed.length,
    rest: [...(first && kept(was).join(' ') !== kept(will).join(' ') ? [{ what: 'order' as const, before: kept(was), after: kept(will) }] : []), ...rest],
    words,
  }
}

/** The ids of whoever these rows name. */
export function idsIn(rows: readonly (RowWords | undefined)[]): ReadonlySet<string> {
  return new Set(rows.flatMap((row) => (row === undefined ? [] : [...row.words, ...row.notes.flatMap((note) => note.words)].flatMap((part) => (typeof part !== 'string' && part.kind === 'id' ? [part.text] : [])))))
}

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
