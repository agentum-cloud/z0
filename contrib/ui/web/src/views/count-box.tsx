// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The box of a number that a rule works out: of which list, how many or the sum of a number of them, whose, and only which of them (logic/count.ts). Over it stands what it
// is as a sentence, and beside it the number that comes out for somebody and a record, which the service says. Nothing of it is in the rule until it is put there.
import { Search } from 'lucide-react'
import { type ReactNode, use, useEffect, useEffectEvent, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Actors } from '../components/actor'
import { Choices } from '../components/choices'
import { Fault } from '../components/fault'
import { useTerms } from '../components/rule'
import { Line } from '../components/sentence'
import { type Changing, ChangingContext, type Typing } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { Skeleton } from '../components/ui/skeleton'
import { t } from '../i18n'
import { who } from '../logic/actors'
import { useCatalogue, useReadablesOf } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { WROTE, bareOf, calledName, isChange } from '../logic/condition'
import { ANYBODY, type Between, type Countable, type Counting, NO_COUNT, type Whose, betweenAfter, countableOf, foundIn, holesIn, inDigits, inNames, isOfEach, isTaken, neutralName, openInCount, questionOfNumber, readBy, equalTo, readOf, stepsOf, titleOfWhose, valueOfCounting, withCounting, wordsOfCounting } from '../logic/count'
import { FactsContext, allOf } from '../logic/facts'
import { numberText } from '../logic/fields'
import { idsOfNotes } from '../logic/rule'
import { ACTION, addCondition, isBlank, isUnsaid, literalAt, partsOfLine, piecesIn, putAt, sameTable } from '../logic/rule-edit'
import { wouldSave } from '../logic/rule-save'
import { isWhole } from '../logic/trial'
import { MADE, type Place, inputsIn, label as labelIn, placeIn, placesOf, quotedNames } from '../logic/words'
import { type Control, type WriteMethod, canonicalJson } from '../sdk'
import { Adds, Pieces, type Whole, WholeContext } from './condition-parts'
import { Asked, Option } from './rule-choice'
import { Small } from './rule-parts'
import { ThreeColumns, Under, Verdict } from './three-columns'
import { NoAnswer, type Side, WhatIsTried, makeUp, useAsked, useTried } from './trial'

const NO_ACTIONS: readonly string[] = []
/**
 * What can be said of each list that a table counts, and of these besides: undefined until it is there, and one that cannot be read is absent. `place` is that of the lines of
 * the table, and `actions` what those do that read the number.
 */
export function useCountables(resource: string, table: unknown, more: readonly string[], actions = NO_ACTIONS): { readonly place: Place; readonly lists: ReadonlyMap<string, Countable> } | undefined {
  const catalogue = useCatalogue()
  // (a list that is another object each time is the same question)
  const [beside, does] = [more.join(' '), actions.join(' ')]
  const named = useMemo(() => [...new Set([...beside.split(' ').filter((one) => one !== ''), ...[...inputsIn(table).values()].flatMap((value) => readOf(value)?.resource ?? [])])], [table, beside])
  const terms = useTerms(resource, useMemo(() => [table, named.map((one) => ({ resource: one }))], [table, named]))
  const readables = useReadablesOf(useMemo(() => [resource, ...named], [resource, named]))
  return useMemo(() => {
    if (terms === undefined || readables === undefined || catalogue === undefined) return undefined
    const place = placeIn(table, resource, terms, placesOf(table))
    const ruled = readables.get(resource)
    const all = named.flatMap((one) => {
      const counted = readables.get(one)
      return counted === undefined || counted === 'failed' || ruled === undefined || ruled === 'failed' || catalogue === 'failed' ? [] : [[one, countableOf(place, one, counted, readBy(ruled, does.split(' ')), catalogue.resources)] as const]
    })
    return { place, lists: new Map(all) }
  }, [terms, readables, catalogue, table, resource, named, does])
}

