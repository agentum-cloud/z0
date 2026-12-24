// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The reading of a list. What the address asks, and the order that is used when it asks none, are checked against the `search` control of the list before
// they are sent, so a list first needs its document, asked for once in a visit. The page the list opens with, in its usual order, settles the columns and
// the filters that are offered, so a list looks the same whatever address it was opened at.
import type { FieldDoc, Hypermedia, Listing, Result } from '../sdk'
import { type Row, addPage } from './rows'
import { NOTHING, type Query, type Searchable, queryOf, readAddress, requestHref, searchable, setCursor, usualSort, writeAddress } from './search'

export interface Basis {
  readonly fields: readonly FieldDoc[]
  readonly can: Searchable
  /** The names of the members the records of the first page hold. */
  readonly first: ReadonlySet<string>
  /** Those of every page read since. */
  readonly seen: ReadonlySet<string>
}

export interface Listed {
  readonly basis: Basis
  readonly rows: readonly Row[]
  /** The cursor of the page after this one. */
  readonly next?: string
  /** The API did not take the cursor of the address (it belongs to other filters, or is none of its own): this is the first page. */
  readonly refused: boolean
}

function membersOf(items: readonly object[], known: Iterable<string> = []): ReadonlySet<string> {
  return new Set([...known, ...items.flatMap((item) => Object.keys(item))])
}

function listed(basis: Basis, page: Listing, refused: boolean): Listed {
  const next = page.more === undefined ? undefined : new URLSearchParams(queryOf(page.more)).get('cursor')
  return { basis, rows: addPage([], page.items, 0), refused, ...(next === undefined || next === null ? {} : { next }) }
}

/** Reads the list at `address`, a path of the app and its query (`/orders?status_in=new`). `bases` is the memory of the visit. */
export async function readList(hm: Hypermedia, address: string, bases: Map<string, Basis>, signal: AbortSignal): Promise<Result<Listed>> {
  const [path = ''] = address.split('?', 1)
  const read = (href: string) => hm.list(href, { pages: 1, signal })
  const asked = (from: Basis): Query => readAddress(from.can, new URLSearchParams(queryOf(address))).query
  let basis = bases.get(path)
  if (basis === undefined) {
    let page = await read(path)
    if (!page.ok) return page
    const can = searchable(page.data.fields, page.data.controls.search)
    // ponytail: the document, then its first page in the usual order, one after the other; one read when the API can say which orders there are without a page
    if (can.control !== undefined && usualSort(can) !== can.sort?.default) page = await read(requestHref(can.control, can, NOTHING))
    if (!page.ok) return page
    const first = membersOf(page.data.items)
    basis = { fields: page.data.fields, can, first, seen: first }
    bases.set(path, basis)
    const { filters, sort, cursor } = asked(basis)
    if (filters.size === 0 && sort === undefined && cursor === undefined) return { ...page, data: listed(basis, page.data, false) }
  }
  const query = asked(basis)
  const { can } = basis
  const { control } = can
  const ask = (q: Query) => read(control === undefined ? writeAddress(path, q) : requestHref(control, can, q))
  let page = await ask(query)
  // The cursor alone may be what is wrong, and a list from its first page is better than none. Anything else is refused again, and said.
  const refused = !page.ok && page.status === 400 && query.cursor !== undefined
  if (refused) page = await ask(setCursor(query, undefined))
  if (!page.ok) return page
  const seen = membersOf(page.data.items, basis.seen)
  basis = { ...basis, seen, first: basis.first.size === 0 ? seen : basis.first } // a list that was empty and has its first records now
  bases.set(path, basis)
  return { ...page, data: listed(basis, page.data, refused) }
}

/** The pages of a list behind a page, and the page itself last: the cursor each begins at, and how many rows are before it when that is known. */
export interface Place {
  /** The empty text for the first page. */
  readonly cursor: string
  readonly start?: number
}

/**
 * The way to the page of `cursor`. It is written beside the address, in the state of the history, when the person turns a page (`note`). An address that
 * was copied has none: then its page is the only one known, and how many rows are before it is not.
 */
export function placesOf(note: unknown, cursor: string | undefined): readonly Place[] {
  if (cursor === undefined) return [{ cursor: '', start: 0 }]
  const places = typeof note === 'object' && note !== null && 'places' in note && Array.isArray(note.places) ? (note.places as unknown[]) : []
  const ok = places.every((place): place is Place => typeof place === 'object' && place !== null && 'cursor' in place && typeof place.cursor === 'string' && (!('start' in place) || Number.isSafeInteger(place.start)))
  return ok && places.at(-1)?.cursor === cursor ? places : [{ cursor }]
}

/** The places with that of the page after this one, or undefined when there is none: a cursor that was read already is a loop of the service, not a page. */
export function placeAfter(places: readonly Place[], page: Listed): readonly Place[] | undefined {
  const { next } = page
  if (next === undefined || places.some((place) => place.cursor === next)) return undefined
  const start = places.at(-1)?.start
  return [...places, { cursor: next, ...(start === undefined ? {} : { start: start + page.rows.length }) }]
}
