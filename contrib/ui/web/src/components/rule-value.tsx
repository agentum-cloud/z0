// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A value of a rule as a button where it is drawn, and the small box it is changed in. The page that changes a rule says what the box holds and takes the value
// (`Changing`); with no such page around it it is text alone.
import { type ReactNode, createContext, use, useEffect, useEffectEvent, useId, useMemo, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { useCatalogue } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { FactsContext, titleOf } from '../logic/facts'
import { words } from '../logic/fields'
import { namesOf } from '../logic/names'
import { heldOf, taken } from '../logic/rule-edit'
import { holderOf } from '../logic/rule-read'
import type { IdPart, Spot } from '../logic/words'
import { canonicalJson } from '../sdk'
import { useNamed } from './actor'
import { Fault } from './fault'
import { DurationInput } from './duration-input'
import { RefList } from './ref-list'
import { RefPicker } from './ref-picker'
import { Button } from './ui/button'
import { Input } from './ui/input'
import { NativeSelect, NativeSelectOption } from './ui/native-select'
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover'

/** What stands in the open box: the place of its value, and what was typed. */
export interface Typing {
  readonly at: string
  readonly held: string
  /** What it held when it was opened; absent of what was typed before the page went away. */
  readonly first?: string
  /** The button it was opened with, for a line may say one value twice; absent until the first of them has taken what was typed before. */
  readonly by?: string
}
export interface Changing {
  readonly typing: Typing | undefined
  readonly onType: (typing: Typing | undefined) => void
  /** The button of a place takes what was typed there before the page went away, unless another has. */
  readonly onClaim: (at: string, by: string) => void
  readonly literal: (at: string) => unknown
  readonly onTake: (at: string, value: unknown) => void
  /** The names of the lines that a value counts in. */
  readonly lines: (at: string) => readonly string[]
}
export const ChangingContext = createContext<Changing | undefined>(undefined)

interface BoxProps {
  readonly spot: Spot
  readonly held: string
  readonly literal: unknown
  /** What the box is of, for a screen reader. */
  readonly label: string
  readonly onHold: (held: string) => void
  readonly onTake: (value: unknown) => void
}

/** One record or one person of the lists that this person may open; a press takes it. */
function RefBox({ list, literal, label, onTake }: { list: string } & Pick<BoxProps, 'literal' | 'label' | 'onTake'>) {
  const names = namesOf(useHypermedia())
  const labels = useSyncExternalStore(names.subscribe, names.get)
  const id = String(literal)
  return <RefList key={list} one label={label} from={useMemo(() => ({ href: list, value: 'id' }), [list])} chosen={[id]} nameOf={(one) => labels.get(list)?.get(one) ?? t('ref.unavailable')} onChoose={(ids) => { onTake(ids.find((one) => one !== id) ?? id) }} />
}

/** The lists of those who may act in this app, as far as this person may open them: its people, its flows. Undefined until it is known which there are. */
export function useActorLists(): readonly { readonly path: string; readonly title: string }[] | undefined {
  const { lists } = use(MeContext)
  const facts = use(FactsContext)
  const catalogue = useCatalogue()
  if (catalogue === undefined) return undefined
  return catalogue === 'failed' ? [] : [...catalogue.resources].filter(([, { actor, path }]) => actor && lists.has(path)).map(([resource, { path }]) => ({ path, title: titleOf(facts, resource) }))
}

export const FLOWS = holderOf('flow')?.list ?? ''
/** Whoever may act in this app is in several lists. The one that has who is there now is shown first. */
function useListOf(id: string, people = false) {
  const lists = useActorLists()
  // (a flow acts too, and is nobody who comes in person)
  const all = people ? lists?.filter(({ path }) => path !== FLOWS) : lists
  const known = namesOf(useHypermedia()).get()
  const [picked, setPicked] = useState<string>()
  return { all, setPicked, list: picked ?? (all?.find(({ path }) => known.get(path)?.get(id) !== undefined) ?? all?.[0])?.path }
}

/** One record of a list, chosen beside other controls, with a name for a screen reader. */
export function RecordPicker({ list, value, label, onChange }: { list: string; value: string; label: string; onChange: (id: string) => void }) {
  const id = useId()
  return (
    <div className="min-w-0">
      <label htmlFor={id} className="sr-only">{label}</label>
      <RefPicker id={id} field={{ name: 'value', type: 'ref', label, options: { href: list, value: 'id' } }} value={value} empty={false} onChange={onChange} />
    </div>
  )
}

/** Somebody, chosen beside other controls: the list, where there are several, and one of it by a part of their name. */
export function WhoPicker({ value, label, people = false, onChange }: { value: string; label: string; /** The flows are not among them. */ people?: boolean; onChange: (id: string) => void }) {
  const { all, list, setPicked } = useListOf(value, people)
  if (all === undefined) return <output className="text-sm text-muted-foreground">{t('list.loading')}</output>
  if (list === undefined) return <p className="text-sm">{t('edit.no-list')}</p>
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {all.length > 1 && (
        <NativeSelect aria-label={t('edit.from-list')} value={list} onChange={(event) => { setPicked(event.target.value) }}>
          {all.map(({ path, title }) => <NativeSelectOption key={path} value={path}>{title}</NativeSelectOption>)}
        </NativeSelect>
      )}
      <RecordPicker list={list} value={value} label={label} onChange={onChange} />
    </div>
  )
}

