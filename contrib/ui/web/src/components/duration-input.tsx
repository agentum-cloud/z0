// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type Ref, useId, useState } from 'react'
import { t } from '../i18n'
import { partsOf, typedOf, unitsOf } from '../logic/duration'
import type { FieldDoc } from '../sdk'
import { FieldLabel } from './ui/field'
import { Input } from './ui/input'

/** A length of time, typed in the units a person thinks in: 14 days, 2 hours. */
export function DurationInput({ field, held, onChange, onBlur, inputRef, invalid, needed }: { field: FieldDoc; held: string; onChange: (held: string) => void; onBlur: () => void; inputRef: Ref<HTMLInputElement>; invalid: boolean; needed: boolean }) {
  const id = useId()
  const [units] = useState(() => unitsOf({ minimum: field.minimum, maximum: field.maximum, now: Number(held) || 0 }))
  const [parts, setParts] = useState(() => partsOf(Number(held) || 0, units))
  return (
    <div className="flex flex-wrap gap-3">
      {units.map((unit, i) => (
        <div key={unit} className="flex w-20 flex-col gap-1">
          <Input
            id={`${id}${unit}`}
            ref={i === 0 ? inputRef : undefined}
            type="text"
            inputMode="numeric"
            autoComplete="off"
            required={needed && i === 0}
            aria-invalid={invalid}
            value={parts[unit] ?? ''}
            placeholder="0"
            onBlur={onBlur}
            onChange={(event) => {
              const next = { ...parts, [unit]: event.currentTarget.value }
              setParts(next)
              onChange(typedOf(next))
            }}
            className="text-foreground tabular-nums"
          />
          <FieldLabel htmlFor={`${id}${unit}`} className="text-xs font-normal text-muted-foreground">
            {t(`form.unit-${unit}`)}
          </FieldLabel>
        </div>
      ))}
    </div>
  )
}
