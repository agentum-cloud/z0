// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule as a person reads it: the lines of a permission in a table (cells.tsx), and those of a table of values a card each, with what it gives, when, and what the inputs are that it
// reads; and the difference between two versions of it, which is what is asked before one takes the place of the other.
import { ListChecks } from 'lucide-react'
import { use, useMemo, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import type { RuleChange } from '../logic/actions'
import { type Names, useNames } from '../logic/actors'
import { manyOf, useCatalogue, useFieldsOf } from '../logic/catalogue'
import { FactsContext, manyIn, oneOf } from '../logic/facts'
import { changeOfFlow } from '../logic/flow-change'
import { useFlowTerms } from '../logic/flow-read'
import { cellsOf } from '../logic/cells'
import { type Changed, type TableChange, changeOf, changedCells, idsOfChange, idsOfTable, isRenamed, notesOfChange, once, pairOf, pairOfRest } from '../logic/rule'
import { type Pair, type Shown, isUnfound, isVague, shownOf } from '../logic/shown'
import { type IdPart, type Note, type Place, type RowWords, type TableWords, type Terms, calledDrawn, placeIn, tableWords } from '../logic/words'
import { Actors, Named } from './actor'
import { LineBeside, LinesTable, inOrder } from './cells'
import { useComing } from './coming'
import { Exactly } from './exact'
import { Draw, Notes, calledLine, hashNow, onHash, rowId } from './drawn'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'
import { Skeleton } from './ui/skeleton'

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

const intoSight = (row: HTMLElement | null) => {
  row?.scrollIntoView({ block: 'center' })
}

/** What a line gives, or a step does, and when. */
export const Gives = ({ row: { gives, when, effect } }: { row: RowWords }) => (
  <>
    {gives !== undefined && <div className="min-w-0"><Draw of={gives} isStart /></div>}
    {when !== undefined ? <div className="min-w-0"><p className="text-xs text-muted-foreground">{t('cell.when')}</p><Draw of={when} /></div> : effect === 'gives' && <p className="text-muted-foreground">{t('cell.always')}</p>}
  </>
)

/** What the lines of a table of values give. */
function Rows({ rows, notes }: { rows: readonly RowWords[]; notes: readonly (readonly Note[])[] }) {
  const here = useSyncExternalStore(onHash, hashNow)
  if (rows.length === 0) return null
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ListChecks aria-hidden="true" className="size-4 text-success" />
          <h2>{t('rule.gives')}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <dl className="flex flex-col divide-y text-sm *:py-3 *:first:pt-0 *:last:pb-0">
          {rows.map((row, i) => (
            <div
              key={row.key}
              id={rowId(row.key)}
              ref={rowId(row.key) === here ? intoSight : undefined}
              className={cn('grid gap-x-6 gap-y-1 sm:grid-cols-[11rem_1fr]', rowId(row.key) === here && 'rounded-md bg-accent px-3 sm:-mx-3')}
            >
              <dt className="font-medium wrap-anywhere">
                <bdi>{calledLine(row)}</bdi>
              </dt>
              <dd className="flex min-w-0 flex-col gap-1 wrap-anywhere">
                <Gives row={row} />
                <Notes of={notes[i] ?? NONE} className="border-t pt-2" />
              </dd>
            </div>
          ))}
        </dl>
      </CardContent>
    </Card>
  )
}

/** What a table of values gives where no line fits. */
export const Otherwise = ({ of }: { of: NonNullable<TableWords['otherwise']> }) => (
  <div className="min-w-0 text-sm">
    {of.kind === 'list' && <p className="font-medium">{t('rule.rest-default')}</p>}
    <Draw of={of} />
  </div>
)

/** Where no line fits, and where one cannot be answered: the half of a permission that its lines do not say. */
const Refused = () => (
  <p className="text-sm text-muted-foreground">
    {t('rule.otherwise')} {t('rule.empty')}
  </p>
)

const SIDES = ['before', 'after'] as const

/** The lines of a permission, which are read and not changed here. */
function Lines({ words, table, place }: { words: TableWords; table: unknown; place: Place }) {
  const all = useMemo(() => inOrder(words.rows.map((row, i) => ({ row, cells: cellsOf(table, i, place) }))), [words, table, place])
  return (
    <>
      {all.length > 0 && <LinesTable label={t('edit.lines')} all={all} place={place} />}
      <Refused />
    </>
  )
}

/** The lines of a table of values, how one of them is chosen, and what there is where none fits. */
function Whole({ words }: { words: TableWords }) {
  return (
    <>
      {words.pick !== undefined && (
        <div className="text-sm text-muted-foreground">
          <Draw of={words.pick} />
        </div>
      )}
      {/* (each input is said once, under the first line that calls it by its name) */}
      <Rows rows={words.rows} notes={once(words.rows.map(({ notes }) => notes))} />
      {words.rest.map((one) => (
        <p key={calledDrawn(one)} className="text-sm">
          <Draw of={one} />
        </p>
      ))}
      {words.otherwise !== undefined && (
        <Otherwise of={words.otherwise} />
      )}
    </>
  )
}

/** A whole rule: what it refuses, what it allows, and that everything else is refused. */
export function Rule({ table, resource }: { table: unknown; resource: string | undefined }) {
  const terms = useTerms(resource, useMemo(() => [table], [table]))
  const words = useMemo(() => (terms === undefined ? undefined : tableWords(table, resource, terms)), [table, resource, terms])
  const ids = useMemo(() => (words === undefined ? NONE : idsOfTable(words)), [words])
  const place = useMemo(() => (terms === undefined ? undefined : placeIn(table, resource, terms)), [table, resource, terms])
  useComing(words === undefined)
  if (words === undefined) return <Bars />
  return (
    <Actors ids={ids}>
      {resource === undefined || place === undefined || words.rest.length > 0 ? <Whole words={words} /> : <Lines words={words} table={table} place={place} />}
    </Actors>
  )
}

