// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The form of a record: a new one, an edit, and what an action takes. What it asks is read from the documents (logic/form.ts), it is sent by the one
// place that writes (logic/run.ts), and what was typed in it is never lost without a word: not when somebody else changed the record, not when the session
// or the connection ended, not by a wrong press.
import { LoaderCircle } from 'lucide-react'
import { type ComponentProps, type ReactNode, use, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { toast } from 'sonner'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useIsMobile } from '../lib/use-mobile'
import { differences } from '../logic/actions'
import { useHypermedia } from '../logic/client'
import { type Draft, PersonContext, type Sent, draftOf, dropDraft, keepDraft } from '../logic/drafts'
import { clip, fieldLabel } from '../logic/fields'
import { type Held, type Operation, type Values, bodyOf, changedIn, join, placed, resolverOf, slotsOf, valuesOf } from '../logic/form'
import { runnerOf } from '../logic/run'
import { guardLeaving } from '../router'
import { type Control, type Doc, type FieldDoc, type WriteMethod, link, newDraft } from '../sdk'
import { type Clash, FormField } from './form-field'
import { type FormNotice, NoticeOfForm, keepsWhatWasTyped } from './form-notice'
import { Question, UNREAD, useCanBeRead } from './question'
import { Button } from './ui/button'
import { FieldGroup } from './ui/field'

interface FormProps {
  /** What the draft of this form is kept under: another form has another. */
  draft: string
  operation: Operation
  /** What the record is called; nothing for a new one. */
  name?: string
  /** What the form asks. */
  fields: readonly FieldDoc[]
  /** The record that is changed, and every field it is shown with. */
  doc?: Doc
  shown?: readonly FieldDoc[]
  control: Control<WriteMethod>
  /** The same control of the record as it is now, after somebody else has changed it; undefined when it is not offered any more. */
  again?: (now: Doc) => Control<WriteMethod> | undefined
  /** The button that sends it, and the one that sends it and begins the next (of a new record). */
  word: string
  another?: string
  /** The button that puts it away. */
  away: string
  inDialog?: boolean
  /** It was done: `more` when the person goes on with another one. */
  onDone: (now: Doc | undefined, more: boolean) => void
  onAway: () => void
  /** What is said before anything is asked. */
  children?: ReactNode
}

/** The foot of the page, where the buttons stay in reach however long the form is (as those of a record on a phone, components/actions.tsx). */
const FOOT = 'max-w-none! sticky bottom-0 z-10 -mx-4 -mb-4 border-t bg-background px-4 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] md:-mx-6 md:-mb-6 md:px-6'

interface SendButtonProps extends Pick<ComponentProps<typeof Button>, 'size' | 'variant' | 'className' | 'children' | 'aria-label'> {
  /** It takes no press: the form is on its way, or has only just opened, or is not offered any more. */
  waits: boolean
  onSend: () => void
}

function SendButton({ waits, onSend, className, ...rest }: SendButtonProps) {
  return (
    <Button
      {...rest}
      type="button"
      aria-disabled={waits}
      className={cn(UNREAD, className)}
      // the focus stays in the field: were it left now, a fault would be written under it and the button would move away under the press
      onMouseDown={(event) => {
        event.preventDefault()
      }}
      onClick={(event) => {
        if (event.detail < 2) onSend()
      }}
    />
  )
}

const clashesOf =(theirs: Values, mine: Values): Readonly<Record<string, Clash>> => Object.fromEntries(Object.entries(theirs).map(([name, held]) => [name, { theirs: held, mine: mine[name] ?? '' }]))

