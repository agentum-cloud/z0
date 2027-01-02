// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The client of `application/vnd.z0+json` (docs/hypermedia.md): it follows links and runs controls, and builds no URL of its own.
import type { Draft } from './draft.ts'
import { type CollectionDoc, type Control, type Controls, type Doc, type FieldDoc, type WriteMethod, link } from './documents.ts'
import { canonicalJson, isRecord, parseJson } from './json.ts'
import { type Result, failure, isSignInResponse, success, unreadable, wasNotDone } from './result.ts'
import { type Near, nearOf } from './problem.ts'
import { type Transport, resolveHref } from './transport.ts'

const MEDIA_TYPE = 'application/vnd.z0+json'

/** Pages `list` reads at most when the caller does not say. */
export const DEFAULT_PAGE_CAP = 20

/** The most pages `list` may be asked to read. */
export const MAX_PAGES = 1000

const WRITE_METHODS: ReadonlySet<string> = new Set<WriteMethod>(['POST', 'PUT', 'PATCH', 'DELETE'])

/** A control that is no write was given to `run`: a document of another service, or a control typed loosely. */
export class UnsupportedMethodError extends Error {
  constructor(readonly method: string) {
    super(`run sends a POST, PUT, PATCH or DELETE control, not ${method}`)
    this.name = 'UnsupportedMethodError'
  }
}

/** A `high_impact` control was run before the person confirmed it: ask them first, then pass `confirmed: true`. */
export class HighImpactNotConfirmedError extends Error {
  constructor(readonly href: string) {
    super(`${href} is high impact: ask the person first, then run it with { confirmed: true }`)
    this.name = 'HighImpactNotConfirmedError'
  }
}

export interface CallOptions {
  readonly signal?: AbortSignal
}

export interface GetOptions extends CallOptions {
  /** The id of an `approval_request` of this caller: the document then has the control that its votes unlock, with the header that runs it. */
  readonly approval?: string
}

export interface ListOptions extends CallOptions {
  /** The most pages to read, a whole number from 1 to `MAX_PAGES`; the answer holds `more` when there were more. */
  readonly pages?: number
}

export interface RunOptions extends CallOptions {
  /** Set only after the person confirmed the change: `run` refuses a `high_impact` control without it. */
  readonly confirmed?: boolean
}

export interface Listing<R extends object = object> {
  readonly items: readonly Doc<R>[]
  readonly fields: readonly FieldDoc[]
  /** The controls of the first page: `create`, `search`. */
  readonly controls: Controls
  readonly pages: number
  /** The `next` link of the last page read, when the cap stopped the read before the end. */
  readonly more?: string
}

/** A file the service has stored and no record holds yet: its `id` is the value of the `file` field that takes it. */
export interface StoredFile {
  readonly id: string
  readonly name: string
  readonly size: number
  readonly content_type: string
}

/** One write of a batch: an operation of a resource, which the entry lists by its plural (`orders`). */
export interface BatchOperation {
  readonly resource: string
  /** `create`, `update`, `patch`, `delete`, `restore`, or the name of an action. */
  readonly op: string
  /** The record, but of a create; and the version of it that the operation expects. */
  readonly id?: string
  readonly if_match?: number
  readonly body?: object
  /** The approval request that this operation is the one run of. */
  readonly approval_request?: string
}

/** Either nothing is kept (`dry_run`), or the batch is done under the key of the draft. */
export type BatchOptions = CallOptions & ({ readonly dry_run: true; readonly draft?: never } | { readonly draft: Draft; readonly dry_run?: never })

export interface BatchResult {
  readonly op: string
  /** What the same operation alone would answer with. */
  readonly status: number
  /** The record as plain JSON, with no links and no controls; absent of a delete. */
  readonly record?: Readonly<Record<string, unknown>>
}

type Members = Readonly<Record<string, unknown>>

/** The table that `evaluate` computes: the one in force, a saved version, or one that is not saved, for whoever may save it. */
type Tried = { readonly version_id?: string; readonly table?: never } | { readonly version_id?: never; readonly table: Members }

/**
 * A request that is tried by a permission table, and not made. The record is as it is before the request: a stored one, or one that is made up, with every field
 * that the table reads. `new` is the body of the request: an `update` empties what it leaves out, a `patch` keeps it. `facts` say who asks, by the names of the
 * table (`$actor.id`, `$actor.owner`, `$request.kind`); without them it is the caller. A 400 lists in `problem.errors` all that the table reads and the body does
 * not say (`required`), and what it says and nothing reads (`not_read`).
 */
