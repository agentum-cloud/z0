// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The box of the conditions of a line: what they may read, the conditions and their groups, and whether each is so for one request on one record. It works on a table of
// its own, which the page keeps with what else was changed; nothing is in the line until it is put there. Whether something is so is the service's to say
// (logic/is-it-so.ts), asked as the page of a trial asks (trial.tsx).
import { Check, CircleHelp, Copy, FolderPlus, Lock, Minus, Pencil, Plus, Search, StepBack, StepForward, Trash2, Undo2 } from 'lucide-react'
import { type ReactNode, createContext, use, useEffect, useEffectEvent, useId, useMemo, useRef, useState } from 'react'
import { Actors, useNamed } from '../components/actor'
import { OpenCondition } from '../components/condition'
import { Question } from '../components/question'
import { Line, useTerms } from '../components/rule'
import { type Changing, ChangingContext, type Typing } from '../components/rule-value'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '../components/ui/dialog'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { who } from '../logic/actors'
import type { ResourcePage } from '../logic/catalogue'
import { type Name, calledName, emptiesIn, nameTurned, neverIn, openedOf, saidName, sectionsOf } from '../logic/condition'
import { type So, WHOLE, type When, questionOf, soOf, unseenIn } from '../logic/is-it-so'
import { idsOfTable } from '../logic/rule'
import { BLANK, type Together, addCondition, copyCondition, groupIn, insertAt, isBlank, isUnsaid, literalAt, mayNest, partsOfLine, piecesIn, putAt, regroupAt, rowAt, sameTable, settled, takeAt, wrapAt } from '../logic/rule-edit'
import { isWhole } from '../logic/trial'
import { type Place, type Terms, actionWords, joined, placeIn, placesOf, plain, sentence, tableWords } from '../logic/words'
import { type Control, type PermissionAnswer, type WriteMethod, canonicalJson } from '../sdk'
import { Everybody, NeverSo, isOfChange } from './rule-line'
import { NoAnswer, type Side, WhatIsTried, makeUp, useAsked, useTried } from './trial'

/** What stands in the box: the line it is of, the condition that is open, and the table with what was changed in it. */
export interface Boxed {
  readonly line: string
  readonly at: string | undefined
  readonly table: unknown
}

interface BoxProps {
  boxed: Boxed
  /** The line in the table of the page, and what the box began with. */
  i: number
  base: unknown
  name: string
  rule: string
  resource: string
  names: readonly Name[]
  /** All the actions there are. */
  actions: readonly string[]
  operations: ResourcePage['operations']
  /** Asks what a table says; absent for whoever may not. */
  control: Control<WriteMethod> | undefined
  onChange: (boxed: Boxed) => void
  onPut: (table: unknown) => void
  onLeave: () => void
  /** Gives the focus back. */
  onClosed: () => void
  /** What the lines are called that a value counts in. */
  linesOf: (at: string) => readonly string[]
}

/** What every piece of the box reads. */
interface Whole {
  readonly table: unknown
  readonly i: number
  readonly place: Place
  readonly names: readonly Name[]
  readonly effect: unknown
  readonly open: string | undefined
  readonly so: ReadonlyMap<string, So>
  readonly mayRead: (name: Name) => boolean
  readonly onOpen: (at: string | undefined) => void
  /** What writes a field that a condition compares. */
  readonly operations: ResourcePage['operations']
  readonly actions: readonly string[]
  /** How often something was taken back: a box that is open then begins anew with what is there. */
  readonly turn: number
  /** Another table, and which condition is open then; the one that is open now, without it. `typed`: the place where it was typed, which is one change however many letters it has. */
  readonly onTable: (table: unknown, open?: { readonly at: string | undefined }, typed?: string) => void
}
const WholeContext = createContext<Whole | undefined>(undefined)
function useWhole(): Whole {
  const whole = use(WholeContext)
  if (whole === undefined) throw new Error('a condition stands in its box')
  return whole
}