export interface CountProps {
  counting: Counting
  /** What it was when it was opened. */
  begun: Counting
  table: unknown
  rule: string
  /** What the rule is of. */
  resource: string
  control: Control<WriteMethod> | undefined
  /** What the lines do that read it. */
  actions: readonly string[]
  /** A line that refuses reads it. */
  isRefusal: boolean
  /** What the lines are called that read it, and change with it. */
  lines: readonly string[]
  onChange: (counting: Counting) => void
  onPut: (made: { readonly table: unknown; readonly name: string }) => void
  onLeave: () => void
  onClosed: () => void
}

export function CountBox(props: CountProps) {
  const { counting, begun, table, rule, resource, control, actions, isRefusal, lines, onChange, onPut, onLeave, onClosed } = props
  const hm = useHypermedia()
  const facts = use(FactsContext)
  const all = useCountables(resource, table, useMemo(() => (counting.resource === '' ? [] : [counting.resource]), [counting.resource]), actions)
  const list = all?.lists.get(counting.resource)
  const content = useRef<HTMLDivElement>(null)
  const [past, setPast] = useState<readonly Counting[]>([])
  const [typedAt, setTypedAt] = useState<string>()
  const [turn, setTurn] = useState(0)
  /** What is said in the foot after a press that came too soon, or that the service did not take. */
  const [stopped, setStopped] = useState<readonly string[]>([])
  const [busy, setBusy] = useState(false)
  const change = (next: Partial<Counting>, typed?: string) => {
    if (typed === undefined || typed !== typedAt) setPast([...past.slice(-49), counting])
    setTypedAt(typed)
    setStopped([])
    onChange({ ...counting, ...next })
  }
  const undo = () => {
    const [before] = past.slice(-1)
    if (before === undefined) return
    setPast(past.slice(0, -1))
    setTypedAt(undefined)
    setTurn((n) => n + 1)
    setStopped([])
    onChange(before)
  }
  const nameFault = counting.name.trim() !== '' && inNames(counting.name) === undefined ? t('count.name-none') : isTaken(table, counting) ? t('count.name-taken') : undefined
  const open = openInCount(counting)
  const value = useMemo(() => (list === undefined || openInCount(counting) !== undefined ? undefined : valueOfCounting(counting, list, table)), [counting, list, table])
  const scale = scaleOf(counting, all?.place)
  const words = list === undefined ? undefined : wordsOfCounting(counting, list)
  const ids = useMemo(() => (words === undefined ? [] : idsOfNotes([{ name: '', said: '', words, is: '' }])), [words])
  // (in one column the sentence is under the lists)
  useEffect(() => {
    if (counting.resource !== '') content.current?.querySelector('[data-sentence]')?.scrollIntoView({ block: 'nearest' })
  }, [counting.resource])
  const point = (to: string) => { content.current?.querySelector<HTMLElement>(`[data-part="${to}"] :is(input, button, select)`)?.focus() }
  async function put() {
    if (busy) return
    if (list === undefined || value === undefined || nameFault !== undefined) {
      setStopped([open === 'list' || list === undefined ? t('count.still-list') : open === 'whose' ? t('count.still-whose') : open === 'only' ? t('box.unfinished') : (nameFault ?? '')])
      point(open ?? 'name')
      return
    }
    setBusy(true)
    const said = await wouldSave(hm, { decision_id: rule, table: questionOfNumber(table, value, [1n], scale) })
    setBusy(false)
    if (!said.ok && said.faults) setStopped(said.problem.errors?.map(({ detail }) => detail) ?? [])
    else onPut(withCounting(table, counting, list))
  }
  // (the sentence stays over what scrolls, and what is reached by the keyboard comes to stand under it)
  const head = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const section = head.current?.closest('section')
    if (section instanceof HTMLElement) section.style.scrollPaddingTop = `${String((head.current?.offsetHeight ?? 0) + 8)}px`
  })
  /** The name by which the rule has the same number already. */
  const there = value === undefined ? undefined : equalTo(table, counting.input, value)
  return (
    <Actors ids={ids}>
      <ThreeColumns
        content={content}
        title={t('count.title')}
        about={t('count.about')}
        onUndo={past.length === 0 ? undefined : undo}
        isChanged={!sameTable(counting, begun)}
        leaves={t('count.leave-what')}
        onLeave={onLeave}
        onOpened={() => { point(counting.resource === '' ? 'list' : 'whose') }}
        onClosed={onClosed}
        left={{ title: t('count.lists'), body: <ListsOf facts={facts} chosen={counting.resource} onPick={(next) => { change({ ...NO_COUNT, input: counting.input, name: counting.name, resource: next }) }} /> }}
        middle={{
          title: t('count.title'),
          body: (
            <div className="flex min-w-0 flex-col gap-5">
              <div ref={head} className="z-10 -mx-4 -mt-4 bg-background px-4 pt-4 pb-2 @4xl:sticky @4xl:-top-4">
                <div aria-live="polite" data-sentence className="rounded-lg border bg-muted p-3 text-base leading-7 wrap-anywhere">
                  {words === undefined ? <p className="text-sm text-muted-foreground">{t(counting.resource === '' ? 'count.choose-list' : 'list.loading')}</p> : <ChangingContext value={undefined}><Line of={words} /></ChangingContext>}
                  {words !== undefined && counting.whose === '' && <p className="text-sm text-muted-foreground">{t('count.whose-open')}</p>}
                  {lines.length > 0 && <p className="pt-1 text-sm">{t('count.changes', { count: lines.length, names: quotedNames(lines) })}</p>}
                </div>
              </div>
              {list !== undefined && all !== undefined && (
                <>
                  <WhatOfIt list={list} counting={counting} onPick={(field) => { change({ field }) }} />
                  <WhoseIsIt key={list.resource} list={list} counting={counting} rule={rule} table={table} actions={actions} onPick={(whose) => { change({ whose, loose: false }) }} />
                  <OnlyThose list={list} counting={counting} turn={turn} onChange={change} />
                  <Said list={list} counting={counting} ruled={resource} actions={actions} isRefusal={isRefusal} onChange={change} />
                  <NameIs counting={counting} made={neutralName(counting, all.place.terms)} fault={nameFault} there={there} onType={(name) => { change({ name }, 'name') }} />
                </>
              )}
            </div>
          ),
        }}
        right={{ title: t('count.comes-to'), body: control === undefined ? <p className="@4xl:px-4">{t('try.may-not')}</p> : <Comes table={table} value={value} scale={scale} isSum={counting.field !== ''} rule={rule} resource={resource} control={control} /> }}
        says={stopped.length > 0 ? <div role="alert" className="min-w-0 flex-1 wrap-anywhere">{stopped.map((one) => <p key={one}>{one}</p>)}</div> : <p className="text-muted-foreground">{t('count.not-yet')}</p>}
        put={
          <Button type="button" aria-disabled={busy} onClick={(event) => { if (event.detail < 2) void put() }}>
            {t(counting.input === '' ? 'count.put' : 'count.put-changed')}
          </Button>
        }
      />
    </Actors>
  )
}