/** Any number of those who act, each ticked in its list: the people, or the flows. */
export function WhoList({ ids, label, isOfFlows = false, onChoose }: { ids: readonly string[]; label: string; isOfFlows?: boolean; onChoose: (ids: readonly string[]) => void }) {
  const names = useNamed()
  const { all, list: first, setPicked } = useListOf(ids[0] ?? '', true)
  const list = isOfFlows ? FLOWS : first
  const from = useMemo(() => ({ href: list ?? '', value: 'id' }), [list])
  if (all === undefined) return <output className="text-sm text-muted-foreground">{t('list.loading')}</output>
  if (list === undefined) return <p className="text-sm">{t('edit.no-list')}</p>
  return (
    <div data-who-list className="flex max-w-sm min-w-0 flex-col gap-2">
      {!isOfFlows && all.length > 1 && (
        <NativeSelect aria-label={t('edit.from-list')} value={list} onChange={(event) => { setPicked(event.target.value) }}>
          {all.map(({ path, title }) => <NativeSelectOption key={path} value={path}>{title}</NativeSelectOption>)}
        </NativeSelect>
      )}
      <div className="min-w-0 overflow-hidden rounded-md border bg-background">
        <RefList key={list} label={label} from={from} chosen={ids} nameOf={(id) => names({ kind: 'who', text: id }).text} onChoose={onChoose} />
      </div>
    </div>
  )
}

