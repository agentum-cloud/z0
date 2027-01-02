// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Nobody approves what they were not shown. Whatever a request is for, the page draws it as pairs of texts, as it is now and as it would be, with the exact
// list of what is different under them (exact.ts), and every kind of request passes this one place before there is an Approve. What is drawn may look alike or
// have a part as it is written, or a name that is not found, as of an account that was deleted: then the list stands open, which has each id whole. What takes the Approve away is a
// value that their documents do not tell (`isTold`, fields.ts), which is never taken for nothing.
import { t } from '../i18n'
import { canonicalJson } from '../sdk'
import type { Names } from './actors'
import type { Leaf } from './exact'
import { look } from './looks'
import { type Words, plain } from './words'

/** One side of what is different, as it is drawn. */
export interface Side {
  readonly text: string
  /** Each id in it, by the name it is drawn with. */
  readonly named: ReadonlyMap<string, string>
  /** The ids in it whose name is not found. */
  readonly unseen: readonly string[]
  /** A part of it is given as it is written. */
  readonly raw: boolean
  /** A name in it is on its way. */
  readonly pending: boolean
}
/** Something that is not the same; one side is absent of what is new or gone. */
export interface Pair {
  readonly now: Side | undefined
  readonly after: Side | undefined
  /** The exact list of what is not the same in it. */
  readonly leaves: readonly Leaf[]
}

/**
 * Whether the two sides of a pair do not tell what changes: they look the same, a part is given as it is written, a name in what changes is not found, two ids in them are drawn alike, or more than one value changes,
 * of which a person sees one and takes it for all.
 */
export function isVague(pair: Pair): boolean {
  const { now, after, leaves } = pair
  const named = new Map([...(now?.named ?? []), ...(after?.named ?? [])])
  return leaves.length > 1 || isUnfound(pair) || look(now?.text ?? '') === look(after?.text ?? '') || now?.raw === true || after?.raw === true || new Set([...named.values()].map(look)).size < named.size
}

/** `shown`: all of it is before the person. `blind`: something is not, and `why` says what. */
export type Shown = { readonly state: 'pending' } | { readonly state: 'shown' } | { readonly state: 'blind'; readonly why: string }

export const PENDING: Shown = { state: 'pending' }
export const blind = (what: string, places?: Readonly<Record<string, string>>): Shown => ({ state: 'blind', why: t(`approval.blind-${what}`, places) })

/** What is drawn of one side, each id by the name it is drawn with. */
export function sideOf(all: readonly Words[], names: Names): Side {
  const parts = all.flat().filter((part) => typeof part !== 'string')
  const ids = parts.flatMap((part) => (part.kind === 'who' || part.kind === 'record' ? [{ id: part.text, ...names(part) }] : []))
  return {
    text: all.map((one) => plain(one, (part) => names(part).text)).join('\n'),
    named: new Map(ids.map(({ id, text }) => [id, text])),
    unseen: ids.filter(({ state }) => state === 'unseen').map(({ id }) => id),
    raw: parts.some(({ kind }) => kind === 'raw'),
    pending: ids.some(({ state }) => state === 'pending'),
  }
}

const others = (a: readonly string[] = [], b: readonly string[] = []): boolean => [...new Set(a)].sort().join('\n') !== [...new Set(b)].sort().join('\n')

/** Whether what changes is, or has in it, somebody or something whose name is not found. */
export function isUnfound({ now, after, leaves }: Pair): boolean {
  const written = leaves.flatMap((leaf) => [leaf.before, leaf.after]).map((value) => (value === undefined ? '' : canonicalJson(value)))
  return others(now?.unseen, after?.unseen) || [...(now?.unseen ?? []), ...(after?.unseen ?? [])].some((id) => written.some((value) => value.includes(id)))
}

/** Whether a person who has these pairs before them has been shown what is different: each name has come, or is known to be found nowhere. */
export function shownOf(pairs: readonly Pair[]): Shown {
  return pairs.some(({ now, after }) => now?.pending === true || after?.pending === true) ? PENDING : { state: 'shown' }
}