const scaleOf = ({ resource, field }: Counting, place: Place | undefined): number => {
  const doc = field === '' ? undefined : place?.terms.fieldsOf(resource).find(({ name }) => name === field)
  // (a number whose digits nobody tells is looked at to the sixth behind the point)
  return doc === undefined || doc.type === 'int' ? 0 : (doc.scale ?? 6)
}

/** The lists of the app, by what the menu calls them. */
function ListsOf({ facts, chosen, onPick }: { facts: Parameters<typeof allOf>[0]; chosen: string; onPick: (resource: string) => void }) {
  const [find, setFind] = useState('')
  const all = useMemo(() => [...new Map(allOf(facts).map((one) => [one.resource, one])).values()].toSorted((a, b) => a.label.localeCompare(b.label)), [facts])
  const some = all.filter(({ label, resource }) => `${label} ${resource}`.toLocaleLowerCase().includes(find.trim().toLocaleLowerCase()))
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <div className="relative">
        <Search aria-hidden="true" className="absolute top-2.5 left-2.5 size-4 text-muted-foreground" />
        <Input aria-label={t('count.find')} placeholder={t('count.find')} autoComplete="off" className="pl-8" value={find} onChange={(event) => { setFind(event.currentTarget.value) }} />
      </div>
      <fieldset data-part="list" aria-label={t('count.lists')} className="flex min-w-0 flex-col gap-1">
        {some.map(({ resource, label }) => (
          <button key={resource} type="button" aria-pressed={resource === chosen} className="w-full min-w-0 cursor-pointer rounded-md border border-transparent px-2 py-1.5 text-left font-medium wrap-anywhere hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring aria-pressed:border-primary aria-pressed:bg-accent" onClick={() => { if (resource !== chosen) onPick(resource) }}>
            {label}
          </button>
        ))}
        {some.length === 0 && <p className="text-muted-foreground">{t('count.none-found')}</p>}
      </fieldset>
    </div>
  )
}

