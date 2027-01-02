// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The runs of the flows, in place of the records they are kept as (`flow_run`, `flow_step`, `flow_wait`): those that stopped first; and one of them, for the person
// who has to get it going again: why it stopped, the one thing to do next, and what has happened, step by step.
import { Check, CircleDashed, CircleHelp, CircleStop, Clock, Play, Undo2, X } from 'lucide-react'
import { type ReactNode, use, useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { ActionMenu, FOOT, useRunning } from '../components/actions'
import { Actors, Chain, Id, useNamed } from '../components/actor'
import { Notes } from '../components/drawn'
import { Link } from '../components/link'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { ToRule } from '../components/refused'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { WaitsFor, timeText } from '../components/waits'
import { t } from '../i18n'
import { titleOfRule } from '../logic/facts'
import { cn } from '../lib/cn'
import { useIsMobile } from '../lib/use-mobile'
import { type Action, rowText } from '../logic/actions'
import { MeContext, who } from '../logic/actors'
import { waitsOf } from '../logic/approvals'
import { changesOf, latest } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { isTold, member, spaced, textOf, words } from '../logic/fields'
import { useFlowTerms } from '../logic/flow-read'
import { type Call, type Next, type RunParts, type StepRow, atOf, callAt, callsIn, canHaveLanded, expectedBy, isOpen, isRead, itemsOf, last, nextOf, saysAll, settledFrom, spanText, stepAt, stepRowOf, triesOf, undoOf, whyOf } from '../logic/flow-run'
import { type RunRead, type RunsRead, readRun, readRuns, seen, startOf } from '../logic/flow-run-read'
import { type FlowTerms, type Step, type StepWords, calledStep, cellNotes, flowWords, stepHeading, stepWords, stepsOf } from '../logic/flow-words'
import { useLoad } from '../logic/load'
import { idsOfNotes } from '../logic/rule'
import { type RecordNames, type Ref, callText, recordOf, refOfCall, refsOf, useRecordNames } from '../logic/run-names'
import { runnerOf } from '../logic/run'
import { type IdPart, isObject } from '../logic/words'
import { type Control, type Doc, type WriteMethod, isWrite } from '../sdk'
import { Gone } from './Record'
import { Loading, Page, type ViewProps } from './rule'

const NONE: readonly never[] = []

/** How a run stands, in a word. */
const STATES: Readonly<Record<string, string>> = { running: 'runs', paused: 'paused', incident: 'stopped', compensating: 'undoes', completed: 'done', compensated: 'undone', terminated: 'ended' }
const stateOf = (run: Doc, waits: boolean): string => t(`run.is-${textOf(run, 'status') === 'running' && waits ? 'waits' : (STATES[textOf(run, 'status')] ?? 'runs')}`)

/** What a run is called: its flow, and the record it is about or the time it was due. */
function titleOf(run: Doc, flow: Doc | undefined, resource: string, names: RecordNames): string {
  const name = flow === undefined ? t('run.flow-unseen') : titleOfRule(flow)
  const record = recordOf(run, resource)
  if (record !== undefined) return t('run.title', { flow: name, record: names(record).text })
  const due = textOf(run, 'due_at')
  return t('run.title-at', { flow: name, at: timeText(due === '' ? textOf(run, 'created_at') : due) })
}

// ---- One run

interface About {
  readonly parts: RunParts
  readonly terms: FlowTerms
  readonly names: RecordNames
}

/** A step of a run by its node, as a sentence names it; for one of a list, with the record of the list. */
function stepText({ parts, terms, names }: About, node: string): string {
  const { undo, step } = atOf(node)
  const said = callText(callAt(parts, undo ? node.slice('undo:'.length) : node, terms.operationOf), words(step), terms, names)
  return undo ? t('run.undo-of', { step: said }) : said
}

/** The same without the record, where that stands beside it. */
function shortText({ parts, terms }: About, node: string): string {
  const step = stepAt(parts, atOf(node))
  const operation = atOf(node).undo ? step?.undo?.operation : step?.operation
  const said = step?.wait ? t('flow.wait-for', { one: spaced(step.wait.resource) }) : operation ? calledStep(operation, terms) : words(atOf(node).step)
  return `“${said}”`
}

/** Why it stopped, on one line of a list. */
function briefText(about: About, { brief, refusal, node }: ReturnType<typeof whyOf>): string {
  const step = node === '' ? t('run.a-step') : shortText(about, node)
  return refusal !== undefined && refusal.row !== '' ? t('run.brief-row', { step, rule: rowText(refusal.row, refusal.title) }) : t(brief, { step })
}

/** Reads the run again while something of it is still on its way, seldomer each time. */
const [FIRST_MS, SELDOM_MS] = [1000, 30_000]
function useWatch(live: boolean, again: () => void) {
  const [round, setRound] = useState(0)
  useEffect(() => {
    if (!live) return
    const timer = setTimeout(() => {
      setRound(round + 1)
      if (!document.hidden) again()
    }, Math.min(FIRST_MS * 2 ** round, SELDOM_MS))
    return () => {
      clearTimeout(timer)
    }
  }, [live, round, again])
}

/** The clock, once this instant has passed; until then the page waits for it. */
function useAfter(at: number): boolean {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (now >= at) return
    const timer = setTimeout(() => {
      setNow(Date.now())
    }, Math.min(Math.max(0, at - Date.now()) + 1, SELDOM_MS))
    return () => {
      clearTimeout(timer)
    }
  }, [at, now])
  return now >= at
}

