// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What has been done to a record, of the trail that contrib/audit keeps (docs/audit.md): one entry for each version, with who, when and what. It is asked for where
// the rules let this person list the trail and nowhere else, so that whoever may not is not even asked about it, and it says no value that the page of the
// record does not show them.
import type { Doc, FieldDoc, Hypermedia, Listing, Result } from '../sdk'
import { t } from '../i18n'
import { fieldLabel, fieldOf, formatValue, isEnum, isTold, member, textOf, words } from './fields'
import { TRAIL, pathsOf } from './rule-read'

/** The entries that a record shows; the others are in the list of the trail. */
const LAST = 20

/** The list of the trail, of the one record; undefined when nobody can say what the trail calls its resource. `record` is the path of the record: `/orders/<id>`. */
async function addressOf(hm: Hypermedia, record: string): Promise<string | undefined> {
  const [, plural = '', id = ''] = record.split('/')
  const paths = await pathsOf(hm).get()
  const resource = [...paths].find(([, path]) => path === `/${plural}`)?.[0]
  return resource === undefined ? undefined : `${TRAIL}?${new URLSearchParams({ resource, record_id: id }).toString()}`
}

export interface TrailRead {
  readonly entries: readonly Doc[]
  /** Where the older ones are, when there are more. */
  readonly rest?: string | undefined
}

const NOTHING: Result<TrailRead> = { ok: true, status: 200, replayed: false, data: { entries: [] } }

/** The newest entries first. `path` is that of the record, with its version behind a `#`: another version has one entry more. */
export async function readTrail(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<TrailRead>> {
  const [record = ''] = path.split('#')
  const list = await addressOf(hm, record)
  if (list === undefined) return NOTHING
  const read: Result<Listing> = await hm.list(`${list}&${new URLSearchParams({ sort: '-created_at', limit: String(LAST) }).toString()}`, { pages: 1, signal })
  if (!read.ok) return read
  const { items, more } = read.data
  return { ...read, data: { entries: items.toSorted((a, b) => (textOf(a, 'created_at') === textOf(b, 'created_at') ? versionIn(b) - versionIn(a) : 0)), ...(more === undefined ? {} : { rest: list }) } }
}

const versionIn = (entry: Doc): number => Number(member(entry, 'record_version') ?? 0)

/** A field that an entry changed: what it was and what it became, as texts, where the page of the record shows its value to this person and a line can hold them. */
export interface Step {
  readonly label: string
  readonly from?: string
  readonly to?: string
}

/** The kinds of a value that a line says; a long text, a file, a JSON value and another record are said by the name of the field alone. */
const SAID: ReadonlySet<string> = new Set(['string', 'email', 'phone', 'url', 'int', 'decimal', 'bool', 'date', 'time'])

/** What an entry did, in a word or two: "Approve", an action of the application; "Created"; "Changed". */
export function didOf(entry: Doc): string {
  const [action, op] = [textOf(entry, 'action'), textOf(entry, 'op')]
  if (action !== '') return words(action)
  return ['create', 'delete', 'restore', 'erase'].includes(op) ? t(`trail.${op}`) : t('trail.change')
}

/** One side of a change in words. The trail keeps no value that whoever wrote it neither saw nor sent: `{"changed":true}` stands there (docs/audit.md, "Hidden fields"). */
function sideOf(field: FieldDoc, value: unknown): string {
  if (value === null || value === undefined) return t('value.none')
  if (typeof value === 'object') return t('trail.hidden')
  return isEnum(field) ? words(formatValue(field, value)) : formatValue(field, value)
}

/** The fields an entry changed; of a create none are said, for the record has them. */
export function stepsOf(entry: Doc, fields: readonly FieldDoc[], doc: Doc): readonly Step[] {
  const changes = member(entry, 'changes')
  if (textOf(entry, 'op') === 'create' || typeof changes !== 'object' || changes === null) return []
  return Object.entries(changes).map(([name, change]): Step => {
    const field = fieldOf(fields, name)
    const label = fieldLabel(field)
    if (!Array.isArray(change) || change.length !== 2 || !SAID.has(field.type) || !fields.includes(field) || !isTold(doc, name)) return { label }
    const [from, to] = change as readonly unknown[]
    return { label, from: sideOf(field, from), to: sideOf(field, to) }
  })
}
