// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one dialog of the actions, for a record and for a row of a list alike: it asks before an action that cannot be taken back by a press, or for what the
// action takes, and it says why one was not done, or that nobody knows, with what to do next. What was done is said by a toast (logic/run.ts).
import { use, useEffect, useEffectEvent, useId, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { giveBack } from '../lib/focus'
import { type Action, actionsOf, useConsequences } from '../logic/actions'
import { useHypermedia } from '../logic/client'
import { PersonContext, draftOfAction, dropDraft, formOf } from '../logic/drafts'
import { clip, words } from '../logic/fields'
import type { Values } from '../logic/form'
import { type Job, type Trouble, inDialog, isRefusal, runnerOf } from '../logic/run'
import { leave, useLocation } from '../router'
import type { FieldDoc } from '../sdk'
import { CopyButton } from './copy-button'
import { AsItIsNow, Different } from './different'
import { Form } from './form'
import { LostText } from './lost-text'
import { ProblemPanel, SignInHere } from './problem'
import { Question, type Saying } from './question'
import { Refused } from './refused'
import { Bars, type Difference, DifferenceOf, useDifference } from './rule'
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
  const lines = useConsequences(job.action, job.target.fields, job.target.doc)
  const difference = useDifference(job.action.says?.change)
  return (
    <Question
      saying={job.trouble === undefined ? asking(job, runner.go, difference, lines) : telling(job, job.trouble, runner)}
      onAway={() => {
        runner.dismiss(job)
      }}
      onClosed={() => {
        giveBack(job.from, job.key)
      }}
    />
  )
}

/** An action that takes values: the form of them, in a dialog, over what will happen. */
function ActionFormDialog({ job }: { job: Job }) {
  const runner = runnerOf(useHypermedia())
  const { action, name, target } = job
  const lines = useConsequences(action, target.fields, target.doc)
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
          giveBack(job.from, job.key)
        }}
      >
        <DialogHeader className="min-w-0 text-left">
          <DialogTitle className="min-w-0 leading-snug wrap-anywhere">
            <bdi>{action.says?.title ?? t(action.control.high_impact === true ? 'action.ask' : 'action.verb', { action: action.label, name: clip(name, IN_TITLE) })}</bdi>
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
          step={action.label}
          makes={action.makes}
          away={action.label === dismiss ? t('action.back') : dismiss}
          inDialog
          onDone={(now) => {
            runner.finish(job, now)
          }}
          onAway={() => {
            runner.dismiss(job)
          }}
        >
          {lines.map((line) => (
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
              <CopyButton text={value} of={words(name)} />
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

const verb = (action: Action, name: string): string => action.says?.yes ?? t('action.verb', { action: action.label, name: clip(name, ON_BUTTON) })

function asking(job: Job, go: (job: Job) => void, difference: Difference | undefined, lines: readonly string[]): Saying {
  const { action, name } = job
  if (job.review === 'changed') return { title: t('review.changed'), body: <p>{t('review.look')}</p>, away: t('review.again') }
  const dismiss = t('action.dismiss')
  return {
    title: action.says?.title ?? t('action.ask', { action: action.label, name: clip(name, IN_TITLE) }),
    body: (
      <>
        {lines.map((line) => (
          <p key={line}>{line}</p>
        ))}
        {action.says?.change !== undefined && (difference === undefined ? <Bars /> : <DifferenceOf of={difference} />)}
      </>
    ),
    // an action may be called "Cancel" too, and two buttons that begin with one word are a trap
    away: action.label === dismiss ? t('action.back') : dismiss,
    next: {
      label: verb(action, name),
      removes: action.removes,
      waits: job.review === 'checking' || (action.says?.change !== undefined && difference?.shown.state !== 'shown'),
      run: () => {
        go(job)
      },
    },
  }
}

function telling(job: Job, trouble: Trouble, { go, press, dismiss }: ReturnType<typeof runnerOf>): Saying {
  const { action, target, from } = job
  const name = clip(job.name, IN_TITLE)
  const said = { action: action.label, name }
  const away = t('action.close')
  // the same press with its own key: what was done already is answered, and not done again
  const again = {
    label: action.says?.resend ?? t('problem.again'),
    removes: false,
    run: () => {
      go(job)
    },
  }
  const now = trouble.now === 'gone' ? undefined : trouble.now
  const asItIsNow = <AsItIsNow fields={target.fields} before={target.doc} now={trouble.now} />
  switch (trouble.kind) {
    case 'changed': {
      const { ofScreen, then } = action
      if (ofScreen === true) return { title: t('trouble.changed', { name }), away, body: <p>{t('trouble.changed-why', said)}</p>, ...(then === undefined ? {} : { next: { label: t('trouble.changed-look'), removes: false, run: () => { dismiss(job); then() } } }) }
      const offered = now === undefined ? undefined : actionsOf(now).find((one) => one.name === action.name)
      return {
        title: t('trouble.changed', { name }),
        away,
        body: (
          <>
            <p>{t('trouble.changed-why', said)}</p>
            {now === undefined ? asItIsNow : <Different fields={target.fields} before={target.doc} now={now} />}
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
                  press({ ...target, doc: now }, offered, from) // a new press, on the record as it is now: it is asked first when the action asks
                },
              },
            }),
      }
    }
    case 'unknown': {
      const refused = isRefusal(trouble.problem) // why, and the way to the login, whatever the record says: without it each "try again" ends the same
      return {
        title: t('trouble.unknown'),
        away,
        next: again,
        body: (
          <>
            <p>{t('trouble.unknown-why', said)}</p>
            {(trouble.now !== undefined || !refused) && asItIsNow}
            {refused && <ProblemPanel problem={trouble.problem} doubt />}
            {!refused && trouble.signIn && <SignInHere problem={trouble.problem} />}
            <p>{t('trouble.unknown-again')}</p>
          </>
        ),
      }
    }
    case 'lost': // it went with no key, so there is no button that sends it again
      return {
        title: t('trouble.unknown'),
        away,
        body: (
          <>
            <p>{t('trouble.unknown-why', said)}</p>
            {asItIsNow}
            {trouble.problem.code === 'insufficient_user_authentication' && <ProblemPanel problem={trouble.problem} doubt />}
            {trouble.signIn && <SignInHere problem={trouble.problem} />}
            <p>{t('trouble.lost-look')}</p>
          </>
        ),
      }
    case 'busy':
      return { title: t('trouble.not-done', said), away, next: again, body: <ProblemPanel problem={trouble.problem} /> }
    case 'sign-in':
      return { title: t('trouble.not-done', said), away, body: <ProblemPanel problem={trouble.problem} /> }
    case 'refused':
      return { title: t('trouble.not-done', said), away, body: <Refused problem={trouble.problem} doc={target.doc} action={action.label} /> }
  }
}
