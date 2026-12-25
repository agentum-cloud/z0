// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the screens of a rule and of an approval read: the record itself first, whose refusal is the screen's, and then what stands beside it, which may be
// missing and is then said to be.
import { type Doc, type Hypermedia, type Listing, type Result, link } from '../sdk'
import { type Asked, VOTES, askedOf, createOf, isActivate } from './approvals'
import type { RuleChange } from './actions'
import { isTold, member, textOf } from './fields'
import { type Version, versionsOf } from './rule'
import { perClient } from './store'

const VERSIONS = '/decision_versions'
const RULES = '/decisions'
/** The most versions that are read of a rule. */
const MOST = 200

/** A document that stands beside another; undefined when it is not there, or not for this person. */
async function beside(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Doc | undefined> {
  const read = await hm.get(path, { signal })
  return read.ok ? read.data : undefined
}

/** A rule with its versions, and the one in force. */
export interface RuleRead {
  readonly rule: Doc
  /** Undefined when this person may not read them. */
  readonly versions?: readonly Version[]
  readonly active?: Version
}

/** Whether a table is one of values, which it says itself: a permission gives an `effect`. */
const isOfValues = (version: Doc | undefined): boolean => {
  const table = version === undefined ? undefined : member(version, 'table')
  const outputs = typeof table === 'object' && table !== null ? member(table, 'outputs') : undefined
  return Array.isArray(outputs) && !outputs.some((one) => typeof one === 'object' && one !== null && member(one as object, 'name') === 'effect')
}

/**
 * Why nobody can say to this person what is in force, by the end of the key of its sentence: `unread` when they may not read that version, `unsure` when the rule
 * does not tell which it is, or what it rules. Undefined when they can be told, that nothing is in force too.
 */
export function unreadOf({ rule, active }: RuleRead, version?: Doc): 'unread' | 'unsure' | undefined {
  if (!isTold(rule, 'active_version_id') || !(isTold(rule, 'resource') || isOfValues(active?.doc) || isOfValues(version))) return 'unsure'
  if (textOf(rule, 'active_version_id') === '') return undefined
  return active === undefined || !isTold(active.doc, 'table') ? 'unread' : undefined
}

/** What a version would change once it is in force; or why this person cannot be shown it, as above and `unread-version` when it does not tell what it says. */
export function changeOfVersion(read: RuleRead, version: Doc): RuleChange | 'unread' | 'unsure' | 'unread-version' {
  if (!isTold(version, 'table')) return 'unread-version'
  const resource = textOf(read.rule, 'resource')
  return unreadOf(read, version) ?? { resource: resource === '' ? undefined : resource, before: read.active === undefined ? undefined : member(read.active.doc, 'table'), after: member(version, 'table') }
}

async function withVersions(hm: Hypermedia, rule: Doc, signal: AbortSignal): Promise<RuleRead> {
  const read = await hm.list(`${VERSIONS}?${new URLSearchParams({ decision_id: textOf(rule, 'id'), sort: '-created_at', limit: String(MOST) }).toString()}`, { pages: 1, signal })
  if (!read.ok) return { rule }
  const versions = versionsOf(read.data.items, read.data.more !== undefined)
  const id = textOf(rule, 'active_version_id')
  const among = versions.find((version) => version.id === id)
  const doc = among === undefined && id !== '' ? await beside(hm, `${VERSIONS}/${id}`, signal) : undefined
  const active = among ?? (doc === undefined ? undefined : { id, doc })
  return { rule, versions, ...(active === undefined ? {} : { active }) }
}

// `async`, as every read of a screen: a path the SDK refuses is a failed screen, not a throw in the effect.
export async function readRule(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<RuleRead>> {
  const read = await hm.get(path, { signal })
  return read.ok ? { ...read, data: await withVersions(hm, read.data, signal) } : read
}

/** One version, and its rule when this person may read it. */
export async function readVersion(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<{ readonly version: Doc; readonly of?: RuleRead }>> {
  const read = await hm.get(path, { signal })
  if (!read.ok) return read
  const rule = await beside(hm, link(read.data, 'decision') ?? `${RULES}/${textOf(read.data, 'decision_id')}`, signal)
  return { ...read, data: { version: read.data, ...(rule === undefined ? {} : { of: await withVersions(hm, rule, signal) }) } }
}

/** The page of the row that refused something, when this person may read the rules; undefined when there is none to show. */
export async function pathOfRule(hm: Hypermedia, name: string, signal: AbortSignal): Promise<string | undefined> {
  const read = await hm.list(`${RULES}?${new URLSearchParams({ name, limit: '1' }).toString()}`, { pages: 1, signal })
  const [rule] = read.ok ? read.data.items : []
  return rule === undefined ? undefined : `${RULES}/${textOf(rule, 'id')}`
}

/** The path of the list of each resource, as the entry of the service has them, read once in a visit. */
const pathsOf = perClient((hm: Hypermedia) => {
  let asked: Promise<ReadonlyMap<string, string>> | undefined
  const read = async () => {
    const entry = await hm.get('/')
    const items = entry.ok ? entry.data._links['item'] : undefined
    if (items === undefined || !('length' in items)) {
      asked = undefined // (it is asked for again by the next that needs it)
      return new Map<string, string>()
    }
    return new Map(items.flatMap((one) => ('name' in one && typeof one.name === 'string' ? [[one.name, one.href.slice(one.href.lastIndexOf('/'))] as const] : [])))
  }
  return { get: () => (asked ??= read()) }
})

export interface ApprovalRead {
  readonly asked: Asked
  /** The record it is about; undefined for what makes one, and when this person may not read it. */
  readonly record?: Doc
  /** The version it would put in force, and its rule. */
  readonly version?: Doc
  readonly rule?: RuleRead
  /** The votes on it, with the control that gives one; undefined when this person may not read them. */
  readonly votes?: Listing
}

export async function readApproval(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<ApprovalRead>> {
  const read = await hm.get(path, { signal })
  if (!read.ok) return read
  const asked = askedOf(read.data)
  const list = (await pathsOf(hm).get()).get(asked.resource)
  const [record, votes] = await Promise.all([
    asked.record === undefined || list === undefined ? undefined : beside(hm, `${list}/${asked.record}`, signal),
    hm.list(`${VOTES}?${new URLSearchParams({ approval_request_id: asked.id, sort: 'created_at', limit: String(MOST) }).toString()}`, { pages: 1, signal }),
  ])
  const next = asked.resource === 'decision' && isActivate(asked.resource, nameOf(asked)) ? asked.input['active_version_id'] : undefined
  const [version, rule] = typeof next !== 'string' || record === undefined ? [] : await Promise.all([beside(hm, `${VERSIONS}/${next}`, signal), withVersions(hm, record, signal)])
  return { ...read, data: { asked, ...(record === undefined ? {} : { record }), ...(version === undefined ? {} : { version }), ...(rule === undefined ? {} : { rule }), ...(votes.ok ? { votes: votes.data } : {}) } }
}

/** The name of the action a request is for: an operation is its name and the name of its resource. */
export const nameOf = ({ operation, resource }: Pick<Asked, 'operation' | 'resource'>): string => (operation.endsWith(`_${resource}`) ? operation.slice(0, -resource.length - 1) : '')

/** What a list says of a version that a request would put in force. */
export interface VersionLine {
  /** Undefined when there are more versions than were read. */
  readonly number?: number
  readonly reason: string
}

/** The requests a person may see: those that are open, those that are over (the newest), and the votes on the open ones. */
export interface ApprovalsRead {
  readonly open: readonly Asked[]
  readonly over: readonly Asked[]
  readonly votes: readonly Doc[]
  /** The rules let this person vote; whether a vote counts is said by the page of each. */
  readonly mayVote: boolean
  readonly paths: ReadonlyMap<string, string>
  /** The versions of the rules they are about, by their ids, as far as this person may read them. */
  readonly versions: ReadonlyMap<string, VersionLine>
  /** There are more of each than were read. */
  readonly more: { readonly open: boolean; readonly over: boolean }
}

/** How many that are over are shown: they are looked up, not worked through. */
const LAST = 50

/** The versions of the rules that these requests are about, all read together. */
async function versionsIn(hm: Hypermedia, all: readonly Asked[], signal: AbortSignal): Promise<ReadonlyMap<string, VersionLine>> {
  const rules = [...new Set(all.flatMap((asked) => (asked.resource === 'decision' && asked.record !== undefined && isActivate(asked.resource, nameOf(asked)) ? [asked.record] : [])))]
  if (rules.length === 0) return new Map()
  const read = await hm.list(`${VERSIONS}?${new URLSearchParams({ decision_id_in: rules.join(','), sort: '-created_at', limit: String(MOST) }).toString()}`, { pages: 3, signal })
  if (!read.ok) return new Map()
  return new Map(
    rules.flatMap((rule) =>
      versionsOf(
        read.data.items.filter((doc) => textOf(doc, 'decision_id') === rule),
        read.data.more !== undefined,
      ).map(({ id, doc, number }) => [id, { reason: textOf(doc, 'reason'), ...(number === undefined ? {} : { number }) }] as const),
    ),
  )
}

/** `path` is the list, and `#rules` behind it says that this person may read the rules. */
export async function readApprovals(hm: Hypermedia, address: string, signal: AbortSignal): Promise<Result<ApprovalsRead>> {
  const [path = '', rules] = address.split('#')
  const listed = (more: Readonly<Record<string, string>>) => hm.list(`${path}?${new URLSearchParams({ sort: '-created_at', ...more }).toString()}`, { pages: 1, signal })
  const [open, over, paths] = await Promise.all([listed({ status: 'open', limit: String(MOST) }), listed({ status_in: 'used,cancelled', limit: String(LAST) }), pathsOf(hm).get()])
  if (!open.ok) return open
  if (!over.ok) return over
  const ids = open.data.items.map((doc) => textOf(doc, 'id'))
  const votes = ids.length === 0 ? undefined : await hm.list(`${VOTES}?${new URLSearchParams({ approval_request_id_in: ids.join(','), limit: String(MOST) }).toString()}`, { pages: 5, signal })
  const [waiting, ended] = [open.data.items.map(askedOf), over.data.items.map(askedOf)]
  return {
    ...open,
    data: {
      open: waiting,
      over: ended,
      versions: rules === undefined ? new Map() : await versionsIn(hm, [...waiting, ...ended], signal),
      votes: votes?.ok === true ? votes.data.items : [],
      mayVote: votes?.ok === true && createOf(votes.data.controls) !== undefined,
      paths,
      more: { open: open.data.more !== undefined, over: over.data.more !== undefined },
    },
  }
}
