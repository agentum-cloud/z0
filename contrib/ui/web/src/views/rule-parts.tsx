// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the parts of the page on which a rule is changed are drawn with, and what each of them is given.
import { ChevronRight, Eye, type LucideIcon, Pencil, Plus, Trash2 } from 'lucide-react'
import { type ReactNode, useId } from 'react'
import { useNamed } from '../components/actor'
import { Line } from '../components/sentence'
import { Button } from '../components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
import { t } from '../i18n'
import type { ResourcePage } from '../logic/catalogue'
import type { Piece } from '../logic/cells'
import { type Name, emptiesIn, saidName } from '../logic/condition'
import { who } from '../logic/actors'
import { type Naming, statesOf } from '../logic/line-names'
import { type Asked, sameFor, sightBeside } from '../logic/questions'
import { isUnsaid, literalAt, rowAt, takeAt } from '../logic/rule-edit'
import { type Place, type Terms, actionWords, joined, plain, rowsIn, sentence } from '../logic/words'

export function Opens({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Collapsible className="flex w-full min-w-0 flex-col items-start gap-2">
      <CollapsibleTrigger asChild>
        <Button variant="link" size="sm" className="group/opens px-0 has-[>svg]:px-0">
          {label}
          <ChevronRight aria-hidden="true" className="transition-transform group-data-[state=open]/opens:rotate-90" />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className="w-full min-w-0">{children}</CollapsibleContent>
    </Collapsible>
  )
}

/** Who may ask for a yes too, and who may say it; the empty text for nobody yet. */
export interface AsksAndGives {
  readonly asker: string
  readonly giver: string
}

/** What changes a line of a permission, and what there is to choose for it. */
export interface Changes {
  readonly resource: string
  readonly terms: Terms
  readonly page: ResourcePage
  /** What a line may read; undefined where that could not be read, and then no condition is written. */
  readonly names: readonly Name[] | undefined
  /** The tables there were, the last first: a line that is turned back has again what the turn took. */
  readonly earlier: readonly unknown[]
  /** What a line is called, by its key. */
  readonly nameOf: (key: string) => string
  /** The actions that a line may name. */
  readonly actions: readonly string[]
  /** What the cells of a line offer is made of this. */
  readonly asked: Asked
  /** The fields that the other lines show, where they do not show all: a new line that allows shows the same. */
  readonly fields: readonly string[] | undefined
  /** Another table. `typed`: the place where it was typed, which is one change however many letters it has. `at`: the condition at which the keyboard goes on. */
  readonly onTable: (table: unknown, typed?: string, at?: string) => void
  /** The same of what was chosen in a cell of a line: a new one has what its first step brings. `isFlow`: it is for a flow. `isHow`: how they come was said. */
  readonly onLine: (table: unknown, line: string, isFlow: boolean, isHow?: boolean) => void
  /** Another table with a line more, which is opened. `as`: it was made for the one that is open, as one to be said (`open`), or as one that is finished, and that one stays open (`ready`). */
  readonly onMore: (table: unknown, line: string, as?: 'open' | 'ready') => void
  /** Whether a line was made here and is not saved yet. */
  readonly isNew: (line: string) => boolean
  /** The line is taken away: its key and its name, and the keys of all lines as they are drawn. */
  readonly onTake: (table: unknown, key: string, name: string, drawn?: readonly string[]) => void
  /** The line that is open is put away. */
  readonly onDone: (line: string) => void
  /** How often something was taken back: what was typed in a box goes with it. */
  readonly turn: number
  /** The page is left for the draft of another rule, where a line was made ready. */
  readonly onAway: (to: string) => void
  /** Whom somebody chose for the yes that a line waits for: it stays chosen while other lines, and other rules, are open. */
  readonly yeses: { readonly of: (line: string) => AsksAndGives; readonly onPick: (line: string, who: AsksAndGives) => void }
  /** The box of the conditions of a line, by its key, at one of them; with none, a new one is begun. */
  readonly onBox: (line: string, at: string | undefined) => void
}

export interface PartProps {
  changes: Changes
  table: unknown
  i: number
}

/** A part of the line that is open. Its heading has the focus where what had it has gone. */
export function Part({ title, children }: { title: string; children: ReactNode }) {
  const id = useId()
  return (
    <section data-part aria-labelledby={id} className="grid min-w-0 gap-x-4 gap-y-2 border-t pt-4 @2xl:grid-cols-[6.5rem_minmax(0,1fr)]">
      <h2 id={id} tabIndex={-1} className="font-medium outline-none">{title}</h2>
      <div className="flex min-w-0 flex-col gap-2">{children}</div>
    </section>
  )
}
export const Small = ({ id, children }: { id?: string; children: ReactNode }) => (
  <p id={id} className="text-xs text-muted-foreground">
    {children}
  </p>
)

/** The way to one more line, which then stands open in the table. */
export const AddALine = ({ changes: { names }, onPress }: Pick<PartProps, 'changes'> & { onPress: () => void }) =>
  names === undefined ? <Small>{t('line.unread')}</Small> : (
    <Button type="button" variant="outline" size="sm" className="self-start" data-add onClick={(event) => { if (event.detail < 2) onPress() }}>
      <Plus aria-hidden="true" />
      {t('line.add')}
    </Button>
  )

