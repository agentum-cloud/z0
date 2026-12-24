// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The rows of a list: a table where there is room for one, and where there is not, each record as a few lines with their words.
import { columnVisibilityFeature, tableFeatures, useTable } from '@tanstack/react-table'
import { ArrowDown, ArrowUp, ChevronsUpDown } from 'lucide-react'
import { type ReactNode, useMemo } from 'react'
import { Cut } from '../components/cut'
import { Link } from '../components/link'
import { RefName } from '../components/ref-name'
import { Button } from '../components/ui/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../components/ui/table'
import { Value } from '../components/value'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import type { Column } from '../logic/columns'
import { fieldLabel, formatValue, hasMember, idOf, isBlank, isEnum, isNumber, member } from '../logic/fields'
import type { Labels } from '../logic/names'
import { labelOf, refOf, useRefLabels } from '../logic/refs'
import type { Row } from '../logic/rows'
import type { FieldDoc } from '../sdk'

interface RowsProps {
  plural: string
  /** What the list is called. */
  title: string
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
  if (isNumber(field)) return <span className="whitespace-nowrap tabular-nums">{formatValue(field, value)}</span>
  if (field.type === 'time' || field.type === 'date') return <span className="whitespace-nowrap">{formatValue(field, value)}</span>
  return <Cut text={formatValue(field, value)} />
}

/** The name of a record, which is its link: the link covers its row (`after:`), so a click anywhere in the row opens the record. */
function Name({ field, row, plural, onOpen }: { field: FieldDoc | undefined; row: Row } & Pick<RowsProps, 'plural' | 'onOpen'>) {
  const id = idOf(row.item)
  const text = field === undefined ? '' : formatValue(field, member(row.item, field.name))
  const name = isBlank(text) ? t('list.open') : text // the row still has a link, though the name of the record is hidden from this person
  return (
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
            <bdi>{short}</bdi>
          </Link>
        )
      }
    </Cut>
  )
}

const NO_FIELDS: readonly FieldDoc[] = []

/** How many things beside its name a record has where there is no room for a table. */
const FEW = 3

/** Each record as its name and the next few things that are drawn of it, with their words. */
export function Cards({ plural, title, rows, columns, visible, busy, onOpen }: RowsProps) {
  const [lead, ...others] = useMemo(() => columns.filter(({ field }) => visible.has(field.name)).map(({ field }) => field), [columns, visible])
  const items = useMemo(() => rows.map((row) => row.item), [rows])
  const labels = useRefLabels(others.length === 0 ? NO_FIELDS : others, items)
  return (
    <ul aria-label={t('list.table', { plural: title })} aria-busy={busy} className="divide-y overflow-hidden rounded-lg border bg-card transition-opacity aria-busy:opacity-50">
      {rows.map((row) => {
        const few = others.filter((field) => hasMember(row.item, field.name)).slice(0, FEW)
        return (
          <li key={row.key} className="relative flex flex-col gap-1.5 px-4 py-3 text-sm">
            <Name field={lead} row={row} plural={plural} onOpen={onOpen} />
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

const features = tableFeatures({ columnVisibilityFeature })

interface GridProps extends RowsProps {
  /** The keys a header can sort by. */
  sorts: readonly string[]
  sort: { readonly key: string; readonly down: boolean } | undefined
  onSort: (key: string) => void
}

/** The table. The server filters, sorts and cuts the pages, so the model of the table has no rows of its own to work on: it holds which columns there are. */
export function Grid({ plural, title, rows, columns, visible, busy, onOpen, sorts, sort, onSort }: GridProps) {
  const defs = useMemo(() => columns.map(({ field }) => ({ id: field.name })), [columns])
  const table = useTable({
    features,
    columns: defs,
    data: rows,
    getRowId: (row) => row.key,
    state: { columnVisibility: Object.fromEntries(columns.map(({ field }) => [field.name, visible.has(field.name)])) },
  })
  const byName = useMemo(() => new Map(columns.map(({ field }) => [field.name, field])), [columns])
  const drawn = useMemo(() => columns.filter(({ field }) => visible.has(field.name)).map(({ field }) => field), [columns, visible])
  const items = useMemo(() => rows.map((row) => row.item), [rows])
  const labels = useRefLabels(drawn, items) // of the columns that are drawn, and of no other
  return (
    <div className="overflow-hidden rounded-lg border bg-card">
      <Table aria-label={t('list.table', { plural: title })} aria-busy={busy} className="transition-opacity aria-busy:opacity-50">
        <TableHeader className="bg-muted/50">
          {table.getHeaderGroups().map((group) => (
            <TableRow key={group.id}>
              {group.headers.map((header) => {
                const field = byName.get(header.column.id)
                if (field === undefined) return null
                const label = <bdi>{fieldLabel(field)}</bdi>
                const now = sort?.key === field.name ? sort : undefined
                const Icon = now === undefined ? ChevronsUpDown : now.down ? ArrowDown : ArrowUp
                const right = isNumber(field)
                if (!sorts.includes(field.name)) {
                  return (
                    <TableHead key={header.id} className={cn('first:pl-4 last:pr-4', right && 'pr-6 text-right')}>
                      {label}
                    </TableHead>
                  )
                }
                return (
                  <TableHead key={header.id} aria-sort={now === undefined ? 'none' : now.down ? 'descending' : 'ascending'} className={cn('first:pl-4 last:pr-4', right && 'pr-6 text-right')}>
                    <Button
                      variant="ghost"
                      size="sm"
                      className={cn(right ? '-mr-2.5' : '-ml-2.5')}
                      onClick={() => {
                        onSort(field.name)
                      }}
                    >
                      {label}
                      <Icon aria-hidden="true" className={cn('size-3.5', now === undefined && 'opacity-50')} />
                    </Button>
                  </TableHead>
                )
              })}
            </TableRow>
          ))}
        </TableHeader>
        <TableBody>
          {table.getRowModel().rows.map((row) => (
            <TableRow key={row.id} className="relative">
              {row.getVisibleCells().map((cell, i) => {
                const field = byName.get(cell.column.id)
                if (field === undefined) return null
                return (
                  <TableCell key={cell.id} className={cn('h-11 first:pl-4 last:pr-4', isNumber(field) && 'pr-6 text-right')}>
                    {i === 0 ? <Name field={field} row={row.original} plural={plural} onOpen={onOpen} /> : <Cell field={field} row={row.original} labels={labels} />}
                  </TableCell>
                )
              })}
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}