export function Form({ draft, operation, name = '', fields, doc, shown = fields, control, again, word, another, away, inDialog = false, onDone, onAway, children }: FormProps) {
  const runner = runnerOf(useHypermedia())
  const person = use(PersonContext)
  const phone = useIsMobile()
  const read = useCanBeRead()
  const ready = read || !inDialog // a dialog opens under the finger that asked for it

  /** The record and the control the form is of now: another version after somebody else has changed it, and no control once it is not offered. */
  const [at, setAt] = useState<{ readonly doc: Doc | undefined; readonly control: Control<WriteMethod> | undefined }>({ doc, control })
  const slots = useMemo(() => slotsOf(operation, fields, at.doc, at.control?.writable), [operation, fields, at])
  const [start] = useState((): { readonly first: Values; readonly values: Values; readonly theirs: Values; readonly kept?: Draft } => {
    const first = valuesOf(slots, doc)
    const kept = draftOf(person, draft)
    const joined = kept === undefined ? undefined : join(slots, { ...first, ...kept.first }, { ...first, ...kept.now }, first)
    // (a draft that says nothing which the record does not hold is none)
    if (kept === undefined || joined === undefined || (changedIn(slots, first, joined.values).length === 0 && kept.left.length === 0)) return { first, values: first, theirs: {} }
    return { first, ...joined, kept }
  })
  const [first, setFirst] = useState<Values>(start.first)
  const [clashes, setClashes] = useState(() => clashesOf(start.theirs, start.values))
  const [notice, setNotice] = useState<FormNotice | undefined>(start.kept === undefined ? undefined : { kind: 'draft', kept: start.kept })
  const [running, setRunning] = useState(false)
  const [leaving, setLeaving] = useState<() => void>()
  /** How many times the fields have begun anew. */
  const [round, setRound] = useState(0)

  // What the inputs hold is the form's; what is found wrong is said when a field is left, and from then on as it is typed.
  const form = useForm<Record<string, Held>>({ defaultValues: start.values, resolver: useMemo(() => resolverOf(slots), [slots]), mode: 'onTouched', shouldFocusError: false })
  const { getValues, setValue, setError, setFocus, clearErrors, handleSubmit, reset } = form

  /** The request that was sent last, for as long as it may have been done: sent again, it is the same one. */
  const sent = useRef<Sent | undefined>(start.kept?.sent)
  const busy = useRef(false)
  /** The form is over: it was done, or the person has said that it may go. */
  const over = useRef(false)
  /** The person has gone to the login, and what was typed is kept: the browser has nothing to ask. */
  const calm = useRef(false)
  const files = useRef(new Set<Promise<void>>())
  const top = useRef<HTMLDivElement>(null)
  /** Where the focus goes once the form can take it again. */
  const aim = useRef<() => void>(undefined)

  const holds = useEffectEvent(() => !over.current && (busy.current || files.current.size > 0 || changedIn(slots, first, getValues()).length > 0))
  const keep = () => keepDraft(person, draft, slots, first, getValues(), sent.current)
  const keepNow = useEffectEvent(keep)
  const letGo = () => {
    over.current = true
    dropDraft()
  }
  const letGoNow = useEffectEvent(letGo)

  // The three ways out of a page: by the app and its steps (the router asks here), by the browser (which asks in its own words), and by a page that is
  // gone with no question at all, which keeps the draft.
  useEffect(() => {
    const release = guardLeaving({
      holds: () => holds(),
      ask: (go) => {
        setLeaving(() => () => {
          letGoNow()
          go()
        })
      },
    })
    const unload = (event: BeforeUnloadEvent) => {
      if (holds() && !calm.current) event.preventDefault()
    }
    const hide = () => {
      if (holds()) keepNow()
    }
    window.addEventListener('beforeunload', unload)
    window.addEventListener('pagehide', hide)
    document.addEventListener('visibilitychange', hide)
    return () => {
      release()
      window.removeEventListener('beforeunload', unload)
      window.removeEventListener('pagehide', hide)
      document.removeEventListener('visibilitychange', hide)
    }
  }, [])

  const gone = useRef(false)
  useEffect(() => {
    gone.current = false
    dropDraft() // it is in the form now, or is of another one that was left: the page writes it again when it goes
    return () => {
      gone.current = true
    }
  }, [])

  const begin = slots.find(({ why }) => why === undefined)?.field.name
  const focusFirst = useEffectEvent(() => {
    // a person at a desk goes on typing; on a phone the keys would cover the page before it was read, and a dialog puts the focus itself
    if (begin !== undefined && !phone && !inDialog) setFocus(begin)
  })
  useEffect(() => {
    focusFirst()
  }, [])
  useEffect(() => {
    if (running) return // what is being sent takes no focus
    aim.current?.()
    aim.current = undefined
  })

  const say = (next: FormNotice) => {
    aim.current = () => top.current?.focus()
    setNotice(next)
  }
  const point = (field: string | undefined) => {
    if (field !== undefined) aim.current = () => { setFocus(field) }
  }

  /** The fields as they were at first, with nothing typed. */
  function beginAnew() {
    over.current = false
    sent.current = undefined
    setClashes({})
    setNotice(undefined)
    reset(first)
    setRound((n) => n + 1)
    point(begin)
  }

  /** Puts the record as it is now under what was typed. */
  function rebase(now: Doc) {
    const next = again?.(now)
    const slotsNow = slotsOf(operation, fields, now, next?.writable)
    const firstNow = valuesOf(slotsNow, now)
    const { values, theirs } = join(slotsNow, first, getValues(), firstNow)
    const taken = at.doc === undefined ? [] : differences(shown, at.doc, now).filter((field) => !Object.hasOwn(theirs, field.name))
    setAt({ doc: now, control: next })
    setFirst(firstNow)
    setClashes(clashesOf(theirs, values))
    for (const { field } of slotsNow) setValue(field.name, values[field.name] ?? '')
    clearErrors()
    say({ kind: 'joined', taken: taken.map(fieldLabel), clashes: Object.keys(theirs).length > 0, over: next === undefined })
  }

  function done(now: Doc | undefined, more: boolean) {
    letGo()
    if (gone.current) {
      toast.success(t('form.done-away', { name: clip(name === '' ? word : name, 60) }))
      return
    }
    onDone(now, more)
    if (more) beginAnew()
  }

  async function send(more: boolean): Promise<void> {
    if (at.control === undefined) return
    const values = getValues()
    const changed = changedIn(slots, first, values)
    if ((operation === 'patch' || operation === 'update') && changed.length === 0) {
      say({ kind: 'nothing' })
      return
    }
    const body = bodyOf(operation, slots, first, values, at.doc)
    const request = JSON.stringify([at.control.href, at.control.headers ?? {}, body])
    const before = sent.current?.request === request ? sent.current : undefined
    const one = newDraft(before?.key)
    sent.current = { key: one.key, request }
    setNotice(undefined)
    const ending = await runner.write({ control: at.control, body, draft: one, confirmed: true, doc: at.doc, before: before !== undefined && notice?.kind === 'trouble' ? notice.trouble : undefined })
    if (ending.done) {
      done(ending.now, more)
      return
    }
    const { trouble } = ending
    if (trouble.kind !== 'unknown' && trouble.kind !== 'busy') sent.current = undefined // it was not done, so what is sent next is another try
    if (gone.current) {
      toast.error(t('form.not-done-away', { name: clip(name === '' ? word : name, 60) }))
      return
    }
    if (typeof trouble.now === 'object' && trouble.kind === 'changed') {
      rebase(trouble.now)
      return
    }
    if (typeof trouble.now === 'object' && trouble.kind === 'unknown' && operation !== 'action' && !changed.some(({ field }) => field.writeOnly === true)) {
      // the answer was lost, and the record holds what was sent: it was done, or somebody has made it so
      if (changedIn(slots, valuesOf(slots, trouble.now), values).length === 0) {
        done(trouble.now, more)
        return
      }
    }
    const { at: faults, rest } = placed(slots, trouble.problem)
    for (const [field, message] of faults) setError(field, { type: 'server', message })
    if (faults.size === 0 || rest.length > 0) say({ kind: 'trouble', trouble, rest })
    else point(slots.find(({ field }) => faults.has(field.name))?.field.name)
  }

  /** One send at a time, once the files that are on their way have arrived. */
  async function submit(more: boolean): Promise<void> {
    if (busy.current || !ready) return
    busy.current = true
    setRunning(true)
    try {
      await Promise.all(files.current)
      await handleSubmit(
        () => send(more),
        (errors) => {
          point(slots.find(({ field }) => field.name in errors)?.field.name)
        },
      )()
    } finally {
      busy.current = false
      setRunning(false)
    }
  }

  const box = useRef<HTMLFormElement>(null)
  const byKeys = useEffectEvent((event: KeyboardEvent) => {
    if (event.key !== 'Enter' || !(event.ctrlKey || event.metaKey)) return
    // not from what lies open over the form (the choices of a record, a question); the choices that fade away have the focus a moment longer, and do not count
    const above = event.target instanceof Element ? event.target.closest('[role="dialog"], [role="alertdialog"], [role="menu"]') : null
    if (above?.getAttribute('data-state') === 'open' && !above.contains(box.current)) return
    event.preventDefault()
    void submit(another !== undefined && event.shiftKey)
  })
  useEffect(() => {
    const listen = (event: KeyboardEvent) => {
      byKeys(event)
    }
    document.addEventListener('keydown', listen)
    return () => {
      document.removeEventListener('keydown', listen)
    }
  }, [])

  const size = phone ? 'lg' : 'default'
  const waits = running || !ready || at.control === undefined
  return (
    <>
      <form
        ref={box}
        noValidate
        aria-busy={running}
        className="flex min-w-0 flex-1 flex-col gap-6 *:max-w-2xl"
        // the browser would send it at an Enter in a field, and a code that is scanned ends with one
        onSubmit={(event) => {
          event.preventDefault()
        }}
        onInput={() => {
          calm.current = false
        }}
      >
        {children}
        {notice !== undefined && (
          <div
            ref={top}
            tabIndex={-1}
            className="rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-ring"
            onClickCapture={(event) => {
              if (event.target instanceof Element && event.target.closest('a[href]') !== null && keepsWhatWasTyped(notice)) calm.current = keep()
            }}
          >
            <NoticeOfForm
              notice={notice}
              name={name}
              word={word}
              isNew={operation === 'create'}
              doc={at.doc}
              labelOf={(one) => fieldLabel(fields.find((field) => field.name === one) ?? { name: one, type: '' })}
              onStartOver={() => {
                letGo()
                beginAnew()
              }}
            />
          </div>
        )}
        {operation === 'update' && <p className="text-sm text-muted-foreground">{t('form.whole')}</p>}
        <div inert={running} className="min-w-0">
          <FieldGroup key={round}>
            {slots.map((slot) => (
              <FormField
                key={slot.field.name}
                slot={slot}
                control={form.control}
                doc={at.doc}
                collection={(at.doc === undefined ? undefined : link(at.doc, 'collection')) ?? control.href}
                clash={clashes[slot.field.name]}
                onSending={(sending) => {
                  files.current.add(sending)
                  void sending.finally(() => files.current.delete(sending))
                }}
              />
            ))}
          </FieldGroup>
        </div>
        <div data-over={!inDialog} className={cn('mt-auto flex flex-wrap items-center gap-2', inDialog ? 'flex-row-reverse' : FOOT)}>
          <SendButton
            size={size}
            waits={waits}
            variant={control.high_impact === true ? 'destructive' : 'default'}
            className={cn('min-w-24', phone && 'flex-1', running && 'aria-disabled:cursor-default aria-disabled:opacity-60')}
            onSend={() => {
              void submit(false)
            }}
          >
            {running && <LoaderCircle aria-hidden="true" className="animate-spin" />}
            <bdi className="truncate">{running ? t('action.running') : word}</bdi>
          </SendButton>
          {another !== undefined && (
            <SendButton
              size={size}
              waits={waits}
              variant="outline"
              aria-label={another}
              onSend={() => {
                void submit(true)
              }}
            >
              {phone ? t('form.another-short') : another}
            </SendButton>
          )}
          <Button type="button" size={size} variant={inDialog ? 'outline' : 'ghost'} onClick={onAway}>
            {away}
          </Button>
          {!phone && !inDialog && <p className="ml-2 text-xs text-muted-foreground">{t('form.keys', { key: navigator.userAgent.includes('Mac') ? '⌘' : 'Ctrl' })}</p>}
        </div>
        <output className="sr-only">{running ? t('action.running') : ''}</output>
      </form>
      {leaving !== undefined && (
        <Question
          saying={{
            title: t('form.leave'),
            body: <p>{t('form.leave-why')}</p>,
            away: t('form.stay'),
            next: { label: t('form.leave-yes'), removes: true, run: leaving },
          }}
          onAway={() => {
            setLeaving(undefined)
          }}
        />
      )}
    </>
  )
}
