// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one place an action runs, from a record or from a row of a list, and a form is sent. It begins with a press and with nothing else: no address, no
// hash and no step of the history leads here. It belongs to the page and not to the screen, so a person who goes on to another record still learns how it
// ended.
import { toast } from 'sonner'
import { t } from '../i18n'
import { giveBack } from '../lib/focus'
import { type Control, type Doc, type Draft, type Failure, type FieldDoc, type Hypermedia, type Problem, type Result, type WriteMethod, link, newDraft } from '../sdk'
import { type Action, actionsOf, isOwn, valueText } from './actions'
import { changesOf, note, versionOf } from './changes'
import { clip, fieldLabel, hasMember, isStamp, member, recordName } from './fields'
import { unreachable } from './load'
import { createStore, perClient } from './store'

/** A record as it is on screen; a row of a list has its fields in the document of the list. */
export interface Target {
  readonly doc: Doc
  readonly fields: readonly FieldDoc[]
}

/**
 * How it ended when it was not done, or when nobody can say:
 * - `changed`: somebody changed the record first;
 * - `unknown`: the answer was lost, or came from something that does not know;
 * - `busy`: nothing was done, and the same may be asked again;
 * - `sign-in`: the session has ended, or is not enough;
 * - `refused`: every other refusal.
 */
type TroubleKind = 'changed' | 'unknown' | 'busy' | 'sign-in' | 'refused'

export interface Trouble {
  readonly kind: TroubleKind
  readonly problem: Problem
  /** The faults of the body, by the JSON Pointer of the field. */
  readonly fields: Failure['fields']
  /** The record as it was read afterwards; `gone` when it is not there, absent when it was not or could not be read. */
  readonly now?: Doc | 'gone'
}

/** One write, and what is known of it. */
interface Sending {
  readonly control: Control<WriteMethod>
  readonly body: unknown
  readonly draft: Draft
  /** The person was asked, or had the form of it before them. */
  readonly confirmed: boolean
  /** The record it changes; a create has none. */
  readonly doc?: Doc | undefined
  /** How the try before ended, of the same draft. */
  readonly before?: Trouble | undefined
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
  /** Its Idempotency-Key: one for a press, and the same when a press whose answer was lost is tried again. */
  readonly draft: Draft
  readonly phase: 'ask' | 'run' | 'said'
  readonly trouble?: Trouble
  /** The button it was asked with. */
  readonly from: HTMLElement | undefined
}

function troubleKind(failure: Failure | undefined): TroubleKind {
  if (failure === undefined) return 'unknown'
  if (failure.kind === 'step-up' || failure.kind === 'unauthorized') return 'sign-in'
  const { code } = failure.problem
  if (failure.kind === 'conflict' || code === 'stale' || code === 'action_refused') return 'changed'
  if (code === 'timeout' || code === 'contention') return 'busy'
  // the service itself refuses with a 4xx; a 5xx (`outcome_unknown`, the page of a gateway) and an answer that cannot be read say nothing of the write
  return failure.status >= 400 && failure.status < 500 ? 'refused' : 'unknown'
}

/** The service says of a record that it is not there; a 404 with no such code is of something in front of it, and says nothing of the record. */
const GONE = 'not_found'

/** How long a toast stays: longer with "Restore" in it, which has to be read and reached. */
const TOAST_MS = 5_000
const RESTORE_MS = 12_000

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
  const changes = changesOf(hm)
  /** The last toast about each record, by its `self`. */
  const told = new Map<string, string | number>()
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
  function say({ key, action, name, target: { fields } }: Job, now: Doc | undefined): void {
    const restore = now === undefined ? undefined : actionsOf(now).find((one) => one.name === 'restore')
    const field = fields.find((one) => one.name === action.control.sets)
    // each has an id of its own: one given to a toast whose button was just pressed goes with it, a moment later and unread
    const before = told.get(key)
    if (before !== undefined) toast.dismiss(before) // (with no id it takes every toast away)
    told.set(key, toast.success(t(isOwn(action.name) ?`action.done-${action.name}` : 'action.done', { action: action.label, name: clip(name, 60) }), {
      duration: restore === undefined ? TOAST_MS : RESTORE_MS,
      description: now === undefined || field === undefined || !hasMember(now, field.name) ? undefined : t('action.now', { field: fieldLabel(field), value: valueText(field, now) }),
      action:
        now === undefined || restore === undefined
          ? undefined
          : {
              label: restore.label,
              onClick: () => {
                press({ doc: now, fields }, restore, undefined)
              },
            },
    }))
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

  /** The one place a write leaves this page, an action's and a form's, and where its answer becomes words. */
  async function write({ control, body, draft, confirmed, doc, before }: Sending): Promise<Ending> {
    let result: Result<Doc | undefined> | undefined
    try {
      result = await hm.run(control, body, draft, { confirmed })
    } catch {
      // no answer: the write may have been done before the connection was cut
    }
    if (result?.ok === true) {
      if (doc !== undefined) note(changes, doc, result.data)
      return { done: true, now: result.data }
    }
    // a "try again" that finds the session gone says nothing of the press whose answer was lost
    const kind = before?.kind === 'unknown' && troubleKind(result) === 'sign-in' ? 'unknown' : troubleKind(result)
    const problem = result?.problem ?? unreachable()
    if (doc !== undefined && problem.code === GONE) note(changes, doc, undefined)
    const now = doc !== undefined && (kind === 'changed' || kind === 'unknown') ? await readAgain(doc) : undefined
    return { done: false, trouble: { kind, problem, fields: result?.fields ?? new Map<string, never>(), ...(now === undefined ? {} : { now }) } }
  }

  /** What was made with a record and is in this one answer alone (the key of an API key): the members the record has not when it is read again. */
  async function showOnce(doc: Doc | undefined, fields: readonly FieldDoc[]): Promise<void> {
    if (doc === undefined) return
    const known = new Set(fields.map(({ name }) => name))
    const more = Object.keys(doc).flatMap((name): readonly (readonly [string, string])[] => {
      const value = member(doc, name)
      return typeof value === 'string' && !known.has(name) && !isStamp(name) ? [[name, value]] : []
    })
    if (more.length === 0) return
    const now = await readAgain(doc)
    const values = more.filter(([name]) => typeof now !== 'object' || !hasMember(now, name))
    if (values.length > 0) once.set({ name: recordName(fields, doc).text, values })
  }

  /** An action was done: the screens draw what the record is now, and the person is told. */
  function finish(job: Job, now: Doc | undefined): void {
    drop(job)
    say(job, now)
    giveBack(job.from)
    void showOnce(now, job.target.fields)
  }

  async function run(job: Job): Promise<void> {
    put({ ...job, phase: 'run' })
    // `confirmed` only when the person was asked: the SDK refuses a high-impact control without it
    const ending = await write({ control: job.action.control, body: undefined, draft: job.draft, confirmed: job.action.asks, doc: job.target.doc, before: job.trouble })
    if (ending.done) finish(job, ending.now)
    else put({ ...job, phase: 'said', trouble: ending.trouble })
  }

  /** A press of an action. While the one before is on its way for the same record, it is passed over. */
  function press(target: Target, action: Action, from: HTMLElement | undefined): void {
    const key = link(target.doc, 'self')
    if (key === undefined || jobs.get().get(key)?.phase === 'run') return
    const job: Job = { key, target, action, name: recordName(target.fields, target.doc).text, draft: newDraft(), phase: 'ask', from }
    if (action.asks) put(job)
    else void run(job)
  }

  return {
    jobs,
    once,
    press,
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
      if (job !== undefined) drop(job)
    },
  }
})
