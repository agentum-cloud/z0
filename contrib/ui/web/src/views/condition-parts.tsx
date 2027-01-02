// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The conditions of a box and their groups, each with its buttons and its boxes: of a line (condition-box.tsx), and of the records that a rule counts (count-box.tsx). They
// stand in a table of the box's own, whose one line they are.
import { Check, CircleHelp, Copy, FolderPlus, Lock, Minus, Pencil, Plus, Search, StepBack, StepForward, Trash2 } from 'lucide-react'
import { type ReactNode, createContext, use, useId, useState } from 'react'
import { useNamed } from '../components/actor'
import { OpenCondition } from '../components/condition'
import { Draw, Notes } from '../components/drawn'
import { ChangingContext } from '../components/rule-value'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { listText, t } from '../i18n'
import { cn } from '../lib/cn'
import type { ResourcePage } from '../logic/catalogue'
import { type Name, calledName, neverIn, openedOf, sectionsOf } from '../logic/condition'
import type { So } from '../logic/is-it-so'
import { BLANK, type Together, copyCondition, groupIn, insertAt, isBlank, isUnsaid, literalAt, putAt, regroupAt, takeAt, wrapAt } from '../logic/rule-edit'
import { type Place, actionNames, calledDrawn, notesOf, treeOf } from '../logic/words'
import { Empties } from './rule-parts'
import { NeverSo, isOfChange } from './rule-when'

/** What every piece of the box reads. */
export interface Whole {
  readonly table: unknown
  readonly i: number
  readonly place: Place
  readonly names: readonly Name[]
  /** What the line does where they hold; undefined of a count, where what is empty is said once for all of it. */
  readonly effect: unknown
  readonly open: string | undefined
  /** Undefined where it is not asked. */
  readonly so: ReadonlyMap<string, So> | undefined
  readonly mayRead: (name: Name) => boolean
  readonly onOpen: (at: string | undefined) => void
  /** What writes a field that a condition compares. */
  readonly operations: ResourcePage['operations']
  readonly actions: readonly string[]
  /** Whether the save takes the conditions as deep as they stand in each other in this table. */
  readonly nests: (table: unknown) => boolean
  /** How often something was taken back: a box that is open then begins anew with what is there. */
  readonly turn: number
  /** Another table, and which condition is open then; the one that is open now, without it. `typed`: the place where it was typed, which is one change however many letters it has. */
  readonly onTable: (table: unknown, open?: { readonly at: string | undefined }, typed?: string) => void
}
export const WholeContext = createContext<Whole | undefined>(undefined)
function useWhole(): Whole {
  const whole = use(WholeContext)
  if (whole === undefined) throw new Error('a condition stands in its box')
  return whole
}

const SO = { yes: Check, no: Minus, before: StepBack, after: StepForward, unknown: CircleHelp, hidden: Lock } as const
/** Whether it is so here. It is no fault that something is not. */
export function IsSo({ at }: { at: string }) {
  const { so } = useWhole()
  const is = so?.get(at)
  if (is === undefined) return null
  const Mark = SO[is]
  return (
    <Badge variant="outline" data-so={is} className={cn('gap-1', is !== 'yes' && 'text-muted-foreground')}>
      <Mark aria-hidden="true" className={is === 'yes' ? 'text-success' : undefined} />
      {t(`box.so-${is}`)}
    </Badge>
  )
}

/** A button that is a picture alone, named by what it does and of what. The second press of a double one is none: what it would be on has moved there under the hand. */
const Icon = ({ called, of, icon: Picture, onPress }: { called: string; of: string; icon: typeof Copy; onPress: () => void }) => (
  <Button type="button" variant="ghost" size="icon" className="size-8" title={called} aria-label={`${called}: ${of}`} onClick={(event) => { if (event.detail < 2) onPress() }}>
    <Picture aria-hidden="true" />
  </Button>
)

/** The buttons of a condition or of a group, whose names say of what they are. */
function Buttons({ at, said, children }: { at: string; said: string; children?: ReactNode }) {
  const { table, i, nests, onTable } = useWhole()
  const copy = copyCondition(table, i, at)
  return (
    <div className="flex shrink-0 items-center gap-1">
      {children}
      {nests(copy) && <Icon called={t('box.copy')} of={said} icon={Copy} onPress={() => { onTable(copy, { at: undefined }) }} />}
      <Icon called={t('box.take')} of={said} icon={Trash2} onPress={() => { onTable(takeAt(table, at), { at: undefined }) }} />
    </div>
  )
}