const Heading = ({ of, is }: { of: RowWords | undefined; is: 'new' | 'gone' | 'changed' }) =>
  of === undefined ? null : (
    <>
      <bdi>{calledLine(of)}</bdi>
      <span className="ml-2 font-normal text-muted-foreground">{t(`rule.row-${is}`)}</span>
    </>
  )

/** The difference of two tables as a page draws it. */
export interface Difference {
  readonly resource: string | undefined
  /** What its lines are: those of a rule, or the steps of a flow. */
  readonly of: 'rule' | 'flow'
  readonly change: TableChange
  readonly names: Names
  /** Where the lines of a permission stand, for what their cells say; undefined of any other table. */
  readonly place: Place | undefined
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
  return useMemo(() => (change === undefined ? undefined : { resource, place: flow === true || resource === undefined || terms === undefined ? undefined : placeIn(after ?? before, resource, terms), of: flow === true ? ('flow' as const) : ('rule' as const), change, names, shown: shownOf([...change.rows.map((one) => pairOf(one, names)), ...change.rest.map((one) => pairOfRest(one, names))]) }), [change, names, resource, flow, terms, before, after])
}

/** The heading of a difference, which says how much there is to read: on a phone it goes on under the buttons. */
export const headingOf = (of: Difference | undefined): string => {
  const count = of === undefined ? 0 : of.change.rows.length + of.change.rest.length
  return of === undefined || count === 0 ? t('rule.difference') : t(`${of.of}.difference-count`, { count })
}

/** One side of a row that is another, of a table of values or of a flow: as it is now, or as it would be. */
function Side({ of, row, when, notes, place, renamed }: { of: Difference['of']; row: RowWords | undefined; when: 'now' | 'after'; notes: readonly Note[]; place?: string | undefined; /** The line has another title, which is said on each side. */ renamed: boolean }) {
  return (
    <div data-side={when} className={cn('flex min-w-0 flex-col gap-1 border-l-3 pl-3', when === 'now' ? 'border-warning' : 'border-success')}>
      <p className="text-xs text-muted-foreground">{t(when === 'now' ? 'rule.now' : 'rule.after')}</p>
      {renamed && <p className="font-medium">{row?.title === undefined ? t('rule.no-title') : <bdi>{`“${row.title}”`}</bdi>}</p>}
      {row === undefined ? <p>{t(`${of}.${when === 'now' ? 'not-yet' : 'no-more'}`)}</p> : <Gives row={row} />}
      {place !== undefined && <p>{place}</p>}
      <Notes of={notes} />
    </div>
  )
}

/** Both sides of a line of a permission, in the cells of the table. */
function Beside({ row, place, names, before, after }: { row: Changed; place: Place; names: Names; before: readonly Note[]; after: readonly Note[] }) {
  const isOther = isRenamed(row.before, row.after)
  const side = (when: 'now' | 'after', of: RowWords | undefined, notes: readonly Note[]) => ({
    when, row: of, cells: when === 'now' ? row.cells?.before : row.cells?.after, none: t(when === 'now' ? 'rule.not-yet' : 'rule.no-more'),
    says: !isOther && notes.length === 0 ? null : <>{isOther && <p className="font-medium">{of?.title === undefined ? t('rule.no-title') : <bdi>{`“${of.title}”`}</bdi>}</p>}<Notes of={notes} /></>,
  })
  return <LineBeside label={(row.after ?? row.before)?.name ?? row.key} place={place} others={changedCells(row, names)} sides={[side('now', row.before, before), side('after', row.after, after)]} />
}

/** What is another when one table takes the place of the other, each row by its name, now and after; what stays is counted. */
export function DifferenceOf({ of: { resource, of, change, names, shown, place } }: { of: Difference }) {
  const { rows, rest, same, turned } = change
  if (rows.length === 0 && rest.length === 0 && turned.length === 0) return <p>{t('rule.no-difference')}</p>
  const isOpen = (pair: Pair) => ({ open: shown.state !== 'pending' && isVague(pair), unfound: shown.state !== 'pending' && isUnfound(pair) })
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
              {place !== undefined ? <div className="min-w-0 sm:col-span-2"><Beside row={row} place={place} names={names} before={before[i] ?? NONE} after={after[i] ?? NONE} /></div> : (
                <>
                  <Side of={of} row={row.before} when="now" notes={before[i] ?? NONE} renamed={isRenamed(row.before, row.after)} />
                  <Side of={of} row={row.after} when="after" notes={after[i] ?? NONE} place={row.place} renamed={isRenamed(row.before, row.after)} />
                </>
              )}
              {(common[i]?.length ?? 0) > 0 && (
                <div className="flex flex-col gap-1 sm:col-span-2">
                  <Notes of={common[i] ?? NONE} />
                </div>
              )}
              <div className="min-w-0 sm:col-span-2">
                <Exactly of={row.leaves} {...isOpen(pairOf(row, names))} />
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
                  <div className="min-w-0">{one[when] === undefined ? t('rule.nothing') : <Draw of={one[when]} />}</div>
                </div>
              ))}
              <div className="min-w-0 sm:col-span-2">
                <Exactly of={one.leaves} {...isOpen(pairOfRest(one, names))} />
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
