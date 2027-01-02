// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a rule is drawn with, in a sentence and in a cell of its table: the pieces of a sentence, what the inputs in it are, the name of a line, and the place of a line on its page.
import { Ban, Check, Footprints, ListChecks, UserCheck } from 'lucide-react'
import { Fragment, type ReactNode, createElement } from 'react'
import { look } from '../logic/looks'
import { type Note, type Part, type Phrase, type RowWords, isNeutral } from '../logic/words'
import { Id } from './actor'
import { ValueOf } from './rule-value'

function pieceOf(part: Part): ReactNode {
  if (typeof part === 'string') return part
  switch (part.kind) {
    case 'who':
    case 'record':
      return <Id part={part} />
    case 'input':
      return (
        <i>
          <bdi>{part.text}</bdi>
        </i>
      )
    case 'raw':
      return (
        <code className="rounded bg-muted px-1 font-mono text-xs break-all">
          <bdi>{part.text}</bdi>
        </code>
      )
    case 'value':
      return (
        <strong className="font-semibold">
          <bdi>{part.text}</bdi>
        </strong>
      )
  }
}

/** A piece of a sentence. One that is a literal of the rule can be pressed where the rule is changed. */
function Piece({ part, start = false }: { part: Part; start?: boolean }) {
  const drawn = start && typeof part === 'object' && (part.kind === 'who' || part.kind === 'record') ? <Id part={part} start /> : pieceOf(part)
  if (typeof part === 'string' || part.kind === 'input' || part.spot === undefined) return drawn
  return (
    <ValueOf spot={part.spot} text={part.text} {...(part.kind === 'who' || part.kind === 'record' ? { id: part } : {})}>
      {drawn}
    </ValueOf>
  )
}

/** A sentence, with what is compared in bold and whoever it names by name. */
export const Sentence = ({ of }: { of: Phrase }) => createElement(Fragment, null, ...of.map((part) => createElement(Piece, { part })))

/** A sentence that stands alone. A word of ours begins it with a capital, and the name, the address or the id of somebody with the letters it has. */
export function Line({ of }: { of: Phrase }) {
  const [first, ...rest] = of
  if (typeof first === 'object' && (first.kind === 'who' || first.kind === 'record')) {
    return (
      <p>
        <Piece part={first} start />
        <Sentence of={rest} />
      </p>
    )
  }
  return (
    <p className={typeof first === 'string' || first?.kind === 'input' ? 'first-letter:uppercase' : undefined}>
      <Sentence of={of} />
    </p>
  )
}

/** What inputs are that a sentence calls by their names. */
export const Notes = ({ of }: { of: readonly Note[] }) =>
  of.map((note) => (
    <p key={note.name} className="text-xs text-muted-foreground">
      <i>
        <bdi>{note.said}</bdi>
      </i>
      {': '}
      <Sentence of={note.words} />
    </p>
  ))

export const ICONS = { deny: Ban, yes: UserCheck, allow: Check, gives: ListChecks, step: Footprints }
/** The colour of each: what refuses, what waits for others, and the rest. */
export const TONES = { deny: 'text-destructive', yes: 'text-warning', allow: 'text-success', gives: 'text-success', step: 'text-success' }

/** The place of a row on the page of its rule, for the address of a refusal. */
export const rowId = (key: string): string => `row-${key}`

export function onHash(listener: () => void) {
  window.addEventListener('hashchange', listener)
  return () => {
    window.removeEventListener('hashchange', listener)
  }
}
/** The row the address names. The browser goes to it by itself only when it is on the page already, and the rows come when they have been read. */
export function hashNow(): string {
  try {
    return decodeURIComponent(window.location.hash.slice(1))
  } catch {
    return '' // (an address that somebody typed)
  }
}
/** What a line is called: its title, with its key in small under it, which is what a program knows it by, where that says something and something else. `children` stand behind the title. */
export const Called = ({ row, children }: { row: RowWords; children?: ReactNode }) => (
  <>
    <bdi>{row.title ?? row.name}</bdi>
    {children}
    {row.title !== undefined && !isNeutral(row.key) && look(row.title).toLocaleLowerCase() !== look(row.name).toLocaleLowerCase() && <span className="block text-xs font-normal text-muted-foreground">{row.name}</span>}
  </>
)
