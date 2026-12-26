// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { Icon } from './menu'

/** The icon of an entry; one that the application names (`ui.Icon` in Go) is drawn as Lucide draws its own. With none its place is left free, so that the names stand in one line. */
export function Picture({ of: Of }: { of: Icon | undefined }) {
  if (Of === undefined) return <span aria-hidden="true" className="size-4 shrink-0" />
  if (typeof Of !== 'string') return <Of aria-hidden="true" className="size-4 shrink-0" />
  return (
    <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" className="size-4 shrink-0">
      <path d={Of} />
    </svg>
  )
}
