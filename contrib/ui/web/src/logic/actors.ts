// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who an id is, and which record. `created_by`, the authors of a request and the ids in a rule are ids of people, of flows, of keys: of the resources whose
// records act, which the catalogue names. A field that names a record has its list. The names are read from the lists this person may open, as those of any
// record that is named (refs.ts). An id that none of them gives is somebody, or a record, they may not see, and is said to be one; two of them on one screen
// never read the same, so nobody takes one for the other. An id that is none of z0's comes from a sign-in outside the app, or names an agent by its word: no list
// has it, and it is said as it is written, between quotation marks, as a rule says it.
import { createContext, use, useMemo } from 'react'
import { t } from '../i18n'
import type { Doc } from '../sdk'
import { useCatalogue } from './catalogue'
import { UUID, SHORT, hasMember, member, textOf } from './fields'
import { look, reveal } from './looks'
import { labelOf, pathOf, useLabels } from './refs'
import type { IdPart } from './words'

/** The person of this page: their id, and the paths of the lists they may open, which are those of the menu. */
export interface Me {
  readonly id: string
  readonly lists: ReadonlySet<string>
}
export const MeContext = createContext<Me>({ id: '', lists: new Set() })

/** What an id is called on this screen. */
export interface Called {
  /** `unseen`: this person may not know who or what it is. */
  readonly state: 'known' | 'pending' | 'unseen'
  readonly text: string
  /** The same at the beginning of a sentence. */
  readonly start: string
  /** It is the name of somebody or something, and not a word such as "you". */
  readonly isName?: boolean
}
export type Names = (part: IdPart) => Called

export const who = (id: string): IdPart => ({ kind: 'who', text: id })

/** The ids of a chain that something was done through are kept in one text, with the record separator of ASCII between them. */
const SEPARATOR = '\u001e'
export const throughOf = (doc: Doc): readonly string[] => textOf(doc, 'created_via').split(SEPARATOR).filter((id) => id !== '')
/** Whoever made these records, and what they acted through. */
export const makersOf = (docs: readonly Doc[]): readonly IdPart[] => docs.flatMap((doc) => [textOf(doc, 'created_by'), ...throughOf(doc)]).map(who)
/** Who made a record. `always`: one of this kind is always somebody's; of any other it is said that nobody made it, the app itself did, only when it has no kind of a maker either, which is hidden from no one. */
export const makerOf = (doc: Doc, always = false): IdPart => who(!hasMember(doc, 'created_by') && (always || hasMember(doc, 'created_kind')) ? HIDDEN : textOf(doc, 'created_by'))
/** No id: whoever it is, the document does not tell. */
const HIDDEN = '?'
export const isAgent = (doc: Doc): boolean => member(doc, 'created_kind') === 'agent'

const same = (text: string): Pick<Called, 'text' | 'start'> => ({ text, start: text })
const both = (key: string, places?: Readonly<Record<string, string | number>>): Pick<Called, 'text' | 'start'> => ({ text: t(key, places), start: t(`${key}-start`, places) })

/** The list that the name of a record is read from, when this person may open it: by its place in the app, whatever root the service puts in front of it. */
const listFor = ({ kind, list }: IdPart, { lists }: Me): string | undefined => {
  const path = kind === 'record' && list !== undefined ? list.slice(list.lastIndexOf('/')) : ''
  return lists.has(path) ? path : undefined
}

/** The names of these ids, all asked for together. */
export function useNames(parts: readonly IdPart[]): Names {
  const me = use(MeContext)
  const others = useMemo(() => new Set(parts.filter(({ kind, text }) => kind === 'who' && text !== me.id && UUID.test(text)).map(({ text }) => text)), [parts, me.id])
  const catalogue = useCatalogue(others.size > 0)
  const actors = useMemo(() => (catalogue === undefined || catalogue === 'failed' ? [] : [...catalogue.resources.values()].filter(({ actor, path }) => actor && me.lists.has(path)).map(({ path }) => path)), [catalogue, me.lists])
  const wanted = useMemo(() => {
    const ids = new Map<string, Set<string>>(others.size === 0 ? [] : actors.map((path) => [path, new Set(others)]))
    for (const part of parts) {
      const list = listFor(part, me)
      if (list !== undefined && part.text !== me.id) ids.set(list, (ids.get(list) ?? new Set()).add(part.text))
    }
    return ids
  }, [parts, others, actors, me])
  const labels = useLabels(wanted)
  return useMemo(() => {
    const waits = catalogue === undefined
    const seen = (part: IdPart): Called => {
      const { kind, text: id } = part
      const list = listFor(part, me)
      if (kind === 'who' && id === '') return { state: 'known', ...both('actor.app') }
      if (id === me.id) return { state: 'known', ...both('actor.me') }
      if (kind === 'who' && id !== HIDDEN && !UUID.test(id)) return { state: 'known', isName: true, ...same(`“${reveal(id)}”`) }
      const from = kind === 'who' ? (others.has(id) ? actors : []) : list !== undefined ? [list] : []
      const found = from.map((path) => ({ path, label: labelOf(labels, path, id) }))
      const known = found.find(({ label }) => label.state === 'known')
      if (known?.label.state === 'known') return { state: 'known', isName: true, ...(kind === 'who' && pathOf({ href: known.path, id }).startsWith('/flows/') ? both('actor.flow', { name: known.label.text }) : same(known.label.text)) }
      if ((kind === 'who' && others.has(id) && waits) || found.some(({ label }) => label.state === 'pending')) return { state: 'pending', ...same(t('actor.pending')) }
      return { state: 'unseen', ...(kind === 'who' ? both('actor.unseen') : same(t('actor.record', { id: id.slice(0, SHORT) }))) }
    }
    const strangers = [...new Set(parts.filter((part) => part.kind === 'who' && seen(part).state === 'unseen').map(({ text }) => text))]
    /** The ids that have each name. */
    const named = new Map<string, Set<string>>()
    for (const part of parts) {
      const text = look(seen(part).text) // (what looks the same is one name to a person)
      named.set(text, (named.get(text) ?? new Set()).add(part.text))
    }
    return (part) => {
      const one = seen(part)
      const nth = part.kind === 'who' ? strangers.indexOf(part.text) : 0
      if (nth > 0) return { state: 'unseen', ...(nth === 1 ? both('actor.unseen-other') : both('actor.unseen-more', { n: nth + 1 })) }
      if (one.state !== 'known' || (named.get(look(one.text))?.size ?? 0) < 2) return one
      const id = part.text.slice(0, SHORT)
      return { state: 'known', isName: true, text: t('actor.twice', { name: one.text, id }), start: t('actor.twice', { name: one.start, id }) }
    }
  }, [me, others, actors, labels, catalogue, parts])
}
