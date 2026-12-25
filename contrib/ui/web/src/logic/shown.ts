// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Nobody approves what they were not shown. Whatever a request is for, the page draws it as pairs of texts, as it is now and as it would be, with the exact
// list of what is different under them (exact.ts), and every kind of request passes this one place before there is an Approve. The sentences may read alike or
// have no words for a part: then the list stands open. What takes the Approve away is what no list can show this person.
import { t } from '../i18n'
import type { Names } from './actors'
import { look } from './looks'
import { type Phrase, plain } from './words'

/** One side of what is different, as it is drawn. */
export interface Side {
  readonly text: string
  /** Each id in it, by the name it is drawn with. */
  readonly named: ReadonlyMap<string, string>
  /** The ids in it that this person may not see. */
  readonly unseen: readonly string[]
  /** A part of it has no words. */
  readonly raw: boolean
  /** A name in it is on its way. */
  readonly pending: boolean
}
/** Something that is not the same; one side is absent of what is new or gone. */
export interface Pair {
  readonly now: Side | undefined
  readonly after: Side | undefined
}

/** Whether the sentences of a pair do not say what changes: they look the same, a part has no words, or two ids in them are drawn alike. */
export function isVague({ now, after }: Pair): boolean {
  const named = new Map([...(now?.named ?? []), ...(after?.named ?? [])])
  return look(now?.text ?? '') === look(after?.text ?? '') || now?.raw === true || after?.raw === true || new Set([...named.values()].map(look)).size < named.size
}

/** `shown`: all of it is before the person. `blind`: something is not, and `why` says what. */
export type Shown = { readonly state: 'pending' } | { readonly state: 'shown' } | { readonly state: 'blind'; readonly why: string }

export const PENDING: Shown = { state: 'pending' }
export const blind = (what: string, places?: Readonly<Record<string, string>>): Shown => ({ state: 'blind', why: t(`approval.blind-${what}`, places) })

/** Sentences as one side, each id by the name it is drawn with. */
export function sideOf(phrases: readonly Phrase[], names: Names): Side {
  const parts = phrases.flat().filter((part) => typeof part !== 'string')
  const ids = parts.flatMap((part) => (part.kind === 'who' || part.kind === 'record' ? [{ id: part.text, ...names(part) }] : []))
  return {
    text: phrases.map((phrase) => plain(phrase, (part) => names(part).text)).join('\n'),
    named: new Map(ids.map(({ id, text }) => [id, text])),
    unseen: ids.filter(({ state }) => state === 'unseen').map(({ id }) => id),
    raw: parts.some(({ kind }) => kind === 'raw'),
    pending: ids.some(({ state }) => state === 'pending'),
  }
}

const others = (a: readonly string[] = [], b: readonly string[] = []): boolean => [...new Set(a)].sort().join('\n') !== [...new Set(b)].sort().join('\n')

/** Whether a person who has these pairs before them has been shown what is different. */
export function shownOf(pairs: readonly Pair[]): Shown {
  if (pairs.some(({ now, after }) => now?.pending === true || after?.pending === true)) return PENDING
  if (pairs.some(({ now, after }) => others(now?.unseen, after?.unseen))) return blind('unseen')
  return { state: 'shown' }
}