export type PermissionTrial = Tried & { readonly action: string; readonly new?: Members; readonly facts?: Members; readonly inputs?: never } & (
    | { readonly record_id: string; readonly record?: never }
    | { readonly record: Members; readonly record_id?: never }
    | { readonly action: 'create'; readonly record?: never; readonly record_id?: never }
  )

/** A table of values is tried on its inputs; one that has a type is given, and the others are computed. */
export type ValueTrial = Tried & { readonly inputs?: Members; readonly facts?: Members; readonly action?: never; readonly record?: never; readonly record_id?: never; readonly new?: never }

interface TrialAnswer {
  /** The key of the row that decided, or `default`, and its title when it has one. */
  readonly row: string
  readonly row_title?: string
  /** Absent for a table that is not saved. */
  readonly version_id?: string
}

/** What a permission table says of a request. `allow` says that the rules let it through: a check of the application, a value that is taken or a scope may refuse it still. */
export interface PermissionAnswer extends TrialAnswer {
  readonly effect: 'allow' | 'deny'
  /** Of a refusal that no deny row made: the allow row nearest, and which of its conditions are not met. */
  readonly near?: Near
  /** It passes once others have approved it. */
  readonly approvable?: true
  /** The record is in a state that the action does not start from, whatever the rules say. */
  readonly state?: { readonly field: string; readonly value: string | null; readonly from: readonly string[] }
  /** The fields that the table reads and the application fills in by itself at a write: the trial does not know what it would put there. */
  readonly hook_set?: readonly string[]
  /** The fields of the record that the subject sees. */
  readonly fields: readonly string[]
}

export interface ValueAnswer extends TrialAnswer {
  readonly outputs: Members
}

/** Asks what a table says, with nothing written (docs/policy-reference.md). `requiredOutputs`: the columns that an answer without which is none. */
interface Evaluate {
  (control: Control<WriteMethod>, body: PermissionTrial, options?: CallOptions): Promise<Result<PermissionAnswer>>
  (control: Control<WriteMethod>, body: ValueTrial, options?: CallOptions & { readonly requiredOutputs?: readonly string[] }): Promise<Result<ValueAnswer>>
}

export interface Hypermedia {
  /**
   * Send several writes as one: all of them are done or none is. The control is `batch` of the entry. With `dry_run` the service runs every check, says what it
   * would answer and keeps nothing. In a refusal `problem.errors` names the operation by its `index` and the place in its body by `field`. An operation of
   * high impact is not marked in the control: ask the person first. A batch of actions on outbox rows takes no key, so here it can be tried and not done: run
   * those one by one.
   */
  batch: (control: Control<WriteMethod>, operations: readonly BatchOperation[], options: BatchOptions) => Promise<Result<readonly BatchResult[]>>
  /** Try a rule, or a table of values, with the control `evaluate` of its decision: nothing is written. Older clients may not expose this method. */
  evaluate?: Evaluate
  /** Read the visible skipped starts for a record, newest first. */
  flowSkips: (control: Control<WriteMethod>, input: { readonly record_id: string }, options?: CallOptions) => Promise<Result<{ readonly items: readonly { readonly at: string; readonly reason: 'live_run' | 'unread' | 'not_matched' }[] }>>
  /** Read a saved flow version's requirements. The report is JSON, with no record envelope or write key. */
  requirements: (control: Control<WriteMethod>, options?: CallOptions) => Promise<Result<{ readonly requirements: readonly unknown[]; readonly next?: string }>>
  /** GET a document: the entry, a record or a collection page. `href` is a path the service gave. */
  get: <R extends object = object>(href: string, options?: GetOptions) => Promise<Result<Doc<R>>>
  /** GET a page of plain JSON that a document links to (the `catalogue` of the entry), which is no document of this type: what it is is the caller's to check. */
  json: (href: string, options?: CallOptions) => Promise<Result<unknown>>
  /** GET a collection and follow `next` until the end, the page cap, or a `next` already read. */
  list: <R extends object = object>(href: string, options?: ListOptions) => Promise<Result<Listing<R>>>
  /**
   * Run a write control: its method to its href, `Content-Type` of its `type`, every header it lists (`If-Match` of the version the
   * document it came from showed) and the `Idempotency-Key` of the draft; the SDK's own `Accept`, `Content-Type` and `Idempotency-Key` win
   * over a header of the control. A body is JSON; `undefined` sends none. An answer with no body (a 204) has `data` undefined.
   * A control with `idempotent: false` goes with no key, and once with a draft: a second `run` throws `SentOnceError`, unless the service refused the
   * first, which did nothing (`wasNotDone`).
   */
  run: <R extends object = object>(control: Control<WriteMethod>, body: unknown, draft: Draft, options?: RunOptions) => Promise<Result<Doc<R> | undefined>>
  /**
   * Send the bytes of a file to the control `upload_<field>` of a collection, under its own media type and the name `name`. It writes no record: a
   * create or a patch then names the file by its `id`, and the service deletes in the end a file that none does.
   */
  upload: (control: Control<WriteMethod>, file: Blob, name: string, options?: CallOptions) => Promise<Result<StoredFile>>
}