const SO = { yes: Check, no: Minus, before: StepBack, after: StepForward, unknown: CircleHelp, hidden: Lock } as const
/** Whether it is so here. It is no fault that something is not. */
function IsSo({ at }: { at: string }) {
  const { so } = useWhole()
  const is = so.get(at)
  if (is === undefined) return null
  const Mark = SO[is]
  return (
    <Badge variant="outline" data-so={is} className={cn('gap-1', is !== 'yes' && 'text-muted-foreground')}>
      <Mark aria-hidden="true" className={is === 'yes' ? 'text-success' : undefined} />
      {t(`box.so-${is}`)}
    </Badge>
  )
}

/** A button that is a picture alone, named by what it does and of what. The second press of a double one is none: what it would be on has moved there under the hand. */
const Icon = ({ called, of, icon: Picture, onPress }: { called: string; of: string; icon: typeof Copy; onPress: () => void }) => (
  <Button type="button" variant="ghost" size="icon" className="size-8" title={called} aria-label={`${called}: ${of}`} onClick={(event) => { if (event.detail < 2) onPress() }}>
    <Picture aria-hidden="true" />
  </Button>
)

/** The buttons of a condition or of a group, whose names say of what they are. */
function Buttons({ at, said, children }: { at: string; said: string; children?: ReactNode }) {
  const { table, i, onTable } = useWhole()
  const copy = copyCondition(table, i, at)
  return (
    <div className="flex shrink-0 items-center gap-1">
      {children}
      {mayNest(table, copy, i) && <Icon called={t('box.copy')} of={said} icon={Copy} onPress={() => { onTable(copy, { at: undefined }) }} />}
      <Icon called={t('box.take')} of={said} icon={Trash2} onPress={() => { onTable(takeAt(table, at), { at: undefined }) }} />
    </div>
  )
}

/** What is said of a value that may be empty, where a comparison reads one. A line that refuses counts what it cannot tell; one that allows does not, and neither does a group that says none. */
function Empties({ node, isInNone }: { node: unknown; isInNone: boolean }) {
  const { names, place, effect } = useWhole()
  const empty = emptiesIn(node, names)
  if (empty.length === 0) return null
  const said = plain(joined(empty.map((name) => [saidName(place, name)]), 'or'))
  return <p className="text-xs text-muted-foreground">{t(effect === 'deny' ? 'box.empty-deny' : isInNone ? 'box.empty-none' : 'box.empty', { name: said })}</p>
}

function Condition({ at, node, isInNone }: { at: string; node: unknown; isInNone: boolean }) {
  const { table, i, place, names, open, mayRead, operations, actions, turn, onOpen, onTable } = useWhole()
  const called = useNamed()
  const changing = use(ChangingContext)
  const isOpen = open === at
  const opened = openedOf(node, names, place)
  const mayOpen = isBlank(node) || opened !== undefined
  const of = isUnsaid(node) ? undefined : sentence(place, node)
  const said = of === undefined ? t('box.unsaid') : plain(of, (id) => called(id).text)
  const wrapped = wrapAt(table, at)
  return (
    <li data-piece={at} className={cn('flex min-w-0 flex-col gap-2 rounded-md border bg-card p-3', isOpen && 'border-primary ring-1 ring-primary')}>
      <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
        <div className="min-w-40 flex-1 leading-7 wrap-anywhere">{of === undefined ? <p className="text-muted-foreground">{t(isBlank(node) ? 'box.choose-name' : 'box.unsaid')}</p> : (
          // (while it is open its values are changed in its boxes alone)
          <ChangingContext value={isOpen ? undefined : changing}>
            <Line of={of} />
          </ChangingContext>
        )}</div>
        <Buttons at={at} said={said}>
          {mayOpen && (
            <Button type="button" variant="ghost" size="sm" aria-expanded={isOpen} aria-label={`${t(isOpen ? 'box.close' : 'line.change')}: ${said}`} onClick={() => { onOpen(isOpen ? undefined : at) }}>
              {!isOpen && <Pencil aria-hidden="true" />}
              {t(isOpen ? 'box.close' : 'line.change')}
            </Button>
          )}
          {!isBlank(node) && mayNest(table, wrapped, i) && (
            <Button type="button" variant="ghost" size="sm" aria-label={`${t('box.group')}: ${said}`} onClick={() => { onTable(wrapped, { at: `${at}/any/1` }) }}>
              <FolderPlus aria-hidden="true" />
              {t('box.group')}
            </Button>
          )}
        </Buttons>
      </div>
      {isOpen && mayOpen && <OpenCondition key={turn} node={node} names={names} place={place} mayRead={mayRead} isOfChange={isOfChange(table, i, actions)} onChange={(next, isTyped) => { onTable(putAt(table, at, next), undefined, isTyped === true ? at : undefined) }} />}
      {!isInNone && <NeverSo never={neverIn(node, table, i, actions, operations)} place={place} onBefore={(before) => { onTable(putAt(table, at, before)) }} />}
      {!mayOpen && <p className="text-xs text-muted-foreground">{t('box.closed')}</p>}
      <Empties node={node} isInNone={isInNone} />
      <div className="min-h-6">{/* (its place is kept while it is asked anew) */}
        <IsSo at={at} />
      </div>
    </li>
  )
}

