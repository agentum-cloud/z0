// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one dialog of the actions, for a record and for a row of a list alike: it asks before an action that cannot be taken back by a press, or for what the
// action takes, and it says why one was not done, or that nobody knows, with what to do next. What was done is said by a toast (logic/run.ts).
import { use, useEffect, useEffectEvent, useId, useMemo, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { giveBack } from '../lib/focus'
import { type Action, actionsOf, consequences, differences } from '../logic/actions'
import { versionOf } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { PersonContext, draftOfAction, dropDraft, formOf } from '../logic/drafts'
import { clip, fieldLabel, hasMember, words } from '../logic/fields'
import type { Values } from '../logic/form'
import { useRefLabels } from '../logic/refs'
import { type Job, type Trouble, inDialog, isRefusal, runnerOf } from '../logic/run'
import { leave, useLocation } from '../router'
import type { Doc, FieldDoc } from '../sdk'
import { CopyButton } from './copy-button'
import { FieldValue } from './field-value'
import { Form } from './form'
import { LostText } from './lost-text'
import { ProblemPanel } from './problem'
import { Question, type Saying } from './question'
import { Refused } from './refused'
import { Toasts } from './toasts'
import { AlertDialog, AlertDialogAction, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from './ui/alert-dialog'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from './ui/dialog'
import { Input } from './ui/input'
import { Label } from './ui/label'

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
      {job !== undefined && (job.phase === 'ask' && job.action.fields.length > 0 ? <ActionFormDialog key={job.key} job={job} /> : <ActionDialog key={`${job.key} ${job.phase}`} job={job} />)}
      {job === undefined && <ShownOnce />}
      <LeftOpen />
      <Toasts />
    </>
  )
}

/**
 * What was typed in the dialog of an action when the page went (to the login, or to be loaded again). The page that comes back opens the dialog again, with
 * the text in it, and sends nothing; when the action is not offered any more it says so, and gives the text.
 */
function LeftOpen() {
  const { resume } = runnerOf(useHypermedia())
  const person = use(PersonContext)
  const [over, setOver] = useState<{ readonly action: string; readonly fields: readonly FieldDoc[]; readonly typed: Values }>()
  const open = useEffectEvent(() => {
    const kept = draftOfAction(person)
    if (kept === undefined) return
    void resume(kept.self, kept.action).then((fields) => {
      if (fields !== undefined && Object.keys(kept.typed).length > 0) setOver({ ...kept, fields })
    })
  })
  useEffect(() => {
    open()
  }, [])
  if (over === undefined) return null
  return (
    <Question
      saying={{ title: t('form.lost-action', { action: words(over.action) }), body: <LostText fields={over.fields} lost={over.typed} />, away: t('action.close') }}
      onAway={() => {
        dropDraft()
        setOver(undefined)
      }}
    />
  )
}

function ActionDialog({ job }: { job: Job }) {
  const runner = runnerOf(useHypermedia())
  return (
    <Question
      saying={job.trouble === undefined ? asking(job, runner.go) : telling(job, job.trouble, runner)}
      onAway={() => {
        runner.dismiss(job)
      }}
      onClosed={() => {
        giveBack(job.from)
      }}
    />
  )
}

/** An action that takes values: the form of them, in a dialog, over what will happen. */
function ActionFormDialog({ job }: { job: Job }) {
  const runner = runnerOf(useHypermedia())
  const { action, name, target } = job
  const dismiss = t('action.dismiss')
  return (
    <Dialog
      open
      onOpenChange={() => {
        leave(() => {
          runner.dismiss(job)
        })
      }}
    >
      <DialogContent
        showCloseButton={false}
        aria-describedby={undefined}
        className="max-h-[calc(100dvh-2rem)] overflow-y-auto"
        onCloseAutoFocus={(event) => {
          event.preventDefault()
          giveBack(job.from)
        }}
      >
        <DialogHeader className="min-w-0 text-left">
          <DialogTitle className="min-w-0 leading-snug wrap-anywhere">
            <bdi>{action.control.high_impact === true ? t('action.ask', { action: action.label, name: clip(name, IN_TITLE) }) : t('action.verb', { action: action.label, name: clip(name, IN_TITLE) })}</bdi>
          </DialogTitle>
        </DialogHeader>
        <Form
          draft={formOf(job.key, action.name)}
          operation="action"
          name={name}
          fields={action.fields}
          doc={target.doc}
          shown={target.fields}
          control={action.control}
          again={(now) => actionsOf(now).find((one) => one.name === action.name)?.control}
          word={verb(action, name)}
          away={action.label === dismiss ? t('action.back') : dismiss}
          inDialog
          onDone={(now) => {
            runner.finish(job, now)
          }}
          onAway={() => {
            runner.dismiss(job)
          }}
        >
          {consequences(action, target.fields, target.doc).map((line) => (
            <p key={line} className="text-sm wrap-anywhere text-muted-foreground">
              {line}
            </p>
          ))}
        </Form>
      </DialogContent>
    </Dialog>
  )
}

/** What a service shows once, such as a key it has made: it is on no page afterwards, so it is put away by the button that says so and by nothing else. */
function ShownOnce() {
  const { once } = runnerOf(useHypermedia())
  const shown = useSyncExternalStore(once.subscribe, once.get)
  const id = useId()
  if (shown === undefined) return null
  return (
    <AlertDialog open>
      <AlertDialogContent
        onEscapeKeyDown={(event) => {
          event.preventDefault()
        }}
      >
        <AlertDialogHeader className="min-w-0 place-items-start text-left">
          <AlertDialogTitle className="min-w-0 wrap-anywhere">
            <bdi>{t('once.title', { name: clip(shown.name, IN_TITLE) })}</bdi>
          </AlertDialogTitle>
          <AlertDialogDescription>{t('once.why')}</AlertDialogDescription>
        </AlertDialogHeader>
        {shown.values.map(([name, value]) => (
          <div key={name} className="flex min-w-0 flex-col gap-2">
            <Label htmlFor={`${id} ${name}`}>{words(name)}</Label>
            <div className="flex gap-2">
              <Input id={`${id} ${name}`} readOnly value={value} className="font-mono" />
              <CopyButton text={value} />
            </div>
          </div>
        ))}
        <AlertDialogFooter>
          <AlertDialogAction
            onClick={() => {
              once.set(undefined)
            }}
          >
            {t('once.kept')}
          </AlertDialogAction>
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
      const refused = isRefusal(trouble.problem) // why, and the way to the login, whatever the record says: without it each "try again" ends the same
      return {
        title: t('trouble.unknown'),
        away,
        next: again,
        body: (
          <>
            <p>{t('trouble.unknown-why', said)}</p>
            {same ? <p>{t(versionOf(now) === versionOf(target.doc) ? 'trouble.unknown-same' : 'trouble.unknown-unseen')}</p> : (different ?? (refused ? null : <p>{t('trouble.unknown-unread')}</p>))}
            {refused && <ProblemPanel problem={trouble.problem} doubt />}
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
