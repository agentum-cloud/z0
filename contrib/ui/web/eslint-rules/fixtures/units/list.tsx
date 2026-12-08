// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

interface Row { id: string; name: string; note?: string }
export function List({ rows, empty }: { rows: Row[]; empty: string }) {
  if (rows.length === 0) return <p>{empty}</p>
  return (
    <ul>
      {rows.map((row) => (
        <li key={row.id}>
          {row.name}
          {row.note !== undefined && <span className="text-muted-foreground">{row.note}</span>}
        </li>
      ))}
    </ul>
  )
}
export function anchorFor(id: string): string { return `#${id}` }
export const ACCENT = 'text-[var(--accent)]'
