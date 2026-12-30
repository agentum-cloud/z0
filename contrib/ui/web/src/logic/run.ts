// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one place an action runs, from a record or from a row of a list, and a form is sent. It begins with a press and with nothing else: no address, no
// hash and no step of the history leads here. It belongs to the page and not to the screen, so a person who goes on to another record still learns how it
// ended.
import { toast } from 'sonner'
import { t } from '../i18n'
import { giveBack } from '../lib/focus'
import { type Control, type Doc, type Failure, type FieldDoc, type Hypermedia, type Problem, type Result, type WriteMethod, link, newDraft, wasNotDone } from '../sdk'
import { type Action, actionsOf, isOwn, valueText } from './actions'
import { changesOf, note, versionOf } from './changes'
import { clip, fieldLabel, hasMember, isStamp, member, textOfName } from './fields'
import { displayProblem, unreachable } from './load'
import { nameOfRecord } from './names'
import { createStore, perClient } from './store'

/** A record as it is on screen; a row of a list has its fields in the document of the list. */
export interface Target {
  readonly doc: Doc
  readonly fields: readonly FieldDoc[]
  /** What the page calls it, when its own fields do not say it: "Quote, version 3". */
  readonly called?: string
}

/**
 * How it ended when it was not done, or when nobody can say:
 * - `changed`: somebody changed the record first;
 * - `unknown`: the answer was lost, or came from something that does not know, and the request had a key: the same request is safe to send again;
 * - `lost`: the same of a request that had none. Nobody will ever know, and sent again it may be done twice;
 * - `busy`: nothing was done, and the same may be asked again;
 * - `sign-in`: the session has ended, or is not enough;
 * - `refused`: every other refusal.
 *
 * "Done once at most" is said of `unknown` alone, and no `unknown` can be made without the key that keeps the promise.
 */
export type Trouble = Told & ({ readonly kind: 'changed' | 'lost' | 'busy' | 'sign-in' | 'refused' } | { readonly kind: 'unknown'; readonly key: string })

interface Told {
  /** A sign-in page or redirect can arrive even after the service received the write. */
  readonly signIn?: boolean
  readonly problem: Problem
  /** The faults of the body, by the JSON Pointer of the field. */
  readonly fields: Failure['fields']
  /** The record as it was read afterwards; `gone` when it is not there, absent when it was not or could not be read. */
  readonly now?: Doc | 'gone'
}

/** The request that was sent last, for as long as it is not done. */
export interface Sent {
  /** Its Idempotency-Key; undefined when it went with none, to a route that takes none. */
  readonly key: string | undefined
  /** The request as a text. */
  readonly request: string
  /** It may have been done: no answer has said how it ended. */
  readonly doubt: boolean
  /** It holds a secret or a file, which no storage may keep. */
  readonly hidden: boolean
  /** When it was sent, by the clock of the browser. */
  readonly at: number
}

const requestOf = (control: Control<WriteMethod>, body: unknown): string => JSON.stringify([control.method, control.href, control.headers ?? {}, body])

/** How long the service remembers a key (docs/hypermedia.md section 6). */
const REMEMBERED_MS = 24 * 3_600_000

function remembered(at: number): boolean {
  const age = Date.now() - at
  return age >= 0 && age < REMEMBERED_MS
}

/**
 * Whether what would be sent now is that request again, with a key the service still knows: with another body, or for another version of the record, it is
 * not. Nor is it when no body can be made of what was typed since, or when it had no key.
 */
export function isAgain({ key, request, at }: Sent, control: Control<WriteMethod>, body: () => unknown): boolean {
  try {
    return key !== undefined && remembered(at) && request === requestOf(control, body())
  } catch {
    return false
  }
}

/** One write, and what is known of it. */
interface Sending {
  readonly control: Control<WriteMethod>
  readonly body: unknown
  /** What this form or this press has sent before; `write` alone puts something in it. */
  readonly sent: { current?: Sent | undefined }
  /** The body holds a secret or a file. */
  readonly hidden?: boolean
  /** The person was asked, or had the form of it before them. */
  readonly confirmed: boolean
  /** The record it changes; a create has none. */
  readonly doc?: Doc | undefined
  /** It takes the record away: an answer with nothing in it says that the record is gone. */
  readonly removes?: boolean
}

type Ending = { readonly done: true; readonly now: Doc | undefined } | { readonly done: false; readonly trouble: Trouble }

/** What a service shows once, and of which record. */
interface Once {
  readonly name: string
  readonly values: readonly (readonly [name: string, value: string])[]
}