function Part({ title, name, children }: { title: string; name: string; children: ReactNode }) {
  const id = useId()
  return (
    <section data-part={name} aria-labelledby={id} className="flex min-w-0 flex-col gap-2">
      <h3 id={id} className="font-semibold">{title}</h3>
      {children}
    </section>
  )
}

interface PartOf {
  list: Countable
  counting: Counting
}

function WhatOfIt({ list: { numbers, place }, counting: { field }, onPick }: PartOf & { onPick: (field: string) => void }) {
  const [first] = numbers
  if (first === undefined) return null
  return (
    <Part name="what" title={t('count.what')}>
      <div className="flex flex-wrap items-center gap-2">
        <Choices label={t('count.what')} value={field === '' ? 'count' : 'sum'} onPick={(next) => { if (next !== undefined) onPick(next === 'sum' ? first.field : '') }} choices={['count', 'sum'].map((value) => ({ value, label: t(`count.does-${value}`) }))} />
        {field !== '' && (
          <NativeSelect aria-label={t('count.number')} value={field} onChange={(event) => { onPick(event.target.value) }}>
            {numbers.map((name) => <NativeSelectOption key={name.field} value={name.field}>{calledName(place, name)}</NativeSelectOption>)}
          </NativeSelect>
        )}
      </div>
    </Part>
  )
}

const MOST_AT_ONCE = 8
/** Those of them that the save refuses, for the list would be read whole for each record of the rule: the service says which. Undefined until it has. */
function useNotBuilt(rule: string, table: unknown, list: Countable): ReadonlySet<string> | undefined {
  const hm = useHypermedia()
  const [found, setFound] = useState<ReadonlySet<string>>()
  const ask = useEffectEvent(async (): Promise<ReadonlySet<string>> => {
    const some = list.whoses.filter(isOfEach)
    const groups = Array.from({ length: Math.ceil(some.length / MOST_AT_ONCE) }, (_, i) => some.slice(i * MOST_AT_ONCE, (i + 1) * MOST_AT_ONCE))
    const all = await Promise.all(groups.map(async (group) => {
      const inputs = group.map((whose, i) => ({ name: `n_${String(i)}`, value: valueOfCounting({ ...NO_COUNT, resource: list.resource, whose: whose.key }, list, table) }))
      const said = await wouldSave(hm, { decision_id: rule, table: { ...questionOfNumber({}, 0, [1n], 0), inputs, rows: inputs.map(({ name }) => ({ key: name, when: { all: [{ field: ACTION, eq: 'get' }, { field: `$input.${name}`, gte: 1 }] }, then: { effect: 'allow' } })) } })
      if (said.ok || !said.faults) return []
      return (said.problem.errors ?? []).flatMap(({ field = '' }) => group[Number(/^\/table\/inputs\/(\d+)/.exec(field)?.[1] ?? -1)]?.key ?? [])
    }))
    return new Set(all.flat())
  })
  useEffect(() => {
    let isHere = true
    void ask().then((keys) => { if (isHere) setFound(keys) })
    return () => { isHere = false }
  }, []) // (it is of one list and one rule: another has a part of its own)
  return found
}

