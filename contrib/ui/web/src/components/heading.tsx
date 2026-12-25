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

/** The title of a page, or of a large part of one, and what stands beside it. */
export function Heading({ title, children, level = 1 }: HeadingProps) {
  const Tag = level === 1 ? 'h1' : 'h2'
  return (
    <div className="flex min-h-8 items-start justify-between gap-4">
      <Tag className={cn('min-w-0 font-semibold tracking-tight wrap-anywhere', level === 1 ? 'text-2xl' : 'text-lg')}>
        <bdi>{title}</bdi>
      </Tag>
      {children !== undefined && <div className="flex min-h-8 shrink-0 items-center gap-2">{children}</div>}
    </div>
  )
}