function WhoBox(of: Pick<BoxProps, 'literal' | 'label' | 'onTake'>) {
  const id = useId()
  const { all, list, setPicked } = useListOf(String(of.literal))
  if (all === undefined) return <output className="block p-3 text-sm text-muted-foreground">{t('list.loading')}</output>
  if (list === undefined) return <p className="p-3 text-sm">{t('edit.no-list')}</p>
  return (
    <>
      {all.length > 1 && (
        <div className="flex items-center gap-2 px-3 pt-3 text-sm">
          <label htmlFor={id}>{t('edit.from-list')}</label>
          <NativeSelect id={id} value={list} onChange={(event) => { setPicked(event.target.value) }}>
            {all.map(({ path, title }) => (
              <NativeSelectOption key={path} value={path}>
                {title}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
      )}
      <RefBox {...of} list={list} />
    </>
  )
}

export const inApp = (list: string): string => list.slice(list.lastIndexOf('/'))

function RecordBox({ list, ...of }: { list: string } & Pick<BoxProps, 'literal' | 'label' | 'onTake'>) {
  const { lists } = use(MeContext)
  return lists.has(inApp(list)) ? <RefBox {...of} list={inApp(list)} /> : <p className="p-3 text-sm">{t('edit.no-list')}</p>
}

/** The input of a value that is typed or picked, by its kind. */
export function Typed({ spot: { is, among = [] }, held, label, onHold, wrong }: { spot: Omit<Spot, 'at'> } & Pick<BoxProps, 'held' | 'label' | 'onHold'> & { wrong: string | undefined }) {
  const named = { 'aria-label': label, ...(wrong === undefined ? {} : { 'aria-describedby': wrong }) }
  const said = { ...named, 'aria-invalid': wrong !== undefined }
  if (is === 'choice' || is === 'yes') {
    const options = is === 'yes' ? ['true', 'false'] : among
    return (
      <NativeSelect {...said} value={held} onChange={(event) => { onHold(event.target.value) }}>
        {options.map((one) => (
          <NativeSelectOption key={one} value={one}>
            {is === 'yes' ? t(one === 'true' ? 'value.yes' : 'value.no') : options.some((other) => other !== one && words(other) === words(one)) ? one : words(one)}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    )
  }
  if (is === 'span' || is === 'seconds') {
    return (
      <fieldset {...named}>
        <DurationInput field={{ name: 'value', type: 'duration' }} held={held} onChange={onHold} onBlur={() => undefined} inputRef={null} invalid={wrong !== undefined} needed />
      </fieldset>
    )
  }
  const type = is === 'date' ? 'date' : is === 'time' ? 'datetime-local' : 'text'
  return (
    <Input
      {...said}
      type={type}
      {...(is === 'time' ? { step: held.length > 16 ? 1 : 60 } : {})}
      inputMode={is === 'number' ? 'decimal' : undefined}
      autoComplete="off"
      autoCapitalize="none"
      spellCheck={false}
      value={held}
      className={is === 'number' ? 'tabular-nums' : undefined}
      onFocus={(event) => { if (type === 'text') event.currentTarget.select() }}
      onChange={(event) => { onHold(event.currentTarget.value) }}
    />
  )
}

/** Enter takes what was typed, and Esc leaves it. */
function Box({ spot, held, literal, label, onHold, onTake, onLeave }: BoxProps & { onLeave: () => void }) {
  const [fault, setFault] = useState<string>()
  const id = useId()
  return (
    <form
      noValidate
      className="flex flex-col gap-3 px-4 pt-3 pb-4"
      onSubmit={(event) => {
        event.preventDefault()
        event.stopPropagation()
        const got = taken(spot, held, literal)
        if ('fault' in got) setFault(got.fault)
        else onTake(got.value)
      }}
    >
      <Typed spot={spot} held={held} label={label} wrong={fault === undefined ? undefined : id} onHold={(next) => { setFault(undefined); onHold(next) }} />
      {fault !== undefined && <Fault id={id}>{fault}</Fault>}
      <div className="flex justify-end gap-2">
        <Button type="button" size="sm" variant="ghost" onClick={onLeave}>
          {t('edit.leave-it')}
        </Button>
        <Button type="submit" size="sm">
          {t('edit.take')}
        </Button>
      </div>
    </form>
  )
}

/** A value, somebody or a record, which opens its box when the page changes the rule. */
export function ValueOf({ spot, text, id, children }: { spot: Spot; /** What it says; of an id the page has the name. */ text: string; id?: IdPart; children: ReactNode }) {
  const names = useNamed()
  const changing = use(ChangingContext)
  const by = useId()
  const { at, is, of } = spot
  const isWaiting = changing?.typing?.at === at && changing.typing.by === undefined
  const claim = useEffectEvent(() => { changing?.onClaim(at, by) })
  useEffect(() => {
    if (isWaiting) claim()
  }, [isWaiting])
  if (changing === undefined) return children
  const { typing, onType, literal, onTake, lines } = changing
  const [said, now] = [id === undefined ? text : names(id).text, literal(at)]
  const open = typing?.at === at && typing.by === by
  const held = open ? typing.held : heldOf(spot, now)
  const shared = at.startsWith('/inputs/') ? lines(at) : []
  const label = t('edit.instead', { value: said })
  const box = { literal: now, label, onTake: (value: unknown) => { onTake(at, value) } }
  return (
    <Popover
      modal
      open={open}
      onOpenChange={(next) => {
        onType(next ? { at, held, first: held, by } : undefined)
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          data-at={at}
          aria-label={of === undefined || of === '' ? t('edit.change', { value: said }) : t('edit.change-of', { value: said, of })}
          className="inline-block min-h-6 min-w-6 max-w-full cursor-pointer rounded-sm border-b-2 border-dashed border-info/60 bg-info/10 px-1 py-0.5 text-left wrap-anywhere hover:bg-info/20 focus-visible:outline-2 focus-visible:outline-ring"
        >
          {children}
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        collisionPadding={16}
        aria-label={label}
        aria-describedby={`${by}-about`}
        className="max-h-(--radix-popover-content-available-height) w-80 max-w-[calc(100vw-2rem)] overflow-y-auto p-0"
        // (a press beside it does not take away what was typed: Esc does)
        onInteractOutside={(event) => { if (held !== heldOf(spot, now)) event.preventDefault() }}
      >
        <div id={`${by}-about`} className="flex flex-col text-xs text-muted-foreground">
          {shared.length > 1 && (
            <p className="border-b bg-warning/10 px-4 py-3 text-sm wrap-anywhere text-foreground">
              <bdi>{t('edit.shared', { count: shared.length, names: shared.map((name) => `“${name}”`).join(', ') })}</bdi>
            </p>
          )}
          <p className="px-4 pt-3">{t('edit.only-here')}</p>
        </div>
        {is === 'who' ? <WhoBox {...box} /> : is === 'record' ? <RecordBox {...box} list={id?.list ?? ''} /> : <Box {...box} spot={spot} held={held} onHold={(next) => { onType({ ...typing, at, held: next }) }} onLeave={() => { onType(undefined) }} />}
      </PopoverContent>
    </Popover>
  )
}

/**
 * The number of a box that holds a text of its own while somebody types in it, and what it gave last: where the definition has another value there, whoever changed it, the box
 * begins anew with that (as its `key`).
 */
export function useOwn(value: unknown): readonly [turn: number, gives: (value: unknown) => void] {
  const now = canonicalJson(value ?? null)
  const [own, setOwn] = useState({ gave: now, turn: 0 })
  if (own.gave !== now) setOwn({ gave: now, turn: own.turn + 1 })
  return [own.turn, (next) => { setOwn({ ...own, gave: canonicalJson(next ?? null) }) }]
}
