// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react'
import { cn } from '../lib/cn'

interface HeadingProps {
  title: string
  /** What stands beside it: a button, a line of text. */
  children?: ReactNode
  /** 1 for the title of the page, of which there is one; 2 for a part under it. */
  level?: 1 | 2
}

/**
 * The title of a page, or of a large part of one, and what stands beside it. The title takes what is left of the line, and no less than its longest word (an item
 * of a flex box is no narrower, and no wider than `max-w-full`): where that is too little the rest goes under it. A word is broken only when it is longer than the
 * whole line.
 */
export function Heading({ title, children, level = 1 }: HeadingProps) {
  const Tag = level === 1 ? 'h1' : 'h2'
  return (
    <div className="flex min-h-8 flex-wrap items-start justify-between gap-x-4 gap-y-2">
      <Tag className={cn('max-w-full flex-1 font-semibold tracking-tight wrap-break-word', level === 1 ? 'text-2xl' : 'text-lg')}>
        <bdi>{title}</bdi>
      </Tag>
      {children !== undefined && <div className="flex min-h-8 max-w-full flex-wrap items-center gap-2">{children}</div>}
    </div>
  )
}
