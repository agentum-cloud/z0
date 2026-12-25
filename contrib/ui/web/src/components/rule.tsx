// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule as a person reads it (logic/words.ts): one sentence for each row, with what the inputs it counts are under it; and the difference between two
// versions of it, which is what is asked before one takes the place of the other.
import { Ban, Check, ListChecks } from 'lucide-react'
import { Fragment, type ReactNode, createElement, useMemo, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import type { RuleChange } from '../logic/actions'
import { manyOf, useCatalogue, useResource } from '../logic/catalogue'
import { spaced } from '../logic/fields'
import { changeOf, idsIn } from '../logic/rule'
import { type Part, type Phrase, type RowWords, type TableWords, type Terms, plain, tableWords } from '../logic/words'
import { Actors, Who } from './actor'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'
import { Skeleton } from './ui/skeleton'

function pieceOf(part: Part): ReactNode {
  if (typeof part === 'string') return part
  switch (part.kind) {
    case 'id':
      return <Who id={part.text} />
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

/** A sentence, with what is compared in bold and whoever it names by name. */
const Sentence =({ of }: { of: Phrase }) => createElement(Fragment, null, ...of.map(pieceOf))

/**
 * What the documents say of what a rule speaks of; undefined while they are on their way. A catalogue that cannot be read leaves the names as the rule has
 * them, and nothing out.
 */
function useTerms(resource: string | undefined): Terms | undefined {
  const catalogue = useCatalogue()
  const own = useResource(resource)
  return useMemo(() => {
    if (catalogue === undefined || (resource !== undefined && own === undefined)) return undefined
    return {
      one: resource === undefined ? undefined : spaced(resource),
      fieldsOf: (name) => (name === resource && own !== undefined && own !== 'failed' ? own.fields : []),
      many: (name) => manyOf(catalogue, name),
    }
  }, [catalogue, own, resource])
}

const Bars = () => (
  <div className="flex flex-col gap-4">
    <output className="sr-only">{t('record.loading')}</output>
    <Skeleton className="h-28 w-full rounded-xl" />
    <Skeleton className="h-44 w-full rounded-xl" />
  </div>
)

/** The words of a row, and under them what each input it reads is. */
function Row({ row }: { row: RowWords }) {
  return (
    <>
      <p className="first-letter:uppercase">
        <Sentence of={row.words} />
      </p>
      {row.notes.map((note) => (
        <p key={note.name} className="text-xs text-muted-foreground">
          <i>
            <bdi>{note.name}</bdi>
          </i>
          {': '}
          <Sentence of={note.words} />
        </p>
      ))}
    </>
  )
}

const ICONS = { deny: Ban, allow: Check, gives: ListChecks }

/** The place of a row on the page of its rule, for the address of a refusal. */
export const rowId = (key: string): string => `row-${key}`

function onHash(listener: () => void) {
  window.addEventListener('hashchange', listener)
  return () => {
    window.removeEventListener('hashchange', listener)
  }
}
/** The row the address names. The browser goes to it by itself only when it is on the page already, and the rows come when they have been read. */
function hashNow(): string {
  try {
    return decodeURIComponent(window.location.hash.slice(1))
  } catch {
    return '' // (an address that somebody typed)
  }
}
const intoSight = (row: HTMLElement | null) => {
  row?.scrollIntoView({ block: 'center' })
}

function Rows({ rows, effect }: { rows: readonly RowWords[]; effect: RowWords['effect'] }) {
  const some = rows.filter((row) => row.effect === effect)
  const Icon = ICONS[effect]
  const here = useSyncExternalStore(onHash, hashNow)
  if (some.length === 0) return null
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Icon aria-hidden="true" className={effect === 'deny' ? 'size-4 text-destructive' : 'size-4 text-success'} />
          <h2>{t(`rule.${effect}`)}</h2>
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
                <bdi>{row.name}</bdi>
              </dt>
              <dd className="flex min-w-0 flex-col gap-1 wrap-anywhere">
                <Row row={row} />
              </dd>
            </div>
          ))}
        </dl>
      </CardContent>
    </Card>
  )
}

function Whole({ words }: { words: TableWords }) {
  return (
    <>
      {words.pick !== undefined && (
        <p className="text-sm text-muted-foreground">
          <Sentence of={words.pick} />
        </p>
      )}
      <Rows rows={words.rows} effect="deny" />
      <Rows rows={words.rows} effect="allow" />
      <Rows rows={words.rows} effect="gives" />
      {words.rest.map((one) => (
        <p key={plain(one)} className="text-sm">
          <Sentence of={one} />
        </p>
      ))}
      <p className="text-sm text-muted-foreground">
        {words.otherwise === undefined ? t(words.rows.some((row) => row.effect === 'deny') ? 'rule.otherwise-unknown' : 'rule.otherwise') : <Sentence of={words.otherwise} />}
      </p>
    </>
  )
}

