// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { Inbox } from 'lucide-react'
import type { ComponentType, ReactNode } from 'react'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from './ui/empty'

interface NoticeProps {
  /** A picture of the case, one of lucide-react's for example; an empty tray when there is none. */
  icon?: ComponentType<{ 'aria-hidden': 'true' }>
  title: string
  /** What the person can do about it, in one or two sentences. */
  children: ReactNode
  /** The button that does it, when the app has one. */
  action?: ReactNode
  /** The level of the title: 1 when the notice is the page, 2 under the title of a page. */
  level?: 1 | 2
  /** For what went wrong: a screen reader says it at once. */
  alert?: boolean
}

/** A screen, or the place of a list, with nothing to show in it: what is the case, and what to do now. */
export function Notice({ icon: Icon = Inbox, title, children, action, level = 1, alert = false }: NoticeProps) {
  const Heading = level === 1 ? 'h1' : 'h2'
  return (
    <Empty className={level === 1 ? undefined : 'flex-none border py-16'} role={alert ? 'alert' : undefined}>
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <Icon aria-hidden="true" />
        </EmptyMedia>
        <EmptyTitle>
          <Heading>
            <bdi>{title}</bdi>
          </Heading>
        </EmptyTitle>
        <EmptyDescription>{children}</EmptyDescription>
      </EmptyHeader>
      {action !== undefined && <EmptyContent>{action}</EmptyContent>}
    </Empty>
  )
}
