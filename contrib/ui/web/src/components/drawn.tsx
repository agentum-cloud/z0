// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a rule and a flow are drawn with (logic/words.ts), on every screen: a comparison with its field, how it is compared and its value, a group as a frame with its members in it,
// and a list of what something has; and the name of a line, and its place on its page.
import { Ban, Check, UserCheck } from 'lucide-react'
import { Fragment, type ReactNode, createElement, useId } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Drawn, type Note, type Part, type RowWords, type Words, calledGroup } from '../logic/words'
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
        <i className="underline decoration-dotted underline-offset-4">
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

/** A piece of it. One that is a literal of the rule can be pressed where the rule is changed. */
function Piece({ part }: { part: Part }) {
  const drawn = pieceOf(part)
  if (typeof part === 'string' || part.kind === 'input' || part.spot === undefined) return drawn
  return (
    <ValueOf spot={part.spot} text={part.text} {...(part.kind === 'who' || part.kind === 'record' ? { id: part } : {})}>
      {drawn}
    </ValueOf>
  )
}
/** (the pieces have no key of their own: two of them may be the same) */
const all = (pieces: readonly ReactNode[]) => createElement(Fragment, null, ...pieces)
/** `isStart`: an id that stands first begins with a capital where it is no name. */
export const Some = ({ of, isStart = false }: { of: Words; isStart?: boolean }) => all(of.map((part, i) => (isStart && i === 0 && typeof part === 'object' && (part.kind === 'who' || part.kind === 'record') ? createElement(Id, { part, start: true }) : createElement(Piece, { part }))))

const LOOKS = { all: 'border-border', any: 'border-info', none: 'border-warning' }
function Group({ of: { how, of } }: { of: Extract<Drawn, { kind: 'group' }> }) {
  const id = useId()
  return (
    <fieldset aria-labelledby={id} data-group={how} className={cn('my-0.5 flex min-w-0 flex-col gap-1 rounded-md border border-l-4 bg-muted/40 px-2 py-1.5', LOOKS[how])}>
      <p id={id} className="text-xs font-medium text-muted-foreground">{calledGroup(how)}</p>
      <ul className="flex min-w-0 flex-col gap-1">{all(of.map((one) => createElement(Member, { of: one })))}</ul>
    </fieldset>
  )
}

const Member = ({ of }: { of: Drawn }) => <li className="min-w-0"><Draw of={of} /></li>

/** Something by its name. What is no single line stands under the name. */
type Anchor = (name: string) => string
const Named = ({ of: { name, said, drawn }, anchor }: { of: Note; anchor?: Anchor | undefined }) => {
  const id = anchor?.(name)
  return (
    <div data-note id={id} tabIndex={id === undefined ? undefined : -1} className={cn('min-w-0', id !== undefined && 'scroll-mt-24 rounded focus:ring-2 focus:ring-primary', drawn.kind === 'group' || drawn.kind === 'list' ? 'flex flex-col gap-1' : 'flex flex-wrap gap-x-2')}>
      <dt className="text-muted-foreground"><bdi>{said}</bdi></dt>
      <dd className={cn('min-w-0 wrap-anywhere', drawn.kind === 'list' && 'border-l pl-3')}>{drawn.kind === 'list' ? <Notes of={drawn.of} anchor={anchor} /> : <Draw of={drawn} />}</dd>
    </div>
  )
}
/** What inputs are that are read by their names, what a step has, what a line gives. */
export const Notes = ({ of, className, anchor }: { of: readonly Note[]; className?: string; anchor?: Anchor | undefined }) => (of.length === 0 ? null : <dl className={cn('flex min-w-0 flex-col gap-1', className)}>{all(of.map((note) => createElement(Named, { of: note, anchor })))}</dl>)

/** The one way in which a condition, a count, a value or a list of them is drawn: as it is written, in its order, and nothing said of it again. */
export function Draw({ of, isStart = false }: { of: Drawn; isStart?: boolean }): ReactNode {
  switch (of.kind) {
    case 'says':
      return <Some of={of.words} isStart={isStart} />
    case 'is':
      return (
        <span data-is>
          {of.isWhose === true && <span className="mr-1 rounded border px-1 text-xs text-muted-foreground">{t('count.whose')}</span>}
          <Some of={of.field} />
          {of.sign}
          {of.value.length > 0 && ' '}
          <Some of={of.value} />
        </span>
      )
    case 'group':
      return <Group of={of} />
    case 'list':
      return <Notes of={of.of} />
  }
}

export const ICONS = { deny: Ban, yes: UserCheck, allow: Check }
/** The colour of each: what refuses, what waits for others, and what allows. */
export const TONES = { deny: 'text-destructive', yes: 'text-warning', allow: 'text-success' }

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
/** What a line is called. Its key, which is what a program knows it by, stands in the exact text of it alone. */
export const calledLine = ({ title, name }: RowWords): string => title ?? name