const HOWS: readonly Together[] = ['all', 'any', 'none']

/** Another condition, and another group, at the end of a list of them. */
function Adds({ add }: { /** The table with one more at the end of this list, and the place of it. */ add: (node: unknown) => readonly [table: unknown, at: string] }) {
  const { table, i, onTable } = useWhole()
  const [more, at] = add(BLANK)
  const [group, groupAt] = add({ any: [BLANK] })
  return (
    <div className="flex flex-wrap gap-2">
      <Button type="button" variant="outline" size="sm" onClick={() => { onTable(more, { at }) }}>
        <Plus aria-hidden="true" />
        {t('line.add-condition')}
      </Button>
      {mayNest(table, group, i) && (
        <Button type="button" variant="ghost" size="sm" onClick={() => { onTable(group, { at: `${groupAt}/any/0` }) }}>
          <FolderPlus aria-hidden="true" />
          {t('box.add-group')}
        </Button>
      )}
    </div>
  )
}

function GroupOf({ at, isInNone }: { at: string; isInNone: boolean }) {
  const { table, i, onTable } = useWhole()
  const id = useId()
  const group = groupIn(literalAt(table, at))
  if (group === undefined) return null
  const list = `${at}${group.list}`
  const said = t(`box.${group.how}`)
  return (
    <li data-piece={at} className="min-w-0">
      <fieldset aria-labelledby={id} className={cn('flex min-w-0 flex-col gap-3 rounded-lg border-l-4 bg-muted/50 p-3', group.how === 'any' ? 'border-info' : 'border-border')}>
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
          <span id={id} className="sr-only">{said}</span>
          <NativeSelect aria-label={t('box.how')} value={group.how} onChange={(event) => { const how = HOWS.find((one) => one === event.target.value); if (how !== undefined) onTable(regroupAt(table, at, how), { at: undefined }) }}>
            {HOWS.map((how) => {
              const fits = mayNest(table, regroupAt(table, at, how), i)
              return <NativeSelectOption key={how} value={how} disabled={!fits}>{fits ? t(`box.${how}`) : t('box.too-deep', { how: t(`box.${how}`) })}</NativeSelectOption>
            })}
          </NativeSelect>
          <div className="flex items-center gap-2">
            <IsSo at={at} />
            <Buttons at={at} said={said} />
          </div>
        </div>
        <Pieces ats={group.of.map((_, k) => `${list}/${String(k)}`)} isInNone={isInNone || group.how === 'none'} />
        <Adds add={(node) => [insertAt(table, list, group.of.length, node), `${list}/${String(group.of.length)}`]} />
      </fieldset>
    </li>
  )
}

function Pieces({ ats, isInNone }: { ats: readonly string[]; isInNone: boolean }) {
  const { table } = useWhole()
  return (
    <ul className="flex min-w-0 flex-col gap-3">
      {ats.map((at) => (groupIn(literalAt(table, at)) === undefined ? <Condition key={at} at={at} node={literalAt(table, at)} isInNone={isInNone} /> : <GroupOf key={at} at={at} isInNone={isInNone} />))}
    </ul>
  )
}

