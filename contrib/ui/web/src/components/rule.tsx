// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule as a person reads it (logic/words.ts): one sentence for each row, with what the inputs it counts are under it; and the difference between two
// versions of it, which is what is asked before one takes the place of the other.
import { Ban, Check, Footprints, ListChecks, UserCheck } from 'lucide-react'
import { Fragment, type ReactNode, createElement, use, useMemo, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import type { RuleChange } from '../logic/actions'
import { type Names, useNames } from '../logic/actors'
import { manyOf, useCatalogue, useFieldsOf } from '../logic/catalogue'
import { FactsContext, manyIn, oneOf } from '../logic/facts'
import { changeOfFlow } from '../logic/flow-change'
import { useFlowTerms } from '../logic/flow-read'
import { look } from '../logic/looks'
import { type TableChange, changeOf, idsOfChange, idsOfTable, isRenamed, notesOfChange, once, pairOf, pairOfRest } from '../logic/rule'
import { type Pair, type Shown, isVague, shownOf } from '../logic/shown'
import { type IdPart, type Note, type Part, type Phrase, type RowWords, type TableWords, type Terms, HEADS, headOf, isNeutral, plain, tableWords } from '../logic/words'
import { Actors, Id, Named } from './actor'
import { useComing } from './coming'
import { Exactly } from './exact'
import { ValueOf } from './rule-value'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'
import { Skeleton } from './ui/skeleton'

function pieceOf(part: Part): ReactNode {
  if (typeof part === 'string') return part
  switch (part.kind) {
    case 'who':
    case 'record':
      return <Id part={part} />
    case 'input':
      return (
        <i>
          <bdi>{part.text}</bdi>
        </i>
      )
    case 'raw':
      return (
        <code className="rounded bg-muted px-1 font-mono text-xs break-all">
          <bdi>{part.text}</bdi>
        </code>
      )
    case 'value':
      return (
        <strong className="font-semibold">
          <bdi>{part.text}</bdi>
        </strong>
      )
  }
}

/** A piece of a sentence. One that is a literal of the rule can be pressed where the rule is changed. */
function Piece({ part, start = false }: { part: Part; start?: boolean }) {
  const drawn = start && typeof part === 'object' && (part.kind === 'who' || part.kind === 'record') ? <Id part={part} start /> : pieceOf(part)
  if (typeof part === 'string' || part.kind === 'input' || part.spot === undefined) return drawn
  return (
    <ValueOf spot={part.spot} text={part.text} {...(part.kind === 'who' || part.kind === 'record' ? { id: part } : {})}>
      {drawn}
    </ValueOf>
  )
}

/** A sentence, with what is compared in bold and whoever it names by name. */
export const Sentence = ({ of }: { of: Phrase }) => createElement(Fragment, null, ...of.map((part) => createElement(Piece, { part })))

/** A sentence that stands alone. A word of ours begins it with a capital, and the name, the address or the id of somebody with the letters it has. */
export function Line({ of }: { of: Phrase }) {
  const [first, ...rest] = of
  if (typeof first === 'object' && (first.kind === 'who' || first.kind === 'record')) {
    return (
      <p>
        <Piece part={first} start />
        <Sentence of={rest} />
      </p>
    )
  }
  return (
    <p className={typeof first === 'string' || first?.kind === 'input' ? 'first-letter:uppercase' : undefined}>
      <Sentence of={of} />
    </p>
  )
}

const NONE: readonly never[] = []

/**
 * What the documents say of what a rule speaks of; undefined while they are on their way, and when there is no rule yet. A catalogue that cannot be read leaves
 * the names as the rule has them, and nothing out.
 */
export function useTerms(resource: string | undefined, tables: readonly unknown[]): Terms | undefined {
  const wanted = tables.length > 0
  const catalogue = useCatalogue(wanted)
  const facts = use(FactsContext)
  // (the resources that it counts have labels too)
  const named = useMemo(() => {
    if (catalogue === undefined || catalogue === 'failed') return NONE
    const all = new Set([...(resource === undefined ? [] : [resource]), ...[...JSON.stringify(tables).matchAll(/"resource":"(\w+)"/g)].map(([, name = '']) => name)])
    return [...all].filter((name) => catalogue.resources.has(name))
  }, [catalogue, resource, tables])
  const fields = useFieldsOf(named)
  return useMemo(() => {
    if (!wanted || catalogue === undefined || fields === undefined) return undefined
    const of = (name: string) => (catalogue === 'failed' ? undefined : catalogue.resources.get(name))
    return {
      one: resource === undefined ? undefined : oneOf(facts, resource),
      oneOf: (name) => oneOf(facts, name),
      fieldsOf: (name) => fields.get(name) ?? NONE,
      many: (name) => manyIn(facts, name, manyOf(catalogue, name)),
      listOf: (name) => of(name)?.path,
      at: (path) => (catalogue === 'failed' ? undefined : [...catalogue.resources].find(([, one]) => one.path === path)?.[0]),
      acts: (name) => of(name)?.actor === true,
    }
  }, [catalogue, facts, fields, resource, wanted])
}

/** The same for a table that is changed: what was said before stays while that of a resource which it reads since is on its way, and so does what is drawn by it. */
export function useTermsOf(resource: string | undefined, table: unknown): Terms | undefined {
  const now = useTerms(resource, useMemo(() => [table], [table]))
  const [last, setLast] = useState(now)
  if (now !== undefined && now !== last) setLast(now)
  return now ?? last
}

export const Bars = () => (
  <div className="flex flex-col gap-4">
    <output className="sr-only">{t('record.loading')}</output>
    <Skeleton className="h-28 w-full rounded-xl" />
    <Skeleton className="h-44 w-full rounded-xl" />
  </div>
)

/** What inputs are that a sentence calls by their names. */
export const Notes = ({ of }: { of: readonly Note[] }) =>
  of.map((note) => (
    <p key={note.name} className="text-xs text-muted-foreground">
      <i>
        <bdi>{note.said}</bdi>
      </i>
      {': '}
      <Sentence of={note.words} />
    </p>
  ))

export const ICONS = { deny: Ban, yes: UserCheck, allow: Check, gives: ListChecks, step: Footprints }
/** The colour of each: what refuses, what waits for others, and the rest. */
export const TONES = { deny: 'text-destructive', yes: 'text-warning', allow: 'text-success', gives: 'text-success', step: 'text-success' }

/** The place of a row on the page of its rule, for the address of a refusal. */
export const rowId = (key: string): string => `row-${key}`

export function onHash(listener: () => void) {
  window.addEventListener('hashchange', listener)
  return () => {
    window.removeEventListener('hashchange', listener)
  }
}
/** The row the address names. The browser goes to it by itself only when it is on the page already, and the rows come when they have been read. */
export function hashNow(): string {
  try {
    return decodeURIComponent(window.location.hash.slice(1))
  } catch {
    return '' // (an address that somebody typed)
  }
}
const intoSight = (row: HTMLElement | null) => {
  row?.scrollIntoView({ block: 'center' })
}

/** What a line is called: its title, with its key in small under it, which is what a program knows it by, where that says something and something else. `children` stand behind the title. */
export const Called = ({ row, children }: { row: RowWords; children?: ReactNode }) => (
  <>
    <bdi>{row.title ?? row.name}</bdi>
    {children}
    {row.title !== undefined && !isNeutral(row.key) && look(row.title).toLocaleLowerCase() !== look(row.name).toLocaleLowerCase() && <span className="block text-xs font-normal text-muted-foreground">{row.name}</span>}
  </>
)

function Rows({ rows, head, notes }: { rows: readonly RowWords[]; head: (typeof HEADS)[number]; notes: ReadonlyMap<string, readonly Note[]> }) {
  const some = rows.filter((row) => headOf(row) === head)
  const Icon = ICONS[head]
  const here = useSyncExternalStore(onHash, hashNow)
  if (some.length === 0) return null
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Icon aria-hidden="true" className={cn('size-4', TONES[head])} />
          <h2>{t(`rule.${head}`)}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <dl className="flex flex-col divide-y text-sm *:py-3 *:first:pt-0 *:last:pb-0">
          {some.map((row) => (
            <div
              key={row.key}
              id={rowId(row.key)}
              ref={rowId(row.key) === here ? intoSight : undefined}
              className={cn('grid gap-x-6 gap-y-1 sm:grid-cols-[11rem_1fr]', rowId(row.key) === here && 'rounded-md bg-accent px-3 sm:-mx-3')}
            >
              <dt className="font-medium wrap-anywhere">
                <Called row={row} />
              </dt>
              <dd className="flex min-w-0 flex-col gap-1 wrap-anywhere">
                <Line of={row.words} />
                <Notes of={notes.get(row.key) ?? NONE} />
              </dd>
            </div>
          ))}
        </dl>
      </CardContent>
    </Card>
  )
}

