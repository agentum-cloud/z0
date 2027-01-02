// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { ChevronsUpDown, X } from 'lucide-react'
import { type ComponentProps, useId, useMemo, useState } from 'react'
import { t } from '../i18n'
import { clip, fieldLabel } from '../logic/fields'
import { labelOf, refOptions, useRefLabels } from '../logic/refs'
import type { FieldDoc } from '../sdk'
import { RefList } from './ref-list'
import { Button } from './ui/button'
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover'

interface RefPickerProps extends Pick<ComponentProps<'button'>, 'id' | 'ref' | 'aria-invalid' | 'aria-describedby' | 'aria-required'> {
  field: FieldDoc
  /** The id of the record that is chosen, or the empty text. */
  value: string
  onChange: (id: string) => void
  /** It may be left empty. */
  empty: boolean
}

/** One record, chosen by a part of its name: the combobox of the shadcn registry over the list a filter has. A letter typed on it opens it with that letter. */
export function RefPicker({ field, value, onChange, empty, ...button }: RefPickerProps) {
  const list = useId()
  const [open, setOpen] = useState<{ readonly typed: string }>()
  const labels = useRefLabels(
    useMemo(() => [field], [field]),
    useMemo(() => [{ [field.name]: value }], [field.name, value]),
  )
  const from = refOptions(field)
  const nameOf = (id: string): string => {
    const label = labelOf(labels, from?.href ?? '', id)
    return label.state === 'known' ? label.text : t(label.state === 'pending' ? 'list.loading' : 'ref.unavailable')
  }
  return (
    <div className="flex min-w-0 items-center gap-1 text-foreground">
      <Popover
        modal
        open={open !== undefined}
        onOpenChange={(next) => {
          setOpen(next ? { typed: '' } : undefined)
        }}
      >
        <PopoverTrigger asChild>
          <Button
            {...button}
            type="button"
            variant="outline"
            // oxlint-disable-next-line jsx-a11y/prefer-tag-over-role -- a <select> cannot find its choices on the server; a plain button would not say what is chosen
            role="combobox"
            aria-controls={list}
            aria-expanded={open !== undefined}
            disabled={from === undefined}
            onKeyDown={(event) => {
              const letter = event.key.length === 1 && event.key !== ' ' && !event.ctrlKey && !event.metaKey && !event.altKey
              if (!letter && event.key !== 'ArrowDown') return
              event.preventDefault()
              setOpen({ typed: letter ? event.key : '' })
            }}
            className="min-w-0 flex-1 justify-between border-input text-base font-normal aria-invalid:border-destructive md:text-sm"
          >
            <bdi className="truncate">{value === '' ? t('form.choose') : clip(nameOf(value))}</bdi>
            <ChevronsUpDown aria-hidden="true" className="opacity-50" />
          </Button>
        </PopoverTrigger>
        <PopoverContent
          id={list}
          align="start"
          aria-label={fieldLabel(field)}
          // (not as wide as the button, which becomes narrower when a choice is made: Safari then has one size follow the other)
          className="max-h-(--radix-popover-content-available-height) w-96 max-w-[calc(100vw-2rem)] overflow-y-auto p-0"
          onOpenAutoFocus={(event) => {
            event.preventDefault() // which would mark the letter that opened it, and the next one would take its place
            const input = event.currentTarget instanceof HTMLElement ? event.currentTarget.querySelector('input') : null
            input?.focus()
            input?.setSelectionRange(input.value.length, input.value.length)
          }}
        >
          {from !== undefined && (
            <RefList
              one
              label={fieldLabel(field)}
              from={from}
              typed={open?.typed ?? ''}
              chosen={value === '' ? [] : [value]}
              onChoose={(ids) => {
                if (open === undefined) return // it fades away, and a second click would take the choice back
                const id = ids.find((one) => one !== value) ?? (empty ? '' : value) // (the one that is ticked, pressed again, is taken away)
                setOpen(undefined)
                if (id !== value) onChange(id)
              }}
              nameOf={nameOf}
            />
          )}
        </PopoverContent>
      </Popover>
      {empty && value !== '' && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-label={t('form.take-away', { field: fieldLabel(field) })}
          onClick={() => {
            onChange('')
          }}
        >
          <X aria-hidden="true" />
        </Button>
      )}
    </div>
  )
}
