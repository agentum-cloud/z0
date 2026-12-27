// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A short list of places to go to, each with a line about it where there is something to say: the rules, the requests for an approval. The whole of a row is its link.
import type { ReactNode } from 'react'
import { Link } from './link'
import { Badge } from './ui/badge'

interface Row {
  readonly id: string
  readonly to: string
  readonly title: string
  readonly about?: ReactNode
  /** A word beside the title, of what waits there. */
  readonly mark?: string
}

export const Rows = ({ label, rows }: { label: string; rows: readonly Row[] }) => (
  <ul aria-label={label} className="flex flex-col divide-y rounded-lg border bg-card">
    {rows.map(({ id, to, title, about, mark }) => (
      <li key={id} className="relative flex min-w-0 flex-col gap-1 px-4 py-3 first:rounded-t-lg last:rounded-b-lg hover:bg-accent">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <Link to={to} className="font-medium wrap-anywhere after:absolute after:inset-0">
            <bdi>{title}</bdi>
          </Link>
          {mark !== undefined && <Badge variant="outline">{mark}</Badge>}
        </div>
        {about !== undefined && <p className="text-sm wrap-anywhere text-muted-foreground">{about}</p>}
      </li>
    ))}
  </ul>
)
