// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the screens of a rule and of an approval read: the record itself first, whose refusal is the screen's, and then what stands beside it, which may be
// missing and is then said to be.
import { type Control, type Doc, type FieldDoc, type Hypermedia, type Listing, type Result, type WriteMethod, link } from '../sdk'
import { ACTIVATE, type Asked, VOTES, askedOf, createOf, isActivate } from './approvals'
import type { RuleChange } from './actions'
import { isTold, member, textOf } from './fields'
import type { Wanted } from './refs'
import { type Version, versionsOf, waitingOf } from './rule'
import { perClient } from './store'

export const RULES = '/decisions'
export const RULE_VERSIONS = '/decision_versions'
/** The trail that contrib/audit keeps (docs/audit.md). */
export const TRAIL = '/audits'
/** Where a rule and a flow are kept, and their versions: one of them is in force, by the action every such resource has. */
export interface Holder {
  readonly resource: 'decision' | 'flow'
  readonly list: string
  readonly versions: string
  /** The field of a version that names what it is of, and the one that holds it. */
  readonly key: string
  readonly holds: 'table' | 'definition'
}
const HOLDERS: Readonly<Record<string, Holder>> = {
  decision: { resource: 'decision', list: RULES, versions: RULE_VERSIONS, key: 'decision_id', holds: 'table' },
  flow: { resource: 'flow', list: '/flows', versions: '/flow_versions', key: 'flow_id', holds: 'definition' },
}
export const holderOf = (resource: string): Holder | undefined => (Object.hasOwn(HOLDERS, resource) ? HOLDERS[resource] : undefined)
/** The holder that a page is of, by the list in its path. */
const holderAt = (path: string): Holder => (path.startsWith('/flow') ? HOLDERS['flow'] : HOLDERS['decision']) as Holder
/** The most versions that are read of a rule. */
const MOST = 200

