// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What stands over a list: the box that finds, the filters, the columns; on a phone the box and one button, whose sheet holds the filters and the order.
// It is drawn from what the `search` control of the list offers (logic/search.ts) and names no resource.
import { ArrowDown, ArrowUp, ChevronDown, ChevronLeft, CirclePlus, ListFilter, Settings2, X } from 'lucide-react'
import { type ReactNode, type RefObject, useId, useMemo, useRef, useState } from 'react'
import { type EditorProps, FilterEditor } from '../components/filter-editor'
import { SearchBox } from '../components/search-box'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '../components/ui/command'
import { DropdownMenu, DropdownMenuCheckboxItem, DropdownMenuContent, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from '../components/ui/dropdown-menu'
import { Popover, PopoverContent, PopoverTrigger } from '../components/ui/popover'
import { Sheet, SheetClose, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle, SheetTrigger } from '../components/ui/sheet'
import { Choices } from '../components/choices'
import { t } from '../i18n'
import type { Basis } from '../logic/list'
import type { Column } from '../logic/columns'
import { fieldLabel, isNumber, systemField } from '../logic/fields'
import { labelOf, useLabels } from '../logic/refs'
import { type Facet, type Op, type Query, chosen, describe, fromLowest, offered, prefixOf, prefixes, refChoices, setSort, setTests, sortKeys, sorting, testsOf } from '../logic/search'
import { layerOf, setLayer, useStep } from '../router'

/** What a part of the toolbar changes: the query from the one the address holds when it happens, and what was changed, so that one thing changed twice is one step back. */
export type Change = (what: string, next: (query: Query) => Query) => void

interface ToolbarProps {
  basis: Basis
  query: Query
  change: Change
  /** Takes the filters away. */
  onReset: () => void
  /** How often that was. */
  resets: number
  narrow: boolean
}

/** The parts of the toolbar need the same few things of a filter. */
interface FiltersProps extends Pick<EditorProps, 'query' | 'nameOf'> {
  set: (facet: Facet, tests: Partial<Record<Op, string>>) => void
}

const isSet = (facet: Facet, query: Query): boolean => testsOf(facet, query).size > 0

/** The names of the records the Ref filters have chosen. */
function useNames(facets: readonly Facet[], query: Query): EditorProps['nameOf'] {
  const want = useMemo(() => {
    const ids = new Map<string, Set<string>>()
    for (const facet of facets) {
      const from = refChoices(facet)
      if (from === undefined || !isSet(facet, query)) continue
      const { ne } = Object.fromEntries(testsOf(facet, query))
      ids.set(from.href, new Set([...(ids.get(from.href) ?? []), ...chosen(facet, query), ...(ne === undefined ? [] : [ne])]))
    }
    return ids
  }, [facets, query])
  const labels = useLabels(want)
  return (facet, id) => {
    const from = refChoices(facet)
    const label = from === undefined ? undefined : labelOf(labels, from.href, id)
    return label?.state === 'known' ? label.text : t(label?.state === 'pending' ? 'list.loading' : 'ref.unavailable')
  }
}

export function ListToolbar({ basis, query, change, onReset, resets, narrow }: ToolbarProps) {
  const { can, fields, first: held } = basis
  const { first, more } = useMemo(() => offered(can, fields, held), [can, fields, held])
  const searched = useMemo(() => prefixes(can, fields), [can, fields])
  const nameOf = useNames(can.facets, query)
  const [picked, setPicked] = useState<string>()
  const box = searched.find((facet) => facet.name === picked) ?? searched.find((facet) => prefixOf(facet, query) !== '') ?? searched[0]
  // what the box says is not said again by a chip
  const rest = useMemo(() => (box === undefined ? query : setTests(query, box, { ...Object.fromEntries(testsOf(box, query)), prefix: '' })), [box, query])
  const search = (facet: Facet, text: string) => {
    change(`${facet.name} prefix`, (now) => {
      const other = facet === box || box === undefined ? now : setTests(now, box, { ...Object.fromEntries(testsOf(box, now)), prefix: '' })
      return setTests(other, facet, { ...Object.fromEntries(testsOf(facet, other)), prefix: text })
    })
  }
  const filters: FiltersProps = {
    query: rest,
    nameOf,
    set(facet, tests) {
      change(facet.name, (now) => setTests(now, facet, facet === box ? { ...tests, prefix: prefixOf(facet, now) } : tests))
    },
  }
  const on =can.facets.filter((facet) => isSet(facet, rest)).length
  const searchBox = box !== undefined && (
    <SearchBox
      key={resets}
      facets={searched}
      facet={box}
      value={prefixOf(box, query)}
      onSearch={(text) => {
        search(box, text)
      }}
      onFacet={(facet) => {
        setPicked(facet.name)
        if (prefixOf(box, query) !== '') search(facet, prefixOf(box, query))
      }}
      className={narrow ? 'flex-1' : 'max-w-64 min-w-52 flex-1'}
    />
  )
  if (narrow) {
    const all = [...first, ...can.facets.filter((facet) => !first.includes(facet) && !more.includes(facet) && isSet(facet, rest)), ...more]
    const keys = sortKeys(can)
    return (
      <div className="flex items-center gap-2">
        {searchBox}
        {(all.length > 0 || keys.length > 0) && <FilterSheet filters={filters} facets={all} on={on} onReset={onReset} basis={basis} query={query} change={change} />}
      </div>
    )
  }
  return (
    <div className="flex flex-wrap items-center gap-2">
      {searchBox}
      <Pills filters={filters} facets={can.facets} first={first} more={more} />
    </div>
  )
}

/** The filters of a desk. Those of the address that no control here makes are chips too, and can be taken away. */
function Pills({ filters, facets, first, more }: { filters: FiltersProps; facets: readonly Facet[]; first: readonly Facet[]; more: readonly Facet[] }) {
  const add = useRef<HTMLButtonElement>(null)
  // a chip that is there because its filter is on stays while its panel is open: the last tick may be taken away to make another
  const [opened, setOpened] = useState<string>()
  const others = facets.filter((facet) => !first.includes(facet) && (isSet(facet, filters.query) || facet.name === opened))
  const left = more.filter((facet) => !others.includes(facet))
  return (
    <>
      {[...first, ...others].map((facet) => (
        <Pill
          key={facet.name}
          facet={facet}
          filters={filters}
          after={first.includes(facet) ? undefined : add}
          open={opened === facet.name}
          onOpen={(open) => {
            setOpened(open ? facet.name : undefined)
          }}
        />
      ))}
      {left.length > 0 && <AddFilter ref={add} facets={left} filters={filters} />}
    </>
  )
}

const PANEL = 'max-h-(--radix-popover-content-available-height) w-84 max-w-[calc(100vw-2rem)] overflow-y-auto p-0'

/** One filter: the button that opens it and says what it does now, and the one that takes it away. `after` has the focus when the filter goes with its button. */
function Pill({ facet, filters, after, open, onOpen }: { facet: Facet; filters: FiltersProps; after: RefObject<HTMLButtonElement | null> | undefined; open: boolean; onOpen: (open: boolean) => void }) {
  const button = useRef<HTMLButtonElement>(null)
  const { query, nameOf, set } = filters
  const on = isSet(facet, query)
  const says = on ? describe(facet, query, nameOf) : ''
  const face = (
    <>
      <bdi>{facet.label}</bdi>
      {on && (
        <>
          <span aria-hidden="true" className="h-4 border-l" />
          <span className="max-w-48 truncate font-normal text-foreground">
            <bdi>{says}</bdi>
          </span>
        </>
      )}
    </>
  )
  return (
    <div className="flex items-center">
      {facet.kind === 'none' ? (
        <span className="flex h-8 items-center gap-1.5 rounded-l-md border border-r-0 bg-background px-3 text-sm font-medium shadow-xs dark:border-input dark:bg-input/30">{face}</span>
      ) : (
        <Popover open={open} onOpenChange={onOpen}>
          <PopoverTrigger asChild>
            <Button ref={button} variant="outline" size="sm" className={on ? 'rounded-r-none border-r-0' : 'border-dashed'}>
              {!on && <CirclePlus aria-hidden="true" className="text-muted-foreground" />}
              {face}
            </Button>
          </PopoverTrigger>
          <PopoverContent
            aria-label={facet.label}
            align="start"
            className={PANEL}
            onCloseAutoFocus={(event) => {
              if (button.current !== null) return
              event.preventDefault() // the chip went with its panel, and the focus has to be somewhere
              after?.current?.focus()
            }}
          >
            <FilterEditor
              facet={facet}
              query={query}
              nameOf={nameOf}
              calendar
              onChange={(tests) => {
                set(facet, tests)
              }}
              onDone={() => {
                onOpen(false)
              }}
            />
          </PopoverContent>
        </Popover>
      )}
      {on && (
        <Button
          variant="outline"
          size="icon-sm"
          className="rounded-l-none text-muted-foreground"
          aria-label={t('filter.remove', { field: facet.label })}
          onClick={() => {
            set(facet, {})
            // once it is drawn again: "Add filter" is not there while every filter is on
            setTimeout(() => (after ?? button).current?.focus())
          }}
        >
          <X aria-hidden="true" />
        </Button>
      )}
    </div>
  )
}

const focusFirst = (panel: HTMLElement | null) => {
  panel?.querySelector<HTMLElement>('input, button')?.focus()
}

/** The filters that do not stand in the toolbar: the person says which field, and sets it in the same panel. */
function AddFilter({ ref, facets, filters }: { ref: RefObject<HTMLButtonElement | null>; facets: readonly Facet[]; filters: FiltersProps }) {
  const [open, setOpen] = useState(false)
  // kept when the first tick makes it a chip of its own: the panel stays until the person closes it
  const [facet, setFacet] = useState<Facet>()
  const { query, nameOf, set } = filters
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next)
        if (next) setFacet(undefined)
      }}
    >
      <PopoverTrigger asChild>
        <Button ref={ref} variant="ghost" size="sm" className="text-muted-foreground">
          <ListFilter aria-hidden="true" />
          {t('filter.add')}
        </Button>
      </PopoverTrigger>
      <PopoverContent aria-label={facet?.label ?? t('filter.add')} align="start" className={PANEL}>
        {facet === undefined ? (
          <div key="which" ref={focusFirst}>
            <Command label={t('filter.add')} className="bg-transparent">
              <CommandInput placeholder={t('filter.which')} />
              <CommandList label={t('filter.add')}>
                <CommandEmpty>{t('filter.none-found')}</CommandEmpty>
                <CommandGroup>
                  {facets.map((one) => (
                    <CommandItem
                      key={one.name}
                      value={one.name}
                      keywords={[one.label]}
                      onSelect={() => {
                        setFacet(one)
                      }}
                    >
                      <bdi>{one.label}</bdi>
                    </CommandItem>
                  ))}
                </CommandGroup>
              </CommandList>
            </Command>
          </div>
        ) : (
          <>
            <div className="border-b p-1">
              <Button
                variant="ghost"
                size="sm"
                aria-label={t('filter.back', { field: facet.label })}
                onClick={() => {
                  setFacet(undefined)
                }}
              >
                <ChevronLeft aria-hidden="true" />
                <bdi>{facet.label}</bdi>
              </Button>
            </div>
            <div key={facet.name} ref={focusFirst}>
              <FilterEditor
                facet={facet}
                query={query}
                nameOf={nameOf}
                calendar
                onChange={(tests) => {
                  set(facet, tests)
                }}
                onDone={() => {
                  setOpen(false)
                }}
              />
            </div>
          </>
        )}
      </PopoverContent>
    </Popover>
  )
}