/** Whether this long has passed since it became what it is; true of nothing. */
function useOver(of: object | undefined, after: number): boolean {
  const [over, setOver] = useState<object>()
  useEffect(() => {
    if (of === undefined) return
    const timer = setTimeout(() => {
      setOver(of)
    }, after)
    return () => {
      clearTimeout(timer)
    }
  }, [of, after])
  return over === of
}

/** What the acts on a run have in common: they are of what the page shows, so a run that has changed since is read again and nothing is pressed over it. */
const actOf = (name: string, control: Control<WriteMethod>, says: NonNullable<Action['says']>, more: Partial<Action> = {}): Action => ({ name, label: says.yes, control, fields: [], asks: true, removes: false, ofScreen: true, says: { resend: t('run.resend'), ...says }, ...more })

const writeOf = (run: Doc, name: string): Control<WriteMethod> | undefined => {
  const control = run._controls?.[name]
  return control !== undefined && isWrite(control) ? control : undefined
}

interface Acts {
  /** What goes on with the run: the main button. */
  readonly main: Action | undefined
  /** What became of the step that nobody knows of. */
  readonly settle: readonly Action[]
  readonly others: readonly Action[]
  /** What the person may not do, or cannot, and why. */
  readonly notes: readonly string[]
}

/** The names of steps that were done, once for all the records of a list: "“Create reservation”, for 3 sales order lines". */
const doneText = ({ parts, terms, names }: About, { step, nodes }: ReturnType<typeof callsIn>[number]): string => {
  const { within } = step
  if (within === undefined) return callText(callAt(parts, step.id, terms.operationOf), step.id, terms, names)
  const many = terms.many(terms.operationOf(within.operation ?? '')?.resource ?? '')
  return t('run.for-items', { step: `“${calledStep(step.operation ?? '', terms)}”`, count: nodes.length, many })
}

/** Where a person looks before they say whether a step was done; `pending` while its name is on its way, and undefined when they may not see it. */
type Look = { readonly to: string; readonly text: string } | 'pending' | undefined

/** An act that is made with names in its question; undefined while one of them is on its way: the question would keep the words that stand for it. */
function whenNamed(about: About, make: (about: About) => Action | undefined): Action | undefined {
  const pending: string[] = []
  const names: RecordNames = (of) => {
    const name = about.names(of)
    if (name.state === 'pending') pending.push(name.text)
    return name
  }
  const action = make({ ...about, names })
  return pending.length > 0 ? undefined : action
}

/** What can be done about a run, each with what is said of it before the yes. A thing that the page cannot name is not offered. */
function actsOf(run: Doc, about: About | undefined, next: Next, may: { readonly say: boolean; readonly look: Look }, title: string, then: () => void): Acts {
  const [retry, settle, compensate, terminate, pause, resume] = ['retry', 'settle', 'compensate', 'terminate', 'pause', 'resume'].map((name) => writeOf(run, name))
  const notes: string[] = []
  const again = retry === undefined ? undefined : actOf('retry', retry, { title: t('run.again-ask'), of: title, yes: t('run.again'), done: t('run.again-done') }, { asks: false, then })
  const goOn = resume === undefined ? undefined : actOf('resume', resume, { title: t('run.resume'), of: title, yes: t('run.resume'), done: t('run.resume-done') }, { asks: false, then })
  const saying: Action[] = []
  if (next.kind === 'settle' && settle !== undefined && about !== undefined) {
    const call = callAt(about.parts, next.row.node, about.terms.operationOf)
    const step = stepText(about, next.row.node)
    const say = (landed: boolean): Action =>
      actOf('settle', settle, { title: t(landed ? 'run.landed-ask' : 'run.lost-ask'), of: title, yes: t(landed ? 'run.landed' : 'run.lost'), done: t(landed ? 'run.landed-done' : 'run.lost-done'), lines: [t('run.what', { step }), t(landed ? 'run.landed-what' : 'run.lost-what')] }, { body: { settlement: { node: next.row.node, landed } }, then })
    if (may.look === undefined) notes.push(t('run.say-unseen'))
    else if (may.look !== 'pending' && may.say) {
      const lands = canHaveLanded(about.parts, next.row, call)
      if (!lands) notes.push(t('run.landed-needed'))
      saying.push(...(lands ? [say(true)] : []), say(false))
    }
  }
  if (next.kind === 'settle' && settle === undefined) notes.push(t('run.say-not'))
  const others: Action[] = []
  const missing = about?.parts.more === true
  const whole = about !== undefined && saysAll(about.parts) ? about : undefined
  if (missing && (compensate !== undefined || terminate !== undefined)) notes.push(t('run.undo-more'))
  if (next.kind !== 'settle' && next.kind !== 'unseen' && compensate !== undefined && !missing) {
    const plan = whole === undefined ? undefined : undoOf(whole.parts, whole.terms.operationOf)
    if (whole === undefined || plan === undefined) notes.push(t('run.undo-unseen'))
    else if (plan.undone.length === 0 && next.kind !== 'undo-on') notes.push(...(plan.stays.length === 0 ? [] : [t('run.undo-nothing')]))
    else {
      const undo = whenNamed(whole, (all) => {
        const lines = [
          t('run.undo-what'),
          ...plan.undone.map((one, i) => {
            // (a step that only looked at a record has done nothing: what is undone is what the flow says to do then)
            const [node = ''] = one.nodes
            if (isRead(one.step, all.terms.operationOf)) return t('run.undo-only', { n: i + 1, undo: callText(callAt(all.parts, `undo:${node}`, all.terms.operationOf), one.step.id, all.terms, all.names) })
            return t('run.undo-line', { n: i + 1, step: doneText(all, one), undo: calledStep(one.step.undo?.operation ?? '', all.terms) })
          }),
          ...(plan.stays.length === 0 ? [] : [t('run.stays', { steps: plan.stays.map((one) => doneText(all, one)).join(', ') })]),
          t('run.undo-end'),
        ]
        return actOf('compensate', compensate, { title: t('run.undo-ask'), of: title, yes: t('run.undo'), done: t('run.undo-done'), lines }, { then })
      })
      if (undo !== undefined) others.push(undo)
    }
  }
  if (terminate !== undefined && !missing) {
    if (whole === undefined) notes.push(t('run.end-unseen'))
    else {
      const end = whenNamed(whole, (all) => {
        const plan = undoOf(all.parts, all.terms.operationOf)
        const stays = [...plan.stays, ...plan.undone.filter(({ step }) => !isRead(step, all.terms.operationOf))]
        const [unknown] = next.kind === 'settle' ? [next.row.node] : next.kind === 'unseen' && next.of === 'step' ? [next.node] : []
        const lines = [
          t('run.end-what'),
          stays.length === 0 ? t('run.end-nothing') : t('run.stays', { steps: stays.map((one) => doneText(all, one)).join(', ') }),
          ...(unknown === undefined ? [] : [t('run.end-unknown', { step: unknown === '' ? t('run.a-step') : stepText(all, unknown) })]),
        ]
        return actOf('terminate', terminate, { title: t('run.end-ask'), of: title, yes: t('run.end'), done: t('run.end-done'), lines }, { then })
      })
      if (end !== undefined) others.push(end)
    }
  }
  if (pause !== undefined) others.unshift(actOf('pause', pause, { title: t('run.pause'), of: title, yes: t('run.pause'), done: t('run.pause-done') }, { asks: false, then }))
  const undoOn = others.find(({ name }) => name === 'compensate')
  const main = next.kind === 'again' ? again : next.kind === 'resume' ? goOn : next.kind === 'undo-on' ? undoOn : undefined
  if (next.kind === 'again' && again === undefined) notes.push(t('run.again-not'))
  return { main, settle: saying, others: others.filter((one) => one !== main), notes }
}