function Condition({ at, node, isInNone }: { at: string; node: unknown; isInNone: boolean }) {
  const { table, i, place, names, effect, open, so, mayRead, operations, actions, turn, nests, onOpen, onTable } = useWhole()
  const called = useNamed()
  const changing = use(ChangingContext)
  const isOpen = open === at
  const opened = openedOf(node, names, place)
  const mayOpen = isBlank(node) || opened !== undefined
  const of = isUnsaid(node) ? undefined : treeOf(place, node)
  const said = of === undefined ? t('box.unsaid') : calledDrawn(of, (id) => called(id).text)
  const wrapped = wrapAt(table, at)
  return (
    <li data-piece={at} className={cn('flex min-w-0 flex-col gap-2 rounded-md border bg-card p-3', isOpen && 'border-primary ring-1 ring-primary')}>
      <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
        <div className="min-w-40 flex-1 leading-7 wrap-anywhere">{of === undefined ? <p className="text-muted-foreground">{t(isBlank(node) ? 'box.choose-name' : 'box.unsaid')}</p> : (
          // (while it is open its values are changed in its boxes alone)
          <ChangingContext value={isOpen ? undefined : changing}>
            <div><Draw of={of} /></div>
            <Notes of={notesOf(place, of)} className="border-l pl-3 text-xs" />
          </ChangingContext>
        )}</div>
        <Buttons at={at} said={said}>
          {mayOpen && (
            <Button type="button" variant="ghost" size="sm" aria-expanded={isOpen} aria-label={`${t(isOpen ? 'box.close' : 'line.change')}: ${said}`} onClick={() => { onOpen(isOpen ? undefined : at) }}>
              {!isOpen && <Pencil aria-hidden="true" />}
              {t(isOpen ? 'box.close' : 'line.change')}
            </Button>
          )}
          {!isBlank(node) && nests(wrapped) && (
            <Button type="button" variant="ghost" size="sm" aria-label={`${t('box.group')}: ${said}`} onClick={() => { onTable(wrapped, { at: `${at}/any/1` }) }}>
              <FolderPlus aria-hidden="true" />
              {t('box.group')}
            </Button>
          )}
        </Buttons>
      </div>
      {isOpen && mayOpen && <OpenCondition key={turn} node={node} names={names} place={place} mayRead={mayRead} isOfChange={isOfChange(table, i, actions)} onChange={(next, isTyped) => { onTable(putAt(table, at, next), undefined, isTyped === true ? at : undefined) }} />}
      {!isInNone && <NeverSo never={neverIn(node, table, i, actions, operations)} place={place} onBefore={(before) => { onTable(putAt(table, at, before)) }} />}
      {!mayOpen && <p className="text-xs text-muted-foreground">{t('box.closed')}</p>}
      <Empties node={node} names={names} place={place} effect={effect} isInNone={isInNone} />
      {so !== undefined && (
        <div className="min-h-6">{/* (its place is kept while it is asked anew) */}
          <IsSo at={at} />
        </div>
      )}
    </li>
  )
}

const HOWS: readonly Together[] = ['all', 'any', 'none']

/** Another condition, and another group, at the end of a list of them. */
export function Adds({ add }: { /** The table with one more at the end of this list, and the place of it. */ add: (node: unknown) => readonly [table: unknown, at: string] }) {
  const { nests, onTable } = useWhole()
  const [more, at] = add(BLANK)
  const [group, groupAt] = add({ any: [BLANK] })
  return (
    <div className="flex flex-wrap gap-2">
      <Button type="button" variant="outline" size="sm" onClick={() => { onTable(more, { at }) }}>
        <Plus aria-hidden="true" />
        {t('line.add-condition')}
      </Button>
      {nests(group) && (
        <Button type="button" variant="ghost" size="sm" onClick={() => { onTable(group, { at: `${groupAt}/any/0` }) }}>
          <FolderPlus aria-hidden="true" />
          {t('box.add-group')}
        </Button>
      )}
    </div>
  )
}