/** Where no line fits, and where one cannot be answered: the half of a permission that its lines do not say. */
const Otherwise = () => (
  <p className="text-sm text-muted-foreground">
    {t('rule.otherwise')} {t('rule.empty')}
  </p>
)

const SIDES = ['before', 'after'] as const

function Whole({ words }: { words: TableWords }) {
  // each input is said once, under the first line of the page that calls it by its name
  const drawn = HEADS.flatMap((head) => words.rows.filter((row) => headOf(row) === head))
  const said = once(drawn.map(({ notes }) => notes))
  const notes = new Map(drawn.map((row, i) => [row.key, said[i] ?? NONE]))
  return (
    <>
      {words.pick !== undefined && (
        <p className="text-sm text-muted-foreground">
          <Sentence of={words.pick} />
        </p>
      )}
      {HEADS.map((head) => (
        <Rows key={head} rows={words.rows} head={head} notes={notes} />
      ))}
      {words.rest.map((one) => (
        <p key={plain(one)} className="text-sm">
          <Sentence of={one} />
        </p>
      ))}
      {words.otherwise === undefined ? (
        <Otherwise />
      ) : (
        <p className="text-sm text-muted-foreground">
          <Sentence of={words.otherwise} />
        </p>
      )}
    </>
  )
}

/** A whole rule: what it refuses, what it allows, and that everything else is refused. */
export function Rule({ table, resource }: { table: unknown; resource: string | undefined }) {
  const terms = useTerms(resource, useMemo(() => [table], [table]))
  const words = useMemo(() => (terms === undefined ? undefined : tableWords(table, resource, terms)), [table, resource, terms])
  const ids = useMemo(() => (words === undefined ? NONE : idsOfTable(words)), [words])
  useComing(words === undefined)
  if (words === undefined) return <Bars />
  return (
    <Actors ids={ids}>
      <Whole words={words} />
    </Actors>
  )
}