/** The names that there are, by where they come from. A press puts one into the condition that is open, or begins another with it. */
function Names({ onPick }: { onPick: (name: Name) => void }) {
  const { names, place, mayRead, table, i, actions } = useWhole()
  const isBoth = isOfChange(table, i, actions)
  const id = useId()
  const [find, setFind] = useState('')
  const some = sectionsOf(names, place, find)
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <div className="relative">
        <Search aria-hidden="true" className="absolute top-2.5 left-2.5 size-4 text-muted-foreground" />
        <Input aria-label={t('read.find')} placeholder={t('read.find')} autoComplete="off" className="pl-8" value={find} onChange={(event) => { setFind(event.currentTarget.value) }} />
      </div>
      {some.map(({ from, names: here }) => (
        <fieldset key={from} aria-labelledby={`${id}-${from}`} className="flex min-w-0 flex-col gap-1">
          <h4 id={`${id}-${from}`} className="text-xs font-medium text-muted-foreground">
            {t(from === 'record' && isBoth ? 'read.from-both' : `read.from-${from}`)}
          </h4>
          {here.map((name) => {
            const may = mayRead(name)
            return (
              <button key={name.field} type="button" aria-disabled={!may} className="flex w-full min-w-0 cursor-pointer flex-col rounded-md px-2 py-1.5 text-left wrap-anywhere hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring aria-disabled:cursor-default" onClick={() => { if (may) onPick(name) }}>
                <span className={cn('font-medium', !may && 'text-muted-foreground')}>{calledName(place, name)}</span>
                <span className="font-mono text-xs text-muted-foreground">{name.field}</span>
                {!may && <span className="text-xs text-muted-foreground">{t('read.not-for', { actions: plain(joined(actionWords(name.refused), 'or')) })}</span>}
              </button>
            )
          })}
        </fieldset>
      ))}
      {some.length === 0 && <p className="text-muted-foreground">{`${t('filter.none-found')} ${t('read.none-found')}`}</p>}
    </div>
  )
}

/** Which of the conditions are so, for what is chosen beside them. What reads something that may not be seen is asked no more, so that the rest is told all the same. */
function useIsItSo({ table, i, rule, resource, control, only }: { table: unknown; i: number; rule: string; resource: string; control: Control<WriteMethod>; only: readonly string[] | undefined }) {
  const tried = useTried(rule, resource, '', only)
  const said = tried?.said
  /** What may not be seen of this record by this person: of the next it is asked anew. */
  const key = canonicalJson(said ?? null)
  const [unseen, setUnseen] = useState<{ readonly key: string; readonly marks: ReadonlySet<string> }>({ key, marks: new Set() })
  const marks = unseen.key === key ? unseen.marks : NO_MARKS
  const question = useMemo(() => (said === undefined ? undefined : questionOf(table, i, said.action, marks)), [table, i, said, marks])
  const sides = useMemo((): readonly Side[] => Object.entries(question?.tables ?? {}).map(([when, held]) => ({ key: when as When, title: '', table: held, asked: { table: held }, page: '' })), [question])
  const { answers, asks, looked } = useAsked({ said: said ?? NO_SAID, me: '', slots: [], fields: [], path: undefined, ...tried, control, sides, resource })
  // (of two answers the one that says nothing is the one to speak of)
  const outcomes = useMemo(() => sides.map((side) => ({ side, outcome: answers?.get(side.key)?.outcome })), [sides, answers])
  const { outcome, side } = outcomes.find((one) => one.outcome !== undefined && one.outcome.state !== 'said') ?? outcomes[0] ?? {}
  const refusal = outcome?.state === 'refused' && (outcome.problem.code === 'not_shown' || outcome.problem.code === 'list_not_shown') ? outcome.problem.field : undefined
  const mark = refusal === undefined || question === undefined ? undefined : unseenIn(question, table, refusal)
  if (mark !== undefined && !marks.has(mark)) setUnseen({ key, marks: new Set([...marks, mark]) })
  const so = useMemo(() => (question === undefined ? NOTHING : soOf(question, Object.fromEntries(outcomes.map((one) => [one.side.key, answerIn(one.outcome)])))), [question, outcomes])
  return { tried, tables: useMemo(() => [table], [table]), asks, looked, outcome: mark === undefined ? outcome : undefined, side, so }
}
const NO_MARKS: ReadonlySet<string> = new Set()
const NO_SAID = { list: '', who: '', how: 'person', action: '', made: false, record: '', is: {}, sends: {}, facts: {}, inputs: {} } as const
const NOTHING: ReadonlyMap<string, So> = new Map()
type Outcome = NonNullable<ReturnType<NonNullable<ReturnType<typeof useAsked>['answers']>['get']>>['outcome']
const answerIn = (outcome: Outcome | undefined): PermissionAnswer | undefined => (outcome?.state === 'said' && 'effect' in outcome.answer ? outcome.answer : undefined)