// The envelope is checked down to the members a screen reads without looking again (a link's `href`, a field's `name` and `type`, a control's
// `method` and `href`); the record's own members are the caller's to declare (`R`) and the service's to keep.
const isLink = (value: unknown): boolean => isRecord(value) && typeof value.href === 'string'
const isField = (value: unknown): boolean => isRecord(value) && typeof value.name === 'string' && typeof value.type === 'string'
const isFields = (value: unknown): boolean => Array.isArray(value) && value.every(isField)
const isControl = (value: unknown): boolean => isRecord(value) && typeof value.method === 'string' && typeof value.href === 'string' && (value.fields === undefined || isFields(value.fields))
const isApprovable = (value: unknown): boolean => isRecord(value) && typeof value.name === 'string' && typeof value.operation === 'string' && (value.fields === undefined || isFields(value.fields))
const isRefusedStep = (value: unknown): boolean => isRecord(value) && ['name', 'sets', 'decision', 'row'].every((member) => typeof value[member] === 'string') && (value.row_title === undefined || typeof value.row_title === 'string')
const isBatchResult = (value: unknown): value is BatchResult => isRecord(value) && typeof value.op === 'string' && typeof value.status === 'number' && (value.record === undefined || isRecord(value.record))
const isStoredFile =(value: unknown): value is StoredFile => isRecord(value) && ['id', 'name', 'content_type'].every((member) => typeof value[member] === 'string') && typeof value.size === 'number'
const allMembers = (value: unknown, ok: (member: unknown) => boolean): boolean => isRecord(value) && Object.values(value).every(ok)

function isDoc<R extends object>(value: unknown): value is Doc<R> {
  return (
    isRecord(value) &&
    allMembers(value._links, (l) => (Array.isArray(l) ? l.every(isLink) : isLink(l))) &&
    (value._fields === undefined || isFields(value._fields)) &&
    (value._controls === undefined || allMembers(value._controls, isControl)) &&
    (value._approvable === undefined || (Array.isArray(value._approvable) && value._approvable.every(isApprovable))) &&
    (value._refused === undefined || (Array.isArray(value._refused) && value._refused.every(isRefusedStep))) &&
    (value._embedded === undefined || allMembers(value._embedded, (e) => isDoc(e)))
  )
}

function isCollection<R extends object>(value: unknown): value is CollectionDoc<R> {
  return isDoc(value) && '_items' in value && Array.isArray(value._items) && value._items.every((item) => isDoc(item))
}

const each = (members: Readonly<Record<string, unknown>>, change: (member: unknown) => unknown) => Object.fromEntries(Object.entries(members).map(([name, member]) => [name, change(member)]))
const listed = (name: string) => (value: unknown): unknown => (isRecord(value) && value[name] === null ? { ...value, [name]: [] } : value)

/** A service up to v0.6 writes null for a list of no fields: it is an empty list, in every document of the answer. A member of a record stays as it is. */
function listsOf(value: unknown): unknown {
  const doc = listed('_fields')(value)
  if (!isRecord(doc)) return doc
  return {
    ...doc,
    ...(isRecord(doc._controls) ? { _controls: each(doc._controls, listed('fields')) } : {}),
    ...(isRecord(doc._embedded) ? { _embedded: each(doc._embedded, listsOf) } : {}),
    ...(Array.isArray(doc._items) ? { _items: doc._items.map(listsOf) } : {}),
  }
}

/** The answer of a call as a result: a refusal, a document the guard accepts, or `unreadable`. */
function settle<T>(response: Response, text: string, isT: (value: unknown) => value is T): Result<T> {
  if (isSignInResponse(response)) return unreadable(response)
  if (!response.ok) return failure(response, text) // an opaque redirect has no body: it ends in `unreadable`, which sees it
  let value: unknown
  try {
    value = listsOf(parseJson(text))
  } catch {
    return unreadable(response)
  }
  return isT(value) ? success(response, value) : unreadable(response)
}