/** A document that stands beside another; undefined when it is not there, or not for this person. */
async function beside(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Doc | undefined> {
  const read = await hm.get(path, { signal })
  return read.ok ? read.data : undefined
}

/** A rule, or a flow, with its versions, and the one in force. */
export interface RuleRead {
  readonly holder: Holder
  readonly rule: Doc
  /** Undefined when this person may not read them. */
  readonly versions?: readonly Version[]
  readonly active?: Version
  /** The versions that were in force once, as far as this person may know. */
  readonly left?: ReadonlySet<string>
  /** They may write another version. */
  readonly mayWrite?: true
  readonly createVersion?: Control<WriteMethod>
  /** What a version says of why it was made, as the documents have the field. */
  readonly reason?: FieldDoc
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
export function unreadOf({ holder: { resource, holds }, rule, active }: RuleRead, version?: Doc): 'unread' | 'unsure' | undefined {
  if (!isTold(rule, 'active_version_id') || !(resource === 'flow' || isTold(rule, 'resource') || isOfValues(active?.doc) || isOfValues(version))) return 'unsure'
  if (textOf(rule, 'active_version_id') === '') return undefined
  return active === undefined || !isTold(active.doc, holds) ? 'unread' : undefined
}

/** What a version would change once it is in force; or why this person cannot be shown it, as above and `unread-version` when it does not tell what it says. */
export function changeOfVersion(read: RuleRead, version: Doc): RuleChange | 'unread' | 'unsure' | 'unread-version' {
  const { resource: kind, holds } = read.holder
  if (!isTold(version, holds)) return 'unread-version'
  const resource = textOf(read.rule, 'resource')
  return unreadOf(read, version) ?? { ...(kind === 'flow' ? { flow: true } : {}), resource: resource === '' ? undefined : resource, before: read.active === undefined ? undefined : member(read.active.doc, holds), after: member(version, holds) }
}

async function withVersions(hm: Hypermedia, holder: Holder, rule: Doc, signal: AbortSignal): Promise<RuleRead> {
  const { versions: list, key } = holder
  const read = await hm.list(`${list}?${new URLSearchParams({ [key]: textOf(rule, 'id'), sort: '-created_at', limit: String(MOST) }).toString()}`, { pages: 1, signal })
  if (!read.ok) return { holder, rule }
  const versions = versionsOf(read.data.items, read.data.more !== undefined)
  const id = textOf(rule, 'active_version_id')
  const among = versions.find((version) => version.id === id)
  const doc = among === undefined && id !== '' ? await beside(hm, `${list}/${id}`, signal) : undefined
  const active = among ?? (doc === undefined ? undefined : { id, doc })
  const createVersion = createOf(read.data.controls)
  const reason = read.data.fields.find(({ name }) => name === 'reason')
  return { holder, rule, versions, ...(active === undefined ? {} : { active }), ...(createVersion === undefined ? {} : { mayWrite: true as const, createVersion }), ...(reason === undefined ? {} : { reason }) }
}

// `async`, as every read of a screen: a path the SDK refuses is a failed screen, not a throw in the effect.
/** `#trail` behind the path says that this person may read the trail. */
export async function readRule(hm: Hypermedia, address: string, signal: AbortSignal): Promise<Result<RuleRead>> {
  const [path = '', trail] = address.split('#')
  const read = await hm.get(path, { signal })
  if (!read.ok) return read
  const holder = holderAt(path)
  const [data, left] = await Promise.all([withVersions(hm, holder, read.data, signal), wereInForce(hm, holder.resource, trail !== undefined, textOf(read.data, 'id'))])
  return { ...read, data: { ...data, left } }
}

/** The page on which the values of a rule are changed, from the version in force, or from another one of it. */
export const editOfRule = (rule: string, from?: string): string => `${RULE_VERSIONS}/new?${new URLSearchParams({ decision_id: rule, ...(from === undefined ? {} : { from }) }).toString()}`

/** The page of a new version of a rule or of a flow, with what it is of chosen in it; from the one in force, or from another one of it. */
export const newVersionOf = ({ versions, key }: Holder, id: string, from?: string): string => `${versions}/new?${new URLSearchParams({ [key]: id, ...(from === undefined ? {} : { from }) }).toString()}`

/** Whether this person may change the values of a rule: they read the whole of what is in force, and may write a version. */
export const mayEdit = (read: RuleRead): boolean => read.holder.resource === 'decision' && read.mayWrite === true && read.active !== undefined && unreadOf(read) === undefined

/** A rule that is changed: the rule, and the versions that the change may have started from, as far as they can be read. */
export interface EditRead {
  readonly read: RuleRead
  readonly from: ReadonlyMap<string, Doc>
}

/** The path is that of the rule, or of the flow, with the ids of the versions it is changed from behind a `#`. */
export async function readEdit(hm: Hypermedia, address: string, signal: AbortSignal): Promise<Result<EditRead>> {
  const [path = '', ids = ''] = address.split('#')
  const read = await readRule(hm, path, signal)
  if (!read.ok) return read
  const { versions = [], active, holder: { versions: list, key, holds } } = read.data
  const known = new Map([...versions, ...(active === undefined ? [] : [active])].map(({ id, doc }) => [id, doc]))
  const missing = ids.split(',').filter((id) => id !== '' && !known.has(id))
  for (const [i, doc] of (await Promise.all(missing.map((id) => beside(hm, `${list}/${encodeURIComponent(id)}`, signal)))).entries()) {
    if (doc !== undefined && textOf(doc, key) === textOf(read.data.rule, 'id')) known.set(missing[i] ?? '', doc)
  }
  // (one that does not tell what it holds is nothing to begin from)
  return { ...read, data: { read: read.data, from: new Map([...known].filter(([, doc]) => isTold(doc, holds))) } }
}

/** What is in force of a rule by now, when it is another version than `was`: the rule and that version. Undefined when it is not, and when nobody can say. */
export async function inForceNow(hm: Hypermedia, { list, versions }: Holder, rule: string, was: string): Promise<{ readonly rule: Doc; readonly version: Doc } | undefined> {
  const signal = new AbortController().signal
  const now = await beside(hm, `${list}/${rule}`, signal).catch(() => undefined)
  const id = now === undefined ? '' : textOf(now, 'active_version_id')
  if (now === undefined || id === '' || id === was) return undefined
  const version = await beside(hm, `${versions}/${id}`, signal).catch(() => undefined)
  return version === undefined ? undefined : { rule: now, version }
}

/** How many of the newest versions are looked at for one that waits, each with the whole of its table; and how many activations for one that was left. */
const NEWEST = 50
const itemsOf = (page: Result<unknown>): readonly Doc[] => (page.ok && typeof page.data === 'object' && page.data !== null && 'items' in page.data && Array.isArray(page.data.items) ? (page.data.items as unknown[]).filter((one): one is Doc => typeof one === 'object' && one !== null) : [])

/** The versions that were in force once, by the trail of contrib/audit, for whoever may read it (`mayTrail`); of a rule, or of a flow, or of all of them. */
async function wereInForce(hm: Hypermedia, resource: Holder['resource'], mayTrail: boolean, record?: string): Promise<ReadonlySet<string>> {
  if (!mayTrail) return new Set()
  const read = await hm.json(`${TRAIL}?${new URLSearchParams({ resource, action: ACTIVATE, ...(record === undefined ? {} : { record_id: record }), sort: '-created_at', limit: String(MOST) }).toString()}`)
  return new Set(
    itemsOf(read).flatMap((entry) => {
      const changes = member(entry, 'changes')
      const pointer = typeof changes === 'object' && changes !== null ? member(changes, 'active_version_id') : undefined
      return Array.isArray(pointer) ? pointer.filter((id) => typeof id === 'string') : []
    }),
  )
}

/**
 * The ids of the rules that have a version which waits to be put in force; undefined when that cannot be read. The versions are read as plain JSON: nothing is
 * done with them here, and the service then asks no rule what may be.
 */
export async function waitingRules(hm: Hypermedia, mayTrail: boolean): Promise<ReadonlySet<string> | undefined> {
  const [rules, versions, left] = await Promise.all([hm.list(`${RULES}?limit=200`, { pages: 10 }), hm.json(`${RULE_VERSIONS}?${new URLSearchParams({ sort: '-created_at', limit: String(NEWEST) }).toString()}`), wereInForce(hm, 'decision', mayTrail)])
  if (!rules.ok || !versions.ok) return undefined
  const all = itemsOf(versions)
  return new Set(rules.data.items.filter((rule) => waitingOf(rule, all.filter((version) => textOf(version, 'decision_id') === textOf(rule, 'id')), left).length > 0).map((rule) => textOf(rule, 'id')))
}

/** How many tables are asked for at a time. */
const AT_A_TIME = 50

/**
 * The rule in force of each resource, by the resource: the whole table, or undefined where this person may not read it. The path is not asked for: it names the
 * read, for whoever keeps it (load.ts).
 */
export async function readInForce(hm: Hypermedia, _path: string, signal: AbortSignal): Promise<Result<ReadonlyMap<string, Doc | undefined>>> {
  const rules = await hm.list(`${RULES}?limit=200`, { pages: 10, signal })
  if (!rules.ok) return rules
  const active = new Map(rules.data.items.flatMap((rule) => (textOf(rule, 'resource') === '' || textOf(rule, 'active_version_id') === '' ? [] : [[textOf(rule, 'active_version_id'), textOf(rule, 'resource')] as const])))
  const [ids, tables] = [[...active.keys()], new Map<string, Doc>()]
  for (let from = 0; from < ids.length; from += AT_A_TIME) {
    const query = new URLSearchParams({ id_in: ids.slice(from, from + AT_A_TIME).join(','), limit: String(AT_A_TIME) })
    // (a page is cut by its size too: each goes on until there is no more)
    for (let next: string | undefined = ''; next !== undefined; ) {
      if (next !== '') query.set('cursor', next)
      const read = await hm.json(`${RULE_VERSIONS}?${query.toString()}`, { signal })
      if (!read.ok) return read
      for (const version of itemsOf(read)) tables.set(active.get(textOf(version, 'id')) ?? '', version)
      next = typeof read.data === 'object' && read.data !== null && 'next' in read.data && typeof read.data.next === 'string' && read.data.next !== '' && read.data.next !== next ? read.data.next : undefined
    }
  }
  return { ...rules, data: new Map([...active.values()].map((resource) => [resource, tables.get(resource)])) }
}

/** What the page that chooses a rule reads: the rule there is, when there is one, and the controls that make a rule and a version of one, for whoever may. */
export interface ChoiceRead {
  readonly rule?: RuleRead
  readonly makeRule?: Control<WriteMethod>
  /** What a rule is made with: its title and its description are somebody's to say. */
  readonly fields: readonly FieldDoc[]
  readonly makeVersion?: Control<WriteMethod>
}

/** The path is that of the rules, asked for the one of a resource, with `#trail` behind it as of `readRule`. */
export async function readChoice(hm: Hypermedia, address: string, signal: AbortSignal): Promise<Result<ChoiceRead>> {
  const [path = '', trail] = address.split('#')
  const [rules, versions] = await Promise.all([hm.list(path, { pages: 1, signal }), hm.list(`${RULE_VERSIONS}?limit=1`, { pages: 1, signal })])
  if (!rules.ok) return rules
  if (!versions.ok) return versions
  const [rule] = rules.data.items
  const read = rule === undefined ? undefined : await readRule(hm, `${RULES}/${textOf(rule, 'id')}${trail === undefined ? '' : `#${trail}`}`, signal)
  if (read?.ok === false) return read
  const [makeRule, makeVersion] = [createOf(rules.data.controls), createOf(versions.data.controls)]
  return { ...rules, data: { fields: rules.data.fields, ...(read === undefined ? {} : { rule: read.data }), ...(makeRule === undefined ? {} : { makeRule }), ...(makeVersion === undefined ? {} : { makeVersion }) } }
}

/** One version, and its rule when this person may read it. */
export async function readVersion(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<{ readonly version: Doc; readonly of?: RuleRead }>> {
  const read = await hm.get(path, { signal })
  if (!read.ok) return read
  const holder = holderAt(path)
  const rule = await beside(hm, link(read.data, holder.resource) ?? `${holder.list}/${textOf(read.data, holder.key)}`, signal)
  return { ...read, data: { version: read.data, ...(rule === undefined ? {} : { of: await withVersions(hm, holder, rule, signal) }) } }
}

/** The page of a rule, by its name or by what it rules, when this person may read the rules; undefined when there is none to show. */
export async function pathOfRule(hm: Hypermedia, of: { readonly name: string } | { readonly resource: string }, signal: AbortSignal): Promise<string | undefined> {
  const read = await hm.list(`${RULES}?${new URLSearchParams({ ...of, limit: '1' }).toString()}`, { pages: 1, signal })
  const [rule] = read.ok ? read.data.items : []
  return rule === undefined ? undefined : `${RULES}/${textOf(rule, 'id')}`
}

/** The path of the list of each resource, as the entry of the service has them, read once in a visit. */
export const pathsOf = perClient((hm: Hypermedia) => {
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

/** The records these requests are about, by the path of their list, of the lists that this person may open. */
export function recordsOf(requests: readonly Asked[], paths: ReadonlyMap<string, string>, lists: ReadonlySet<string>): Wanted {
  const ids = new Map<string, Set<string>>()
  for (const { resource, record } of requests) {
    const path = paths.get(resource)
    if (path !== undefined && record !== undefined && lists.has(path)) ids.set(path, (ids.get(path) ?? new Set<string>()).add(record))
  }
  return ids
}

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
  const holder = isActivate(asked.resource, nameOf(asked)) ? holderOf(asked.resource) : undefined
  const next = asked.input['active_version_id']
  const [version, rule] = typeof next !== 'string' || record === undefined || holder === undefined ? [] : await Promise.all([beside(hm, `${holder.versions}/${next}`, signal), withVersions(hm, holder, record, signal)])
  return { ...read, data: { asked, ...(record === undefined ? {} : { record }), ...(version === undefined ? {} : { version }), ...(rule === undefined ? {} : { rule }), ...(votes.ok ? { votes: votes.data } : {}) } }
}

/** The name of the action a request is for: an operation is its name and the name of its resource. */
export const nameOf = ({ operation, resource }: Pick<Asked, 'operation' | 'resource'>): string => (operation.endsWith(`_${resource}`) ? operation.slice(0, -resource.length - 1) : '')

/** What a list says of a version that a request would put in force. */
export interface VersionLine {
  readonly parent: string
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
  /** The versions of the rules and the flows they are about, by their ids, as far as this person may read them. */
  readonly versions: ReadonlyMap<string, VersionLine>
  /** There are more of each than were read. */
  readonly more: { readonly open: boolean; readonly over: boolean }
}

/** How many that are over are shown: they are looked up, not worked through. */
const LAST = 50

/** The versions of the rules and the flows that these requests are about, all of a kind read together. */
async function versionsIn(hm: Hypermedia, all: readonly Asked[], signal: AbortSignal): Promise<ReadonlyMap<string, VersionLine>> {
  const lines = await Promise.all(
    Object.values(HOLDERS).map(async ({ resource, versions, key }) => {
      const ids = [...new Set(all.flatMap((asked) => (asked.resource === resource && asked.record !== undefined && isActivate(resource, nameOf(asked)) ? [asked.record] : [])))]
      if (ids.length === 0) return []
      const read = await hm.list(`${versions}?${new URLSearchParams({ [`${key}_in`]: ids.join(','), sort: '-created_at', limit: String(MOST) }).toString()}`, { pages: 3, signal })
      if (!read.ok) return []
      return ids.flatMap((id) =>
        versionsOf(
          read.data.items.filter((doc) => textOf(doc, key) === id),
          read.data.more !== undefined,
        ).map((version) => [version.id, { parent: id, reason: textOf(version.doc, 'reason'), ...(version.number === undefined ? {} : { number: version.number }) }] as const),
      )
    }),
  )
  return new Map(lines.flat())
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