/** The buttons of a run: the one that goes on with it, and the others in a menu; on a phone at the foot of the window. */
function Buttons({ run, acts, look, bar }: { run: Doc; acts: Acts; look: { readonly to: string; readonly text: string } | undefined; bar: boolean }) {
  const { press } = runnerOf(useHypermedia())
  const target = { doc: run, fields: NONE }
  const running = useRunning(target)
  const { main, settle, others } = acts
  if (main === undefined && settle.length === 0 && others.length === 0 && look === undefined) return null
  const size = bar ? 'lg' : 'default'
  const button = (action: Action) => (
    <Button
      key={action.label}
      size={size}
      variant={action === main ? 'default' : 'outline'}
      aria-disabled={running !== undefined}
      className={cn('aria-disabled:cursor-default aria-disabled:opacity-60', bar && 'min-w-0 flex-1')}
      onClick={(event) => {
        if (event.detail < 2) press(target, action, event.currentTarget)
      }}
    >
      {action.asks ? t('action.asks', { action: action.label }) : action.label}
    </Button>
  )
  return (
    <div data-over={bar} className={cn('flex flex-wrap items-center gap-2', bar && [FOOT, 'mt-auto'])}>
      {look !== undefined && (
        <Button asChild size={size} className={cn('h-auto min-h-9 min-w-0 whitespace-normal', bar && ['min-h-10', settle.length > 0 ? 'w-full' : 'flex-1'])}>
          <Link to={look.to}>
            <bdi className="text-center wrap-anywhere">{look.text}</bdi>
          </Link>
        </Button>
      )}
      {main !== undefined && button(main)}
      {settle.map(button)}
      {others.length > 0 && <ActionMenu target={target} actions={others} running={running} label={t('action.more')} size={bar ? 'icon-lg' : 'icon'} variant="outline" className={bar ? 'ml-auto' : undefined} />}
    </div>
  )
}

/** What of a step a run stopped over, by the code that it stopped with: its condition, when it is done, what it waits for; of a value that is none all that it has. */
const OVER: Readonly<Record<string, RegExp>> = { when: / when$/, end: / end$/, wait_timeout: / (until|at-most)$/, wait_deadline_invalid: / at-most$/, value: /./ }
function notesOver({ parts, terms }: About, { key, node }: ReturnType<typeof whyOf>) {
  const [is, at] = [OVER[key.replace('run.why-', '')], atOf(node)]
  const step = is === undefined ? undefined : stepAt(parts, at)
  return step === undefined || is === undefined ? NONE : stepWords(parts.definition, step, terms, at.each === undefined ? undefined : stepAt(parts, { undo: false, step: at.each })).notes.filter(({ name }) => is.test(name))
}

