// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The box of the conditions of a line: what they may read, the conditions and their groups, and whether each is so for one request on one record. It works on a table of
// its own, which the page keeps with what else was changed; nothing is in the line until it is put there. Whether something is so is the service's to say
// (logic/is-it-so.ts), asked as the page of a trial asks (trial.tsx).
import { Calculator } from 'lucide-react'
import { type ReactNode, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import { Actors } from '../components/actor'
import { useTerms, useTermsOf } from '../components/rule'
import { type Changing, ChangingContext, type Typing } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { listText, t } from '../i18n'
import { who } from '../logic/actors'
import type { ResourcePage } from '../logic/catalogue'
import { type Name, nameTurned, openedOf } from '../logic/condition'
import { type Counting, NO_COUNT } from '../logic/count'
import { type So, WHOLE, type When, questionOf, soOf, unseenIn } from '../logic/is-it-so'
import { idsOfTable } from '../logic/rule'
import { BLANK, UNSAID, addCondition, groupIn, isBlank, isUnsaid, literalAt, mayNest, partsOfLine, piecesIn, putAt, rowAt, sameTable, settled } from '../logic/rule-edit'
import { isWhole } from '../logic/trial'
import { type Place, type Terms, actionNames, placeIn, placesOf, tableWords } from '../logic/words'
import { type Control, type PermissionAnswer, type WriteMethod, canonicalJson } from '../sdk'
import { Adds, IsSo, Names, Pieces, type Whole, WholeContext } from './condition-parts'
import { CountBox } from './count-box'
import { Everybody } from './rule-who'
import { ThreeColumns, Under, Verdict } from './three-columns'
import { NoAnswer, type Side, WhatIsTried, makeUp, useAsked, useTried } from './trial'

/** What stands in the box: the line it is of, the condition that is open, and the table with what was changed in it. */
export interface Boxed {
  readonly line: string
  readonly at: string | undefined
  readonly table: unknown
  /** What is counted or added up, while the box of that is open over it. */
  readonly count?: Counting | undefined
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
    <Under
      verdict={
        <Verdict title={t('box.whole')}>
          {is !== undefined && <p className="text-lg leading-snug font-semibold">{t(`box.whole-${is}`)}</p>}
          {(is === 'before' || is === 'after') && <p className="text-xs">{t(effect === 'deny' ? 'box.either-deny' : 'box.both-allow')}</p>}
          {is === undefined && outcome?.state === 'refused' && side !== undefined && <NoAnswer side={side} said={tried.said} resource={resource} fields={tried.fields} terms={terms} problem={outcome.problem} onMake={() => { makeUp(tried.say, which) }} />}
          {is === undefined && outcome?.state !== 'refused' && <p>{t(isUnfinished ? 'box.not-finished' : side === undefined ? 'box.nothing-to-ask' : outcome?.state === 'asks' ? 'try.asks' : outcome?.state === 'said' ? 'box.whole-unknown' : isWhole(tried.said, tried.slots) ? 'try.asking' : 'box.choose')}</p>}
        </Verdict>
      }
    >
      <WhatIsTried of={tried} resource={resource} tables={of.tables} asks={of.asks} looked={of.looked} which={which} />
      <p className="text-xs text-muted-foreground">{t('box.conditions-alone')}</p>
    </Under>
  )
}

export function ConditionBox(props: BoxProps) {
  return props.control === undefined ? <OfLine {...props} so={NOTHING} right={<p className="@4xl:px-4">{t('try.may-not')}</p>} /> : <AskingBox {...props} control={props.control} />
}

function AskingBox({ control, ...props }: BoxProps & { control: Control<WriteMethod> }) {
  const { boxed: { table }, i, resource, rule } = props
  const { acts } = partsOfLine(table, i)
  // (a list of actions that is another object each time is no other question)
  const named = acts?.names.join(' ')
  const only = useMemo(() => (named === undefined ? undefined : named.split(' ').map((name) => (name === 'list' ? 'get' : name))), [named])
  const of = useIsItSo({ table, i, rule, resource, control, only })
  const terms = useTerms(resource, of.tables)
  return <OfLine {...props} control={control} so={of.so} right={terms === undefined ? null : <IsItSo of={of} resource={resource} terms={terms} isUnfinished={partsOfLine(table, i).conditions.some((at) => isUnsaid(literalAt(table, at)))} effect={literalAt(table, `${rowAt(i)}/then/effect`)} />} who={of.tried?.said.who} />
}