/** "Is it so?": who asks for what on which record, and what is so then of all of it. */
function IsItSo({ of, resource, terms, isUnfinished, effect }: { of: ReturnType<typeof useIsItSo>; resource: string; terms: Terms; /** Something of a condition is still to be said. */ isUnfinished: boolean; effect: unknown }) {
  const which = useRef<HTMLDivElement>(null)
  const { tried, outcome, side, so } = of
  if (tried === undefined) return <output className="text-muted-foreground">{t('list.loading')}</output>
  const is = so.get(WHOLE)
  return (
    <div className="flex min-w-0 flex-col gap-4 @4xl:min-h-0 @4xl:flex-1 @4xl:gap-0">
      {/* (it stays in sight while its questions are answered: over them in a column of its own, and at the top of what scrolls where all is one column) */}
      <div aria-live="polite" className="sticky top-0 z-10 flex shrink-0 @4xl:static @4xl:mx-4 min-w-0 flex-col gap-1 rounded-lg border bg-card p-3 shadow-sm wrap-anywhere">
        <p className="text-xs text-muted-foreground">{t('box.whole')}</p>
        {is !== undefined && <p className="text-lg leading-snug font-semibold">{t(`box.whole-${is}`)}</p>}
        {(is === 'before' || is === 'after') && <p className="text-xs">{t(effect === 'deny' ? 'box.either-deny' : 'box.both-allow')}</p>}
        {is === undefined && outcome?.state === 'refused' && side !== undefined && <NoAnswer side={side} said={tried.said} resource={resource} fields={tried.fields} terms={terms} problem={outcome.problem} onMake={() => { makeUp(tried.say, which) }} />}
        {is === undefined && outcome?.state !== 'refused' && <p>{t(isUnfinished ? 'box.not-finished' : side === undefined ? 'box.nothing-to-ask' : outcome?.state === 'asks' ? 'try.asks' : outcome?.state === 'said' ? 'box.whole-unknown' : isWhole(tried.said, tried.slots) ? 'try.asking' : 'box.choose')}</p>}
      </div>
      <div className="relative flex min-w-0 flex-col gap-4 @4xl:min-h-0 @4xl:flex-1 @4xl:overflow-y-auto @4xl:p-4">
        <WhatIsTried of={tried} resource={resource} tables={of.tables} asks={of.asks} looked={of.looked} which={which} />
        <p className="text-xs text-muted-foreground">{t('box.conditions-alone')}</p>
      </div>
    </div>
  )
}

export function ConditionBox(props: BoxProps) {
  return props.control === undefined ? <Box {...props} so={NOTHING} right={<p className="@4xl:px-4">{t('try.may-not')}</p>} /> : <AskingBox {...props} control={props.control} />
}

function AskingBox({ control, ...props }: BoxProps & { control: Control<WriteMethod> }) {
  const { boxed: { table }, i, resource, rule } = props
  const { acts } = partsOfLine(table, i)
  // (a list of actions that is another object each time is no other question)
  const named = acts?.names.join(' ')
  const only = useMemo(() => (named === undefined ? undefined : named.split(' ').map((name) => (name === 'list' ? 'get' : name))), [named])
  const of = useIsItSo({ table, i, rule, resource, control, only })
  const terms = useTerms(resource, of.tables)
  return <Box {...props} control={control} so={of.so} right={terms === undefined ? null : <IsItSo of={of} resource={resource} terms={terms} isUnfinished={partsOfLine(table, i).conditions.some((at) => isUnsaid(literalAt(table, at)))} effect={literalAt(table, `${rowAt(i)}/then/effect`)} />} who={of.tried?.said.who} />
}