/** One press: what was asked of which record, and how far it is. */
export interface Job {
  /** The `self` link of the record: it has one job at a time. */
  readonly key: string
  readonly target: Target
  readonly action: Action
  /** What the record is called. */
  readonly name: string
  /** What was sent for this press: a "try again" is the same request. */
  readonly sent: Sending['sent']
  readonly phase: 'ask' | 'run' | 'said'
  readonly review?: 'checking' | 'changed'
  readonly address: string
  readonly trouble?: Trouble
  /** The button it was asked with. */
  readonly from: HTMLElement | undefined
}

/** Whether a problem is a refusal, whoever made it: of a try whose outcome nobody knows it says what is in the way of the next one. */
export const isRefusal = ({ status }: Problem): boolean => status >= 400 && status < 500

function troubleKind(failure: Failure | undefined): Exclude<Trouble['kind'], 'lost'> {
  if (failure === undefined) return 'unknown'
  const { code } = failure.problem
  if (code === 'timeout' || code === 'contention') return 'busy'
  if (!wasNotDone(failure)) return 'unknown'
  if (failure.kind === 'step-up' || failure.kind === 'unauthorized') return 'sign-in'
  return failure.kind === 'conflict' || code === 'stale' || code === 'action_refused' ? 'changed' : 'refused'
}

/** The service says of a record that it is not there; a 404 with no such code is of something in front of it, and says nothing of the record. */
const GONE = 'not_found'

/**
 * Whether a refusal says of the try before that it was not done either. The service looks for the key first, and answers one it knows with what was done
 * (docs/hypermedia.md section 6); what it judges after that, the version, the fields and the rules, it has judged because nothing was done. A sign-in, a
 * scope, a limit of something in front of it and a lack of time are refused before that, and say nothing.
 */
function knowsTheKey({ status, problem: { code } }: Failure): boolean {
  return ([400, 409, 412, 422].includes(status) && !['unreadable', 'contention', 'timeout', 'key_reused'].includes(code)) || [GONE, 'forbidden', 'undetermined'].includes(code)
}

/** How long a toast stays that only says what was done. */
const TOAST_MS = 5_000
/** One that a person has to read, or that has a button to be reached, stays until they put it away: the package counts on while the keyboard is on it. */
export const STAYS = { duration: Number.POSITIVE_INFINITY, closeButton: true } as const

/**
 * The one job the dialog of the page is about: a question that is open, which the answer about another record never takes the place of, or else the
 * answer that came first. The others wait for it to be put away.
 */
export function inDialog(jobs: ReadonlyMap<string, Job>): Job | undefined {
  const all = [...jobs.values()]
  return all.find(({ phase }) => phase === 'ask') ?? all.find(({ phase }) => phase === 'said')
}

