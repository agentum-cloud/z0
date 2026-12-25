// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Nobody approves what they were not shown. Whatever a request is for, the page draws it as pairs of texts, as it is now and as it would be, and every kind of
// request passes this one place before there is an Approve: a pair that a person cannot tell apart, or that says something in no words of theirs, takes it away and
// says why. It is asked of the texts that are drawn, not of the documents behind them.
import { t } from '../i18n'
import type { Names } from './actors'
import { look } from './looks'
import { type Phrase, plain } from './words'

/** One side of what is different, as it is drawn. */
export interface Side {
  readonly text: string
  /** What it names that this person may not see, and what it has no words for. */
  readonly unseen: readonly string[]
  readonly raw: readonly string[]
  /** A name in it is on its way. */
  readonly pending: boolean
}
/** Something that is not the same; one side is absent of what is new or gone. */
export interface Pair {
  readonly now: Side | undefined
  readonly after: Side | undefined
  /** A part of it is not the same and reads as if it were, whatever else in it a person sees change. */
  readonly hidden?: boolean
}

/** Whether something in a pair is not the same and looks the same to a person. */
export const isAlike = ({ now, after, hidden }: Pair): boolean => hidden === true || look(now?.text ?? '') === look(after?.text ?? '')

/** `shown`: all of it is before the person. `blind`: something is not, and `why` says what. */
export type Shown = { readonly state: 'pending' } | { readonly state: 'shown' } | { readonly state: 'blind'; readonly why: string }

export const PENDING: Shown = { state: 'pending' }
export const blind = (what: string, places?: Readonly<Record<string, string>>): Shown => ({ state: 'blind', why: t(`approval.blind-${what}`, places) })

/** Sentences as one side, each id by the name it is drawn with. */
export function sideOf(phrases: readonly Phrase[], names: Names): Side {
  const parts = phrases.flat().filter((part) => typeof part !== 'string')
  const ids = parts.flatMap((part) => (part.kind === 'who' || part.kind === 'record' ? [{ id: part.text, state: names(part).state }] : []))
  return {
    text: phrases.map((phrase) => plain(phrase, (part) => names(part).text)).join('\n'),
    unseen: ids.filter(({ state }) => state === 'unseen').map(({ id }) => id),
    raw: parts.flatMap((part) => (part.kind === 'raw' ? [part.text] : [])),
    pending: ids.some(({ state }) => state === 'pending'),
  }
}

const others = (a: readonly string[] = [], b: readonly string[] = []): boolean => [...new Set(a)].sort().join('\n') !== [...new Set(b)].sort().join('\n')

/** Whether a person who has these pairs before them has been shown what is different. */
export function shownOf(pairs: readonly Pair[]): Shown {
  if (pairs.some(({ now, after }) => now?.pending === true || after?.pending === true)) return PENDING
  if (pairs.some(({ now, after }) => others(now?.raw, after?.raw))) return blind('raw')
  if (pairs.some(({ now, after }) => others(now?.unseen, after?.unseen))) return blind('unseen')
  if (pairs.some(isAlike)) return blind('alike')
  return { state: 'shown' }
}