/** Why the run stopped, and what is to be done about it. */
function Why({ about, why, next, notes, resource, from }: { about: About; why: ReturnType<typeof whyOf>; next: Next; notes: readonly string[]; resource: string; from: string | undefined }) {
  const { key, refusal, node } = why
  const stoppedBy = (code: string) => refusal?.code === code || key === `run.why-${code}`
  const refused = stoppedBy('not_allowed')
  const isRule = refused || stoppedBy('read_refused')
  const over = useMemo(() => notesOver(about, why), [about, why])
  return (
    <Card className="border-destructive/40">
      <CardHeader>
        <CardTitle>
          <h2>{t('run.why')}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col items-start gap-3 text-sm wrap-anywhere">
        <p className="text-base">
          <bdi>{t(key, { step: node === '' ? t('run.a-step') : stepText(about, node) })}</bdi>
        </p>
        {over.length > 0 && <Actors ids={idsOfNotes(over)}><Notes of={over} className="w-full rounded-md border p-3" /></Actors>}
        {refused && <p>{refusal !== undefined && refusal.row !== '' ? <bdi>{t('trouble.rule', { rule: rowText(refusal.row, refusal.title) })}</bdi> : t('run.no-line')}</p>}
        <p>
          <bdi>{t(`run.next-${next.kind === 'again' && refused ? 'rule' : next.kind === 'unseen' ? `unseen-${next.of}` : next.kind}`, next.kind === 'unseen' ? { step: next.node === '' ? t('run.a-step') : stepText(about, next.node) } : {})}</bdi>
        </p>
        {from !== undefined && <p className="font-medium">{t('run.say-from', { at: from })}</p>}
        {notes.map((note) => (
          <p key={note} className="text-muted-foreground">
            {note}
          </p>
        ))}
        {isRule && resource !== '' && (
          <Button asChild variant="outline">
            <ToRule of={{ resource }} row={refusal?.row ?? ''} className="">
              {t('run.open-rule')}
            </ToRule>
          </Button>
        )}
      </CardContent>
    </Card>
  )
}

const MARKS = {
  done: { icon: Check, look: 'border-success text-success' },
  bad: { icon: X, look: 'border-destructive text-destructive' },
  unknown: { icon: CircleHelp, look: 'border-warning' },
  waits: { icon: Clock, look: 'border-warning' },
  runs: { icon: Play, look: 'border-primary' },
  undone: { icon: Undo2, look: 'text-muted-foreground' },
  skipped: { icon: CircleDashed, look: 'text-muted-foreground' },
  ended: { icon: CircleStop, look: 'text-muted-foreground' },
} as const
type Mark = keyof typeof MARKS | 'ahead'

function markOf(row: StepRow | undefined, waits: boolean): Mark {
  if (row === undefined) return waits ? 'waits' : 'ahead'
  if (isOpen(row)) return 'unknown'
  switch (row.status) {
    case 'completed':
      return 'done'
    case 'compensated':
      return 'undone'
    case 'skipped':
      return 'skipped'
    case 'failed':
      return 'bad'
    default:
      return 'runs'
  }
}

/** That whoever said what became of a step did it through an agent, or another program, or is an AI. */
function settledThrough(of: Doc): string {
  const [agent, through] = [textOf(of, 'settled_kind') === 'agent', textOf(of, 'settled_via') !== '']
  if (!agent && !through) return ''
  return `, ${t(!agent ? 'actor.through-program' : through ? 'actor.through-some' : 'actor.an-ai')},`
}

/** Whoever said what became of a step. */
const Settler = ({ of }: { of: Doc }) => (
  <>
    <Id part={who(textOf(of, 'settled_by'))} start />
    {settledThrough(of)}
  </>
)

/** One try of a step: what came back. */
function Try({ row, expected }: { row: StepRow; expected: boolean }): ReactNode {
  const { doc, status, code, ended, sentAt } = row
  const at = timeText(ended)
  const settled = textOf(doc, 'settled_by') !== ''
  if (status === 'skipped') return t('run.try-skipped')
  if (settled) {
    return (
      <>
        <Settler of={doc} /> {t(status === 'completed' || status === 'compensated' ? 'run.try-landed' : 'run.try-lost', { at: timeText(textOf(doc, 'settled_at')) })}
      </>
    )
  }
  if (status === 'completed' || status === 'compensated') return t(row.sentAt === '' ? 'run.try-over' : 'run.try-done', { at })
  if (status === 'active') return sentAt === '' ? t('run.try-active', { at: timeText(row.at) }) : t('run.try-unknown', { at: timeText(sentAt) })
  if (expected && code === 'wait_timeout') return t('skips.timeout', { at })
  if (code === 'outcome_unknown') return t('run.try-unknown', { at: timeText(sentAt === '' ? ended : sentAt) })
  if (code === 'too_large' || code === 'value') return t('run.try-failed', { at })
  if (code === '') return t('run.try-unseen', { at })
  const line = row.row === '' ? undefined : t('trouble.rule', { rule: rowText(row.row, row.title) })
  const other = t(`run.no-${code}`) === `run.no-${code}` ? undefined : t(`run.no-${code}`)
  return [t(expected ? 'run.try-expected' : 'run.try-refused', { at }), line ?? other].filter((part) => part !== undefined).join(' ')
}