export const runnerOf = perClient((hm: Hypermedia) => {
  const jobs = createStore<ReadonlyMap<string, Job>>(new Map())
  const once = createStore<Once | undefined>(undefined)
  /** The record of the action that was done last. */
  const done = createStore<Doc | undefined>(undefined)
  const changes = changesOf(hm)
  /** The last toast about each record, by its `self`. */
  const told = new Map<string, string | number>()
  /** The last one that offers a "Restore": it stays, so the next takes its place, and a person who deletes ten has one to put away. */
  let offers: string | number | undefined
  let at: string | undefined

  /** The jobs without that of this record. */
  const others = (job: Job) => {
    const next = new Map(jobs.get())
    next.delete(job.key)
    return next
  }
  const put = (job: Job) => {
    jobs.set(others(job).set(job.key, job)) // as the last: the jobs are in the order in which something became of them
  }
  const drop = (job: Job) => {
    jobs.set(others(job))
  }

  /**
   * Says what was done, with a restore when the answer has one. It is not called an undo: what was deleted with the record stays deleted. A toast about a
   * record takes the place of the one before, whose "Restore" is of an older version.
   */
  function say({ key, action, name, target }: Job, now: Doc | undefined): void {
    const { fields } = target
    if (action.says !== undefined) {
      toast.success(action.says.done, { duration: TOAST_MS })
      return
    }
    const restore = now === undefined ? undefined : actionsOf(now).find((one) => one.name === 'restore')
    const field = fields.find((one) => one.name === action.control.sets)
    // each has an id of its own: one given to a toast whose button was just pressed goes with it, a moment later and unread
    const before = told.get(key)
    if (before !== undefined) toast.dismiss(before) // (with no id it takes every toast away)
    if (restore !== undefined && offers !== undefined) toast.dismiss(offers)
    const id = toast.success(t(isOwn(action.name) ?`action.done-${action.name}` : 'action.done', { action: action.label, name: clip(name, 60) }), {
      ...(restore === undefined ? { duration: TOAST_MS } : STAYS),
      description: now === undefined || field === undefined || !hasMember(now, field.name) ? undefined : t('action.now', { field: fieldLabel(field), value: valueText(hm, field, now) }),
      action:
        now === undefined || restore === undefined
          ? undefined
          : {
              label: restore.label,
              onClick: () => {
                press({ ...target, doc: now }, restore, undefined)
              },
            },
    })
    told.set(key, id)
    if (restore !== undefined) offers = id
  }

  /** The record as it is now, for a person who has to know; undefined when it cannot be read. */
  async function readAgain(doc: Doc): Promise<Doc | 'gone' | undefined> {
    let read: Result<Doc>
    try {
      read = await hm.get(link(doc, 'self') ?? '')
    } catch {
      return undefined
    }
    if (!read.ok && read.problem.code !== GONE) return undefined
    const now = read.ok ? read.data : undefined
    if (now === undefined || versionOf(now) > versionOf(doc)) note(changes, doc, now)
    return now ?? 'gone'
  }

  /**
   * The one place a write leaves this page, an action's and a form's, and where its answer becomes words. It is also the one that knows the key: the same
   * request has the same one until the service says that it was done, however the tries before ended (a refusal is not kept under a key), and another body
   * has another. A control whose route takes no key goes with none, so each time it is another request.
   */
  async function write({ control, body, sent, hidden = false, confirmed, doc, removes = false }: Sending): Promise<Ending> {
    const request = requestOf(control, body)
    const keyed = control.idempotent !== false
    const before = keyed && sent.current?.request === request ? sent.current : undefined
    // Recheck on dispatch too. A still-open dialog can outlive the server's replay window.
    if (before?.doubt === true && !remembered(before.at)) {
      const read = doc === undefined ? undefined : await readAgain(doc)
      return { done: false, trouble: { kind: 'lost', problem: unreachable(), fields: new Map<string, never>(), ...(read === undefined ? {} : { now: read }) } }
    }
    const draft = newDraft(before?.key)
    const key = keyed ? draft.key : undefined
    const now = (doubt: boolean): Sent => ({ key, request, doubt, hidden, at: before?.at ?? Date.now() })
    sent.current = now(true)
    let result: Result<Doc | undefined> | undefined
    try {
      result = await hm.run(control, body, draft, { confirmed })
    } catch {
      // no answer: the write may have been done before the connection was cut
    }
    if (result?.ok === true) {
      sent.current = undefined
      if (doc === undefined) return { done: true, now: result.data }
      // the route of a module may answer with nothing (a 204): what became of the record is then read
      const read = result.data ?? (removes ? 'gone' : await readAgain(doc))
      const became = read === 'gone' ? undefined : read
      if (read !== undefined) note(changes, doc, became)
      return { done: true, now: became }
    }
    const kind = before?.doubt === true && !(result !== undefined && knowsTheKey(result)) ? 'unknown' : troubleKind(result)
    sent.current = now(kind === 'unknown')
    const problem = result === undefined ? unreachable() : displayProblem(result)
    if (doc !== undefined && problem.code === GONE) note(changes, doc, undefined)
    const read = doc !== undefined && (kind === 'changed' || kind === 'unknown') ? await readAgain(doc) : undefined
    const what: Told = { problem, signIn: result?.kind === 'unauthorized', fields: result?.fields ?? new Map<string, never>(), ...(read === undefined ? {} : { now: read }) }
    if (kind !== 'unknown') return { done: false, trouble: { ...what, kind } }
    return { done: false, trouble: key === undefined ? { ...what, kind: 'lost' } : { ...what, kind, key } }
  }

  /**
   * What was made with a record and is in this one answer alone (the key of an API key): the members the record has not when it is read again. One that
   * had this value before is none: the record has gone on since the answer, as a run of a flow does. By the value and not the name: a secret that is made
   * anew twice on one screen is shown twice.
   */
  async function showOnce(doc: Doc | undefined, fields: readonly FieldDoc[], before?: Doc): Promise<void> {
    if (doc === undefined) return
    const known = new Set(fields.map(({ name }) => name))
    const more = Object.keys(doc).flatMap((name): readonly (readonly [string, string])[] => {
      const value = member(doc, name)
      return typeof value === 'string' && !known.has(name) && !isStamp(name) && (before === undefined || member(before, name) !== value) ? [[name, value]] : []
    })
    if (more.length === 0) return
    const now = await readAgain(doc)
    const values = more.filter(([name]) => typeof now !== 'object' || !hasMember(now, name))
    if (values.length > 0) once.set({ name: textOfName(nameOfRecord(hm, fields, doc)), values })
  }

  /** An action was done: the screens draw what the record is now, and the person is told. */
  function finish(job: Job, now: Doc | undefined): void {
    drop(job)
    say(job, now)
    giveBack(job.from, job.key)
    if (job.action.makes === undefined) void showOnce(now, job.target.fields, job.target.doc)
    job.action.then?.()
    done.set(job.target.doc)
  }

  async function run(job: Job): Promise<void> {
    // `confirmed` only when the person was asked: the SDK refuses a high-impact control without it
    const { control, body, asks, removes, makes } = job.action
    // A retry with an uncertain result must keep its original key.
    if (job.action.current !== undefined && job.sent.current === undefined) {
      const checking: Job = { ...job, review: 'checking' }
      put(checking)
      const current = await job.action.current().catch(() => false)
      // Cancel or navigation during the read also cancels the write.
      if (jobs.get().get(job.key) !== checking) return
      if (!current) {
        put({ ...job, review: 'changed' })
        job.action.onFailure?.()
        return
      }
    }
    put({ ...job, phase: 'run' })
    const ending = await write({ control, body, sent: job.sent, confirmed: asks, removes, ...(makes === undefined ? { doc: job.target.doc } : {}) })
    if (ending.done) {
      finish(job, ending.now)
      return
    }
    const { trouble } = ending
    job.action.onFailure?.()
    if (job.action.ofScreen === true && trouble.kind === 'refused' && trouble.problem.code === 'forbidden') {
      // a rule may allow an act in one state of the record alone: when that is another one now, this is what the person has to know, and not that they may not
      const now = await readAgain(job.target.doc)
      if (typeof now === 'object' && versionOf(now) !== versionOf(job.target.doc)) {
        put({ ...job, phase: 'said', trouble: { ...trouble, kind: 'changed', now } })
        return
      }
    }
    put({ ...job, phase: 'said', trouble })
  }

  /** A press of an action. While the one before is on its way for the same record, it is passed over. */
  function press(target: Target, action: Action, from: HTMLElement | undefined): void {
    const key = link(target.doc, 'self')
    if (key === undefined || jobs.get().get(key)?.phase === 'run') return
    const job: Job = { key, address: window.location.pathname + window.location.search, target, action, name: action.says?.of ?? target.called ?? textOfName(nameOfRecord(hm, target.fields, target.doc)), sent: {}, phase: 'ask', from }
    if (action.asks) put(job)
    else void run(job)
  }

  /**
   * Opens again the dialog of an action whose form went with the page, when the page is there again: it asks, and sends nothing. Gives the fields of the
   * record when the action is not offered any more, or none when the record is not there; undefined when it is open, or when nobody could say.
   */
  async function resume(self: string, name: string): Promise<readonly FieldDoc[] | undefined> {
    const page = window.location.pathname
    let read: Result<Doc>
    try {
      read = await hm.get(self)
    } catch {
      return undefined
    }
    if (window.location.pathname !== page) return undefined // the person has gone on
    if (!read.ok) return [GONE, 'forbidden'].includes(read.problem.code) ? [] : undefined
    const { data: doc } = read
    const fields = doc._fields ?? []
    const action = actionsOf(doc).find((one) => one.name === name && one.fields.length > 0)
    if (action === undefined) return fields
    if (jobs.get().size === 0) press({ doc, fields }, action, undefined)
    return undefined
  }

  return {
    jobs,
    once,
    done,
    press,
    resume,
    write,
    finish,
    showOnce,
    /** The answer "yes" to what was asked, or "try again" for the same press. */
    go: (job: Job) => {
      void run(job)
    },
    /** Puts away what a dialog says; one that has gone on since stays. */
    dismiss: (job: Job) => {
      if (jobs.get().get(job.key) === job) drop(job)
    },
    /** The page is at this address. When it is another one, what the dialog asked or said at the one before goes with it. What is on its way goes on, and an answer that waited is told here. */
    arrive: (address: string) => {
      const job = at === undefined || at === address ? undefined : inDialog(jobs.get())
      at = address
      if (job !== undefined && job.address !== address) drop(job)
    },
  }
})