function GroupOf({ at, isInNone }: { at: string; isInNone: boolean }) {
  const { table, nests, onTable } = useWhole()
  const id = useId()
  const group = groupIn(literalAt(table, at))
  if (group === undefined) return null
  const list = `${at}${group.list}`
  const said = t('box.group-of', { how: t(`box.${group.how}`), n: group.of.length })
  return (
    <li data-piece={at} className="min-w-0">
      <fieldset aria-labelledby={id} className={cn('flex min-w-0 flex-col gap-3 rounded-lg border-l-4 bg-muted/50 p-3', group.how === 'any' ? 'border-info' : 'border-border')}>
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
          <span id={id} className="sr-only">{said}</span>
          <NativeSelect aria-label={t('box.how')} value={group.how} onChange={(event) => { const how = HOWS.find((one) => one === event.target.value); if (how !== undefined) onTable(regroupAt(table, at, how), { at: undefined }) }}>
            {HOWS.map((how) => {
              const fits = nests(regroupAt(table, at, how))
              return <NativeSelectOption key={how} value={how} disabled={!fits}>{fits ? t(`box.${how}`) : t('box.too-deep', { how: t(`box.${how}`) })}</NativeSelectOption>
            })}
          </NativeSelect>
          <div className="flex items-center gap-2">
            <IsSo at={at} />
            <Buttons at={at} said={said} />
          </div>
        </div>
        <Pieces ats={group.of.map((_, k) => `${list}/${String(k)}`)} isInNone={isInNone || group.how === 'none'} />
        <Adds add={(node) => [insertAt(table, list, group.of.length, node), `${list}/${String(group.of.length)}`]} />
      </fieldset>
    </li>
  )
}

export function Pieces({ ats, isInNone }: { ats: readonly string[]; isInNone: boolean }) {
  const { table } = useWhole()
  return (
    <ul className="flex min-w-0 flex-col gap-3">
      {ats.map((at) => (groupIn(literalAt(table, at)) === undefined ? <Condition key={at} at={at} node={literalAt(table, at)} isInNone={isInNone} /> : <GroupOf key={at} at={at} isInNone={isInNone} />))}
    </ul>
  )
}

/** The names that there are, by where they come from. A press puts one into the condition that is open, or begins another with it. */
export function Names({ onPick }: { onPick: (name: Name) => void }) {
  const { names, place, mayRead, table, i, actions } = useWhole()
  const isBoth = isOfChange(table, i, actions)
  const id = useId()
  const [find, setFind] = useState('')
  const some = sectionsOf(names, place, find)
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <div className="relative">
        <Search aria-hidden="true" className="absolute top-2.5 left-2.5 size-4 text-muted-foreground" />
        <Input aria-label={t('read.find')} placeholder={t('read.find')} autoComplete="off" className="pl-8" value={find} onChange={(event) => { setFind(event.currentTarget.value) }} />
      </div>
      {some.map(({ from, names: here }) => (
        <fieldset key={from} aria-labelledby={`${id}-${from}`} className="flex min-w-0 flex-col gap-1">
          <h4 id={`${id}-${from}`} className="text-xs font-medium text-muted-foreground">
            {t(from === 'record' && isBoth ? 'read.from-both' : `read.from-${from}`)}
          </h4>
          {here.map((name) => {
            const may = mayRead(name)
            return (
              <button key={name.field} type="button" aria-disabled={!may} className="flex w-full min-w-0 cursor-pointer flex-col rounded-md px-2 py-1.5 text-left wrap-anywhere hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring aria-disabled:cursor-default" onClick={() => { if (may) onPick(name) }}>
                <span className={cn('font-medium', !may && 'text-muted-foreground')}>{calledName(place, name)}</span>
                <span className="font-mono text-xs text-muted-foreground">{name.field}</span>
                {!may && <span className="text-xs text-muted-foreground">{t('read.not-for', { actions: listText(actionNames(name.refused), 'or') })}</span>}
              </button>
            )
          })}
        </fieldset>
      ))}
      {some.length === 0 && <p className="text-muted-foreground">{`${t('filter.none-found')} ${t('read.none-found')}`}</p>}
    </div>
  )
}