/** A whole rule: what it refuses, what it allows, and that everything else is refused. */
export function Rule({ table, resource }: { table: unknown; resource: string | undefined }) {
  const terms = useTerms(resource)
  const words = useMemo(() => (terms === undefined ? undefined : tableWords(table, resource, terms)), [table, resource, terms])
  const ids = useMemo(() => idsIn(words?.rows ?? []), [words])
  if (words === undefined) return <Bars />
  return (
    <Actors ids={ids}>
      <Whole words={words} />
    </Actors>
  )
}

/** One side of a row that is another: as it is now, or as it would be. It says whether the row refuses or allows, which its words do not. */
function Side({ row, when }: { row: RowWords | undefined; when: 'now' | 'after' }) {
  const Icon = row === undefined ? undefined : ICONS[row.effect]
  return (
    <div className={when === 'now' ? 'flex min-w-0 flex-col gap-1 border-l-3 border-warning pl-3' : 'flex min-w-0 flex-col gap-1 border-l-3 border-success pl-3'}>
      <p className="flex flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground">
        <span>{t(when === 'now' ? 'rule.now' : 'rule.after')}</span>
        {row !== undefined && Icon !== undefined && (
          <span className="flex items-center gap-1 font-medium text-foreground">
            <Icon aria-hidden="true" className={row.effect === 'deny' ? 'size-3 text-destructive' : 'size-3 text-success'} />
            {t(`rule.${row.effect}`)}
          </span>
        )}
      </p>
      {row === undefined ? <p>{t(when === 'now' ? 'rule.not-yet' : 'rule.no-more')}</p> : <Row row={row} />}
    </div>
  )
}

const textOfRow = (row: RowWords | undefined): string => (row === undefined ? '' : [row.effect, plain(row.words), ...row.notes.map((note) => `${note.name} ${plain(note.words)}`)].join('\n'))

/** What is another when one table takes the place of the other, each row by its name, now and after; what stays is counted. */
export function RuleDifference({ resource, before, after }: RuleChange) {
  const terms = useTerms(resource)
  const change = useMemo(() => (terms === undefined ? undefined : changeOf(before, after, resource, terms)), [terms, resource, before, after])
  const ids = useMemo(() => idsIn(change?.rows.flatMap((row) => [row.before, row.after]) ?? []), [change])
  if (change === undefined) return <Bars />
  const { rows, rest, same } = change
  if (rows.length === 0 && rest.length === 0) return <p>{t('rule.no-difference')}</p>
  return (
    <Actors ids={ids}>
      <dl aria-label={t('rule.difference')} className="flex w-full flex-col gap-5 text-sm text-foreground">
        {rows.map((row) => (
          <div key={row.key} className="flex min-w-0 flex-col gap-2">
            <dt className="font-medium wrap-anywhere">
              <bdi>{(row.after ?? row.before)?.name}</bdi>
              <span className="ml-2 font-normal text-muted-foreground">{t(row.before === undefined ? 'rule.row-new' : row.after === undefined ? 'rule.row-gone' : 'rule.row-changed')}</span>
            </dt>
            <dd className="grid gap-3 wrap-anywhere sm:grid-cols-2">
              <Side row={row.before} when="now" />
              <Side row={row.after} when="after" />
              {textOfRow(row.before) === textOfRow(row.after) && <p className="text-muted-foreground sm:col-span-2">{t('rule.same-words')}</p>}
            </dd>
          </div>
        ))}
        {rest.map((one) => (
          <div key={one.what} className="flex min-w-0 flex-col gap-2">
            <dt className="font-medium">{t(`rule.rest-${one.what}`)}</dt>
            <dd className="grid gap-3 sm:grid-cols-2">
              {[one.before, one.after].map((value, i) => (
                <code key={i === 0 ? 'now' : 'after'} className="border-l-3 pl-3 font-mono text-xs break-all">
                  <bdi>{JSON.stringify(value ?? null)}</bdi>
                </code>
              ))}
            </dd>
          </div>
        ))}
      </dl>
      {same > 0 && <p className="text-sm text-muted-foreground">{t('rule.same', { count: same })}</p>}
    </Actors>
  )
}