/** The conditions of a line of a rule. */
function OfLine({ name, rule, resource, control, right, who: asks, ...props }: BoxProps & { so: ReadonlyMap<string, So>; right: ReactNode; who?: string | undefined }) {
  const { boxed: { table }, i } = props
  const terms = useTermsOf(resource, table)
  const place = useMemo(() => (terms === undefined ? undefined : placeIn(table, resource, terms, placesOf(table))), [table, resource, terms])
  const ids = useMemo(() => [...(asks === undefined || asks === '' ? [] : [who(asks)]), ...(terms === undefined ? [] : idsOfTable(tableWords(table, resource, terms)))], [asks, table, resource, terms])
  if (place === undefined) return null
  const { acts } = partsOfLine(table, i)
  const about = acts === undefined ? '' : listText(actionNames(acts.names), 'or')
  const effect = literalAt(table, `${rowAt(i)}/then/effect`)
  return (
    <Actors ids={ids}>
      <Conditions
        {...props}
        place={place}
        effect={effect}
        nests={(next) => mayNest(table, next, i)}
        title={t('box.title', { name })}
        about={about === '' ? t('box.about') : t('box.about-actions', { actions: about })}
        leaves={t('box.leave-what')}
        says={t('box.not-yet')}
        puts={t('box.put')}
        right={{ title: t('box.is-it-so'), body: right }}
        beside={<Everybody table={table} i={i} />}
        counting={{ rule, resource, control }}
      />
    </Actors>
  )
}

interface ConditionsProps extends Pick<BoxProps, 'boxed' | 'i' | 'base' | 'names' | 'actions' | 'operations' | 'onChange' | 'onPut' | 'onLeave' | 'onClosed' | 'linesOf'> {
  place: Place
  so?: ReadonlyMap<string, So>
  /** What becomes of them where they hold, and where nobody can tell (rule-parts.tsx, `Empties`). */
  effect: unknown
  nests: Whole['nests']
  title: string
  about: string
  leaves: string
  /** What stands in the foot, and the word of the button that puts them where they belong. */
  says: string
  puts: string
  right?: { readonly title: string; readonly body: ReactNode }
  /** What stands under the conditions. */
  beside?: ReactNode
  /** The rule that works out numbers, where the conditions may read one. */
  counting?: Pick<BoxProps, 'rule' | 'resource' | 'control'>
}

