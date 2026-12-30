// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who an id is, and which record. `created_by`, the authors of a request and the ids in a rule are ids of people, of flows, of keys: of the resources whose
// records act, which the catalogue names. A field that names a record has its list. The names are read from the lists this person may open, as those of any
// record that is named (refs.ts). An id that none of them gives is somebody, or a record, they may not see, and is said to be one; two of them on one screen
// never read the same, so nobody takes one for the other. An id that is no UUID has no list:
// it is said itself where it tells a person something (`outside`).
import { createContext, use, useMemo } from 'react'
import { t } from '../i18n'
import type { Doc } from '../sdk'
import { useCatalogue } from './catalogue'
import { UUID, SHORT, hasMember, member, textOf } from './fields'
import { look, quote } from './looks'
import { labelOf, pathOf, useLabels } from './refs'
import type { IdPart } from './words'

/** The person of this page: their id, and the paths of the lists they may open, which are those of the menu. */
export interface Me {
  readonly name?: string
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
  /** It is a flow, which acts for whoever began it. */
  readonly isFlow?: boolean
}
export type Names = (part: IdPart) => Called

export const who = (id: string): IdPart => ({ kind: 'who', text: id })

/** The ids of a chain that something was done through are kept in one text, with the record separator of ASCII between them. */
const SEPARATOR = '\u001e'
export const throughOf = (doc: Doc): readonly string[] => textOf(doc, 'created_via').split(SEPARATOR).filter((id) => id !== '')
/** A record that a flow made, or somebody with the key of a program: the kind says so to everybody, whoever may not see which. */
export const isOfAService = (doc: Doc): boolean => member(doc, 'created_kind') === 'service'
/** Whoever made these records, and what they acted through. In the order in which they are said, and the flows last, so that a person nobody may see is not "another" one behind a flow. */
export const makersOf = (docs: readonly Doc[]): readonly IdPart[] => {
  const by = (some: readonly Doc[]) => some.map((doc) => textOf(doc, 'created_by'))
  return [...docs.flatMap((doc) => [...(isOfAService(doc) ? [] : by([doc])), ...(isAgent(doc) ? throughOf(doc) : [...throughOf(doc)].reverse())]), ...by(docs.filter(isOfAService))].map(who)
}
/** Whether a document says that nobody made its record, and not that whoever did is hidden: then it has the kind of the maker, which no mask takes away. */
export const isOfTheApp = (doc: Doc): boolean => !hasMember(doc, 'created_by') && !hasMember(doc, 'created_kind')
/** Who made a record. `always`: one of this kind is always somebody's; of any other it is said that nobody made it, the app itself did, only when it has no kind of a maker either, which is hidden from no one. */
export const makerOf = (doc: Doc, always = false): IdPart => who(!hasMember(doc, 'created_by') && (always || !isOfTheApp(doc)) ? HIDDEN : textOf(doc, 'created_by'))
/** No id: whoever it is, the document does not tell. */
const HIDDEN = '?'
export const isAgent = (doc: Doc): boolean => member(doc, 'created_kind') === 'agent'

/** The longest id that a person may know somebody by; what is longer is made by a machine, or by whoever wants to say something with it. */
const MOST_OF_AN_ID = 24
const ADDRESS = /^[\w.+-]+@[a-z\d-]+(?:\.[a-z\d-]+)+$/i

/**
 * How an id that is no UUID is said: of another sign-in ("alice"), or of an agent, which may be the id of a program that somebody registered. A stranger may have
 * chosen it, so it stands between quotation marks that nothing in it can close. Of the address of a program it is the host, for the path may say anything.
 * Undefined for a long one that is neither, which tells nobody anything.
 */
function outside(id: string): string | undefined {
  const host = /^https?:\/\//i.test(id) && URL.canParse(id) ? new URL(id).host : undefined
  const said = host ?? (Array.from(id).length <= MOST_OF_AN_ID || ADDRESS.test(id) ? id : undefined)
  return said === undefined ? undefined : quote(said)
}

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
      const said = kind === 'who' && id !== HIDDEN && !UUID.test(id) ? outside(id) : undefined
      if (said !== undefined) return { state: 'known', isName: true, ...same(said) }
      const from = kind === 'who' ? (others.has(id) ? actors : []) : list !== undefined ? [list] : []
      const found = from.map((path) => ({ path, label: labelOf(labels, path, id) }))
      const known = found.find(({ label }) => label.state === 'known')
      if (known?.label.state === 'known') return { state: 'known', isName: true, ...(kind === 'who' && pathOf({ href: known.path, id }).startsWith('/flows/') ? { isFlow: true, ...both('actor.flow', { name: known.label.text }) } : same(known.label.text)) }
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
      // (two ids that are no UUID, as two addresses of one host, are numbered: the first characters of both are the same)
      const id = UUID.test(part.text) ? part.text.slice(0, SHORT) : String([...(named.get(look(one.text)) ?? [])].indexOf(part.text) + 1)
      return { ...one, isName: true, text: t('actor.twice', { name: one.text, id }), start: t('actor.twice', { name: one.start, id }) }
    }
  }, [me, others, actors, labels, catalogue, parts])
}
