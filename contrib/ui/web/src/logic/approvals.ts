// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What waits for a second person (docs/policy.md, "Approvals"). The document of a record says which changes others have to approve first (`_approvable`); a
// request names one of them, with the version of the record and the values it is about; others vote on it; and who asked then makes the change themselves, once,
// with the control that the votes give them. A request is a record of the service as any other, and this module reads one.
import { t } from '../i18n'
import { type Approvable, type Control, type Doc, type FieldDoc, type WriteMethod, canonicalJson, isWrite } from '../sdk'
import type { Action } from './actions'
import { isAgent, throughOf } from './actors'
import { versionOf } from './changes'
import { type Name, isTold, member, spaced, textOf, textOfName, words } from './fields'
import { HOLDS_VERSIONS } from './words'

/** The lists of the service that hold them: core's own, the same in every app. */
export const REQUESTS = '/approval_requests'
export const VOTES = '/approvals'

const DAY_MS = 24 * 3_600_000
/** How long a request is good for: a week, in which a colleague comes back. */
const GOOD_FOR_MS = 7 * DAY_MS

export interface Asked {
  readonly doc: Doc
  readonly id: string
  readonly operation: string
  readonly resource: string
  /** Undefined for what makes a record. */
  readonly record: string | undefined
  readonly version: number | undefined
  readonly input: Readonly<Record<string, unknown>>
  /** Whoever a vote does not count of: who asked, what they acted through, and who made what the input names. */
  readonly authors: readonly string[]
  readonly by: string
  readonly at: string
  readonly until: string
  readonly status: string
  /** Why it is asked, as whoever asked wrote it; empty where they wrote nothing, or this person may not read it. */
  readonly reason: string
  /** Its document has no reason, and does not tell that none was given: this person may not see it. */
  readonly isWhyOpen: boolean
  /** Something of it is hidden from this person: it is not empty, for a request has every part that it is made of. */
  readonly untold: boolean
}

/** What every request has, whatever it asks for. */
const PARTS = ['operation', 'resource', 'input', 'authors', 'status', 'expires_at']

export function askedOf(doc: Doc): Asked {
  const [input, authors, version, record] = [member(doc, 'input'), member(doc, 'authors'), member(doc, 'record_version'), textOf(doc, 'record_id')]
  return {
    doc,
    id: textOf(doc, 'id'),
    operation: textOf(doc, 'operation'),
    resource: textOf(doc, 'resource'),
    record: record === '' ? undefined : record,
    version: typeof version === 'number' ? version : undefined,
    input: typeof input === 'object' && input !== null && !Array.isArray(input) ? (input as Readonly<Record<string, unknown>>) : {},
    authors: Array.isArray(authors) ? authors.filter((one) => typeof one === 'string') : [],
    by: textOf(doc, 'created_by'),
    at: textOf(doc, 'created_at'),
    until: textOf(doc, 'expires_at'),
    status: textOf(doc, 'status'),
    reason: textOf(doc, 'reason'),
    isWhyOpen: !isTold(doc, 'reason'),
    untold: PARTS.some((name) => !isTold(doc, name)) || (record !== '' && !isTold(doc, 'record_version')),
  }
}

/** Whether a request can still be voted on and used: it is open, and its time is not over. */
export const isOpen = ({ status, until }: Asked, now = Date.now()): boolean => status === 'open' && Date.parse(until) > now

/** Whether an agent of this person asked. What an AI asks for waits for the yes of a person, and that may be theirs: it is not their own request. */
export const isOfMyAgent = ({ by, doc }: Asked, me: string): boolean => by === me && (throughOf(doc).length > 0 || isAgent(doc))

/** Why nobody may vote on a request any more; undefined while they may. */
export function overOf(asked: Asked, now = Date.now()): string | undefined {
  if (!isTold(asked.doc, 'status') || !isTold(asked.doc, 'expires_at')) return undefined
  if (asked.status === 'used') return t('approval.over-used')
  if (asked.status === 'cancelled') return t('approval.over-cancelled')
  return isOpen(asked, now) ? undefined : t('approval.over-late')
}

export interface Vote {
  readonly doc: Doc
  readonly by: string
  readonly at: string
  readonly approves: boolean
  readonly reason: string
  /** It is of an author, and does not count where the rule asks for somebody else. */
  readonly ofAuthor: boolean
}

export const voteOf = (doc: Doc): Vote => ({ doc, by: textOf(doc, 'created_by'), at: textOf(doc, 'created_at'), approves: member(doc, 'verdict') === 'approve', reason: textOf(doc, 'reason'), ofAuthor: member(doc, 'by_author') === true })

/** The versions of a rule or of a flow are put in force by the action every such resource has, which has words of its own. */
export const ACTIVATE = 'activate'
export const isActivate = (resource: string, name: string): boolean => name === ACTIVATE && HOLDS_VERSIONS.has(resource)

/** What z0 does to a record of any resource; every other operation is an action of the application, which has words of its own for it. */
export const OWN: readonly string[] = ['create', 'update', 'patch', 'delete', 'restore', 'erase']
/** What an action is called: z0's own by its word, and one of the application by its name, which is marked as a name when it is one of those words. */
export function calledAction(name: string): string {
  if (OWN.some((own) => own === name)) return t(`approval.do-${name}`)
  const said = words(name)
  return OWN.some((own) => t(`approval.do-${own}`) === said) ? `“${said}”` : said
}