function WhoseIsIt({ list, counting: { whose }, rule, table, actions, onPick }: PartOf & { rule: string; table: unknown; actions: readonly string[]; onPick: (whose: string) => void }) {
  const not = useNotBuilt(rule, table, list)
  // (one that is being made has nothing of its own yet: where that is all that the lines do, it would always be none)
  const isOfNone = ({ ref }: Whose) => ref === '$record.id' && actions.length > 0 && actions.every((name) => name === 'create')
  const some = list.whoses.filter((one) => one.key === whose || !(not?.has(one.key) === true || isOfNone(one)))
  const chosen = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (whose !== '') chosen.current?.querySelector('[data-state="checked"]')?.scrollIntoView({ block: 'nearest' })
  }, [whose])
  return (
    <Part name="whose" title={t('count.whose-title')}>
      {not === undefined ? <Skeleton className="h-24 w-full" /> : (
        <div ref={chosen}>
          <Asked titled question={t('count.whose-title')} value={whose} onPick={onPick}>
            {some.map((one) => <Option key={one.key} value={one.key} title={titleOfWhose(list, one)} />)}
            <Option value={ANYBODY} title={titleOfWhose(list, ANYBODY)} />
          </Asked>
        </div>
      )}
    </Part>
  )
}

const NO_OPERATIONS: Whole['operations'] = new Map()
const always = () => true
/** The conditions of the records that count: the boxes of those of a line, on the fields of this list. */
function OnlyThose({ list: { names, place }, counting: { only, at }, turn, onChange }: PartOf & { turn: number; onChange: (next: Partial<Counting>, typed?: string) => void }) {
  const [typing, setTyping] = useState<Typing>()
  const here = useMemo((): Place => ({ ...place, places: placesOf(only) }), [place, only])
  const { conditions } = partsOfLine(only, 0)
  const box = useRef<HTMLDivElement>(null)
  const [aim, setAim] = useState<{ readonly at: string | undefined }>()
  useEffect(() => {
    if (aim === undefined) return
    const piece = [...(box.current?.querySelectorAll<HTMLElement>('[data-piece]') ?? [])].find((one) => one.getAttribute('data-piece') === aim.at)
    const to = piece?.querySelector<HTMLElement>('[data-compared]') ?? box.current?.querySelector<HTMLElement>('button')
    to?.focus()
  }, [aim])
  const onTable = (table: unknown, to?: { readonly at: string | undefined }, typed?: string) => {
    setTyping(undefined)
    onChange({ only: table, at: to === undefined ? at : to.at }, typed)
    if (to !== undefined) setAim({ at: to.at })
  }
  const whole: Whole = { table: only, i: 0, place: here, names, effect: undefined, open: at, so: undefined, mayRead: always, operations: NO_OPERATIONS, actions: NO_ACTIONS, turn, onOpen: (next) => { onChange({ at: next }, 'open'); if (next !== undefined) setAim({ at: next }) }, onTable }
  const changing: Changing = { typing, onType: setTyping, onClaim: () => undefined, literal: (spot) => literalAt(only, spot), onTake: (spot, value) => { onTable(putAt(only, spot, value)) }, lines: () => [] }
  return (
    <Part name="only" title={t('count.only')}>
      <div ref={box} className="flex min-w-0 flex-col gap-3">
        <WholeContext value={whole}>
          <ChangingContext value={changing}>
            {conditions.length > 0 ? <Pieces ats={conditions} isInNone={false} /> : <Small>{t('count.only-all')}</Small>}
            <Adds add={(node) => { const next = addCondition(only, 0, node); return [next, partsOfLine(next, 0).conditions.at(-1) ?? ''] }} />
          </ChangingContext>
        </WholeContext>
      </div>
    </Part>
  )
}