/** The box of conditions, of a line of a rule or of a flow (flow-conditions.tsx). They are those of a line of a table that is the box's own. */
export function Conditions({ boxed, i, base, place, names, actions, operations, so, effect, nests, title, about, leaves, says, puts, right, beside, counting, onChange, onPut, onLeave, onClosed, linesOf }: ConditionsProps) {
  const { table, at: open } = boxed
  const { acts, conditions } = partsOfLine(table, i)
  const [typing, setTyping] = useState<Typing>()
  const [isStopped, setIsStopped] = useState(false)
  const content = useRef<HTMLDivElement>(null)
  const counts = useRef<HTMLButtonElement>(null)
  /** The box of a count was left with nothing of it taken: its button has the focus again. */
  const left = useRef(false)
  const isChanged = !sameTable(settled(table, base, i), settled(base, base, i))
  /** What there was before each change, and where the last was typed. */
  const [past, setPast] = useState<readonly Boxed[]>([])
  const [typedAt, setTypedAt] = useState<string>()
  const [turn, setTurn] = useState(0)
  const unsaid = conditions.flatMap((at) => piecesIn(literalAt(table, at), at)).find(({ node }) => groupIn(node) === undefined && isUnsaid(node))
  /** Where the keyboard goes on: the condition that is open, by the control that is asked for. */
  const point = (at: string | undefined, part = '[data-compared]') => {
    const piece = [...(content.current?.querySelectorAll<HTMLElement>('[data-piece]') ?? [])].find((one) => one.getAttribute('data-piece') === at)
    const to = piece?.querySelector<HTMLElement>(part) ?? piece?.querySelector<HTMLElement>('button, select, input') ?? content.current?.querySelector<HTMLElement>('[data-conditions]')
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
    onChange({ line: boxed.line, table: after, at: to === undefined ? open : to.at })
    if (to !== undefined) setAim({ at: to.at })
  }
  const lineActions = acts?.names ?? actions
  const mayRead = (one: Name) => !one.refused.some((action) => lineActions.includes(action))
  const pick = (one: Name) => {
    const now = open === undefined ? undefined : literalAt(table, open)
    // (one that the box has no boxes for is not taken away by this: another begins)
    const [to, at] = open !== undefined && now !== undefined && (isBlank(now) || openedOf(now, names, place) !== undefined) ? [table, open] : added(BLANK)
    change(putAt(to, at, nameTurned(literalAt(to, at), one, names.filter(mayRead), place)), { at })
    setAim({ at, control: '[data-way]' })
  }
  const added = (node: unknown, to = table): readonly [unknown, string] => {
    const more = addCondition(to, i, node)
    return [more, partsOfLine(more, i).conditions.at(-1) ?? '']
  }
  /** A number that the rule counts stands as a name among the others, and waits for what it is compared with. */
  const compare = (counted: { readonly table: unknown; readonly name: string }) => {
    const node = { field: `$input.${counted.name}`, gt: UNSAID }
    const [next, at] = open !== undefined && isBlank(literalAt(table, open)) ? [putAt(counted.table, open, node), open] : added(node, counted.table)
    change(next, { at })
    setAim({ at, control: 'input' })
  }
  const changing: Changing = { typing, onType: setTyping, onClaim: () => undefined, literal: (at) => literalAt(table, at), onTake: (at, value) => { change(putAt(table, at, value)) }, lines: linesOf }
  const whole: Whole = {
    table, i, place, names, open, so, mayRead, operations, actions, turn, effect, nests,
    onOpen: (at) => { onChange({ ...boxed, at }); if (at !== undefined) setAim({ at }) },
    onTable: change,
  }
  return (
    <WholeContext value={whole}>
      <ChangingContext value={changing}>
        <ThreeColumns
          content={content}
          title={title}
          about={about}
          onUndo={past.length === 0 ? undefined : undo}
          isChanged={isChanged}
          leaves={leaves}
          onLeave={onLeave}
          onOpened={() => {
            if (left.current) counts.current?.focus()
            else point(aim === undefined ? open : aim.at, aim?.control)
            left.current = false
          }}
          onClosed={onClosed}
          left={{
            title: t('read.title'),
            body: (
              <>
                <Names onPick={pick} />
                {/* (it stays in sight under a long list of them) */}
                {counting !== undefined && (
                  <div className="sticky -bottom-4 -mx-4 -mb-4 border-t bg-background p-3">
                    <Button ref={counts} type="button" variant="outline" size="sm" className="w-full" onClick={() => { onChange({ ...boxed, count: NO_COUNT }) }}>
                      <Calculator aria-hidden="true" />
                      {t('count.open')}
                    </Button>
                  </div>
                )}
              </>
            ),
          }}
          middle={{
            title: t('box.conditions'),
            body: (
              <>
                <div className="flex flex-wrap items-center justify-between gap-2 pb-3">
                  <h3 data-conditions tabIndex={-1} className="font-semibold outline-none">
                    {t(conditions.length > 1 ? 'box.all-together' : 'box.conditions')}
                  </h3>
                  {conditions.length > 1 && <IsSo at={WHOLE} />}
                </div>
                <div className="flex min-w-0 flex-col gap-3">
                  {conditions.length > 0 && <Pieces ats={conditions} isInNone={false} />}
                  {beside}
                  <Adds add={added} />
                </div>
              </>
            ),
          }}
          right={right}
          says={isStopped && unsaid !== undefined ? <p role="alert">{t('box.unfinished')}</p> : <p className="text-muted-foreground">{says}</p>}
          put={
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
              {puts}
            </Button>
          }
          over={boxed.count === undefined || counting === undefined ? undefined : (
            <CountBox
              {...counting}
              counting={boxed.count}
              begun={NO_COUNT}
              table={table}
              actions={lineActions}
              isRefusal={effect === 'deny'}
              lines={NO_LINES}
              onChange={(count) => { onChange({ ...boxed, count }) }}
              onPut={compare}
              onLeave={() => { left.current = true; onChange({ ...boxed, count: undefined }) }}
              onClosed={() => undefined}
            />
          )}
        />
      </ChangingContext>
    </WholeContext>
  )
}
const NO_LINES: readonly string[] = []
