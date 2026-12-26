// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { cn } from '../lib/cn'
import { Button } from './ui/button'

interface Choice {
  readonly value: string
  readonly label: string
}

interface ChoicesProps {
  label: string
  choices: readonly Choice[]
  /** The value that is chosen, if one is; pressing it again takes it back. */
  value: string | undefined
  onPick: (value: string | undefined) => void
  className?: string
}

/** A few words of which one is chosen, all in sight: Yes, No and Empty; the last 7 days. */
export function Choices({ label, choices, value, onPick, className }: ChoicesProps) {
  return (
    <fieldset aria-label={label} className={cn('flex min-w-0 flex-wrap gap-2', className)}>
      {choices.map((choice) => {
        const on = choice.value === value
        return (
          <Button
            key={choice.value}
            type="button"
            size="sm"
            variant={on ? 'default' : 'outline'}
            aria-pressed={on}
            className="pointer-coarse:h-11"
            onClick={() => {
              onPick(on ? undefined : choice.value)
            }}
          >
            {choice.label}
          </Button>
        )
      })}
    </fieldset>
  )
}
