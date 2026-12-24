// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { Inbox } from 'lucide-react'
import { useMemo, useRef, useState } from 'react'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { RefName } from '../components/ref-name'
import { Button } from '../components/ui/button'
import { Skeleton } from '../components/ui/skeleton'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../components/ui/table'
import { Value } from '../components/value'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useHypermedia } from '../logic/client'
import { listColumns } from '../logic/columns'
import { clip, fieldLabel, formatValue, idOf, isBlank, isEnum, isNumber, member } from '../logic/fields'
import { unreachable, useLoad } from '../logic/load'
import { labelOf, refOf, useRefLabels } from '../logic/refs'
import { type Row, addPage } from '../logic/rows'
import type { Doc, FieldDoc, Hypermedia, Listing, Problem } from '../sdk'

/** The most rows a list holds on screen; past it the person narrows the list instead of loading more. */
export const MAX_ROWS = 1000

// `async`: a path the SDK refuses rejects, and the screen says the service could not be reached, instead of throwing in an effect.
async function readFirstPage(hm: Hypermedia, path: string, signal: AbortSignal) {
  return hm.list(path, { pages: 1, signal })
}

interface More {
  /** The rows on screen, the first page's too. */
  readonly rows: readonly Row[]
  /** How many pages were read. */
  readonly pages: number
  /** The `next` link of the last page read; undefined when there is no more. */
  readonly next: string | undefined
  readonly busy: boolean
  readonly problem?: Problem
}

/** The list of a resource: a table of its rows as the API gives them, each row a link to its record. `title` is what the menu calls the list. */
export function List({ plural, title }: { plural: string; title: string }) {
  const loaded = useLoad(`/${plural}`, readFirstPage)
  return (
    <section className="flex min-w-0 flex-1 flex-col gap-4">
      <h1 className="text-2xl font-semibold tracking-tight break-words">
        <bdi>{title}</bdi>
      </h1>
      {loaded.state === 'loading' && <Loading />}
      {loaded.state === 'failed' && <ProblemScreen problem={loaded.problem} again={loaded.again} level={2} />}
      {loaded.state === 'ready' && <Rows plural={plural} title={title} first={loaded.data} />}
    </section>
  )
}

const BARS = ['w-1/3', 'w-full', 'w-11/12', 'w-4/5', 'w-5/6', 'w-2/3']

/** The place of the table while its first page is on its way. */
function Loading() {
  return (
    <div className="flex flex-col gap-3 rounded-lg border bg-card p-4">
      <output className="sr-only">{t('list.loading')}</output>
      {BARS.map((width) => (
        <Skeleton key={width} className={cn('h-5', width)} />
      ))}
    </div>
  )
}

function Rows({ plural, title, first }: { plural: string; title: string; first: Listing }) {
  const hm = useHypermedia()
  const [more, setMore] = useState<More>(() => ({ rows: addPage([], first.items, 0), pages: 1, next: first.more, busy: false }))
  const items = useMemo(() => more.rows.map((row) => row.item), [more.rows])
  const labels = useRefLabels(first.fields, items)
  const columns = listColumns(first.fields, items)
  const count = useRef<HTMLOutputElement>(null)

  async function loadMore() {
    if (more.next === undefined || more.busy) return
    setMore((m) => ({ rows: m.rows, pages: m.pages, next: m.next, busy: true }))
    try {
      const r = await hm.list(more.next, { pages: 1 })
      if (r.ok && r.data.more === undefined) count.current?.focus() // the button goes with the last page: the focus stays beside its place
      setMore((m) => (r.ok ? { rows: addPage(m.rows, r.data.items, m.pages), pages: m.pages + 1, next: r.data.more, busy: false } : { rows: m.rows, pages: m.pages, next: m.next, busy: false, problem: r.problem }))
    } catch {
      setMore((m) => ({ rows: m.rows, pages: m.pages, next: m.next, busy: false, problem: unreachable() }))
    }
  }

  function cell(field: FieldDoc, item: Doc, opens: boolean) {
    const ref = refOf(field, item)
    if (ref !== undefined) return <RefName label={labelOf(labels, ref.href, ref.id)} />
    const value = member(item, field.name)
    const text = formatValue(field, value)
    if (isBlank(text) && opens) return t('list.open') // the row still has a link, though the name of the record is hidden from this person
    if (isEnum(field)) return <Value field={field} value={value} />
    return (
      <span className={cn('block max-w-40 truncate xl:max-w-64', isNumber(field) && 'ml-auto tabular-nums')} title={text}>
        <bdi>{clip(text)}</bdi>
      </span>
    )
  }

  if (more.rows.length === 0) {
    return (
      <Notice icon={Inbox} title={t('list.empty')} level={2}>
        {t('list.empty-hint')}
      </Notice>
    )
  }
  const capped = more.rows.length >= MAX_ROWS
  return (
    <>
      <div className="overflow-hidden rounded-lg border bg-card">
        <Table aria-label={t('list.table', { plural: title })} aria-busy={more.busy}>
          <TableHeader className="bg-muted/50">
            <TableRow>
              {columns.map((field) => (
                <TableHead key={field.name} className={cn('first:pl-4 last:pr-4', isNumber(field) && 'pr-6 text-right')}>
                  <bdi>{fieldLabel(field)}</bdi>
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {more.rows.map(({ key, item }) => {
              const id = idOf(item)
              const record = id === undefined ? undefined : `/${plural}/${id}`
              return (
                <TableRow key={key} className="relative">
                  {columns.map((field, i) => (
                    <TableCell key={field.name} className={cn('h-11 first:pl-4 last:pr-4', isNumber(field) && 'pr-6 text-right')}>
                      {i === 0 && record !== undefined ? (
                        // the link covers its row (`after:`), so a click anywhere in the row opens the record
                        <Link
                          to={record}
                          className="rounded-sm font-medium outline-none after:absolute after:inset-0 hover:underline focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                        >
                          {cell(field, item, true)}
                        </Link>
                      ) : (
                        cell(field, item, false)
                      )}
                    </TableCell>
                  ))}
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      </div>
      {more.problem !== undefined && <ProblemPanel problem={more.problem} />}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <output ref={count} tabIndex={-1} className="block rounded-sm text-sm text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring">
          {more.busy ? t('list.busy') : capped && more.next !== undefined ? t('list.capped', { count: more.rows.length }) : t(more.next === undefined ? 'list.count' : 'list.so-far', { count: more.rows.length })}
        </output>
        {!capped && more.next !== undefined && (
          // Not `disabled`: a focused button that becomes disabled loses the focus, and a keyboard user loses the place. `loadMore` ignores a click while busy.
          <Button variant="outline" aria-disabled={more.busy} aria-busy={more.busy} className="aria-disabled:opacity-50" onClick={() => void loadMore()}>
            {t('list.more')}
          </Button>
        )}
      </div>
    </>
  )
}
