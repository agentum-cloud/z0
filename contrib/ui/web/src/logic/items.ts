// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The records a page of an application reads, as z0's own screens have them: a refusal and a session that has ended are said in the same way (load.ts), and
// a record that an action has changed is what it is now, with nothing read again (changes.ts).
import { useMemo, useSyncExternalStore } from 'react'
import { type Doc, type FieldDoc, type Hypermedia, type Result, link } from '../sdk'
import { changesOf, latest } from './changes'
import { useHypermedia } from './client'
import { textOfName } from './fields'
import { type Loaded, useLoad } from './load'
import { nameOfRecord } from './names'
import { useRefLabels } from './refs'
import { addPage, latestRows } from './rows'

/** A record, with what a screen needs to draw it. */
export interface Item<T extends object = object> {
  /** Its `self` link: the `key` of a part that draws it. */
  readonly key: string
  /** The record itself: a field this person may not see is not there. */
  readonly doc: Doc<T>
  readonly fields: readonly FieldDoc[]
  /** What it is called. */
  readonly name: string
  /** The path of its page: `<Link to={item.path}>`. */
  readonly path: string
}

export interface Items<T extends object = object> {
  readonly items: readonly Item<T>[]
  /** There are more than were read: the `limit` of the address was reached. */
  readonly more: boolean
  /** This person may add a record: the form is at `<the list>/new`. */
  readonly create: boolean
}

/** The path of the page of a record, by its `self` link: its last two parts, whatever root the service put in front. */
const pagePath = (self: string): string => `/${self.split('/').slice(-2).join('/')}`

function itemOf<T extends object>(hm: Hypermedia, key: string, doc: Doc<T>, fields: readonly FieldDoc[]): Item<T> {
  return { key, doc, fields, name: textOfName(nameOfRecord(hm, fields, doc)), path: pagePath(key) }
}

interface Page {
  readonly rows: ReturnType<typeof addPage>
  readonly fields: readonly FieldDoc[]
  readonly more: boolean
  readonly create: boolean
}

async function readPage(hm: Hypermedia, href: string, signal: AbortSignal): Promise<Result<Page>> {
  const page = await hm.list(href, { pages: 1, signal })
  if (!page.ok) return page
  const { items, fields, controls, more } = page.data
  return { ...page, data: { rows: addPage([], items, 0), fields, more: more !== undefined, create: controls['create'] !== undefined } }
}

// `async`: a path the SDK refuses rejects, and the screen says the service could not be reached, instead of throwing in an effect.
const readOne = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.get(path, { signal })

const NO_FIELDS: readonly FieldDoc[] = []
const NO_DOCS: readonly Doc[] = []

function useChanges() {
  const changes = changesOf(useHypermedia())
  return useSyncExternalStore(changes.subscribe, changes.get)
}

/**
 * Reads a list of the API, `/orders?status=new&sort=-created_at&limit=100`, by the filters it offers (docs/hypermedia.md, section 6.1). One read, of 50 records
 * when the address has no `limit`. `T` is what the application knows of a record, from the types made of its OpenAPI document.
 */
export function useList<T extends object = object>(href: string): Loaded<Items<T>> {
  const hm = useHypermedia()
  const loaded = useLoad(href, readPage)
  const changes = useChanges()
  const page = loaded.state === 'ready' ? loaded.data : undefined
  const rows = useMemo(() => (page === undefined ? [] : latestRows(changes, page.rows)), [changes, page])
  // the names of the records these name, read once for the list; `RecordValue` draws them from the memory of the page (names.ts)
  useRefLabels(page?.fields ?? NO_FIELDS, useMemo(() => rows.map(({ item }) => item), [rows]))
  const data = useMemo(
    () => (page === undefined ? undefined : { items: rows.map(({ key, item }) => itemOf(hm, key, item as Doc<T>, page.fields)), more: page.more, create: page.create }),
    [hm, rows, page],
  )
  return loaded.state === 'ready' && data !== undefined ? { ...loaded, data } : (loaded as Exclude<typeof loaded, { state: 'ready' }>)
}

/** Reads one record of the API, `/orders/<id>`. It is undefined once it is not there any more. */
export function useRecord<T extends object = object>(path: string): Loaded<Item<T> | undefined> {
  const hm = useHypermedia()
  const loaded = useLoad(path, readOne)
  const changes = useChanges()
  const doc = loaded.state === 'ready' ? (latest(changes, loaded.data) as Doc<T> | undefined) : undefined
  useRefLabels(doc?._fields ?? NO_FIELDS, useMemo(() => (doc === undefined ? NO_DOCS : [doc]), [doc]))
  if (loaded.state !== 'ready') return loaded
  return { ...loaded, data: doc === undefined ? undefined : itemOf(hm, link(doc, 'self') ?? path, doc, doc._fields ?? NO_FIELDS) }
}
