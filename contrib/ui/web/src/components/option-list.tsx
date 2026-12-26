// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { Check } from 'lucide-react'
import { useState } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { NoneFound } from './none-found'
import { Command, CommandGroup, CommandInput, CommandItem, CommandList } from './ui/command'

export interface Option {
  readonly value: string
  readonly label: string
}

interface OptionListProps {
  label: string
  placeholder: string
  options: readonly Option[]
  chosen: readonly string[]
  onChoose: (chosen: readonly string[]) => void
  /** One is chosen, and not any number: there are no boxes to tick, only a tick at the one that is. */
  one?: boolean | undefined
  /** What is said when no option is left. */
  empty: string
  /** Options that stand first whatever is typed: what was chosen when the list was opened. */
  pinned?: readonly Option[]
  /** The text typed, when the options are found by the server; without it the list finds among the options it has. */
  search?: { readonly text: string; readonly onType: (text: string) => void } | undefined
  /** The options are those of an earlier text, while the next are on their way. */
  busy?: boolean
  /** Brings more options, when there are more. */
  more?: { readonly busy: boolean; readonly onMore: () => void } | undefined
}

/** The value of the item that brings more options: no option has it, because a value is an id or a word. */
const MORE = 'z0 more'

/** Options of which any number is ticked, found by typing: the filter list of the shadcn data table, with a tick a screen reader hears. */
export function OptionList({ label, placeholder, options, chosen, onChoose, one = false, empty, pinned = [], search, busy = false, more }: OptionListProps) {
  const [at, setAt] = useState('')
  /** How many options there were when more were asked for: the first new one is where the person goes on. */
  const [before, setBefore] = useState<number>()
  const rest = options.filter((option) => !pinned.some((pin) => pin.value === option.value))
  const values = [...pinned, ...rest].map((option) => option.value)
  // Enter takes the option that is marked. When the server brings other options the first of them is marked, as it is when the list finds them itself.
  const marked = (before === undefined ? undefined : rest[before]?.value) ?? (values.includes(at) || (at === MORE && more !== undefined) ? at : values[0] ?? '')
  const mark = (value: string) => {
    setAt(value)
    setBefore(undefined)
  }
  const item = (option: Option) => {
    const on = chosen.includes(option.value)
    return (
      <CommandItem
        key={option.value}
        value={option.value}
        keywords={[option.label]}
        aria-checked={on}
        onSelect={() => {
          onChoose(on ? chosen.filter((value) => value !== option.value) : [...chosen, option.value])
        }}
        className="items-start pointer-coarse:py-2.5"
      >
        <span aria-hidden="true" className={cn('mt-0.5 flex size-4 shrink-0 items-center justify-center', !one && 'rounded-xs border', !one && (on ? 'border-primary bg-primary text-primary-foreground' : 'border-input'))}>
          {on && <Check className="size-3.5 text-current" />}
        </span>
        <bdi className="min-w-0 wrap-anywhere">{option.label}</bdi>
      </CommandItem>
    )
  }
  return (
    <Command
      label={label}
      shouldFilter={search === undefined}
      value={marked}
      onValueChange={mark}
      // Enter means what was typed, and these options are not of it yet. (That one of them is marked cannot be helped: the Command marks the first by itself.)
      onKeyDown={(event) => {
        if (busy && event.key === 'Enter') event.preventDefault()
      }}
      className="bg-transparent"
    >
      {/* (a phone of Apple zooms the page to an input whose text is under 16px) */}
      <CommandInput placeholder={placeholder} className="h-9 text-base md:text-sm" {...(search === undefined ? {} : { value: search.text, onValueChange: search.onType })} />
      <CommandList label={label} aria-busy={busy} className={cn(busy && 'opacity-60')}>
        {pinned.length > 0 && <CommandGroup className="border-b">{pinned.map(item)}</CommandGroup>}
        <CommandGroup>
          {rest.map(item)}
          {more !== undefined && (
            <CommandItem
              value={MORE}
              forceMount
              onSelect={() => {
                setBefore(rest.length)
                more.onMore()
              }}
              className="justify-center text-muted-foreground"
            >
              {t(more.busy ? 'list.loading' : 'filter.more-choices')}
            </CommandItem>
          )}
        </CommandGroup>
      </CommandList>
      <NoneFound text={empty} busy={busy} />
    </Command>
  )
}