/** What no card says of a cell, each a whole sentence with the box that changes it. */
export function Advanced({ changes: { names, onBox, onTable }, table, line, pieces, place, children }: { changes: Changes; table: unknown; line: string; pieces: readonly Piece[]; place: Place; children?: (piece: Piece) => ReactNode }) {
  const called = useNamed()
  if (pieces.length === 0) return null
  return (
    <ul aria-label={t('cell.advanced')} className="flex min-w-0 flex-col gap-2">
      {pieces.map((piece) => {
        const of = sentence(place, piece.node)
        const said = plain(of, (id) => called(id).text)
        return (
          <li key={piece.at} data-piece={piece.at} className="flex min-w-0 flex-col gap-2 rounded-md border border-dashed bg-card px-3 py-2">
            <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
              <div className="min-w-40 flex-1 leading-7 wrap-anywhere"><Line of={of} /></div>
              <div className="flex gap-1">
                {names !== undefined && (
                  <Button type="button" variant="ghost" size="sm" data-condition={piece.at} aria-label={`${t('line.change')}: ${said}`} onClick={() => { onBox(line, piece.at) }}>
                    <Pencil aria-hidden="true" />
                    {t('line.change')}
                  </Button>
                )}
                <TakeIt said={said} onPress={() => { onTable(takeAt(table, piece.at)) }} />
              </div>
            </div>
            {children?.(piece)}
          </li>
        )
      })}
    </ul>
  )
}
/** The second press of a double one takes nothing: what it would be on has moved there under the hand. */
export const TakeIt = ({ said, onPress }: { said: string; onPress: () => void }) => (
  <Button type="button" variant="ghost" size="icon" className="size-8" title={t('line.take-condition')} aria-label={`${t('line.take-condition')}: ${said}`} onClick={(event) => { if (event.detail < 2) onPress() }}>
    <Trash2 aria-hidden="true" />
  </Button>
)

/** What is said of a value that may be empty, where a comparison reads one. A line that refuses counts what it cannot tell; one that allows does not, and neither does a group that says none. */
export function Empties({ node, names, place, effect, isInNone = false }: { node: unknown; names: readonly Name[]; place: Place; effect: unknown; isInNone?: boolean }) {
  const empty = effect === undefined ? [] : emptiesIn(node, names)
  if (empty.length === 0) return null
  const said = plain(joined(empty.map((name) => [saidName(place, name)]), 'or'))
  return <p className="text-xs text-muted-foreground">{t(effect === 'deny' ? 'box.empty-deny' : isInNone ? 'box.empty-none' : 'box.empty', { name: said })}</p>
}

/** What may be missing beside this line, and the presses that put it there. */
export const Missing = ({ says, children }: { says: string; children?: ReactNode }) => (
  <div role="note" className="flex min-w-0 flex-col items-start gap-2 rounded-md border border-warning/50 bg-warning/10 px-3 py-2 wrap-anywhere">
    <p>{says}</p>
    {children}
  </div>
)
export const Makes = ({ icon: Picture, onPress, children }: { icon: LucideIcon; onPress: () => void; children: ReactNode }) => (
  <Button type="button" variant="outline" size="sm" className="h-auto min-h-8 max-w-full bg-background text-left whitespace-normal" onClick={(event) => { if (event.detail < 2) onPress() }}>
    <Picture aria-hidden="true" />
    {children}
  </Button>
)

/**
 * That whoever takes a step, or `whom`, who says yes to it, has to see the record, and the lines that let them: of the records that this line is of, by one press that says which
 * they are, or of others, which are then to be said. Where not all of them can be asked of whoever only sees one, they are not called the same.
 */
export function LetThemSee({ changes: { names, actions, fields, onMore }, table, i, place, whom, says }: PartProps & { place: Place; whom?: string; says: string }) {
  const called = useNamed()
  const same = names === undefined ? undefined : sameFor(table, i, names, whom !== undefined)
  const made = same === undefined ? undefined : sightBeside(table, i, actions, fields, whom, same)
  const isReady = made !== undefined && !isUnsaid(literalAt(made.table, `${rowAt(rowsIn(made.table).length - 1)}/when`))
  const which = (same ?? []).map((node) => plain(sentence(place, node), (id) => called(id).text)).join(', ')
  return (
    <Missing says={says}>
      {isReady && <Makes icon={Eye} onPress={() => { onMore(made.table, made.key, 'ready') }}>{which === '' ? t('line.see-all') : t('line.see-these', { which })}</Makes>}
      {names !== undefined && <Makes icon={Eye} onPress={() => { const open = sightBeside(table, i, actions, fields, whom); onMore(open.table, open.key, 'open') }}>{t(isReady ? 'line.see-other' : 'line.see-too')}</Makes>}
    </Missing>
  )
}

/** Actions inside a sentence: "approve or cancel". */
export const doing = (names: readonly string[]): string => plain(joined(actionWords(names, true), 'or'))

/** What a line is named with on this page. */
export function useNaming({ terms, page }: Pick<Changes, 'terms' | 'page'>): Naming {
  const names = useNamed()
  return { terms, states: statesOf(page), called: (id) => { const { state, text, start, isFlow } = names(who(id)); return state !== 'known' ? undefined : isFlow === true ? start : text } }
}
