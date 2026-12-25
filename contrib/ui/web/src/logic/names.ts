// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The names of records other records point at, as far as they were read: one memory for every part of the screen that says one.
import { type Doc, type FieldDoc, type Hypermedia, link } from '../sdk'
import { type Name, recordName } from './fields'
import { createStore, perClient } from './store'

/** What was read: target, id, name. A name is undefined when the target did not give that id (or no name of it). */
export type Labels = ReadonlyMap<string, ReadonlyMap<string, string | undefined>>

export const namesOf = perClient(() => {
  const { get, set, subscribe } = createStore<Labels>(new Map())
  return {
    get,
    subscribe,
    add(fresh: Labels) {
      const next = new Map(get())
      for (const [href, found] of fresh) next.set(href, new Map([...(next.get(href) ?? []), ...found]))
      set(next)
    },
  }
})

/** What one record of each list is called in a sentence, "purchase order", by the path of the list, as the menu of this person has it: `<App>` puts it there once. */
export const onesOf = perClient(() => new Map<string, string>())

/** The path of the list that a link to it, or to one of its records, is of, whatever root the service put in front: `/quotes`. */
const listIn = (href: string): string => `/${href.split('/').findLast((part) => part !== '' && !/^[0-9a-f-]{36}$/.test(part)) ?? ''}`

/** What a record is called: by its own fields, or as one of its list. */
export const nameOfRecord = (hm: Hypermedia, fields: readonly FieldDoc[], doc: Doc, href = link(doc, 'self') ?? ''): Name => recordName(fields, doc, onesOf(hm).get(listIn(href)))
