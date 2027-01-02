// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A table to be read, whose cells stand under each other, each with the word of its column, where there is little room.
import type { ReactNode } from 'react'
import { ROLES } from './cells'

const ROW = 'grid min-w-0 grid-cols-1 gap-x-4 gap-y-1 @3xl:grid-cols-[minmax(0,1.5fr)_minmax(0,1.5fr)_minmax(0,1.5fr)_minmax(0,1fr)_minmax(0,1.2fr)]'

/** `heads`: five columns. A cell that is null has nothing to say, and takes no room where they stand under each other. */
export function StackedTable({ label, heads, rows }: { label: string; heads: readonly string[]; rows: readonly { readonly key: string; readonly cells: readonly ReactNode[] }[] }) {
  return (
    <div className="@container min-w-0 rounded-xl border bg-card text-card-foreground">
      <table {...ROLES.table} aria-label={label} className="block w-full min-w-0 text-sm">
        <thead className="hidden bg-muted/50 text-xs text-muted-foreground @3xl:block">
          <tr {...ROLES.row} className={`${ROW} px-4 py-2`}>
            {heads.map((head) => <th key={head} {...ROLES.columnheader} scope="col" className="text-left font-medium">{head}</th>)}
          </tr>
        </thead>
        <tbody className="block">
          {rows.map(({ key, cells }) => (
            <tr key={key} {...ROLES.row} className={`${ROW} border-t px-4 py-2.5 first:border-t-0`}>
              {cells.map((cell, i) => (
                <td key={heads[i]} {...ROLES.cell} className={cell === null ? 'hidden @3xl:block' : 'grid min-w-0 grid-cols-[6.5rem_minmax(0,1fr)] gap-x-2 @3xl:block'}>
                  {cell !== null && <span className="pt-0.5 text-xs text-muted-foreground @3xl:hidden">{heads[i]}</span>}
                  <div className="min-w-0 wrap-anywhere">{cell}</div>
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
