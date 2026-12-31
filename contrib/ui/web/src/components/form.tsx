// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The form of a record: a new one, an edit, and what an action takes. What it asks is read from the documents (logic/form.ts), it is sent by the one
// place that writes (logic/run.ts), and what was typed in it is never lost without a word: not when somebody else changed the record, not when the session
// or the connection ended, not by a wrong press.
import { LoaderCircle } from 'lucide-react'
import { type ComponentProps, type ReactNode, use, useEffect, useEffectEvent, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { toast } from 'sonner'
import type { GroupConfig } from '../config'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { giveBack } from '../lib/focus'
import { useIsMobile } from '../lib/use-mobile'
import { type Action, differences } from '../logic/actions'
import { useHypermedia } from '../logic/client'
import { PersonContext, draftOf, dropDraft, isHidden, keepDraft } from '../logic/drafts'
import { clip, fieldLabel, fieldOf, sectionsOf } from '../logic/fields'
import { type Held, type Operation, type Slot, type Values, beginning, bodyOf, changedIn, isSame, join, placed, resolverOf, slotOf, slotsOf, valuesOf } from '../logic/form'
import { STAYS, type Sent, isAgain, runnerOf } from '../logic/run'
import { guardLeaving } from '../router'
import { type Control, type Doc, type FieldDoc, type WriteMethod, link } from '../sdk'
import { AssistantSetup } from './assistant-setup'
import { FOOT } from './actions'
import { type Clash, FormField } from './form-field'
import { type FormNotice, NoticeOfForm, keepsWhatWasTyped } from './form-notice'
import { LostText } from './lost-text'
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
  /** The sections it asks them in; what is in none is asked last. */
  groups?: readonly GroupConfig[] | undefined
  /** What the application proposes for a new record, by the field. */
  begins?: Readonly<Record<string, string>> | undefined
  /** The record that is changed, and every field it is shown with. */
  doc?: Doc
  shown?: readonly FieldDoc[]
  control: Control<WriteMethod>
  /** The same control of the record as it is now, after somebody else has changed it; undefined when it is not offered any more. */
  again?: (now: Doc) => Control<WriteMethod> | undefined
  /** The button that sends it, and the one that sends it and begins the next (of a new record). */
  word: string
  another?: string
  /** The label of the step it is of, when it is of one. */
  step?: string
  /** What is sent is another record, which holds what the form asks (a request for an approval). */
  makes?: Action['makes']
  /** The button that puts it away. */
  away: string
  inDialog?: boolean
  /** It was done: `more` when the person goes on with another one. */
  onDone: (now: Doc | undefined, more: boolean) => void
  onAway: () => void
  /** What is said before anything is asked. */
  children?: ReactNode
}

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

/** What the form begins with: the record, or what was typed in it before the page went, joined with the record as it is now. */
interface Start {
  readonly first: Values
  readonly values: Values
  readonly theirs: Values
  readonly lost: Values
  readonly notice?: FormNotice
  readonly sent?: Sent | undefined
}

const NO_GROUPS: readonly GroupConfig[] = []

/** Fields under one heading, which stands beside them where there is room. */
function Part({ label, children }: { label: string; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="grid gap-x-8 gap-y-5 border-t pt-7 first:border-t-0 first:pt-0 @2xl/field-group:grid-cols-[10rem_minmax(0,1fr)]">
      <h2 id={id} className="font-semibold wrap-anywhere">
        <bdi>{label}</bdi>
      </h2>
      <FieldGroup>{children}</FieldGroup>
    </section>
  )
}

