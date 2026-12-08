// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import * as Popover from '@radix-ui/react-popover'
import type { ReactNode } from 'react'

export function Menu({ trigger, label, children }: { trigger: ReactNode; label: string; children: ReactNode }) {
  return (
    <Popover.Root>
      <Popover.Trigger aria-label={label}>{trigger}</Popover.Trigger>
      <Popover.Portal>
        <Popover.Content className="rounded-md border bg-popover p-2" sideOffset={4}>
          {children}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}
export function Progress({ value }: { value: number }) {
  return <progress className="h-2 w-full" value={value} max={100} />
}