export interface HypermediaOptions {
  /** Called once for every call the service answered with a 401 that is no step-up: no session, or one that ended. Send the person to sign in. */
  readonly onUnauthorized?: () => void
}

const isText = (value: unknown): value is string => typeof value === 'string'
const isTexts = (value: unknown): boolean => Array.isArray(value) && value.every(isText)
const isState = (value: unknown): boolean => value === undefined || (isRecord(value) && isText(value.field) && (value.value === null || isText(value.value)) && isTexts(value.from))

/** Whether an answer is one of this trial: of its table, and of the kind that was asked for. */
function isAnswerTo(body: PermissionTrial | ValueTrial, required: readonly string[], v: unknown): boolean {
  if (!isRecord(v) || !isText(v.row) || v.row === '' || (body.version_id !== undefined && v.version_id !== body.version_id) || (body.table !== undefined && v.version_id !== undefined)) return false
  if (body.action !== undefined) return !('outputs' in v) && (v.effect === 'allow' || v.effect === 'deny') && isTexts(v.fields) && isState(v.state) && (v.near === undefined || nearOf(v.near) !== undefined)
  const { outputs } = v
  if ('effect' in v || !isRecord(outputs)) return false
  const count = Object.keys(outputs).length
  return count > 0 && count <= 16 && required.every((name) => Object.hasOwn(outputs, name))
}