interface ColumnMenuProps {
  columns: readonly Column[]
  visible: ReadonlySet<string>
  onColumn: (name: string, visible: boolean) => void
}

/** Which columns the table draws, for as long as the page is open. The first cannot go: it is the way to the record. */
export function ColumnMenu({ columns, visible, onColumn }: ColumnMenuProps) {
  const others = columns.slice(1)
  if (others.length === 0) return null
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="outline" size="sm" className="shrink-0">
          <Settings2 aria-hidden="true" />
          {t('list.columns')}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-44">
        <DropdownMenuLabel>{t('list.columns-shown')}</DropdownMenuLabel>
        <DropdownMenuSeparator />
        {others.map(({ field }) => (
          <DropdownMenuCheckboxItem
            key={field.name}
            checked={visible.has(field.name)}
            onCheckedChange={(on) => {
              onColumn(field.name, on)
            }}
            onSelect={(event) => {
              event.preventDefault() // the menu stays: a person seldom changes one
            }}
          >
            <bdi>{fieldLabel(field)}</bdi>
          </DropdownMenuCheckboxItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

interface FilterSheetProps extends Pick<ToolbarProps, 'basis' | 'query' | 'change' | 'onReset'> {
  filters: FiltersProps
  facets: readonly Facet[]
  /** How many are on. */
  on: number
}

/** The filters and the order on a phone. What is changed acts at once behind the sheet, and the back button closes the sheet before it changes anything. */
function FilterSheet({ filters, facets, on, onReset, basis, query, change }: FilterSheetProps) {
  const open = layerOf(useStep()) !== undefined
  const { can, fields } = basis
  const { set, nameOf, query: rest } = filters
  const now = sorting(can, query)
  const sorts = sortKeys(can).flatMap((key) => {
    const field = fields.find((one) => one.name === key) ?? (key === 'created_at' || key === 'updated_at' ? systemField(key) : undefined)
    if (field === undefined) return [] // the document does not say what it is, so nobody can be told: it has no header either
    const label = { field: fieldLabel(field) }
    if (fromLowest(field)) return [{ value: key, label: t('sort.a-z', label) }, { value: `-${key}`, label: t('sort.z-a', label) }]
    const [down, up] = isNumber(field) ? ['sort.highest', 'sort.lowest'] : ['sort.newest', 'sort.oldest']
    return [{ value: `-${key}`, label: t(down, label) }, { value: key, label: t(up, label) }]
  })
  const sort = now === undefined ? undefined : `${now.down ? '-' : ''}${now.key}`
  return (
    <Sheet open={open} onOpenChange={setLayer}>
      <SheetTrigger asChild>
        <Button variant="outline" className="shrink-0">
          <ListFilter aria-hidden="true" />
          {t('filter.sheet')}
          {on > 0 && (
            <Badge>
              <span aria-hidden="true">{on}</span>
              <span className="sr-only">{t('filter.on', { count: on })}</span>
            </Badge>
          )}
        </Button>
      </SheetTrigger>
      {/* closed by its own button, the shade behind it and Escape: the cross of the part is smaller than a finger */}
      <SheetContent side="bottom" showCloseButton={false} className="max-h-[85dvh] gap-0 rounded-t-xl">
        <SheetHeader className="border-b">
          <SheetTitle>{t('filter.sheet-title')}</SheetTitle>
          <SheetDescription>{on === 0 ? t('filter.on-none') : t('filter.on', { count: on })}</SheetDescription>
        </SheetHeader>
        <div className="min-h-0 flex-1 overflow-y-auto">
          {facets.map((facet) => (
            <Section key={facet.name} label={facet.label} says={isSet(facet, rest) ? describe(facet, rest, nameOf) : undefined}>
              {(close) =>
                facet.kind === 'none' ? (
                  <div className="p-3">
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => {
                        set(facet, {})
                        close()
                      }}
                    >
                      {t('filter.remove', { field: facet.label })}
                    </Button>
                  </div>
                ) : (
                  <FilterEditor
                    facet={facet}
                    query={rest}
                    nameOf={nameOf}
                    calendar={false}
                    onChange={(tests) => {
                      set(facet, tests)
                    }}
                    onDone={close}
                  />
                )
              }
            </Section>
          ))}
          {sorts.length > 0 && (
            <Section label={t('sort.by')} says={sorts.find((one) => one.value === sort)?.label} icon={now?.down === true ? <ArrowDown aria-hidden="true" /> : <ArrowUp aria-hidden="true" />}>
              {(close) => (
                <Choices
                  label={t('sort.by')}
                  choices={sorts}
                  value={sort}
                  onPick={(value) => {
                    change('sort', (asked) => setSort(asked, value === can.sort?.default ? undefined : value))
                    close()
                  }}
                  className="p-3"
                />
              )}
            </Section>
          )}
        </div>
        <SheetFooter className="flex-row border-t">
          {/* the text of the search box is one too */}
          {query.filters.size > 0 && (
            <Button variant="outline" className="flex-1" onClick={onReset}>
              {t('list.reset')}
            </Button>
          )}
          <SheetClose asChild>
            <Button className="flex-1">{t('filter.show')}</Button>
          </SheetClose>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}

/** One part of the sheet: what it is and what it says now, and, when it is pressed, how it is set. */
function Section({ label, says, icon, children }: { label: string; says: string | undefined; icon?: ReactNode; children: (close: () => void) => ReactNode }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  return (
    <Collapsible open={open} onOpenChange={setOpen} className="border-b last:border-b-0">
      <CollapsibleTrigger
        id={id}
        className="group flex min-h-12 w-full items-center gap-3 px-4 py-2 text-left text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset [&_svg]:size-4 [&_svg]:shrink-0"
      >
        <bdi className="shrink-0 font-medium">{label}</bdi>
        <span className="ml-auto flex min-w-0 items-center gap-1.5 text-right text-muted-foreground">
          {says !== undefined && icon}
          <bdi className="line-clamp-2 wrap-anywhere">{says}</bdi>
        </span>
        <ChevronDown aria-hidden="true" className="text-muted-foreground transition-transform group-data-[state=open]:rotate-180" />
      </CollapsibleTrigger>
      <CollapsibleContent className="border-t bg-muted/30">
        {children(() => {
          document.getElementById(id)?.focus() // what had it goes with the panel
          setOpen(false)
        })}
      </CollapsibleContent>
    </Collapsible>
  )
}