const Heading = ({ of, is }: { of: RowWords | undefined; is: 'new' | 'gone' | 'changed' }) =>
  of === undefined ? null : (
    <Called row={of}>
      <span className="ml-2 font-normal text-muted-foreground">{t(`rule.row-${is}`)}</span>
    </Called>
  )

/** The difference of two tables as a page draws it. */
export interface Difference {
  readonly resource: string | undefined
  /** What its lines are: those of a rule, or the steps of a flow. */
  readonly of: 'rule' | 'flow'
  readonly change: TableChange
  readonly names: Names
  /** Whether a person who has it before them has been shown what would change. */
  readonly shown: Shown
}

/** What a rule would become; undefined while the names in it are on their way, and when there is nothing to compare. `beside` are the ids the page says besides. */
export function useDifference(of: RuleChange | undefined, beside: readonly IdPart[] = NONE): Difference | undefined {
  const { resource, before, after, flow } = of ?? {}
  const none = of === undefined
  const both = useMemo(() => (none ? NONE : [before, after]), [none, before, after])
  const terms = useTerms(resource, flow === true ? NONE : both)
  const flows = useFlowTerms(flow === true ? both : NONE)
  const change = useMemo(() => (flows !== undefined ? changeOfFlow(before, after, flows) : terms === undefined ? undefined : changeOf(before, after, resource, terms)), [flows, terms, resource, before, after])
  const names = useNames(useMemo(() => [...beside, ...(change === undefined ? [] : idsOfChange(change))], [beside, change]))
  return useMemo(() => (change === undefined ? undefined : { resource, of: flow === true ? ('flow' as const) : ('rule' as const), change, names, shown: shownOf([...change.rows.map((one) => pairOf(one, names)), ...change.rest.map((one) => pairOfRest(one, names))]) }), [change, names, resource, flow])
}

/** The heading of a difference, which says how much there is to read: on a phone it goes on under the buttons. */
export const headingOf = (of: Difference | undefined): string => {
  const count = of === undefined ? 0 : of.change.rows.length + of.change.rest.length
  return of === undefined || count === 0 ? t('rule.difference') : t(`${of.of}.difference-count`, { count })
}

