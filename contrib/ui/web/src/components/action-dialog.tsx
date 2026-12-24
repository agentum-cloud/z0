// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one dialog of the actions, for a record and for a row of a list alike: it asks before an action that cannot be taken back by a press, and it says why
// one was not done, or that nobody knows, with what to do next. What was done is said by a toast (logic/run.ts).
import { type ReactNode, useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { giveBack } from '../lib/focus'
import { type Action, actionsOf, consequences, differences } from '../logic/actions'
import { versionOf } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { clip, fieldLabel, hasMember, words } from '../logic/fields'
import { useRefLabels } from '../logic/refs'
import { type Job, type Trouble, inDialog, runnerOf } from '../logic/run'
import { useLocation } from '../router'
import type { Doc, FieldDoc, Problem } from '../sdk'
import { FieldValue } from './field-value'
import { ProblemPanel } from './problem'
import { RelatedLinks } from './related-links'
import { Toasts } from './toasts'
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from './ui/alert-dialog'

/** The most characters of the name of a record in a title, and on a button. */
const IN_TITLE = 80
const ON_BUTTON = 24

/** The dialog and the toasts. They are the page's, not a screen's: a person who has gone on to another record still learns how the last action ended. */
export function ActionOutcomes() {
  const { jobs, arrive } = runnerOf(useHypermedia())
  const all = useSyncExternalStore(jobs.subscribe, jobs.get)
  const address = useLocation()
  useEffect(() => {
    arrive(address)
  }, [address, arrive])
  const job = inDialog(all)
  return (
    <>
      <output className="sr-only">{[...all.values()].some(({ phase }) => phase === 'run') ? t('action.running') : ''}</output>
      {job !== undefined && <ActionDialog key={`${job.key} ${job.phase}`} job={job} />}
      <Toasts />
    </>
  )
}

/** What the dialog says and offers. */
interface Saying {
  readonly title: string
  readonly body: ReactNode
  /** The word of the button that does nothing. */
  readonly away: string
  /** The button that does something, when there is something to do. */
  readonly next?: Next
}

interface Next {
  readonly label: string
  readonly removes: boolean
  readonly run: () => void
}

/** How long the button that does something takes no press: a dialog opens under the finger, and the second tap of a double tap comes within it. */
const UNREAD_MS = 500

/** The button that does something. It is there at once, and pale until the person can have seen what it does. */
function Yes({ next }: { next: Next }) {
  const [ready, setReady] = useState(false)
  useEffect(() => {
    const timer = setTimeout(() => {
      setReady(true)
    }, UNREAD_MS)
    return () => {
      clearTimeout(timer)
    }
  }, [])
  return (
    <AlertDialogAction
      variant={next.removes ? 'destructive' : 'default'}
      aria-disabled={!ready}
      className="transition-opacity aria-disabled:cursor-wait aria-disabled:opacity-40"
      onClick={(event) => {
        if (ready) next.run()
        else event.preventDefault() // (which keeps the dialog open)
      }}
    >
      <bdi>{next.label}</bdi>
    </AlertDialogAction>
  )
}

function ActionDialog({ job }: { job: Job }) {
  const runner = runnerOf(useHypermedia())
  const { title, body, away, next } = job.trouble === undefined ? asking(job, runner.go) : telling(job, job.trouble, runner)
  return (
    <AlertDialog
      open
      onOpenChange={() => {
        runner.dismiss(job)
      }}
    >
      <AlertDialogContent
        className="max-h-[calc(100dvh-2rem)] overflow-y-auto"
        onCloseAutoFocus={(event) => {
          event.preventDefault()
          giveBack(job.from)
        }}
      >
        <AlertDialogHeader className="min-w-0 place-items-start text-left">
          <AlertDialogTitle className="min-w-0 wrap-anywhere">
            <bdi>{title}</bdi>
          </AlertDialogTitle>
          <AlertDialogDescription asChild>
            <div className="flex w-full min-w-0 flex-col gap-3 wrap-anywhere">{body}</div>
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{away}</AlertDialogCancel>
          {next !== undefined && <Yes next={next} />}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

const verb = (action: Action, name: string): string => t('action.verb', { action: action.label, name: clip(name, ON_BUTTON) })

function asking(job: Job, go: (job: Job) => void): Saying {
  const { action, name, target } = job
  const dismiss = t('action.dismiss')
  return {
    title: t('action.ask', { action: action.label, name: clip(name, IN_TITLE) }),
    body: consequences(action, target.fields, target.doc).map((line) => <p key={line}>{line}</p>),
    // an action may be called "Cancel" too, and two buttons that begin with one word are a trap
    away: action.label === dismiss ? t('action.back') : dismiss,
    next: {
      label: verb(action, name),
      removes: action.removes,
      run: () => {
        go(job)
      },
    },
  }
}

function telling(job: Job, trouble: Trouble, { go, press }: ReturnType<typeof runnerOf>): Saying {
  const { action, target, from } = job
  const name = clip(job.name, IN_TITLE)
  const said = { action: action.label, name }
  const away = t('action.close')
  // the same press with its own key: what was done already is answered, and not done again
  const again = {
    label: t('problem.again'),
    removes: false,
    run: () => {
      go(job)
    },
  }
  const now = trouble.now === 'gone' ? undefined : trouble.now
  const different = trouble.now === undefined ? undefined : now === undefined ? <p>{t('trouble.gone')}</p> : <Different fields={target.fields} before={target.doc} now={now} />
  switch (trouble.kind) {
    case 'changed': {
      const offered = now === undefined ? undefined : actionsOf(now).find((one) => one.name === action.name)
      return {
        title: t('trouble.changed', { name }),
        away,
        body: (
          <>
            <p>{t('trouble.changed-why', said)}</p>
            {different ?? <p>{t('trouble.unknown-unread')}</p>}
            {now !== undefined && <p>{offered === undefined ? t('trouble.changed-over', said) : t('trouble.changed-again')}</p>}
          </>
        ),
        ...(now === undefined || offered === undefined
          ? {}
          : {
              next: {
                label: verb(offered, job.name),
                removes: offered.removes,
                run: () => {
                  press({ doc: now, fields: target.fields }, offered, from) // a new press, on the record as it is now: it is asked first when the action asks
                },
              },
            }),
      }
    }
    case 'unknown': {
      const same = now !== undefined && differences(target.fields, target.doc, now).length === 0
      const login = trouble.problem.status === 401 // the way to it, whatever the record says: without it each "try again" ends the same
      return {
        title: t('trouble.unknown'),
        away,
        next: again,
        body: (
          <>
            <p>{t('trouble.unknown-why', said)}</p>
            {same ? <p>{t(versionOf(now) === versionOf(target.doc) ? 'trouble.unknown-same' : 'trouble.unknown-unseen')}</p> : (different ?? (login ? null : <p>{t('trouble.unknown-unread')}</p>))}
            {login && <ProblemPanel problem={trouble.problem} />}
            <p>{t('trouble.unknown-again')}</p>
          </>
        ),
      }
    }
    case 'busy':
      return { title: t('trouble.not-done', said), away, next: again, body: <ProblemPanel problem={trouble.problem} /> }
    case 'sign-in':
      return { title: t('trouble.not-done', said), away, body: <ProblemPanel problem={trouble.problem} /> }
    case 'refused':
      return { title: t('trouble.not-done', said), away, body: <Refused problem={trouble.problem} doc={target.doc} /> }
  }
}

/** Why the service refused, in words for the person who asked; a refusal this page has no words for is said in the service's own (the text of a Hook is one). */
function Refused({ problem, doc }: { problem: Problem; doc: Doc }) {
  switch (problem.code) {
    case 'referenced':
      return (
        <>
          <p>{t('trouble.referenced')}</p>
          <RelatedLinks doc={doc} />
        </>
      )
    case 'last_owner':
      return <p>{t('trouble.last-owner')}</p>
    case 'not_found':
      return <p>{t('trouble.gone')}</p>
    case 'forbidden':
    case 'undetermined':
    case 'insufficient_scope':
      return (
        <>
          <p>{t('trouble.forbidden')}</p>
          {/* the key of a deny row is named for what the person has to do ("needs-two-approvals", docs/policy.md), so it is said in words */}
          {problem.row !== undefined && problem.row !== '' && <p>{t('trouble.rule', { rule: words(problem.row.replaceAll('-', '_')) })}</p>}
          {problem.scope !== undefined && <p>{t('trouble.scope', { scope: problem.scope })}</p>}
        </>
      )
    default:
      return <ProblemPanel problem={problem} />
  }
}

/** Each field that has another value now, as it was and as it is. */
function Different({ fields, before, now }: { fields: readonly FieldDoc[]; before: Doc; now: Doc }) {
  const labels = useRefLabels(fields, useMemo(() => [before, now], [before, now]))
  const changed = differences(fields, before, now)
  if (changed.length === 0) return <p>{t('trouble.different-none')}</p>
  return (
    <dl aria-label={t('trouble.different')} className="flex w-full flex-col divide-y rounded-md border text-foreground">
      {changed.map((field) => (
        <div key={field.name} className="flex min-w-0 flex-col gap-1 px-3 py-2">
          <dt className="font-medium">
            <bdi>{fieldLabel(field)}</bdi>
          </dt>
          {[before, now].map((doc, i) => (
            <dd key={i === 0 ? 'before' : 'now'} className="flex min-w-0 flex-wrap items-baseline gap-x-2">
              <span className="w-12 shrink-0 text-muted-foreground">{t(i === 0 ? 'trouble.was' : 'trouble.is')}</span>
              {hasMember(doc, field.name) ? <FieldValue field={field} doc={doc} labels={labels} /> : <span className="text-muted-foreground">{t('value.none')}</span>}
            </dd>
          ))}
        </div>
      ))}
    </dl>
  )
}