/** What a step keeps of the answer, the id of a record as its name. */
function Kept({ row, step, about }: { row: StepRow; step: Step; about: About }) {
  if ('compute' in step.is) return <Notes of={cellNotes(step.id, row.ok)} />
  const call = callAt(about.parts, row.node, about.terms.operationOf)
  const fields = Object.entries(row.ok).flatMap(([name, value]): readonly (readonly [string, ReactNode])[] => {
    const from = /^\$response\.body#\/(.+)$/.exec(textOf(step.outputs, name))?.[1]
    const text = typeof value === 'string' ? value : typeof value === 'number' || typeof value === 'boolean' ? String(value) : undefined
    if (from === undefined || call === undefined || text === undefined) return []
    if (from !== 'id') return [[words(from.replace(/^outputs\//, '')), text]]
    if (call.record !== 'made') return []
    const made = about.names({ resource: call.resource, id: text })
    return [[t('run.made'), made.to === undefined ? made.text : <Link to={made.to} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">{made.text}</Link>]]
  })
  return fields.map(([name, value]) => (
    <p key={name}>
      {name}: <bdi>{value}</bdi>
    </p>
  ))
}

/** What became of a wait. `waiting` is how one that goes on is said: whole, or with no verb, behind the word that says that the run waits. */
function waitText(wait: Doc, names: RecordNames, waiting: 'waiting' | 'for' = 'waiting'): string {
  const [from, to, until] = [textOf(wait, 'created_at'), textOf(wait, 'updated_at'), timeText(textOf(wait, 'deadline'))]
  const record = names({ resource: textOf(wait, 'resource'), id: textOf(wait, 'record_id') }).text
  const status = textOf(wait, 'status')
  return t(`run.wait-${['matched', 'timed_out', 'cancelled', 'gone'].includes(status) ? status : waiting}`, { record, far: spanText(from, to), until })
}

/** The most records of a list that are drawn one by one. */
const EACH = 20

interface EntryProps {
  readonly about: About
  readonly step: Step & { readonly within?: Step }
  readonly said: StepWords | undefined
  readonly node: string
  readonly waits: readonly Doc[]
  readonly n: number
  readonly of?: string
  /** There are more rows than were read, and one of this step may be among them. */
  readonly unread?: boolean
}

/** One step of a run: how it went, or, pale, that it is still ahead. */
function Entry({ about, step, said, node, waits, n, of, unread = false }: EntryProps) {
  const { parts, names, terms } = about
  const rows = parts.tries.get(node) ?? []
  const row = rows.at(-1) ?? (step.body === undefined ? undefined : last(parts.tries, `${node}:items`))
  const own = waits.filter((wait) => textOf(wait, 'node') === node)
  const items = step.body === undefined ? NONE : itemsOf(parts, node)
  const live = textOf(parts.run, 'status') !== 'terminated'
  const mark = row !== undefined && expectedBy(step, row) ? 'done' : step.body !== undefined && rows.length === 0 && row?.status === 'completed' && live ? 'runs' : markOf(row, own.some((wait) => textOf(wait, 'status') === 'waiting'))
  const { icon: Icon, look } = mark === 'ahead' ? { icon: undefined, look: '' } : MARKS[mark]
  const undo = last(parts.tries, `undo:${node}`)
  const call = callAt(parts, node, terms.operationOf)
  const ref = refOfCall(call)
  const record = ref === undefined ? undefined : names(ref)
  const title = said === undefined ? words(step.id) : step.operation === undefined && !step.wait && !said.computes ? said.name : stepHeading(said)
  const [first] = rows
  return (
    <li className="group relative grid grid-cols-[1.75rem_1fr] gap-x-3 pb-5 last:pb-0" data-mark={mark}>
      <span aria-hidden="true" className="absolute top-8 bottom-1 left-3.5 w-px bg-border group-last:hidden" />
      <span aria-hidden="true" className={cn('flex size-7 items-center justify-center rounded-full border bg-card text-xs tabular-nums', look, mark === 'ahead' && 'text-muted-foreground')}>
        {Icon === undefined ? n : <Icon className="size-4" />}
      </span>
      <div className={cn('flex min-w-0 flex-col gap-1 pt-0.5 text-sm wrap-anywhere', mark === 'ahead' && 'text-muted-foreground')}>
        <p className={cn(mark !== 'ahead' && 'font-medium')}>
          <bdi>{of === undefined ? title : t('run.entry-for', { what: title, of })}</bdi>
          {mark !== 'ahead' && <span className="sr-only"> {t(`run.mark-${mark}`)}</span>}
        </p>
        {mark === 'ahead' ? (
          <p className={unread ? undefined : 'sr-only'}>{t(unread ? 'run.mark-unread' : 'run.mark-ahead')}</p>
        ) : (
          <div className="flex flex-col gap-1 text-muted-foreground">
            {record !== undefined && first?.status !== 'skipped' && <p>{record.to === undefined ? record.text : <Link to={record.to} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">{record.text}</Link>}</p>}
            {own.filter((wait) => textOf(wait, 'status') !== 'timed_out' || !rows.some((one) => one.code === 'wait_timeout' && one.try === member(wait, 'try') && expectedBy(step, one))).map((wait) => (
              <p key={textOf(wait, 'id')}>{waitText(wait, names)}</p>
            ))}
            {rows.filter((one) => own.length === 0 || one.status !== 'completed').map((one) => (
              <p key={one.try}>
                <Try row={one} expected={expectedBy(step, one)} />
              </p>
            ))}
            {row !== undefined && step.body === undefined && <Kept row={row} step={step} about={about} />}
            {undo !== undefined && <p>{undo.status === 'completed' ? t('run.undone-at', { at: timeText(undo.ended) }) : isOpen(undo) ? t('run.undo-unknown') : t('run.undo-refused', { at: timeText(undo.ended) })}</p>}
            {items.length > 0 && (
              <p>{t('run.items', { count: items.length, many: terms.many(terms.operationOf(step.operation ?? '')?.resource ?? '') })}</p>
            )}
            {items.length === 0 && step.body !== undefined && row?.status === 'completed' && <p>{t('run.items-none')}</p>}
          </div>
        )}
        {items.length > 0 && (
          <ol className="mt-2 flex flex-col">
            {items.slice(0, EACH).flatMap((item, i) =>
              (step.body ?? NONE).flatMap((one) => {
                const inner = `${node}:${String(i)}:${one.id}`
                if (parts.tries.get(inner) === undefined) return []
                return [<Entry key={inner} about={about} step={{ ...one, within: step }} said={said?.steps.find(({ id }) => id === one.id)} node={inner} waits={NONE} n={i + 1} of={names({ resource: terms.operationOf(step.operation ?? '')?.resource ?? '', id: textOf(item, 'id') }).text} />]
              }),
            )}
          </ol>
        )}
        {items.length > EACH && <p className="text-muted-foreground">{t('run.items-more', { count: items.length - EACH })}</p>}
      </div>
    </li>
  )
}

function Timeline({ about, waits, more, title }: { about: About; waits: readonly Doc[]; more: boolean; title: string }) {
  const { parts, terms } = about
  const begun = new Set([...parts.tries.keys()].map((node) => atOf(node)).map(({ each, step }) => each ?? step))
  const begunTo = parts.steps.findLastIndex(({ id }) => begun.has(id))
  const said = useMemo(() => flowWords(parts.definition, terms).steps, [parts.definition, terms])
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{title}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <ol aria-label={title} className="flex flex-col">
          {parts.steps.map((step, i) => (
            <Entry key={step.id} about={about} step={step} said={said[i]} node={step.id} waits={waits} n={i + 1} unread={parts.more && i <= begunTo} />
          ))}
        </ol>
        {more && <p className="mt-4 text-sm text-muted-foreground">{t('approval.more')}</p>}
      </CardContent>
    </Card>
  )
}

/** What whoever started a run acted through. */
function viaOf(run: Doc): readonly string[] {
  const via = member(run, 'started_via')
  return Array.isArray(via) ? via.filter((id) => typeof id === 'string') : []
}

/** Whoever or whatever started a run. */
function Started({ run }: { run: Doc }) {
  const by = textOf(run, 'started_by')
  const via = viaOf(run)
  const named = useNamed()
  const at = timeText(textOf(run, 'created_at'))
  if (by === '') return t(textOf(run, 'due_at') !== '' ? 'run.started-due' : isTold(run, 'started_by') ? 'run.started-itself' : 'run.started-bare', { at })
  return (
    <>
      {t('run.started', { at })} <Id part={who(by)} />
      {named(who(by)).isFlow === true ? <Chain by={who(by)} through={via} /> : via.length > 0 && `, ${t('actor.through-program')}`}
    </>
  )
}

/** A run with its parts, the words its flow is said with, and the names of what it speaks of. */
interface RunNow {
  readonly parts: RunParts
  readonly terms: FlowTerms | undefined
  readonly names: RecordNames
  /** The resource of the record that started it; empty when this person cannot know. */
  readonly resource: string
  readonly people: readonly IdPart[]
}

const madeId = (step: Step, row: StepRow): readonly string[] => Object.entries(row.ok).flatMap(([name, id]) => (step.outputs[name] === '$response.body#/id' && typeof id === 'string' ? [id] : []))

/** Every record that the page of a run names. */
function refsIn(run: Doc, parts: RunParts, terms: FlowTerms | undefined, resource: string, waits: readonly Doc[]): readonly Ref[] {
  const own = recordOf(run, resource)
  if (terms === undefined) return own === undefined ? [] : [own]
  const nodes = [...new Set([...parts.steps.map(({ id }) => id), ...parts.tries.keys()])]
  const calls = nodes.map((node) => callAt(parts, node, terms.operationOf))
  const made = nodes.flatMap((node, i): readonly Ref[] => {
    const [call, row, step] = [calls[i], last(parts.tries, node), stepAt(parts, atOf(node))]
    return call?.record !== 'made' || row === undefined || step === undefined ? [] : madeId(step, row).map((id) => ({ resource: call.resource, id }))
  })
  const items = parts.steps.flatMap((step) => (step.body === undefined ? [] : itemsOf(parts, step.id).slice(0, EACH).map((item) => ({ resource: terms.operationOf(step.operation ?? '')?.resource ?? '', id: textOf(item, 'id') }))))
  return [...(own === undefined ? [] : [own]), ...refsOf(calls), ...made, ...items, ...waits.map((wait) => ({ resource: textOf(wait, 'resource'), id: textOf(wait, 'record_id') }))]
}

function useRun({ run: first, version, steps, waits, paths, more }: RunRead, run: Doc): RunNow {
  const definition = member(seen(version) ?? NOTHING, 'definition')
  const resource = startOf(seen(version))
  const terms = useFlowTerms(useMemo(() => (definition === undefined ? NONE : [definition]), [definition]))
  const parts = useMemo((): RunParts => ({ run, definition, steps: stepsOf(definition), tries: triesOf((seen(steps) ?? NONE).map(stepRowOf)), seen: steps.state === 'is', more, waitsAt: textOf((seen(waits) ?? NONE).find((wait) => textOf(wait, 'status') === 'waiting') ?? NOTHING, 'node') }), [run, definition, steps, waits, more])
  const names = useRecordNames(useMemo(() => refsIn(run, parts, terms, resource, seen(waits) ?? NONE), [run, parts, terms, resource, waits]), paths)
  const people = useMemo(() => [textOf(first, 'started_by'), ...(seen(steps) ?? NONE).map((doc) => textOf(doc, 'settled_by')), ...viaOf(first)].filter((id) => id !== '').map(who), [first, steps])
  return { parts, terms, names, resource, people }
}
const NOTHING = {}

function RunNowOf({ read, title, again }: { read: RunRead; title: string; again: () => void }) {
  const changes = changesOf(useHypermedia())
  const run = latest(useSyncExternalStore(changes.subscribe, changes.get), read.run)
  return run === undefined ? <Gone plural="flow_runs" title={title} /> : <WholeRun read={read} run={run} again={again} />
}

function WholeRun({ read, run, again }: { read: RunRead; run: Doc; again: () => void }) {
  const phone = useIsMobile()
  const { lists } = use(MeContext)
  const { parts, terms, names, resource, people } = useRun(read, run)
  const [flow, stepDocs, waitDocs] = [seen(read.flow), seen(read.steps), seen(read.waits)]
  // (a version that does not tell what it says is one this person may not read)
  const isTold_ = parts.definition !== undefined
  /** The run that was just told that its step was done, or was tried again: it goes on by itself in a moment. */
  const [pressed, setPressed] = useState<Doc>()
  const tooLate = useOver(pressed, GOES_ON_MS)
  const next = nextOf(parts)
  const status = textOf(run, 'status')
  const claim = member(run, 'settlement')
  const goesOn = !tooLate && next.kind === 'again' && isObject(claim) && claim['landed'] === true && last(parts.tries, String(claim['node']))?.status === 'completed'
  useWatch(['running', 'compensating'].includes(status) || goesOn, again)
  const canSay = useAfter(next.kind === 'settle' ? settledFrom(next.row) : 0)
  const name = titleOf(run, flow, resource, names)
  const then = () => {
    setPressed(run)
    again()
  }
  const about = terms === undefined || stepDocs === undefined || !isTold_ ? undefined : { parts, terms, names }
  const known = about ?? (isTold_ && terms === undefined ? 'pending' : undefined)
  const stopped = status === 'incident'
  const why = whyOf(parts, next)
  const call = next.kind === 'settle' && about !== undefined ? callAt(about.parts, next.row.node, about.terms.operationOf) : undefined
  const look = lookAt(call, names, read.paths, lists)
  const acts = known === 'pending' || goesOn ? { main: undefined, settle: NONE, others: NONE, notes: NONE } : actsOf(run, about, next, { say: canSay, look }, name, then)
  const waiting = (waitDocs ?? NONE).find((wait) => textOf(wait, 'status') === 'waiting')
  const buttons = (bar: boolean) => <Buttons run={run} acts={acts} look={look === 'pending' ? undefined : look} bar={bar} />
  // (what a person would type a body for is none of theirs to ask for: a step is told of by the buttons)
  const waits = waitsOf(run).filter((one) => one.name !== 'settle')
  const nothing: About = { parts, terms: terms ?? NO_TERMS, names }
  const stepName = why.node === '' ? undefined : shortText(about ?? nothing, why.node)
  return (
    <Actors ids={people}>
      <Page
        name={name}
        about={
          <>
            <p className="leading-6 text-foreground">
              <Badge className="mr-1" variant={stopped ? 'destructive' : 'secondary'}>{stateOf(run, waiting !== undefined)}</Badge>{' '}
              {stopped && <bdi>{stepName === undefined ? t('run.since', { at: timeText(textOf(run, 'updated_at')) }) : t('run.at', { step: stepName, at: timeText(textOf(run, 'updated_at')) })}</bdi>}
              {!stopped && waiting !== undefined && status === 'running' && <bdi>{waitText(waiting, names, 'for')}</bdi>}
            </p>
            <p className="mt-1">
              <Started run={run} />
              {' · '}
              {read.flow.state === 'is' ? (
                <Link to={`/flows/${textOf(run, 'flow_id')}`} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
                  {t('run.open-flow')}
                </Link>
              ) : (
                t(read.flow.state === 'none' ? 'run.flow-none' : 'run.flow-may-not')
              )}
            </p>
          </>
        }
        buttons={!phone && buttons(false)}
        foot={phone && buttons(true)}
      >
        {goesOn && (
          <output className="text-sm">{t('run.goes-on')}</output>
        )}
        {stopped && !goesOn && known !== 'pending' && (
          <Why about={about ?? nothing} why={why} next={next} notes={acts.notes} resource={(about === undefined ? undefined : callAt(about.parts, why.node, about.terms.operationOf))?.resource ?? ''} from={next.kind === 'settle' && !canSay ? timeText(new Date(settledFrom(next.row)).toISOString()) : undefined} />
        )}
        {!stopped && acts.notes.length > 0 && ['running', 'paused'].includes(status) && <p className="text-sm text-muted-foreground">{acts.notes.join(' ')}</p>}
        <WaitsFor all={waits.map((one) => ({ target: { doc: run, fields: NONE }, waits: one }))} />
        {known === 'pending' ? (
          <Loading />
        ) : about !== undefined ? (
          <Timeline about={about} waits={waitDocs ?? NONE} more={read.more} title={t('run.happened')} />
        ) : (
          <p className="text-sm text-muted-foreground">{t(stepDocs === undefined ? 'run.steps-unseen' : read.version.state === 'none' ? 'run.version-none' : 'run.version-unseen')}</p>
        )}
        {read.waits.state === 'unseen' && about?.parts.steps.some(({ wait }) => wait !== undefined) === true && <p className="text-sm text-muted-foreground">{t('run.waits-unseen')}</p>}
      </Page>
    </Actors>
  )
}
/** How long the page waits for the engine to go on by itself after it was told that a step was done; then whoever told it may do it. */
const GOES_ON_MS = 15_000
const NO_TERMS: FlowTerms = { one: undefined, oneOf: spaced, fieldsOf: () => NONE, many: spaced, listOf: () => undefined, at: () => undefined, acts: () => false, operationOf: () => undefined }

/** The record that a step was about, or the list of what it would have made, when this person may open it. */
function lookAt(call: Call | undefined, names: RecordNames, paths: ReadonlyMap<string, string>, lists: { readonly has: (path: string) => boolean }): Look {
  const ref = refOfCall(call)
  if (ref !== undefined) {
    const { to, text, state } = names(ref)
    return state === 'pending' ? state : to === undefined ? undefined : { to, text: t('run.look', { record: text }) }
  }
  const list = call?.record === 'made' ? paths.get(call.resource) : undefined
  return list === undefined || !lists.has(list) ? undefined : { to: list, text: t('run.look-list', { many: spaced(list.slice(1)) }) }
}

/** One run. */
export function RunView({ plural, id, title }: ViewProps) {
  const loaded = useLoad(`/${plural}/${id}`, readRun)
  switch (loaded.state) {
    case 'loading':
      return <Loading />
    case 'failed':
      return <ProblemScreen problem={loaded.problem} again={loaded.again} />
    case 'ready':
      return <RunNowOf read={loaded.data} title={title} again={loaded.again} />
  }
}

// ---- The list of them

interface Line {
  readonly run: Doc
  readonly flow: string
  readonly record: string
  readonly state: string
  readonly why: string
  readonly since: string
}

/** The runs of a part of the list, each on one line where there is room for it. */
function Lines({ title, empty, lines, more = false }: { title: string; empty: string | undefined; lines: readonly Line[]; more?: boolean }) {
  if (lines.length === 0 && empty === undefined) return null
  return (
    <section className="flex flex-col gap-3">
      <h2 className="text-lg font-semibold">{title}</h2>
      {lines.length === 0 ? (
        <p className="text-sm text-muted-foreground">{empty}</p>
      ) : (
        <ul aria-label={title} className="flex flex-col divide-y rounded-lg border bg-card text-sm">
          {lines.map(({ run, flow, record, state, why, since }) => (
            <li key={textOf(run, 'id')} className="relative grid min-w-0 gap-x-4 gap-y-1 px-4 py-3 wrap-anywhere first:rounded-t-lg last:rounded-b-lg hover:bg-accent lg:grid-cols-[minmax(0,10rem)_minmax(0,15rem)_minmax(0,1fr)_auto] lg:items-baseline">
              <Link to={`/flow_runs/${textOf(run, 'id')}`} className="font-medium after:absolute after:inset-0">
                <bdi>{flow}</bdi>
              </Link>
              <bdi>{record}</bdi>
              <span className="text-muted-foreground lg:text-foreground">{why === '' ? state : why}</span>
              <span className="whitespace-nowrap text-muted-foreground tabular-nums">{since}</span>
            </li>
          ))}
        </ul>
      )}
      {more && <p className="text-sm text-muted-foreground">{t('approval.more')}</p>}
    </section>
  )
}

function Parts({ read }: { read: RunsRead }) {
  const { stopped, live, over, more, flows, versions, steps, waits, paths } = read
  const all = useMemo(() => [...stopped, ...live, ...over], [stopped, live, over])
  const definitions = useMemo(() => [...new Set(stopped.map((run) => textOf(run, 'flow_version_id')))].flatMap((id) => { const version = versions.get(id); return version === undefined ? [] : [member(version, 'definition')] }), [stopped, versions])
  const terms = useFlowTerms(definitions) ?? NO_TERMS
  const partsOf = useMemo(() => {
    const rows = new Map<string, Doc[]>()
    for (const doc of steps) rows.set(textOf(doc, 'flow_run_id'), [...(rows.get(textOf(doc, 'flow_run_id')) ?? []), doc])
    return (run: Doc): RunParts => {
      const definition = member(versions.get(textOf(run, 'flow_version_id')) ?? {}, 'definition')
      return { run, definition, steps: stepsOf(definition), tries: triesOf((rows.get(textOf(run, 'id')) ?? []).map(stepRowOf)), seen: true, more: false }
    }
  }, [steps, versions])
  const resourceOf = (run: Doc) => startOf(versions.get(textOf(run, 'flow_version_id')))
  const refs = useMemo(() => all.flatMap((run) => recordOf(run, startOf(versions.get(textOf(run, 'flow_version_id')))) ?? []), [all, versions])
  const names = useRecordNames(refs, paths)
  const lineOf = (run: Doc): Line => {
    const [flow, record] = [flows.get(textOf(run, 'flow_id')), recordOf(run, resourceOf(run))]
    const parts = partsOf(run)
    const why = whyOf(parts, nextOf(parts))
    const isStopped = textOf(run, 'status') === 'incident'
    return {
      run,
      flow: flow === undefined ? t('run.flow-unseen') : titleOfRule(flow),
      // (that it is about none is not said of a run that does not tell it)
      record: record !== undefined ? names(record).text : isTold(run, 'record_id') || textOf(run, 'due_at') !== '' ? t('run.record-none') : '',
      state: stateOf(run, waits.has(textOf(run, 'id'))),
      why: isStopped ? briefText({ parts, terms, names }, why) : '',
      since: timeText(textOf(run, isStopped ? 'updated_at' : 'created_at')),
    }
  }
  return (
    <>
      <Lines title={t('run.stopped')} empty={t('run.none-stopped')} lines={stopped.map(lineOf)} more={more.stopped} />
      <Lines title={t('run.live')} empty={undefined} lines={live.map(lineOf)} more={more.live} />
      <Lines title={t('run.over')} empty={undefined} lines={over.map(lineOf)} more={more.over} />
    </>
  )
}

/** The runs of every flow, or of one. */
function Runs({ path }: { path: string }) {
  const loaded = useLoad(path, readRuns)
  if (loaded.state === 'loading') return <Loading />
  return loaded.state === 'failed' ? <ProblemPanel problem={loaded.problem} /> : <Parts read={loaded.data} />
}

export function RunsView({ plural, title }: { plural: string; title: string }) {
  return (
    <Page name={title} about={t('run.about')}>
      <Runs path={`/${plural}`} />
    </Page>
  )
}

/** The runs of one flow, on its page. */
export const RunsOf = ({ flow }: { flow: string }) => <Runs path={`/flow_runs?${new URLSearchParams({ flow_id: flow }).toString()}`} />
