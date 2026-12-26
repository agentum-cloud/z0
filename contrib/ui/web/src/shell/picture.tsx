// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { Icon } from './menu'

/** The icon of an entry; one that the application names (`ui.Icon` in Go) is drawn as Lucide draws its own. One that has none has a dot, so that the names stand in one line and no place in it is empty. */
export function Picture({ of: Of }: { of: Icon | undefined }) {
  if (Of === undefined) {
    return (
      <svg aria-hidden="true" viewBox="0 0 24 24" fill="currentColor" className="size-4 shrink-0">
        <circle cx="12" cy="12" r="3.5" />
      </svg>
    )
  }
  if (typeof Of !== 'string') return <Of aria-hidden="true" className="size-4 shrink-0" />
  return (
    <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" className="size-4 shrink-0">
      <path d={Of} />
    </svg>
  )
}
