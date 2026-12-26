// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { CircleAlert } from 'lucide-react'
import type { ComponentProps } from 'react'
import { FieldError } from './ui/field'

/** What is wrong with what was typed: a mark before it, for it is red beside the grey of a hint, and not everybody sees that. */
export function Fault({ children, ...props }: ComponentProps<typeof FieldError>) {
  return (
    <FieldError {...props} className="flex items-start gap-1.5">
      <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <bdi className="min-w-0 wrap-anywhere">{children}</bdi>
    </FieldError>
  )
}
