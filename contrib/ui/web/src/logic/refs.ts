// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The words of a Ref field. A record holds the id of the record at the other end; a person reads its name. The ids of a page are collected
// and the names are read with ONE `id_in` list read for each target resource (docs/hypermedia.md section 6.1), never one read for a row.
// An id the read does not return (outside the viewer's rows, deleted, or a target that refuses the list) is "Unavailable": nothing of the id is shown. A
// record that it does return and that has no name is the word for one of its list and the first characters of its id, as on its own page.
import { useEffect, useMemo, useRef, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import type { FieldDoc, Hypermedia, RefOptions } from '../sdk'
import { useHypermedia } from './client'
import { UUID, idOf, member, textOfName } from './fields'
import { type Labels, nameOfRecord, namesOf } from './names'

/** The most ids of one `id_in` filter (`maxItems` of the field in the `search` control). */
export const MAX_IDS = 200

/**
 * The most pages followed for ONE read of up to `MAX_IDS` ids. The service may cut a page by the size of the answer and give `next` though
 * the limit was not reached, so one read is not always one page; five pages hold 200 rows of any size the service sends, and no more are
 * followed so that a service that never stops giving `next` costs five requests for each 200 ids, not an endless read.
 */
export const MAX_PAGES_PER_READ = 5

/** The ids a page holds for each target: the `href` of the target's list (with a question of its own behind it, where only some are asked for), then its ids. */
export type Wanted = ReadonlyMap<string, ReadonlySet<string>>

export type Label = { readonly state: 'pending' } | { readonly state: 'unavailable' } | { readonly state: 'known'; readonly text: string }

export function refOptions(field: FieldDoc): RefOptions | undefined {
  const options = field.options
  // Only a Ref whose choices are the ids of the target can be read with `id_in`.
  return field.type === 'ref' && typeof options === 'object' && 'href' in options && options.value === 'id' ? options : undefined
}

/** Whether a screen says a record by this field, whose name it has still to read when the row is there. */
export const isNamed = (field: FieldDoc): boolean => refOptions(field) !== undefined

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

/** Of the names read so far those that are names, and with them the ids of which `asked` is true: any other had none, and its read may have failed. */
export const namesIn = (labels: Labels, asked: (id: string) => boolean = () => false): Labels => new Map([...labels].map(([href, ids]) => [href, new Map([...ids].filter(([id, text]) => text !== undefined || asked(id)))]))

/** The names the target gave for these ids (at most `MAX_IDS`), in one read; none when the read is refused or fails, and `failed` is told when that says nothing of what this person may see. */
async function readTarget(hm: Hypermedia, href: string, ids: readonly string[], signal: AbortSignal, failed?: () => void): Promise<ReadonlyMap<string, string>> {
  const names = new Map<string, string>()
  try {
    const query = new URLSearchParams({ id_in: ids.join(','), limit: String(MAX_IDS) })
    const r = await hm.list(`${href}${href.includes('?') ? '&' : '?'}${query.toString()}`, { signal, pages: MAX_PAGES_PER_READ })
    if (!r.ok) {
      if (r.status !== 403 && r.status !== 404) failed?.()
      return names
    }
    for (const item of r.data.items) {
      const id = idOf(item)
      // a record that was given and says no name (it has no field that can, or the viewer is masked from it) is called as its own page calls it
      if (id !== undefined) names.set(id, textOfName(nameOfRecord(hm, r.data.fields, item, href.split('?')[0])))
    }
  } catch {
    // a network failure or a foreign href: the ids stay without a name, and the page is still drawn
    failed?.()
  }
  return names
}

/** Reads the names of the ids in `want` that `known` does not hold, one read for each target (one more for each `MAX_IDS` ids). */
export async function readLabels(hm: Hypermedia, want: Wanted, known: Labels, signal: AbortSignal, failed?: () => void): Promise<Labels> {
  const targets = await Promise.all(
    [...want].map(async ([href, ids]) => {
      const missing = [...ids].filter((id) => known.get(href)?.has(id) !== true)
      const found = new Map<string, string | undefined>()
      for (let i = 0; i < missing.length; i += MAX_IDS) {
        const chunk = missing.slice(i, i + MAX_IDS)
        const names = await readTarget(hm, href, chunk, signal, failed)
        for (const id of chunk) found.set(id, names.get(id))
      }
      return [href, found] as const
    }),
  )
  return new Map(targets.filter(([, found]) => found.size > 0))
}

export function labelOf(labels: Labels, href: string, id: string): Label {
  const target = labels.get(href)
  if (target?.has(id) !== true) return { state: 'pending' }
  const text = target.get(id)
  return text === undefined ? { state: 'unavailable' } : { state: 'known', text }
}

/** A label as a text: the name, or in words why there is none. */
export const textOfLabel = (label: Label): string => (label.state === 'known' ? label.text : t(label.state === 'pending' ? 'list.loading' : 'ref.unavailable'))

/**
 * The names of these ids. The names read so far are kept while the page is open (names.ts), so a page that is loaded after another asks only for the ids it has not
 * seen, and a list one comes back to has its names at once. An id that had no name is asked for once more by each screen: the read may have failed.
 */
export function useLabels(want: Wanted): Labels {
  const hm = useHypermedia()
  const names = namesOf(hm)
  const asked = useRef(new Set<string>())
  useEffect(() => {
    const known = namesIn(names.get(), (id) => asked.current.has(id))
    const control = new AbortController()
    void readLabels(hm, want, known, control.signal).then((fresh) => {
      if (control.signal.aborted || fresh.size === 0) return
      for (const ids of fresh.values()) for (const id of ids.keys()) asked.current.add(id)
      names.add(fresh)
    })
    return () => {
      control.abort()
    }
  }, [hm, want, names])
  return useSyncExternalStore(names.subscribe, names.get)
}

/** The names of the Ref fields of the records on screen. */
export function useRefLabels(fields: readonly FieldDoc[], docs: readonly object[]): Labels {
  return useLabels(useMemo(() => wanted(fields, docs), [fields, docs]))
}