/** Fields that most people leave as they are, under one line that opens them. It begins open when something in it was `typed` before, and does not close over one that is `wrong`. */
function FoldedPart({ label, typed, wrong, children }: { label: string; typed: boolean; wrong: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(typed)
  if (wrong && !open) setOpen(true)
  return (
    <details
      open={open}
      className="border-t pt-5 first:border-t-0 first:pt-0"
      onToggle={(event) => {
        if (wrong) event.currentTarget.open = true
        setOpen(event.currentTarget.open)
      }}
    >
      <summary className="w-fit cursor-pointer rounded-sm py-2 font-semibold wrap-anywhere outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <h2 className="inline" dir="auto">
          {label}
        </h2>
      </summary>
      <FieldGroup className="pt-5">{children}</FieldGroup>
    </details>
  )
}

const clashesOf = (theirs: Values, mine: Values): Readonly<Record<string, Clash>> => Object.fromEntries(Object.entries(theirs).map(([name, held]) => [name, { theirs: held, mine: mine[name] ?? '' }]))

export function Form({ draft, operation, name = '', fields, groups = NO_GROUPS, begins: proposed, doc, shown = fields, control, again, word, another, step, makes, away, inDialog = false, onDone, onAway, children }: FormProps) {
  const runner = runnerOf(useHypermedia())
  const person = use(PersonContext)
  const phone = useIsMobile()
  const read = useCanBeRead()
  const ready = read || !inDialog // a dialog opens under the finger that asked for it

  /** The record and the control the form is of now: another version after somebody else has changed it, and no control once it is not offered. */
  const [at, setAt] = useState<{ readonly doc: Doc | undefined; readonly control: Control<WriteMethod> | undefined }>({ doc, control })
  const sections = useMemo(() => sectionsOf(groups, beginning(slotsOf(operation, fields, at.doc, at.control?.writable), proposed), ({ field }) => field.name), [groups, proposed, operation, fields, at])
  /** Every field in the order they are drawn in: the first with a fault is the first a person comes to. */
  const slots = useMemo(() => sections.flatMap(({ items }) => items), [sections])
  const [start] = useState((): Start => {
    const first = valuesOf(slots, doc)
    const kept = draftOf(person, draft)
    if (kept === undefined) return { first, values: first, theirs: {}, lost: {} }
    const joined = join(slots, { ...first, ...kept.first }, { ...first, ...kept.now }, first)
    const { left, sent } = kept
    const typed = Object.keys(joined.lost).length > 0 || changedIn(slots, first, joined.values).length > 0
    // an edit that nobody knew the end of, and that leaves nothing to change, was done, or somebody has made it so; of a secret nobody can see that
    const doubt = sent?.doubt === true && (typed || sent.hidden || operation === 'create' || operation === 'action')
    // (a draft that says nothing which the record does not hold is none)
    if (!typed && left.length === 0 && !doubt) return { first, values: first, theirs: {}, lost: {} }
    return { ...joined, sent, notice: { kind: 'draft', left, lost: !doubt ? undefined : isAgain(sent, control, () => bodyOf(operation, slots, joined.first, joined.values, doc)) ? 'safe' : 'look' } }
  })
  const [first, setFirst] = useState<Values>(start.first)
  const [clashes, setClashes] = useState(() => clashesOf(start.theirs, start.values))
  /** What was typed where nothing can be written any more: it stays in sight for as long as the form does. */
  const [lost, setLost] = useState<Values>(start.lost)
  const [notice, setNotice] = useState<FormNotice | undefined>(start.notice)
  const [running, setRunning] = useState(false)
  /** What the person is asked before what they typed is taken away: by leaving the form, or by starting over. */
  const [asking, setAsking] = useState<{ readonly what: 'leave' | 'start-over'; readonly go: () => void }>()
  /** How many times the fields have begun anew. */
  const [round, setRound] = useState(0)

  /** What is wrong, said once for whoever does not see it: when a field is left, and when the form is not sent for it. */
  const [heard, setHeard] = useState('')

  // What the inputs hold is the form's; what is found wrong is said when a field is left, and goes when it is typed over.
  const form = useForm<Record<string, Held>>({ defaultValues: start.values, resolver: useMemo(() => resolverOf(slots, first), [slots, first]), mode: 'onBlur', reValidateMode: 'onBlur', shouldFocusError: false })
  const { getValues, setValue, setError, setFocus, clearErrors, handleSubmit, reset } = form
  const { errors: faulty } = form.formState
  const isWrong = ({ field: { name: one } }: Slot): boolean => faulty[one] !== undefined || clashes[one] !== undefined

  /** The request that was sent last, which `write` (logic/run.ts) keeps until it is done: sent again, it is the same one. */
  const sent = useRef<Sent | undefined>(start.sent)
  const busy = useRef(false)
  /** The form is over: it was done, or the person has said that it may go. */
  const over = useRef(false)
  /** The person has gone to the login, and what was typed is kept: the browser has nothing to ask. */
  const calm = useRef(false)
  const files = useRef(new Set<Promise<void>>())
  const box = useRef<HTMLFormElement>(null)
  const top = useRef<HTMLDivElement>(null)
  /** Where the focus goes once the form can take it again. */
  const aim = useRef<() => void>(undefined)

  const holds = useEffectEvent(() => !over.current && (busy.current || files.current.size > 0 || Object.keys(lost).length > 0 || changedIn(slots, first, getValues()).length > 0))
  const keep = () => keepDraft(person, draft, [...slots, ...Object.keys(lost).map((one) => slotOf(fieldOf(fields, one)))], first, { ...getValues(), ...lost }, sent.current)
  // (that a request was sent and may have been done is kept too, when nothing else is left of the form)
  const keepNow = useEffectEvent(() => {
    if (holds() || (!over.current && sent.current?.doubt === true)) keep()
  })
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
        setAsking({
          what: 'leave',
          go: () => {
            letGoNow()
            go()
          },
        })
      },
    })
    const unload = (event: BeforeUnloadEvent) => {
      if (holds() && !calm.current) event.preventDefault()
    }
    const hide = () => {
      keepNow()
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
      dropDraft() // the form is left and the page is not: a draft written while the page was out of sight is of nothing any more
    }
  }, [])

  const begin = slots.find(({ why }) => why === undefined)?.field.name
  const focusFirst = useEffectEvent(() => {
    // a person at a desk goes on typing; on a phone the keys would cover the page before it was read. A dialog takes the focus at once, and it is not for "Start over"
    if (phone && !inDialog) return
    // (not by `setFocus`, which does it a moment later: by then the person may be typing in another field)
    const input = box.current?.querySelector<HTMLElement>('input, select, textarea, [role="combobox"], [role="radio"]')
    const chosen = input?.closest('[role="radiogroup"]')?.querySelector<HTMLElement>('[aria-checked="true"]') // (at another choice, Space would change the value)
    ;(chosen ?? input)?.focus()
    if (inDialog && input instanceof HTMLInputElement) input.select() // as the dialog does itself, when the focus is not in it yet: what is typed takes the place of what is there
  })
  useLayoutEffect(() => {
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
  /** Says how many fields are wrong and what is wrong with the first, and gives that one: the focus may be in it already, and says nothing then. */
  const tell = (faults: ReadonlyMap<string, string>) => {
    const wrong = slots.filter(({ field }) => faults.has(field.name))
    const [begins] = wrong
    if (begins === undefined) return undefined
    const one = t('form.fault', { field: fieldLabel(begins.field), fault: faults.get(begins.field.name) ?? '' })
    setHeard(wrong.length === 1 ? one : `${t('form.faults', { count: wrong.length })} ${one}`)
    return begins.field.name
  }

  /** The fields as they were at first, with nothing typed. */
  function beginAnew() {
    over.current = false
    sent.current = undefined
    setLost({})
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
    const { values, theirs, ...joined } = join(slotsNow, first, { ...getValues(), ...lost }, valuesOf(slotsNow, now))
    const taken = at.doc === undefined ? [] : differences(shown, at.doc, now).filter((field) => !Object.hasOwn(theirs, field.name))
    setAt({ doc: now, control: next })
    setFirst(joined.first)
    setLost(joined.lost)
    setClashes(clashesOf(theirs, values))
    for (const { field } of slotsNow) setValue(field.name, values[field.name] ?? '')
    clearErrors()
    say({ kind: 'joined', taken: taken.map(fieldLabel), clashes: Object.keys(theirs), over: next === undefined })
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
    const given = bodyOf(operation, slots, first, values, at.doc)
    const body = makes?.wrap === undefined ? given : makes.wrap(given)
    setNotice(undefined)
    const ending = await runner.write({ control: at.control, body, sent, hidden: changed.some(isHidden), confirmed: true, ...(makes === undefined ? { doc: at.doc } : {}) })
    if (ending.done) {
      done(ending.now, more)
      return
    }
    const { trouble } = ending
    if (gone.current) {
      toast.error(t(trouble.kind === 'unknown' || trouble.kind === 'lost' ? 'form.unknown-away' : 'form.not-done-away', { name: clip(name === '' ? word : name, 60) }), STAYS)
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
    if (trouble.kind === 'lost') setAt({ doc: at.doc, control: undefined }) // it is not sent from here again: it went with no key, and may have been done
    const { at: faults, rest } = placed(slots, trouble.problem, makes?.within)
    for (const [field, message] of faults) setError(field, { type: 'server', message })
    const wrong = tell(faults) // (beside the notice too: at its field alone nobody would hear it)
    if (wrong === undefined || rest.length > 0) say({ kind: 'trouble', trouble, rest })
    else point(wrong)
  }

  /** One send at a time, once the files that are on their way have arrived. */
  async function submit(more: boolean): Promise<void> {
    if (busy.current || over.current || !ready) return // (done, and the page is on its way back: it takes a moment)
    busy.current = true
    setRunning(true)
    try {
      await Promise.all(files.current)
      await handleSubmit(
        () => send(more),
        (errors) => {
          point(tell(new Map(Object.entries(errors).map(([of, error]) => [of, error?.message ?? '']))))
        },
      )()
    } finally {
      busy.current = false
      setRunning(false)
    }
  }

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

  const drawn = (slot: Slot) => (
    <FormField
      key={slot.field.name}
      slot={slot}
      control={form.control}
      doc={at.doc}
      collection={(at.doc === undefined ? undefined : link(at.doc, 'collection')) ?? control.href}
      first={first[slot.field.name] ?? ''}
      clash={clashes[slot.field.name]}
      onSending={(sending) => {
        files.current.add(sending)
        void sending.finally(() => files.current.delete(sending))
      }}
      onFault={(fault) => {
        setHeard(t('form.fault', { field: fieldLabel(slot.field), fault }))
      }}
      onRetype={() => {
        clearErrors(slot.field.name)
        setHeard('') // (the same fault again is said again)
      }}
    />
  )
  const size = phone ? 'lg' : 'default'
  const waits = running || !ready || at.control === undefined
  const isLost = notice?.kind === 'trouble' && notice.trouble.kind === 'lost'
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
        {(draft === '/oauth_clients/new' || /^\/oauth_clients\/[^/]+\/edit$/.test(draft)) && (
          <div inert={running}><AssistantSetup key={round} form={form} slots={slots} creating={operation === 'create'} first={first} /></div>
        )}
        {(notice !== undefined || Object.keys(lost).length > 0) && (
          <div
            ref={top}
            tabIndex={-1}
            className="flex flex-col gap-3 rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-ring"
            onClickCapture={(event) => {
              if (event.target instanceof Element && event.target.closest('a[href]') !== null && notice !== undefined && keepsWhatWasTyped(notice)) calm.current = keep()
            }}
          >
            {notice !== undefined && (
              <NoticeOfForm
                notice={notice}
                name={name}
                word={word}
                step={step}
                isNew={operation === 'create'}
                doc={at.doc}
                shown={shown}
                labelOf={(one) => fieldLabel(fieldOf(fields, one))}
                onStartOver={() => {
                  setAsking({
                    what: 'start-over',
                    go: () => {
                      letGo()
                      beginAnew()
                    },
                  })
                }}
                onField={(one) => {
                  setFocus(one)
                }}
              />
            )}
            <LostText fields={fields} lost={lost} />
          </div>
        )}
        {operation === 'update' && <p className="text-sm text-muted-foreground">{t('form.whole')}</p>}
        <div inert={running} className={cn('min-w-0', sections.some(({ label }) => label !== undefined) && 'max-w-4xl!')}>
          <FieldGroup key={round}>
            {sections.map(({ label, folded = false, items }) => {
              const asked = items.map(drawn)
              return label === undefined ? (
                asked
              ) : folded ? (
                <FoldedPart key={items[0]?.field.name} label={label} typed={items.some(({ field: { name: one } }) => !isSame(start.first[one], start.values[one]))} wrong={items.some(isWrong)}>
                  {asked}
                </FoldedPart>
              ) : (
                <Part key={items[0]?.field.name} label={label}>
                  {asked}
                </Part>
              )
            })}
          </FieldGroup>
        </div>
        {/* (at the foot of the page, where the buttons stay in reach however long the form is) */}
        <div data-over={!inDialog} className={cn('mt-auto flex flex-wrap items-center gap-2', inDialog ? 'flex-row-reverse' : ['max-w-none!', FOOT])}>
          {!isLost && (
            <SendButton
              size={size}
              waits={waits}
              variant={control.high_impact === true ? 'destructive' : 'default'}
              className={cn('h-auto min-w-24 whitespace-normal', phone ? 'min-h-10 flex-1 px-3 py-2' : 'min-h-9 py-2', running && 'aria-disabled:cursor-default aria-disabled:opacity-60')}
              onSend={() => {
                void submit(false)
              }}
            >
              {running && <LoaderCircle aria-hidden="true" className="animate-spin" />}
              <bdi className="max-w-full wrap-break-word">{running ? t('action.running') : word}</bdi>
            </SendButton>
          )}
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
          {!phone && <p className={cn('text-xs text-muted-foreground', inDialog ? 'mr-auto' : 'ml-2')}>{t('form.keys', { key: navigator.userAgent.includes('Mac') ? '⌘' : 'Ctrl' })}</p>}
        </div>
        <output className="sr-only">{running ? t('action.running') : heard}</output>
      </form>
      {asking !== undefined && (
        <Question
          saying={
            asking.what === 'leave'
              ? { title: t('form.leave'), body: <p>{t('form.leave-why')}</p>, away: t('form.stay'), next: { label: t('form.leave-yes'), removes: true, run: asking.go } }
              : { title: t('form.start-over-ask'), body: <p>{t('form.start-over-why')}</p>, away: t('form.start-over-no'), next: { label: t('form.start-over'), removes: true, run: asking.go } }
          }
          onAway={() => {
            setAsking(undefined)
          }}
          onClosed={() => { giveBack(undefined, '') }}
        />
      )}
    </>
  )
}