function Box({ boxed, i, base, name, resource, names, actions, operations, so, right, who: asks, onChange, onPut, onLeave, onClosed, linesOf }: BoxProps & { so: ReadonlyMap<string, So>; right: ReactNode; who?: string | undefined }) {
  const { table, at: open } = boxed
  const terms = useTerms(resource, useMemo(() => [table], [table]))
  const place = useMemo(() => (terms === undefined ? undefined : placeIn(table, resource, terms, placesOf(table))), [table, resource, terms])
  const ids = useMemo(() => [...(asks === undefined || asks === '' ? [] : [who(asks)]), ...(terms === undefined ? [] : idsOfTable(tableWords(table, resource, terms)))], [asks, table, resource, terms])
  const { acts, conditions } = partsOfLine(table, i)
  const [typing, setTyping] = useState<Typing>()
  const [asking, setAsking] = useState(false)
  const [isStopped, setIsStopped] = useState(false)
  const content = useRef<HTMLDivElement>(null)
  const isChanged = !sameTable(settled(table, base, i), settled(base, base, i))
  /** What there was before each change, and where the last was typed. */
  const [past, setPast] = useState<readonly Boxed[]>([])
  const [typedAt, setTypedAt] = useState<string>()
  const [turn, setTurn] = useState(0)
  const unsaid = conditions.flatMap((at) => piecesIn(literalAt(table, at), at)).find(({ node }) => groupIn(node) === undefined && isUnsaid(node))
  const leave = () => {
    if (isChanged) setAsking(true)
    else onLeave()
  }
  /** Where the keyboard goes on: the condition that is open, by the control that is asked for. */
  const point = (at: string | undefined, control = '[data-compared]') => {
    const piece = [...(content.current?.querySelectorAll<HTMLElement>('[data-piece]') ?? [])].find((one) => one.getAttribute('data-piece') === at)
    const to = piece?.querySelector<HTMLElement>(control) ?? piece?.querySelector<HTMLElement>('button, select, input') ?? content.current?.querySelector<HTMLElement>('[data-conditions]')
    to?.focus()
  }
  const [aim, setAim] = useState<{ readonly at: string | undefined; readonly control?: string }>()
  const pointNow = useEffectEvent(point)
  useEffect(() => {
    if (aim !== undefined) pointNow(aim.at, aim.control)
  }, [aim])
  const undo = () => {
    const [before] = past.slice(-1)
    if (before === undefined) return
    setPast(past.slice(0, -1))
    setTypedAt(undefined)
    setTurn((n) => n + 1)
    setTyping(undefined)
    setIsStopped(false)
    onChange(before)
  }
  const change = (after: unknown, to?: { readonly at: string | undefined }, typed?: string) => {
    if (typed === undefined || typed !== typedAt) setPast([...past.slice(-49), boxed])
    setTypedAt(typed)
    setIsStopped(false)
    setTyping(undefined)
    onChange({ ...boxed, table: after, at: to === undefined ? open : to.at })
    if (to !== undefined) setAim({ at: to.at })
  }
  const lineActions = acts?.names ?? actions
  const mayRead = (one: Name) => !one.refused.some((action) => lineActions.includes(action))
  if (place === undefined) return null
  const pick = (one: Name) => {
    const now = open === undefined ? undefined : literalAt(table, open)
    // (one that the box has no boxes for is not taken away by this: another begins)
    const [to, at] = open !== undefined && now !== undefined && (isBlank(now) || openedOf(now, names, place) !== undefined) ? [table, open] : added(BLANK)
    change(putAt(to, at, nameTurned(literalAt(to, at), one, names.filter(mayRead), place)), { at })
    setAim({ at, control: '[data-way]' })
  }
  const added = (node: unknown): readonly [unknown, string] => {
    const more = addCondition(table, i, node)
    return [more, partsOfLine(more, i).conditions.at(-1) ?? '']
  }
  const changing: Changing = { typing, onType: setTyping, onClaim: () => undefined, literal: (at) => literalAt(table, at), onTake: (at, value) => { change(putAt(table, at, value)) }, lines: linesOf }
  const whole: Whole = {
    table, i, place, names, open, so, mayRead, operations, actions, turn,
    effect: literalAt(table, `${rowAt(i)}/then/effect`),
    onOpen: (at) => { onChange({ ...boxed, at }); if (at !== undefined) setAim({ at }) },
    onTable: change,
  }
  const about = acts === undefined ? '' : plain(joined(actionWords(acts.names), 'or'))
  return (
    <Actors ids={ids}>
      <Dialog open onOpenChange={leave}>
        <DialogContent
          ref={content}
          showCloseButton={false}
          className="flex h-[calc(100dvh-2rem)] w-full flex-col gap-0 overflow-hidden p-0 text-sm sm:max-w-[min(90rem,calc(100%-2rem))]"
          onOpenAutoFocus={(event) => { event.preventDefault(); point(open) }}
          onCloseAutoFocus={(event) => { event.preventDefault(); onClosed() }}
          onInteractOutside={(event) => { event.preventDefault() }}
        >
          <div className="flex items-start justify-between gap-3 border-b px-5 py-3">
            <div className="min-w-0">
            <DialogTitle className="leading-snug wrap-anywhere">{t('box.title', { name })}</DialogTitle>
            <DialogDescription>{about === '' ? t('box.about') : t('box.about-actions', { actions: about })}</DialogDescription>
            </div>
            <Button type="button" variant="outline" size="sm" aria-disabled={past.length === 0} className="aria-disabled:cursor-default aria-disabled:opacity-50" onClick={undo}>
              <Undo2 aria-hidden="true" />
              {t('expr.undo')}
            </Button>
          </div>
          <WholeContext value={whole}>
            <ChangingContext value={changing}>
              <div className="@container min-h-0 flex-1">
                {/* (what is hidden from the eye is placed in what scrolls, and not in the box around it, which would scroll with its head and its foot) */}
                <div className="relative h-full scroll-pt-28 overflow-y-auto @4xl:grid @4xl:grid-cols-[minmax(0,15rem)_minmax(0,1fr)_minmax(0,19rem)] @4xl:divide-x @4xl:overflow-hidden">
                  <section aria-label={t('read.title')} className="relative max-h-64 overflow-y-auto border-b p-4 @4xl:max-h-none @4xl:border-b-0">
                    <h3 className="pb-3 font-semibold">{t('read.title')}</h3>
                    <Names onPick={pick} />
                  </section>
                  <section aria-label={t('box.conditions')} className="relative p-4 @4xl:overflow-y-auto">
                    <div className="flex flex-wrap items-center justify-between gap-2 pb-3">
                      <h3 data-conditions tabIndex={-1} className="font-semibold outline-none">
                        {t(conditions.length > 1 ? 'box.all-together' : 'box.conditions')}
                      </h3>
                      {conditions.length > 1 && <IsSo at={WHOLE} />}
                    </div>
                    <div className="flex min-w-0 flex-col gap-3">
                      {conditions.length > 0 && <Pieces ats={conditions} isInNone={false} />}
                      <Everybody table={table} i={i} />
                      <Adds add={added} />
                    </div>
                  </section>
                  <section aria-label={t('box.is-it-so')} className="relative border-t p-4 @4xl:flex @4xl:min-h-0 @4xl:flex-col @4xl:border-t-0 @4xl:px-0 @4xl:pb-0">
                    <h3 className="pb-3 font-semibold @4xl:px-4">{t('box.is-it-so')}</h3>
                    {right}
                  </section>
                </div>
              </div>
            </ChangingContext>
          </WholeContext>
          <div className="flex flex-wrap items-center justify-between gap-2 border-t px-5 py-3">
            {isStopped && unsaid !== undefined ? <p role="alert">{t('box.unfinished')}</p> : <p className="text-muted-foreground">{t('box.not-yet')}</p>}
            <div className="ml-auto flex gap-2">
              <Button type="button" variant="outline" onClick={leave}>
                {t('edit.leave-it')}
              </Button>
              <Button
                type="button"
                onClick={() => {
                  if (unsaid === undefined) {
                    onPut(settled(table, base, i))
                    return
                  }
                  setIsStopped(true)
                  onChange({ ...boxed, at: unsaid.at })
                  setAim({ at: unsaid.at })
                }}
              >
                {t('box.put')}
              </Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>
      {asking && <Question saying={{ title: t('box.leave'), body: t('box.leave-what'), away: t('expr.stay'), next: { label: t('box.leave-yes'), removes: true, run: onLeave } }} onAway={() => { setAsking(false) }} />}
    </Actors>
  )
}