export function createHypermedia(transport: Transport, hooks: HypermediaOptions = {}): Hypermedia {
  /** The one place every answer passes: a call that found the person signed out says so, whoever made it. */
  const seen = <T>(result: Result<T>): Result<T> => {
    if (!result.ok && result.kind === 'unauthorized') hooks.onUnauthorized?.()
    return result
  }

  /** `url` comes from `resolveHref`: the one place an href of a document is put behind the base. */
  async function send(method: string, url: string, headers: Headers, body: string | Blob | undefined, options: CallOptions): Promise<{ response: Response; text: string }> {
    const init: RequestInit = { method, headers }
    if (body !== undefined) init.body = body
    if (options.signal !== undefined) init.signal = options.signal
    const response = await transport.fetch(url, init)
    return { response, text: await response.text() }
  }

  const get: Hypermedia['get'] = async <R extends object>(href: string, options: GetOptions = {}) => {
    const headers = new Headers({ Accept: MEDIA_TYPE })
    if (options.approval !== undefined) headers.set('Approval-Request', options.approval)
    const { response, text } = await send('GET', resolveHref(transport.baseUrl, href), headers, undefined, options)
    return settle(response, text, isDoc<R>)
  }

  const json: Hypermedia['json'] = async (href, options = {}) => {
    const { response, text } = await send('GET', resolveHref(transport.baseUrl, href), new Headers({ Accept: 'application/json' }), undefined, options)
    return settle(response, text, (value): value is unknown => value !== undefined)
  }

  const list: Hypermedia['list'] = async <R extends object>(href: string, options: ListOptions = {}): Promise<Result<Listing<R>>> => {
    const cap = options.pages ?? DEFAULT_PAGE_CAP
    if (!Number.isInteger(cap) || cap < 1 || cap > MAX_PAGES) throw new RangeError(`pages is a whole number from 1 to ${String(MAX_PAGES)}, not ${String(cap)}`)
    const items: Doc<R>[] = []
    const read = new Set<string>()
    let fields: readonly FieldDoc[] = []
    let controls: Controls = {}
    let next: string | undefined = href
    let pages = 0
    while (next !== undefined && pages < cap && !read.has(next)) {
      read.add(next)
      const { response, text } = await send('GET', resolveHref(transport.baseUrl, next), new Headers({ Accept: MEDIA_TYPE }), undefined, options)
      const page = settle(response, text, isCollection<R>)
      if (!page.ok) return page
      if (pages === 0) {
        fields = page.data._fields ?? []
        controls = page.data._controls ?? {}
      }
      items.push(...page.data._items)
      next = link(page.data, 'next')
      pages++
    }
    const more = next !== undefined && !read.has(next) ? next : undefined // a `next` already read is a loop of the service, not more
    return { ok: true, status: 200, replayed: false, data: { items, fields, controls, pages, ...(more === undefined ? {} : { more }) } }
  }

  const run: Hypermedia['run'] = async <R extends object>(control: Control<WriteMethod>, body: unknown, draft: Draft, options: RunOptions = {}): Promise<Result<Doc<R> | undefined>> => {
    if (!WRITE_METHODS.has(control.method)) throw new UnsupportedMethodError(control.method)
    if (control.high_impact === true && options.confirmed !== true) throw new HighImpactNotConfirmedError(control.href)
    const url = resolveHref(transport.baseUrl, control.href) // before the draft is bound: a refused href leaves the draft as it was
    const text = body === undefined ? undefined : JSON.stringify(body)
    const keyed = control.idempotent !== false
    draft.bind(`${control.method} ${control.href} ${body === undefined ? '' : canonicalJson(body)}`, keyed)
    // The control's headers first, then the SDK's own: a header of the control never replaces the key of the draft or the media types.
    const headers = new Headers(control.headers)
    headers.set('Accept', MEDIA_TYPE)
    if (keyed) headers.set('Idempotency-Key', draft.key)
    else headers.delete('Idempotency-Key')
    if (text !== undefined && control.type !== undefined) headers.set('Content-Type', control.type)
    else headers.delete('Content-Type')
    const { response, text: answer } = await send(control.method, url, headers, text, options)
    if (response.ok && !isSignInResponse(response) && answer === '') return success(response, undefined)
    const result = settle(response, answer, isDoc<R>)
    if (!keyed && !result.ok && wasNotDone(result)) draft.free()
    return result
  }

  const batch: Hypermedia['batch'] = async (control, operations, options) => {
    // (a program with no types may leave out both, or say 'true': it would be done, and with no key)
    const { dry_run: dry, draft }: { readonly dry_run?: unknown; readonly draft?: Draft } = options
    if (dry === undefined ? draft === undefined : dry !== true || draft !== undefined) throw new TypeError('a batch takes either dry_run: true or a draft')
    if (control.method !== 'POST') throw new UnsupportedMethodError(control.method)
    const url = resolveHref(transport.baseUrl, control.href)
    const body = { ...(dry === true ? { dry_run: true } : {}), operations }
    const headers = new Headers(control.headers)
    headers.set('Accept', 'application/json')
    headers.set('Content-Type', 'application/json')
    headers.delete('Idempotency-Key')
    if (draft !== undefined) {
      draft.bind(`${control.method} ${control.href} ${canonicalJson(body)}`, true)
      headers.set('Idempotency-Key', draft.key)
    }
    const { response, text } = await send('POST', url, headers, JSON.stringify(body), options)
    // (an answer that does not say it was a dry run is of a batch that may have been done, and one that speaks of other operations is of no batch of ours)
    const isAnswer = (value: unknown): value is { readonly results: readonly BatchResult[] } =>
      isRecord(value) && (dry === true ? value.dry_run === true : value.dry_run === undefined || value.dry_run === false) &&
      Array.isArray(value.results) && value.results.length === operations.length && value.results.every((one, i) => isBatchResult(one) && one.op === operations[i]?.op && one.status >= 200 && one.status < 300)
    const answer = settle(response, text, isAnswer)
    return answer.ok ? { ...answer, data: answer.data.results } : answer
  }

  const upload: Hypermedia['upload'] = async (control, file, name, options = {}) => {
    const url = resolveHref(transport.baseUrl, control.href)
    const headers = new Headers(control.headers)
    headers.set('Accept', 'application/json')
    headers.set('Content-Type', file.type)
    headers.set('Content-Disposition', `attachment; filename*=UTF-8''${encodeURIComponent(name).replace(/['()*]/g, (c) => `%${c.charCodeAt(0).toString(16)}`)}`) // (RFC 8187)
    const { response, text } = await send(control.method, url, headers, file, options)
    return settle(response, text, isStoredFile)
  }

  async function evaluate(control: Control<WriteMethod>, body: PermissionTrial, options?: CallOptions): Promise<Result<PermissionAnswer>>
  async function evaluate(control: Control<WriteMethod>, body: ValueTrial, options?: CallOptions & { readonly requiredOutputs?: readonly string[] }): Promise<Result<ValueAnswer>>
  async function evaluate(control: Control<WriteMethod>, body: PermissionTrial | ValueTrial, options: CallOptions & { readonly requiredOutputs?: readonly string[] } = {}): Promise<Result<PermissionAnswer | ValueAnswer>> {
    if (control.method !== 'POST' || control.high_impact === true || !/\/decisions\/[^/?#]+\/evaluate$/.test(control.href)) throw new UnsupportedMethodError(control.method)
    const headers = new Headers({ Accept: 'application/json', 'Content-Type': 'application/json' })
    const { response, text } = await send('POST', resolveHref(transport.baseUrl, control.href), headers, JSON.stringify(body), options)
    return seen(settle(response, text, (v): v is PermissionAnswer | ValueAnswer => isAnswerTo(body, options.requiredOutputs ?? [], v)))
  }

  return {
    get: async <R extends object>(href: string, call?: GetOptions) => seen(await get<R>(href, call)),
    evaluate,
    batch: async (control, operations, call) => seen(await batch(control, operations, call)),
    previewFlow: async (control, input, call = {}) => {
      const id = /\/flow_versions\/([^/?#]+)\/preview$/.exec(control.href)?.[1]
      if (control.method !== 'POST' || control.high_impact === true || id === undefined) throw new UnsupportedMethodError(control.method)
      const headers = new Headers({ Accept: 'application/json', 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
      const { response, text } = await send('POST', resolveHref(transport.baseUrl, control.href), headers, JSON.stringify(input), call)
      const step = (s: unknown) => isRecord(s) && isText(s.step_id) && isText(s.status) &&
        ['not_evaluated', 'computed', 'skipped', 'ended', 'would_call', 'blocked', 'waiting'].includes(s.status) &&
        (s.status !== 'would_call' || (isText(s.operationId) && isRecord(s.parameters) && isRecord(s.requestBody))) &&
        (s.status !== 'computed' || isRecord(s.outputs)) &&
        [s.field, s.code, s.delay, s.operationId].every((v) => v === undefined || isText(v)) &&
        [s.outputs, s.wait, s.requestBody, s.parameters].every((v) => v === undefined || isRecord(v)) &&
        (s.sources === undefined || (Array.isArray(s.sources) && s.sources.every((v) => isRecord(v) && isText(v.field) && isTexts(v.reads))))
      return seen(settle(response, text, (v): v is import('./preview.ts').FlowPreview =>
        isRecord(v) && v.version_id === id && isText(v.at) && v.effects_sent === 0 && typeof v.complete === 'boolean' &&
        isText(v.trigger) && ['matched', 'not_matched', 'assumed', 'unknown'].includes(v.trigger) &&
        (v.source === undefined || v.source === 'sample' || v.source === 'current') && (v.old === undefined || v.old === 'sample') &&
        (v.field === undefined || isText(v.field)) && (v.code === undefined || isText(v.code)) && Array.isArray(v.steps) && v.steps.every(step)))
    },
    flowSkips: async (control, input, call = {}) => {
      if (control.method !== 'POST' || control.high_impact === true || !/\/flow_versions\/[^/?#]+\/skips$/.test(control.href)) throw new UnsupportedMethodError(control.method)
      const headers = new Headers({ Accept: 'application/json', 'Content-Type': 'application/json' })
      const { response, text } = await send('POST', resolveHref(transport.baseUrl, control.href), headers, JSON.stringify({ record_id: input.record_id }), call)
      return seen(settle(response, text, (value): value is { items: { at: string; reason: 'live_run' | 'unread' | 'not_matched' }[] } => isRecord(value) && Array.isArray(value.items) && value.items.every((item: unknown) => isRecord(item) && typeof item.at === 'string' && (item.reason === 'live_run' || item.reason === 'unread' || item.reason === 'not_matched'))))
    },
    requirements: async (control, call = {}) => {
      if (control.method !== 'POST' || control.high_impact === true || !/\/flow_versions\/[^/?#]+\/requirements$/.test(control.href)) throw new UnsupportedMethodError(control.method)
      const headers = new Headers({ Accept: 'application/json', 'Content-Type': 'application/json' })
      const { response, text } = await send('POST', resolveHref(transport.baseUrl, control.href), headers, '{}', call)
      return seen(settle(response, text, (value): value is { requirements: unknown[]; next?: string } => isRecord(value) && Array.isArray(value.requirements) && (value.next === undefined || typeof value.next === 'string')))
    },
    json: async (href: string, call?: CallOptions) => seen(await json(href, call)),
    list: async <R extends object>(href: string, call?: ListOptions) => seen(await list<R>(href, call)),
    run: async <R extends object>(control: Control<WriteMethod>, body: unknown, draft: Draft, call?: RunOptions) => seen(await run<R>(control, body, draft, call)),
    upload: async (control: Control<WriteMethod>, file: Blob, name: string, call?: CallOptions) => seen(await upload(control, file, name, call)),
  }
}
