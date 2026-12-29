// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The names of records other records point at, as far as they were read: one memory for every part of the screen that says one.
import type { ResourceConfig } from '../config'
import { t } from '../i18n'
import { type Doc, type FieldDoc, type Hypermedia, link } from '../sdk'
import { EMPTY_FACTS, titleOfRule } from './facts'
import { type Name, hasMember, member, recordName, textOf } from './fields'
import { createStore, perClient } from './store'

/** What was read: target, id, name. A name is undefined when the target did not give that id (or no name of it). */
export type Labels = ReadonlyMap<string, ReadonlyMap<string, string | undefined>>

export const namesOf = perClient(() => {
  const { get, set, subscribe } = createStore<Labels>(new Map())
  return {
    get,
    subscribe,
    facts: EMPTY_FACTS,
    add(fresh: Labels) {
      const next = new Map(get())
      for (const [href, found] of fresh) next.set(href, new Map([...(next.get(href) ?? []), ...found]))
      set(next)
    },
  }
})

/** What one record of each list is called in a sentence, "purchase order", by the path of the list, as the menu of this person has it: `<App>` puts it there once. */
export const onesOf = perClient(() => new Map<string, string>())
/** What the menu calls each list, by its path. */
export const titlesOf = perClient(() => new Map<string, string>())
/** What the application says of each list and of its records (the columns, the groups), by the path of the list, on whatever page they stand. */
export const saidOf = perClient(() => new Map<string, ResourceConfig>())

/** The path of the list that a link to it, or to one of its records, is of, whatever root the service put in front: `/quotes`. */
export const listIn = (href: string): string => `/${href.split('/').findLast((part) => part !== '' && !/^[0-9a-f-]{36}$/.test(part)) ?? ''}`

/** The identity module's list, including when it stands among the app's own lists. */
export function isKeyList(hm: Hypermedia, path: string): boolean {
  if (path !== '/api_keys') return false
  const said = saidOf(hm).get(path)
  return said === undefined || said.system || said.link.signIn === true
}

/** Deletion ends a key. Only a visible activation status says whether it was ever usable. */
export function deletedKey(hm: Hypermedia, doc: Doc, href = link(doc, 'collection') ?? link(doc, 'self') ?? ''): 'revoked' | 'unused' | undefined {
  if (!hasMember(doc, 'deleted_at') || !isKeyList(hm, listIn(href))) return undefined
  const status = textOf(doc, 'status')
  return status === 'active' ? 'revoked' : status === 'pending' ? 'unused' : undefined
}

/** What the field says now. The record and its history keep the original value. */
export function displayValue(hm: Hypermedia, doc: Doc, field: FieldDoc): unknown {
  const state = field.name === 'status' ? deletedKey(hm, doc) : undefined
  return state === undefined ? member(doc, field.name) : t(`key.${state}`)
}

/** The tone the application gives the value of a field of this record; undefined where it gives none. */
export function toneOf(hm: Hypermedia, doc: Doc, { name }: FieldDoc): string | undefined {
  if (name === 'status' && deletedKey(hm, doc) !== undefined) return undefined
  const tones = saidOf(hm).get(listIn(link(doc, 'self') ?? ''))?.tones
  const of = tones !== undefined && Object.hasOwn(tones, name) ? tones[name] : undefined
  const value = textOf(doc, name)
  return of !== undefined && Object.hasOwn(of, value) ? of[value] : undefined
}

/** The lists of the versions of a rule and of a flow. Their one text is why they were made, which is a quotation beside a version and never its name. */
const VERSIONS: ReadonlySet<string> = new Set(['/decision_versions', '/flow_versions'])

/** The lists of the rules and of the flows. The name of one is for the programs that speak of it; a person calls it by its title, where it has one. */
const TITLED: ReadonlySet<string> = new Set(['/decisions', '/flows'])

/** What a record is called: by its own fields, or as one of its list. A version is called by its number, where the page knows that (`Target.called`). */
export function nameOfRecord(hm: Hypermedia, fields: readonly FieldDoc[], doc: Doc, href = link(doc, 'self') ?? ''): Name {
  return nameOfReference(hm, fields, doc, href) ?? { text: t('ref.unavailable') }
}

/** A reference to a hidden or deleted rule must not name it by its id or another field. */
export function nameOfReference(hm: Hypermedia, fields: readonly FieldDoc[], doc: Doc, href = link(doc, 'self') ?? ''): Name | undefined {
  const list = listIn(href)
  if (VERSIONS.has(list)) return recordName([], doc, t('rule.version-one'))
  if (!TITLED.has(list)) {
    const visible = deletedKey(hm, doc, href) === undefined ? fields : fields.filter(({ name }) => name !== 'status')
    return recordName(visible, doc, onesOf(hm).get(list))
  }
  if (hasMember(doc, 'deleted_at')) return undefined
  // A flow also names an actor in the audit trail. Keep its own spelling there.
  const title = list === '/decisions' ? titleOfRule(doc, namesOf(hm).facts) : textOf(doc, 'title') || textOf(doc, 'name')
  return title === '' ? undefined : { text: title }
}
