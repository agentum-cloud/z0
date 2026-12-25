// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The rows of a list: a table where there is room for one, and where there is not, each record as a few lines with their words.
import { ArrowDown, ArrowUp, ChevronsUpDown } from 'lucide-react'
import { type ReactNode, useMemo } from 'react'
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
import { UUID, canName, clip, fieldLabel, formatValue, hasMember, idOf, isBlank, isEnum, isNumber, member, textOfName } from '../logic/fields'
import { type Labels, nameOfRecord } from '../logic/names'
import { labelOf, refOf, textOfLabel, useRefLabels } from '../logic/refs'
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

/** The value of a field in a list. */
function Cell({ field, row, labels }: { field: FieldDoc; row: Row; labels: Labels }): ReactNode {
  const ref = refOf(field, row.item)
  if (ref !== undefined) return <RefName label={labelOf(labels, ref.href, ref.id)} />
  const value = member(row.item, field.name)
  if (value === undefined || isEnum(field)) return <Value field={field} value={value} />
  // digits of one width: a column of dates is as wide at 11:11 as at 20:00, so what fits, fits at any hour
  if (isNumber(field) || field.type === 'time' || field.type === 'date') return <span className="whitespace-nowrap tabular-nums">{formatValue(field, value)}</span>
  return <Cut text={formatValue(field, value)} />
}

/**
 * What a row is called: by the first of its `drawn` columns, whatever that is. Where it says nothing (it has no value yet, or is a record this person may not
 * see) by the next that can name something, a record or a text and no number, time or word of a closed list; else as its own page calls it.
 */
function useNameOf({ drawn, fields, labels }: { drawn: readonly FieldDoc[]; fields: readonly FieldDoc[]; labels: Labels }): (row: Row) => string {
  const hm = useHypermedia()
  return ({ item }) => {
    for (const field of drawn.filter((one, i) => i === 0 || one.type === 'ref' || canName(one))) {
      const ref = refOf(field, item)
      const label = ref === undefined ? undefined : labelOf(labels, ref.href, ref.id)
      const text = label === undefined ? formatValue(field, member(item, field.name)) : label.state === 'unavailable' ? '' : textOfLabel(label)
      if (!isBlank(text) && !UUID.test(text)) return text
    }
    return textOfName(nameOfRecord(hm, fields, item))
  }
}

/** The name of a record, which is its link: the link covers its row (`after:`), so a click anywhere in the row opens the record. */
function Name({ name, row, plural, onOpen }: { name: string; row: Row } & Pick<RowsProps, 'plural' | 'onOpen'>) {
  const id = idOf(row.item)
  const deleted = isDeleted(row.item) // by an action of a moment ago: the row stays where it was until the list is read again, so that no other row is under the pointer
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
      <Cut text={name}>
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
  const items = useMemo(() => rows.map((row) => row.item), [rows])
  const labels = useRefLabels(drawn, items)
  const nameOf = useNameOf({ drawn, fields, labels })
  return (
    <ul aria-label={t('list.table', { plural: title })} aria-busy={busy} className="divide-y overflow-hidden rounded-lg border bg-card transition-opacity aria-busy:opacity-50">
      {rows.map((row) => {
        const few = others.filter((field) => hasMember(row.item, field.name)).slice(0, FEW)
        return (
          <li key={row.key} className="relative flex flex-col gap-1.5 px-4 py-3 text-sm">
            <div className="flex min-w-0 items-start justify-between gap-2">
              <Name name={nameOf(row)} row={row} plural={plural} onOpen={onOpen} />
              {/* (not into the line below, where the button of a text that is cut may be) */}
              <span className="-mt-1 -mr-2 shrink-0">
                <Menu row={row} fields={fields} plural={plural} />
              </span>
            </div>
            {few.length > 0 && (
              <dl className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-3 gap-y-1">
                {few.map((field) => (
                  <div key={field.name} className="contents">
                    <dt className="max-w-32 text-muted-foreground">
                      <bdi>{fieldLabel(field)}</bdi>
                    </dt>
                    <dd className="min-w-0">
                      <Cell field={field} row={row} labels={labels} />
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

/** The table. The server filters, sorts and cuts the pages, so it only draws. */
export function Grid({ plural, title, fields, rows, columns, visible, busy, onOpen, sorts, sort, onSort }: GridProps) {
  const drawn = useMemo(() => columns.filter(({ field }) => visible.has(field.name)).map(({ field }) => field), [columns, visible])
  const items = useMemo(() => rows.map((row) => row.item), [rows])
  const menus = useMemo(() => items.some(hasRowActions), [items])
  const labels = useRefLabels(drawn, items) // of the columns that are drawn, and of no other
  const nameOf = useNameOf({ drawn, fields, labels })
  return (
    <div className="overflow-hidden rounded-lg border bg-card">
      <Table aria-label={t('list.table', { plural: title })} aria-busy={busy} className="transition-opacity aria-busy:opacity-50">
        <TableHeader className="bg-muted/50">
          <TableRow>
            {drawn.map((field) => {
              const label = <bdi>{fieldLabel(field)}</bdi>
              const now = sort?.key === field.name ? sort : undefined
              const Icon = now === undefined ? ChevronsUpDown : now.down ? ArrowDown : ArrowUp
              const right = isNumber(field)
              if (!sorts.includes(field.name)) {
                return (
                  <TableHead key={field.name} className={cn('first:pl-4 last:pr-4', right && 'pr-3 text-right')}>
                    {label}
                  </TableHead>
                )
              }
              return (
                <TableHead key={field.name} aria-sort={now === undefined ? 'none' : now.down ? 'descending' : 'ascending'} className={cn('first:pl-4 last:pr-4', right && 'pr-3 text-right')}>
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
              {drawn.map((field, i) => (
                <TableCell key={field.name} className={cn('h-11 first:pl-4 last:pr-4', isNumber(field) && 'pr-3 text-right')}>
                  {i === 0 ? <Name name={nameOf(row)} row={row} plural={plural} onOpen={onOpen} /> : <Cell field={field} row={row} labels={labels} />}
                </TableCell>
              ))}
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
