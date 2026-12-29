// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The rows of a list: a table where there is room for one, and where there is not, each record as a few lines with their words.
import { ArrowDown, ArrowUp, ChevronsUpDown } from 'lucide-react'
import { type ReactNode, type RefObject, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { RowActions, hasRowActions } from '../components/actions'
import { Cut } from '../components/cut'
import { Link } from '../components/link'
import { RefName } from '../components/ref-name'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../components/ui/table'
import { Value } from '../components/value'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { isDeleted } from '../logic/actions'
import { useHypermedia } from '../logic/client'
import type { Column } from '../logic/columns'
import { UUID, areMarked, canName, clip, fieldLabel, formatValue, hasMember, idOf, isBlank, isEnum, isNumber, textOfName } from '../logic/fields'
import { type Labels, displayValue, nameOfRecord, toneOf } from '../logic/names'
import { isNamed, labelOf, refOf, textOfLabel, useRefLabels } from '../logic/refs'
import type { Row } from '../logic/rows'
import type { FieldDoc } from '../sdk'

interface RowsProps {
  plural: string
  /** What the list is called. */
  title: string
  /** The fields of the document of the list: its rows have none of their own. */
  fields: readonly FieldDoc[]
  rows: readonly Row[]
  /** Every column there is, in its one order. */
  columns: readonly Column[]
  visible: ReadonlySet<string>
  /** The rows are those of what was asked before. */
  busy: boolean
  /** Told which row is opened. */
  onOpen: (key: string) => void
}

/**
 * The place of a name that is still to be read: one line, and a width that no name changes (`contain`: what is in it is not counted), so that nothing moves when
 * the names come. A name that is longer is cut, with the button that shows the whole.
 */
const HELD = 'contain-inline-size'
/** The least of it in a table, whose columns ask for room; a card has the width of the phone, and gives it what is left. */
const IN_TABLE = 'min-w-32'

/** The value of a field in a list. */
function Cell({ field, row, labels, marked, className }: { field: FieldDoc; row: Row; labels: Labels; marked: ReadonlySet<string>; className?: string }): ReactNode {
  const hm = useHypermedia()
  const ref = refOf(field, row.item)
  if (ref !== undefined) {
    return (
      <div className={cn(HELD, className)}>
        <RefName label={labelOf(labels, ref.href, ref.id)} />
      </div>
    )
  }
  const value = displayValue(hm, row.item, field)
  if (value === undefined || isEnum(field)) return <Value field={field} value={value} tone={toneOf(hm, row.item, field)} />
  // digits of one width: a column of dates is as wide at 11:11 as at 20:00, so what fits, fits at any hour
  if (isNumber(field) || field.type === 'time' || field.type === 'date') return <span className="whitespace-nowrap tabular-nums">{formatValue(field, value, marked.has(field.name))}</span>
  return <Cut text={formatValue(field, value)} />
}

/** The columns of whole numbers of which one has its thousands marked, and so all. */
const useMarked = (drawn: readonly FieldDoc[], items: readonly object[]): ReadonlySet<string> => useMemo(() => new Set(drawn.filter((field) => areMarked(field, items)).map(({ name }) => name)), [drawn, items])

/**
 * What a row is called: by the first of its `drawn` columns, whatever that is. Where it says nothing (it has no value yet, or is a record this person may not
 * see) by the next that can name something, a record or a text and no number, time or word of a closed list; else as its own page calls it.
 */
function useNameOf({ drawn, fields, labels, marked }: { drawn: readonly FieldDoc[]; fields: readonly FieldDoc[]; labels: Labels; marked: ReadonlySet<string> }): (row: Row) => string {
  const hm = useHypermedia()
  return ({ item }) => {
    for (const field of drawn.filter((one, i) => i === 0 || one.type === 'ref' || canName(one))) {
      const ref = refOf(field, item)
      const label = ref === undefined ? undefined : labelOf(labels, ref.href, ref.id)
      const text = label === undefined ? formatValue(field, displayValue(hm, item, field), marked.has(field.name)) : label.state === 'unavailable' ? '' : textOfLabel(label)
      if (!isBlank(text) && !UUID.test(text)) return text
    }
    return textOfName(nameOfRecord(hm, fields, item))
  }
}

/** The name of a record, which is its link: the link covers its row (`after:`), so a click anywhere in the row opens the record. */
function Name({ name, held, row, plural, onOpen, className }: { name: string; held: boolean; row: Row; className?: string } & Pick<RowsProps, 'plural' | 'onOpen'>) {
  const id = idOf(row.item)
  const deleted = isDeleted(row.item) // by an action of a moment ago: the row stays where it was until the list is read again, so that no other row is under the pointer
  return (
    <span className={cn('flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1', held && HELD, held && className)}>
      <Cut text={name} one={held}>
        {(short) =>
          id === undefined ? (
            <bdi>{short}</bdi>
          ) : (
            <Link
              to={`/${plural}/${id}`}
              data-row={row.key}
              onClick={() => {
                onOpen(row.key)
              }}
              className="rounded-sm font-medium outline-none after:absolute after:inset-0 hover:underline focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
            >
              <bdi className={cn(deleted && 'line-through')}>{short}</bdi>
            </Link>
          )
        }
      </Cut>
      {deleted && <Badge variant="outline">{t('system.deleted')}</Badge>}
    </span>
  )
}

/** What can be done to the record of a row. It is called by the name of the record, whatever columns are drawn. */
function Menu({ row, fields, plural }: { row: Row; fields: readonly FieldDoc[]; plural: string }) {
  const name = textOfName(nameOfRecord(useHypermedia(), fields, row.item))
  return <RowActions target={{ doc: row.item, fields }} name={clip(name)} path={`/${plural}/${idOf(row.item) ?? ''}`} />
}

/** How many things beside its name a record has where there is no room for a table. */
const FEW = 3

/** Each record as its name and the next few things that are drawn of it, with their words. */
export function Cards({ plural, title, fields, rows, columns, visible, busy, onOpen }: RowsProps) {
  const drawn = useMemo(() => columns.filter(({ field }) => visible.has(field.name)).map(({ field }) => field), [columns, visible])
  const others = drawn.slice(1)
  const leads = drawn[0] !== undefined && isNamed(drawn[0])
  const items = useMemo(() => rows.map((row) => row.item), [rows])
  const labels = useRefLabels(drawn, items)
  const marked = useMarked(drawn, items)
  const nameOf = useNameOf({ drawn, fields, labels, marked })
  return (
    <ul aria-label={t('list.table', { plural: title })} aria-busy={busy} className="divide-y overflow-hidden rounded-lg border bg-card transition-opacity aria-busy:opacity-50">
      {rows.map((row) => {
        const few = others.filter((field) => hasMember(row.item, field.name)).slice(0, FEW)
        return (
          <li key={row.key} className="@container relative flex flex-col gap-1.5 px-4 py-3 text-sm">
            <div className="flex min-w-0 items-start justify-between gap-2 *:first:flex-1">
              <Name name={nameOf(row)} held={leads} row={row} plural={plural} onOpen={onOpen} />
              {/* (not into the line below, where the button of a text that is cut may be) */}
              <span className="-mt-1 -mr-2 shrink-0">
                <Menu row={row} fields={fields} plural={plural} />
              </span>
            </div>
            {few.length > 0 && (
              // (with the text set large there is no room for a value beside its word, and it goes under it)
              <dl className="grid items-baseline gap-x-3 gap-y-1 @min-[12rem]:grid-cols-[fit-content(40%)_minmax(0,1fr)]">
                {few.map((field) => (
                  <div key={field.name} className="contents">
                    <dt className="wrap-break-word text-muted-foreground">
                      <bdi>{fieldLabel(field)}</bdi>
                    </dt>
                    <dd className="min-w-0">
                      <Cell field={field} row={row} labels={labels} marked={marked} />
                    </dd>
                  </div>
                ))}
              </dl>
            )}
          </li>
        )
      })}
    </ul>
  )
}

interface GridProps extends RowsProps {
  /** The keys a header can sort by. */
  sorts: readonly string[]
  sort: { readonly key: string; readonly down: boolean } | undefined
  onSort: (field: FieldDoc) => void
}

/** Whether the table is no wider than its box. Then the page scrolls and never the box, and the headers can stay at the top of the window. */
function useFits(box: RefObject<HTMLElement | null>): boolean {
  const [fits, setFits] = useState(true)
  useLayoutEffect(() => {
    const [element, table] = [box.current, box.current?.querySelector('table')]
    if (element === null || table === null || table === undefined) return undefined
    const measure = () => {
      setFits(table.offsetWidth <= element.clientWidth + 1)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    observer.observe(table)
    return () => {
      observer.disconnect()
    }
  }, [box])
  return fits
}

/** The table. The server filters, sorts and cuts the pages, so it only draws. */
export function Grid({ plural, title, fields, rows, columns, visible, busy, onOpen, sorts, sort, onSort }: GridProps) {
  const drawn = useMemo(() => columns.filter(({ field }) => visible.has(field.name)).map(({ field }) => field), [columns, visible])
  const items = useMemo(() => rows.map((row) => row.item), [rows])
  const menus = useMemo(() => items.some(hasRowActions), [items])
  const labels = useRefLabels(drawn, items) // of the columns that are drawn, and of no other
  const box = useRef<HTMLDivElement>(null)
  const fits = useFits(box)
  const marked = useMarked(drawn, items)
  const nameOf = useNameOf({ drawn, fields, labels, marked })
  return (
    // (a box that can scroll keeps the headers to itself, so there is none where the table fits)
    <div ref={box} className={cn('rounded-lg border bg-card', fits ? 'overflow-clip *:data-[slot=table-container]:overflow-visible' : 'overflow-hidden')}>
      <Table aria-label={t('list.table', { plural: title })} aria-busy={busy} className="transition-opacity aria-busy:opacity-50">
        <TableHeader data-stays>
          <TableRow>
            {drawn.map((field) => {
              const label = <bdi>{fieldLabel(field)}</bdi>
              const now = sort?.key === field.name ? sort : undefined
              const Icon = now === undefined ? ChevronsUpDown : now.down ? ArrowDown : ArrowUp
              const right = isNumber(field)
              if (!sorts.includes(field.name)) {
                return (
                  <TableHead key={field.name} className={cn('first:pl-4 last:pr-4', right && 'pr-3 text-right', isNamed(field) && 'w-[30%]')}>
                    {label}
                  </TableHead>
                )
              }
              return (
                <TableHead key={field.name} aria-sort={now === undefined ? 'none' : now.down ? 'descending' : 'ascending'} className={cn('first:pl-4 last:pr-4', right && 'pr-3 text-right', isNamed(field) && 'w-[30%]')}>
                  <Button
                    variant="ghost"
                    size="sm"
                    className={cn(right ? '-mr-2.5' : '-ml-2.5')}
                    onClick={() => {
                      onSort(field)
                    }}
                  >
                    {label}
                    <Icon aria-hidden="true" className={cn('size-3.5', now === undefined && 'opacity-50')} />
                  </Button>
                </TableHead>
              )
            })}
            {/* no header: each button under it says what it is, and of which record */}
            {menus && <TableCell className="w-9 p-0" />}
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((row) => (
            <TableRow key={row.key} className="relative">
              {drawn.map((field, i) =>
                i === 0 ? (
                  // (it says whose the other cells of the row are)
                  <TableHead key={field.name} scope="row" className={cn('h-11 p-2 pl-4 font-normal last:pr-4', isNumber(field) && 'pr-3 text-right')}>
                    <Name className={IN_TABLE} name={nameOf(row)} held={isNamed(field)} row={row} plural={plural} onOpen={onOpen} />
                  </TableHead>
                ) : (
                  <TableCell key={field.name} className={cn('h-11 last:pr-4', isNumber(field) && 'pr-3 text-right')}>
                    <Cell className={IN_TABLE} field={field} row={row} labels={labels} marked={marked} />
                  </TableCell>
                ),
              )}
              {menus && (
                <TableCell className="w-9 py-0 pr-1 pl-0">
                  <Menu row={row} fields={fields} plural={plural} />
                </TableCell>
              )}
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}
