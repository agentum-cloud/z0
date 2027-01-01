// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the parts of the page on which a rule is changed are drawn with, and what each of them is given.
import { ChevronRight, type LucideIcon, Plus } from 'lucide-react'
import type { ReactNode } from 'react'
import { useNamed } from '../components/actor'
import { Button } from '../components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
import { t } from '../i18n'
import type { ResourcePage } from '../logic/catalogue'
import type { Name } from '../logic/condition'
import { who } from '../logic/actors'
import { type Naming, statesOf } from '../logic/line-names'
import type { Answers } from '../logic/questions'
import { type Terms, actionWords, joined, plain } from '../logic/words'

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
  /** Another table; `line` is the one that is chosen then. */
  readonly onTable: (table: unknown, line?: string) => void
  /** The line is taken away: its key and its name. */
  readonly onTake: (table: unknown, key: string, name: string) => void
  /** The questions of which a line is made are opened, with what is answered already. */
  readonly onAsk: (begun?: Answers) => void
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

export function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-2 border-t pt-4">
      <h3 className="font-medium">{title}</h3>
      {children}
    </div>
  )
}
export const Small = ({ id, children }: { id?: string; children: ReactNode }) => (
  <p id={id} className="text-xs text-muted-foreground">
    {children}
  </p>
)

/** The way to one more line. */
export const AddALine = ({ changes: { onAsk, names } }: Pick<PartProps, 'changes'>) =>
  names === undefined ? <Small>{t('line.unread')}</Small> : (
    <Button type="button" variant="outline" size="sm" className="self-start" data-ask onClick={() => { onAsk() }}>
      <Plus aria-hidden="true" />
      {t('ask.title')}
    </Button>
  )

/** A line that may be missing beside this one, and the press that asks for it. */
export function Missing({ says, makes, icon: Picture, onPress }: { says: string; makes: string; icon: LucideIcon; onPress?: (() => void) | undefined }) {
  return (
    <div role="note" className="flex min-w-0 flex-col items-start gap-2 rounded-md border border-warning/50 bg-warning/10 px-3 py-2 wrap-anywhere">
      <p>{says}</p>
      {onPress !== undefined && (
        <Button type="button" variant="outline" size="sm" className="bg-background" onClick={(event) => { if (event.detail < 2) onPress() }}>
          <Picture aria-hidden="true" />
          {makes}
        </Button>
      )}
    </div>
  )
}

/** Actions inside a sentence: "approve or cancel". */
export const doing = (names: readonly string[]): string => plain(joined(actionWords(names), 'or'))

/** What a line is named with on this page. */
export function useNaming({ terms, page }: Pick<Changes, 'terms' | 'page'>): Naming {
  const names = useNamed()
  return { terms, states: statesOf(page), called: (id) => { const { state, text, start, isFlow } = names(who(id)); return state !== 'known' ? undefined : isFlow === true ? start : text } }
}