/** One side of a row that is another: as it is now, or as it would be. It says whether the row refuses or allows, which its words do not. */
function Side({ of, row, when, notes, place, renamed }: { of: Difference['of']; row: RowWords | undefined; when: 'now' | 'after'; notes: readonly Note[]; place?: string | undefined; /** The line has another title, which is said on each side. */ renamed: boolean }) {
  const head = row === undefined ? undefined : headOf(row)
  const Icon = head === undefined ? undefined : ICONS[head]
  return (
    <div data-side={when} className={cn('flex min-w-0 flex-col gap-1 border-l-3 pl-3', when === 'now' ? 'border-warning' : 'border-success')}>
      <p className="flex flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground">
        <span>{t(when === 'now' ? 'rule.now' : 'rule.after')}</span>
        {of === 'rule' && head !== undefined && Icon !== undefined && (
          <span className="flex items-center gap-1 font-medium text-foreground">
            <Icon aria-hidden="true" className={cn('size-3', TONES[head])} />
            {t(`rule.${head}`)}
          </span>
        )}
      </p>
      {renamed && <p className="font-medium">{row?.title === undefined ? t('rule.no-title') : <bdi>{`“${row.title}”`}</bdi>}</p>}
      {row === undefined ? <p>{t(`${of}.${when === 'now' ? 'not-yet' : 'no-more'}`)}</p> : <Line of={row.words} />}
      {place !== undefined && <p>{place}</p>}
      <Notes of={notes} />
    </div>
  )
}

/** What is another when one table takes the place of the other, each row by its name, now and after; what stays is counted. */
export function DifferenceOf({ of: { resource, of, change, names, shown } }: { of: Difference }) {
  const { rows, rest, same, turned } = change
  if (rows.length === 0 && rest.length === 0 && turned.length === 0) return <p>{t('rule.no-difference')}</p>
  const isOpen = (pair: Pair) => shown.state !== 'pending' && isVague(pair)
  // (what an input is is said once on a page, where it is the same)
  const notes = rows.map(notesOfChange)
  const [common = NONE, before = NONE, after = NONE] = [notes.map(({ both }) => both), notes.map((row) => row.before), notes.map((row) => row.after)].map(once)
  return (
    <Named by={names}>
      <dl aria-label={t('rule.difference')} className="flex w-full flex-col gap-5 text-sm text-foreground">
        {rows.map((row, i) => (
          <div key={row.key} className="flex min-w-0 flex-col gap-2">
            <dt className="font-medium wrap-anywhere">
              <Heading of={row.after ?? row.before} is={row.before === undefined ? 'new' : row.after === undefined ? 'gone' : 'changed'} />
            </dt>
            <dd className="grid gap-3 wrap-anywhere sm:grid-cols-2">
              <Side of={of} row={row.before} when="now" notes={before[i] ?? NONE} renamed={isRenamed(row.before, row.after)} />
              <Side of={of} row={row.after} when="after" notes={after[i] ?? NONE} place={row.place} renamed={isRenamed(row.before, row.after)} />
              {(common[i]?.length ?? 0) > 0 && (
                <div className="flex flex-col gap-1 sm:col-span-2">
                  <Notes of={common[i] ?? NONE} />
                </div>
              )}
              <div className="min-w-0 sm:col-span-2">
                <Exactly of={row.leaves} open={isOpen(pairOf(row, names))} />
              </div>
            </dd>
          </div>
        ))}
        {rest.map((one) => (
          <div key={one.what} className="flex min-w-0 flex-col gap-2">
            <dt className="font-medium">{t(`${one.what === 'order' ? of : 'rule'}.rest-${one.what}`)}</dt>
            <dd className="grid gap-3 wrap-anywhere sm:grid-cols-2">
              {(one.what === 'other' ? NONE : SIDES).map((when) => (
                <div key={when} data-side={when === 'before' ? 'now' : 'after'} className={cn('flex min-w-0 flex-col gap-1 border-l-3 pl-3', when === 'before' ? 'border-warning' : 'border-success')}>
                  <p className="text-xs text-muted-foreground">{t(when === 'before' ? 'rule.now' : 'rule.after')}</p>
                  <Line of={one[when].length === 0 ? [t('rule.nothing')] : one[when]} />
                </div>
              ))}
              <div className="min-w-0 sm:col-span-2">
                <Exactly of={one.leaves} open={isOpen(pairOfRest(one, names))} />
              </div>
            </dd>
          </div>
        ))}
      </dl>
      {same > 0 && <p className="text-sm text-muted-foreground">{t(`${of}.same`, { count: same })}</p>}
      {turned.length > 0 && (
        <div className="text-sm text-muted-foreground">
          <p>{t('rule.turned')}</p>
          <Exactly of={turned} open={false} />
        </div>
      )}
      {resource !== undefined && <p className="text-sm text-muted-foreground">{t('rule.empty')}</p>}
    </Named>
  )
}

/** The same, of a question that is asked before one table takes the place of the other. */
export function RuleDifference({ of }: { of: Difference | undefined }) {
  return of === undefined ? <Bars /> : <DifferenceOf of={of} />
}
