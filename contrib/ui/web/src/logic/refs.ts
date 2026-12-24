// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The words of a Ref field. A record holds the id of the record at the other end; a person reads its name. The ids of a page are collected
// and the names are read with ONE `id_in` list read for each target resource (docs/hypermedia.md section 6.1), never one read for a row.
// An id the read does not return (outside the viewer's rows, deleted, or a target that refuses the list) has no name, and a screen says so:
// it never shows the id as if it were a name.
import { useEffect, useMemo, useState } from 'react'
import type { FieldDoc, Hypermedia, RefOptions } from '../sdk'
import { useHypermedia } from './client'
import { idOf, member, nameText } from './fields'

/** The most ids of one `id_in` filter (`maxItems` of the field in the `search` control). */
export const MAX_IDS = 200

/**
 * The most pages followed for ONE read of up to `MAX_IDS` ids. The service may cut a page by the size of the answer and give `next` though
 * the limit was not reached, so one read is not always one page; five pages hold 200 rows of any size the service sends, and no more are
 * followed so that a service that never stops giving `next` costs five requests for each 200 ids, not an endless read.
 */
export const MAX_PAGES_PER_READ = 5

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/

/** The ids a page holds for each target: the `href` of the target's list, then its ids. */
export type Wanted = ReadonlyMap<string, ReadonlySet<string>>

/** What was read: target, id, name. A name is undefined when the target did not give that id (or no name of it). */
export type Labels = ReadonlyMap<string, ReadonlyMap<string, string | undefined>>

export type Label = { readonly state: 'pending' } | { readonly state: 'unavailable' } | { readonly state: 'known'; readonly text: string }

function refOptions(field: FieldDoc): RefOptions | undefined {
  const options = field.options
  // Only a Ref whose choices are the ids of the target can be read with `id_in`.
  return field.type === 'ref' && typeof options === 'object' && 'href' in options && options.value === 'id' ? options : undefined
}

/** The target and the id of a Ref field of a record; undefined for a field that is no Ref, has no value, or whose value is not a UUID. */
export function refOf(field: FieldDoc, doc: object): { readonly href: string; readonly id: string } | undefined {
  const options = refOptions(field)
  const id = member(doc, field.name)
  return options !== undefined && typeof id === 'string' && UUID.test(id) ? { href: options.href, id } : undefined
}

/** The path in the app of the record a Ref names: the list of the target is the last segment of its href, whatever root the service put in front. */
export function pathOf(ref: { readonly href: string; readonly id: string }): string {
  return `/${ref.href.slice(ref.href.lastIndexOf('/') + 1)}/${ref.id}`
}

/** The ids of the Ref fields of these records, for each target. A value that is not a UUID is never asked for. */
export function wanted(fields: readonly FieldDoc[], docs: readonly object[]): Wanted {
  const out = new Map<string, Set<string>>()
  for (const field of fields) {
    for (const doc of docs) {
      const ref = refOf(field, doc)
      if (ref === undefined) continue
      const ids = out.get(ref.href) ?? new Set<string>()
      ids.add(ref.id)
      out.set(ref.href, ids)
    }
  }
  return out
}

/** The names the target gave for these ids (at most `MAX_IDS`), in one read; none when the read is refused or fails. */
async function readTarget(hm: Hypermedia, href: string, ids: readonly string[], signal: AbortSignal): Promise<ReadonlyMap<string, string>> {
  const names = new Map<string, string>()
  try {
    const query = new URLSearchParams({ id_in: ids.join(','), limit: String(MAX_IDS) })
    const r = await hm.list(`${href}?${query.toString()}`, { signal, pages: MAX_PAGES_PER_READ })
    if (!r.ok) return names
    for (const item of r.data.items) {
      const id = idOf(item)
      const text = nameText(r.data.fields, item) // a record with no field that can name it, or whose name the viewer is masked from, has none: never its id
      if (id !== undefined && text !== undefined) names.set(id, text)
    }
  } catch {
    // a network failure or a foreign href: the ids stay without a name, and the page is still drawn
  }
  return names
}

/** Reads the names of the ids in `want` that `known` does not hold, one read for each target (one more for each `MAX_IDS` ids). */
export async function readLabels(hm: Hypermedia, want: Wanted, known: Labels, signal: AbortSignal): Promise<Labels> {
  const targets = await Promise.all(
    [...want].map(async ([href, ids]) => {
      const missing = [...ids].filter((id) => known.get(href)?.has(id) !== true)
      const found = new Map<string, string | undefined>()
      for (let i = 0; i < missing.length; i += MAX_IDS) {
        const chunk = missing.slice(i, i + MAX_IDS)
        const names = await readTarget(hm, href, chunk, signal)
        for (const id of chunk) found.set(id, names.get(id))
      }
      return [href, found] as const
    }),
  )
  return new Map(targets.filter(([, found]) => found.size > 0))
}

function merge(labels: Labels, fresh: Labels): Labels {
  const out = new Map(labels)
  for (const [href, found] of fresh) out.set(href, new Map([...(labels.get(href) ?? []), ...found]))
  return out
}

export function labelOf(labels: Labels, href: string, id: string): Label {
  const target = labels.get(href)
  if (target?.has(id) !== true) return { state: 'pending' }
  const text = target.get(id)
  return text === undefined ? { state: 'unavailable' } : { state: 'known', text }
}

/**
 * The names of the Ref fields of the records on screen. The labels read so far are kept for as long as the screen is, so a page that is
 * loaded after another asks only for the ids it has not seen.
 */
export function useRefLabels(fields: readonly FieldDoc[], docs: readonly object[]): Labels {
  const hm = useHypermedia()
  const want = useMemo(() => wanted(fields, docs), [fields, docs])
  const [labels, setLabels] = useState<Labels>(() => new Map())
  useEffect(() => {
    const control = new AbortController()
    void readLabels(hm, want, labels, control.signal).then((fresh) => {
      if (!control.signal.aborted && fresh.size > 0) setLabels((prev) => merge(prev, fresh))
    })
    return () => {
      control.abort()
    }
  }, [hm, want, labels])
  return labels
}
