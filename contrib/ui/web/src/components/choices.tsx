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
export function Choices({ value, onPick, ...some }: ChoicesProps) {
  return <Several {...some} chosen={value === undefined ? [] : [value]} onPick={(one, on) => { onPick(on ? one : undefined) }} />
}

interface SeveralProps extends Pick<ChoicesProps, 'label' | 'className'> {
  choices: readonly (Choice & { /** It takes no press: `id` is of the words that say why. */ readonly why?: string | undefined; /** It opens something under it, which is there, or is not. */ readonly opened?: boolean })[]
  chosen: readonly string[]
  onPick: (value: string, on: boolean) => void
}

/** The same, of which any number is chosen. */
export function Several({ label, choices, chosen, onPick, className }: SeveralProps) {
  return (
    <fieldset aria-label={label} className={cn('flex min-w-0 flex-wrap gap-2', className)}>
      {choices.map((choice) => {
        const on = chosen.includes(choice.value)
        return (
          <Button
            key={choice.value}
            type="button"
            size="sm"
            variant={on ? 'default' : 'outline'}
            aria-pressed={on}
            aria-expanded={choice.opened}
            aria-disabled={choice.why === undefined ? undefined : true}
            aria-describedby={choice.why}
            className="pointer-coarse:h-11 aria-expanded:border-ring aria-disabled:cursor-default aria-disabled:opacity-50"
            onClick={() => {
              if (choice.why === undefined) onPick(choice.value, !on)
            }}
          >
            {choice.label}
          </Button>
        )
      })}
    </fieldset>
  )
}
