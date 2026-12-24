// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { ChevronDown, Search, X } from 'lucide-react'
import { useRef, useState } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useLater } from '../lib/use-later'
import { isBlank } from '../logic/fields'
import { type Facet, MAX_TYPED } from '../logic/search'
import { Button } from './ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from './ui/dropdown-menu'
import { Input } from './ui/input'

interface SearchBoxProps {
  /** The fields that can be searched; the box searches one. */
  facets: readonly Facet[]
  facet: Facet
  onFacet: (facet: Facet) => void
  /** What the address asks now. */
  value: string
  onSearch: (text: string) => void
  className?: string
}

/** The box that finds records by the first letters of a field, and says which field. It asks once the person stops typing, or at once with Enter. */
export function SearchBox({ facets, facet, onFacet, value, onSearch, className }: SearchBoxProps) {
  const later = useLater()
  const input = useRef<HTMLInputElement>(null)
  const [typed, setTyped] = useState<{ readonly text: string; readonly asked: boolean }>()
  const [address, setAddress] = useState(value)
  if (address !== value) {
    // the address changed: it is what was typed here, or the back button, a chip; letters typed since are not lost
    setAddress(value)
    if (typed?.asked === true) setTyped(undefined)
  }
  const text = typed?.text ?? value
  const ask = (next: string, now: boolean) => {
    setTyped({ text: next, asked: false })
    later(() => {
      setTyped({ text: next, asked: true })
      onSearch(isBlank(next) ? '' : next)
    }, now)
  }
  const label = t('search.starts', { field: facet.label })
  return (
    <search className={cn('min-w-0', className)}>
      <form
        className="flex items-center rounded-md border border-input bg-background shadow-xs has-[input:focus-visible]:border-ring has-[input:focus-visible]:ring-[3px] has-[input:focus-visible]:ring-ring/50 dark:bg-input/30"
        onSubmit={(event) => {
          event.preventDefault()
          ask(text, true)
        }}
      >
        {facets.length > 1 && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button type="button" variant="ghost" size="sm" className="h-8.5 max-w-32 shrink-0 rounded-r-none border-r" aria-label={t('search.field', { field: facet.label })}>
                <bdi className="truncate">{facet.label}</bdi>
                <ChevronDown aria-hidden="true" className="opacity-50" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start">
              <DropdownMenuRadioGroup
                value={facet.name}
                onValueChange={(name) => {
                  const next = facets.find((one) => one.name === name)
                  if (next !== undefined) onFacet(next)
                }}
              >
                {facets.map((one) => (
                  <DropdownMenuRadioItem key={one.name} value={one.name}>
                    <bdi>{one.label}</bdi>
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        <Search aria-hidden="true" className="ml-3 size-4 shrink-0 text-muted-foreground" />
        <Input
          ref={input}
          type="search"
          enterKeyHint="search"
          autoComplete="off"
          spellCheck={false}
          maxLength={MAX_TYPED}
          aria-label={label}
          placeholder={label}
          value={text}
          onChange={(event) => {
            ask(event.currentTarget.value, event.currentTarget.value === '')
          }}
          className="h-8.5 border-0 bg-transparent px-2 text-ellipsis shadow-none focus-visible:ring-0 dark:bg-transparent [&::-webkit-search-cancel-button]:hidden"
        />
        {text !== '' && (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            className="mr-1 size-7 shrink-0 text-muted-foreground"
            aria-label={t('search.clear')}
            onClick={() => {
              ask('', true)
              input.current?.focus()
            }}
          >
            <X aria-hidden="true" />
          </Button>
        )}
      </form>
    </search>
  )
}