/** What holds of this number and is not seen in it, each in a line. */
function Said({ list, counting, ruled, actions, isRefusal, onChange }: PartOf & { ruled: string; actions: readonly string[]; isRefusal: boolean; onChange: (next: Partial<Counting>) => void }) {
  const { place, resource } = list
  const isOpen = piecesIn({ all: partsOfLine(counting.only, 0).conditions.map((at) => literalAt(counting.only, at)) }, '').some(({ node }) => isBlank(node) || isUnsaid(node))
  const holes = isOpen ? [] : holesIn(counting, list)
  const whose = list.whoses.find(({ key }) => key === counting.whose)
  const one = place.terms.one ?? t('form.one')
  // the rules are asked before a write is stored: what is being made is not there yet, and what is changed is there as it was
  const [isMade, isChanged] = [actions.includes('create'), actions.some(isChange)]
  const itself = [...(whose?.ref === '$record.id' && isMade ? ['count.none-yet'] : []), ...(resource !== ruled ? [] : [...(isMade ? ['count.itself-made'] : []), ...(isChanged ? ['count.itself-changed'] : []), ...(isMade || isChanged ? [] : ['count.itself'])])]
  const isOfNobody = whose !== undefined && !WROTE.test(whose.field) && ['$actor.id', '$record.created_by'].includes(whose.ref)
  return (
    <div className="flex min-w-0 flex-col items-start gap-2">
      {holes.map((name) =>
        name.from === 'judged' ? <p key={name.field}>{name.field === MADE ? t('count.hole-maker', { one }) : t('count.hole-judged', { one, name: labelIn(place, place.ruled, bareOf(name.field)) })}</p> : (
          <div key={name.field} role="note" className="flex min-w-0 flex-col items-start gap-2 rounded-md border border-warning/50 bg-warning/10 px-3 py-2 wrap-anywhere">
            <p>{t('count.hole', { name: calledName(place, name).toLocaleLowerCase() })}</p>
            <Button type="button" variant="outline" size="sm" className="bg-background" onClick={(event) => { if (event.detail < 2) onChange({ only: addCondition(counting.only, 0, { field: name.field, ne: null }) }) }}>
              {t('count.only-with')}
            </Button>
          </div>
        ),
      )}
      {isOfNobody && <Small>{t('count.outside', { many: place.terms.many(resource) })}</Small>}
      <Small>{t('count.deleted', { many: place.terms.many(resource) })}</Small>
      {itself.map((says) => <Small key={says}>{t(says, { one, many: place.terms.many(resource) })}</Small>)}
      {isRefusal && <Small>{t('count.told')}</Small>}
    </div>
  )
}

function NameIs({ counting: { name }, made, fault, there, onType }: { counting: Counting; made: string; fault: string | undefined; there: string | undefined; onType: (name: string) => void }) {
  const id = useId()
  return (
    <div data-part="name" className="flex min-w-0 flex-col gap-1 border-t pt-4">
      <label htmlFor={id} className="font-medium">{t('count.name')}</label>
      <Input id={id} value={name.replaceAll('_', ' ')} maxLength={60} autoComplete="off" placeholder={made.replaceAll('_', ' ')} aria-invalid={fault !== undefined} aria-describedby={`${id}-about`} onChange={(event) => { onType(event.currentTarget.value) }} />
      {fault === undefined ? <Small id={`${id}-about`}>{there === undefined ? t('count.name-about', { name: made.replaceAll('_', ' ') }) : t('count.is-there', { name: there.replaceAll('_', ' ') })}</Small> : <Fault id={`${id}-about`}>{fault}</Fault>}
    </div>
  )
}

// ---- The number that it comes to

/** (it is the number as it stands, or for a record that is made; what else is done with one changes nothing of it here) */
const LOOKS: readonly string[] = ['get', 'create']

interface Found {
  readonly key: string
  readonly between: Between
  /** What is asked now, or was asked last. */
  readonly steps: readonly bigint[] | bigint
  readonly is: 'asked' | 'found' | 'untold' | 'changed'
}