/** What a request asks for, as a question: "Approve quote “Two tables”?", "Put a version of “Quotes” in force?". `called` is the name of the record; undefined while nobody can say it. */
export function questionOf({ resource, operation }: Pick<Asked, 'resource' | 'operation'>, name: string, called: Name | undefined): string {
  if (operation === '' || resource === '') return t('approval.question-unread')
  const one = spaced(resource)
  if (isActivate(resource, name)) return t('approval.question-version', { name: called !== undefined ? `“${textOfName(called)}”` : resource === 'decision' ? t('rule.one') : t('flow.one') })
  if (name === 'create') return t('approval.question-create', { one })
  const action = calledAction(name === '' ? operation : name)
  return called === undefined ? t('approval.question-unnamed', { action, one }) : t('approval.question', { action, record: thingOf(resource, called) })
}
/** A record inside a sentence: "quote “Two tables”", and "quote 1a2b3c4d" for one with no name. */
export const thingOf = (resource: string, { text, short }: Name): string => `${spaced(resource)} ${short ?? `“${text}”`}`

/** An edit is asked for by no screen yet, so that it waits is not said: nothing could be done about it here. */
const EDITS: ReadonlySet<string> = new Set(['patch', 'update'])
/** What of a record waits for the approval of others, and can be asked for here. */
export const waitsOf = (doc: Doc): readonly Approvable[] => (doc._approvable ?? []).filter(({ name }) => !EDITS.has(name))

/** The changes that a screen of their own calls by a word of a person: the acts on a run, and what takes the changed value of a setting away. */
const OF_ITS_OWN: Readonly<Record<string, string>> = { retry_flow_run: 'run.again', compensate_flow_run: 'run.undo', terminate_flow_run: 'run.end', pause_flow_run: 'run.pause', resume_flow_run: 'run.resume', delete_setting: 'setting.back' }
/** What a change that others have to approve is called where it is asked for. Its operation is its name and the name of its resource. */
export const labelOfWaiting = ({ name, operation }: Approvable): string => (Object.hasOwn(OF_ITS_OWN, operation) ? t(OF_ITS_OWN[operation] ?? '') : isActivate(operation.slice(name.length + 1), name) ? t('rule.activate') : calledAction(name))

/** The control that makes a record of a list, of the documents of that list. */
export function createOf(controls: Readonly<Record<string, Control>>): Control<WriteMethod> | undefined {
  const create = controls['create']
  return create !== undefined && isWrite(create) ? create : undefined
}

/** The name of the reason of a request in the form that asks for it: no field of an application begins so, and an action may take a `reason` of its own. */
const WHY = '$reason'
/** The button that asks others for their approval: it makes the request, with what the action takes when it takes something, and with why it is asked (`reason`, the field of a request), which is no part of that. `now` is when it was drawn, so that a second try is the same request. */
export function askAction(waits: Approvable, { create, doc, body, then, now, reason }: { reason: FieldDoc | undefined; create: Control<WriteMethod>; doc: Doc; body?: unknown; then: () => void; now: number }): Action {
  const label = labelOfWaiting(waits)
  const wrap = (given: unknown) => {
    const { [WHY]: why, ...input } = (given ?? {}) as Readonly<Record<string, unknown>>
    return { operation: waits.operation, record_id: textOf(doc, 'id'), input: body ?? input, expires_at: new Date(now + GOOD_FOR_MS).toISOString(), ...(typeof why === 'string' && why.trim() !== '' ? { reason: why.trim() } : {}) }
  }
  const fields: readonly FieldDoc[] = [...(body === undefined ? (waits.fields ?? []).filter((field) => field.readOnly !== true) : []), ...(reason === undefined ? [] : [{ ...reason, name: WHY, label: t('approval.why-ask'), description: t('approval.why-ask-about') }])]
  return {
    name: `ask-${waits.name}`,
    label: t('approval.ask'),
    control: create,
    fields,
    asks: fields.length > 0,
    removes: false,
    ...(fields.length > 0 ? {} : { body: wrap(undefined) }),
    says: { title: t('approval.ask'), yes: t('approval.ask'), done: t('approval.asked'), lines: [t('approval.ask-for', { action: label }), t('approval.ask-what')] },
    makes: { wrap, within: '/input' },
    then,
  }
}

/** Whether a request of this person is for this very change of the record as it is now. */
export const isFor = (asked: Asked, waits: Approvable, doc: Doc, body?: unknown): boolean =>
  asked.operation === waits.operation && asked.record === textOf(doc, 'id') && asked.version === versionOf(doc) && (body === undefined || canonicalJson(asked.input) === canonicalJson(body))

/** Where a request stands for a person, who is `me`: it waits for them, it is theirs, they can do nothing about it, or it is over for them. */
export type Standing = 'forYou' | 'yours' | 'others' | 'done'

/** `votes` are those on the request; `mayVote`, that the rules let this person vote; `isUnseen`, that they may not read the record it is about. */
export function standingOf(asked: Asked, me: string, { votes, mayVote, isUnseen }: { readonly votes: readonly Vote[]; readonly mayVote: boolean; readonly isUnseen: boolean }): Standing {
  if (!isOpen(asked)) return 'done'
  const ofMyAgent = isOfMyAgent(asked, me)
  if (asked.by === me && !ofMyAgent) return 'yours'
  if (votes.some((vote) => vote.by === me)) return 'done'
  return mayVote && !asked.untold && (ofMyAgent || !asked.authors.includes(me)) && !isUnseen ? 'forYou' : 'others' // (what they wrote themselves, or may not read, is not theirs to approve: its page says so)
}