/** The number for what is chosen beside it. The service is asked between which numbers it lies, each time closer. */
function useNumber({ table, value, scale, isSum, rule, resource, control }: { table: unknown; value: unknown; scale: number; isSum: boolean; rule: string; resource: string; control: Control<WriteMethod> }) {
  const tried = useTried(rule, resource, '', LOOKS)
  const said = tried?.said
  const action = said?.action
  const key = canonicalJson([value ?? null, said ?? null, scale])
  const first = useMemo((): Found => { const between: Between = isSum ? {} : { low: 0n }; return { key, between, steps: stepsOf(between, 10n ** BigInt(scale), value ?? null), is: 'asked' } }, [key, isSum, scale, value])
  const [kept, setKept] = useState(first)
  const now = kept.key === key ? kept : first
  if (kept.key !== key) setKept(first)
  const sides = useMemo((): readonly Side[] => {
    if (value === undefined) return []
    const asked = questionOfNumber(table, value, now.steps, scale, action)
    return [{ key: 'now', title: '', table: asked, asked: { table: asked }, page: '' }]
  }, [table, value, now.steps, scale, action])
  const { answers, asks, looked } = useAsked({ said: said ?? NO_SAID, me: '', slots: [], fields: [], path: undefined, ...tried, control, sides, resource })
  const outcome = answers?.get('now')?.outcome
  if (outcome?.state === 'said' && 'effect' in outcome.answer && now.is === 'asked') {
    const { row } = outcome.answer
    if (typeof now.steps === 'bigint') {
      setKept({ ...now, is: row === 'exact' ? 'found' : 'changed' })
    } else {
      const between = betweenAfter(row, now.steps, now.between)
      // A bound from an earlier request can guide the search, but cannot prove the answer.
      const alone = betweenAfter(row, now.steps, first.between)
      if (between === undefined) setKept({ ...now, is: 'untold' })
      else if (alone !== undefined && foundIn(alone) !== undefined) setKept({ ...now, between: alone, is: 'found' })
      else setKept({ key, between, steps: foundIn(between) ?? stepsOf(between, 10n ** BigInt(scale), value), is: 'asked' })
    }
  }
  return { tried, sides, asks, looked, outcome, now, retry: () => { setKept(first) } }
}
const NO_SAID = { list: '', who: '', how: 'person', action: '', made: false, record: '', is: {}, sends: {}, facts: {}, inputs: {} } as const

function Comes(props: { table: unknown; value: unknown; scale: number; isSum: boolean; rule: string; resource: string; control: Control<WriteMethod> }) {
  const { value, scale, resource } = props
  const { tried, sides, asks, looked, outcome, now, retry } = useNumber(props)
  const which = useRef<HTMLDivElement>(null)
  const verdict = useRef<HTMLDivElement>(null)
  const tables = useMemo(() => sides.map(({ table }) => table), [sides])
  const terms = useTerms(resource, tables)
  if (tried === undefined) return <output className="text-muted-foreground @4xl:px-4">{t('list.loading')}</output>
  const [side] = sides
  const number = now.is === 'found' ? foundIn(now.between) : undefined
  const code = outcome?.state === 'refused' ? outcome.problem.code : undefined
  const isUntold = now.is === 'untold' || code === 'undetermined'
  const isHidden = code === 'not_shown' || code === 'list_not_shown'
  const isAsking = value !== undefined && isWhole(tried.said, tried.slots)
  return (
    <Actors ids={[who(tried.said.who), who(tried.me)]}>
      <Under
        verdict={
          <Verdict title={t('count.for')} ref={verdict}>
            {value === undefined ? <p>{t('box.nothing-to-ask')}</p> : number !== undefined ? <p data-number className="text-lg leading-snug font-semibold tabular-nums">{numberText(inDigits(number, scale))}</p> : now.is === 'changed' ? (
              <div>
                <output>{t('count.changed')}</output>
                <Button type="button" variant="outline" size="sm" onClick={() => { verdict.current?.focus(); retry() }}>{t('problem.again')}</Button>
              </div>
            ) : isUntold ? <p className="font-semibold">{t('count.unknown')}</p> : isHidden ? <p>{t(code === 'not_shown' ? 'count.hidden' : 'count.hidden-list')}</p> : outcome?.state === 'refused' && side !== undefined ? (
              <NoAnswer side={side} said={tried.said} resource={resource} fields={tried.fields} terms={terms} problem={outcome.problem} onMake={() => { makeUp(tried.say, which) }} />
            ) : <p>{t(outcome?.state === 'asks' ? 'try.asks' : isAsking ? 'try.asking' : 'box.choose')}</p>}
            {code === 'not_shown' && !tried.said.made && <div><Button type="button" variant="outline" size="sm" onClick={() => { makeUp(tried.say, which) }}>{t('try.make-one')}</Button></div>}
          </Verdict>
        }
      >
        <WhatIsTried of={tried} resource={resource} tables={tables} asks={asks} looked={looked} which={which} />
        <p className="text-xs text-muted-foreground">{t('count.number-alone')}</p>
      </Under>
    </Actors>
  )
}
