// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The lines of a rule where it is changed: of a permission the table of them, in which one line is open at a time (rule-line.tsx), and of a table of values its cards. What the
// check says of them stands above, and leads to its line and its value. The line that is open is the one that the address names.
import { CircleAlert, CircleCheck, Undo2 } from 'lucide-react'
import { type MouseEvent, type RefObject, useEffect, useEffectEvent, useMemo, useRef, useSyncExternalStore } from 'react'
import { type Drawn, LinesTable, inOrder } from '../components/cells'
import { ProblemPanel } from '../components/problem'
import { Draw, Notes, calledLine, hashNow, onHash, rowId } from '../components/drawn'
import { Gives, Otherwise } from '../components/rule'
import { ChangingContext } from '../components/rule-value'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { t } from '../i18n'
import { cellsOf } from '../logic/cells'
import { warningsOf } from '../logic/rule'
import { type Found, linesAt, literalAt, partsOfLine, spotsOf } from '../logic/rule-edit'
import { type Head, type TableWords, headOf, placeIn, rowsIn } from '../logic/words'
import type { Problem } from '../sdk'
import { Warnings } from './rule'
import { Chosen, Exact, TitleOf } from './rule-line'
import { AddALine, type Changes } from './rule-parts'

export type Checked = { readonly state: 'busy' } | { readonly state: 'good'; readonly version: object } | { readonly state: 'bad'; readonly found: readonly Found[]; readonly rest: readonly string[] } | { readonly state: 'unknown'; readonly problem: Problem }

/** Where the keyboard goes on: at the button of a line, in the line that is open, at what of it is still to be said, or at a place of the table. */
export interface Aim {
  readonly line: string | undefined
  readonly to: 'button' | 'line' | 'open' | 'place'
  readonly at?: string | undefined
}

/** The address names this line from now on, or none. */
export function openLine(line: string | undefined): void {
  const { pathname, search } = window.location
  window.history.replaceState(window.history.state, '', `${pathname}${search}${line === undefined ? '' : `#${encodeURIComponent(line)}`}`)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

/** What a table of values gives where no line fits is opened as a line is; no line has this address. */
const OTHERWISE = 'otherwise'
/** The address of the line that a place is read in. */
export const addressOf = (table: unknown, at: string): string | undefined => {
  const [line] = linesAt(table, at)
  return at.startsWith('/default/') ? OTHERWISE : line === undefined ? undefined : rowId(line)
}

interface LinesProps {
  words: TableWords
  table: unknown
  /** The table it began with. */
  base: unknown
  changed: ReadonlySet<string>
  checked: Checked | undefined
  /** Another value at a place: a title, which is a member of its line. */
  onTitle: (at: string, value: unknown) => void
  aim: Aim | undefined
  onAim: (aim: Aim) => void
}

/** Brings the keyboard where it goes on, once that is drawn. */
function useAim(aim: Aim | undefined, box: RefObject<HTMLDivElement | null>) {
  const go = useEffectEvent(() => {
    if (aim === undefined) return
    const all = (selector: string) => [...(box.current?.querySelectorAll<HTMLElement>(selector) ?? [])]
    const at = aim.at ?? ''
    const isIn = (one: HTMLElement) => at.startsWith(`${one.dataset['piece'] ?? '-'}/`) || at === one.dataset['piece']
    const piece = all('[data-chosen] [data-piece]').filter(isIn).at(-1)
    const panel = all('[data-chosen]')[0]
    const button = all('[data-line]').find((one) => one.dataset['line'] === aim.line)
    const to = aim.to === 'button' ? (button ?? all('[data-add]')[0])
      : aim.to === 'open' ? (panel?.querySelector<HTMLElement>('[data-piece] > button') ?? panel)
        : aim.to === 'place' ? (all('[data-chosen] [data-at]').find((one) => one.dataset['at'] === at) ?? piece?.querySelector<HTMLElement>('input, fieldset fieldset button') ?? piece?.querySelector<HTMLElement>('select, button') ?? panel) : panel
    to?.focus()
  })
  useEffect(() => {
    if (aim !== undefined) go()
  }, [aim])
}

/** What had the focus may have gone with what it was of: it is then on the heading of the part where it was, and never nowhere. */
function useKept(table: unknown, box: RefObject<HTMLDivElement | null>) {
  const part = useRef<HTMLElement | null>(null)
  const was = useRef(table)
  useEffect(() => {
    if (was.current === table) return undefined
    was.current = table
    // (a box that closes gives the focus back itself, a moment later)
    const timer = setTimeout(() => {
      if (document.activeElement !== document.body) return
      const to = part.current?.isConnected === true ? part.current.querySelector<HTMLElement>('h2') : box.current?.querySelector<HTMLElement>('[data-chosen]')
      to?.focus({ preventScroll: true })
    }, 100)
    return () => {
      clearTimeout(timer)
    }
  }, [table, box])
  return (event: { target: EventTarget }) => { part.current = event.target instanceof Element ? event.target.closest('[data-part]') : null }
}

/** The lines of a permission. */
export function Lines({ words, table, base, changed, checked, onTitle, aim, onAim, changes, held, gone, onAdd, onUndo }: LinesProps & { changes: Changes; /** The line that is open stays where it is while it is changed, though it refuses by now what it allowed. */ held: { readonly key: string; readonly head: Head } | undefined; /** The line that was just taken away, and the one that stands where it stood. */ gone: { readonly name: string; readonly before: string | undefined } | undefined; onAdd: () => void; onUndo: () => void }) {
  const { resource, terms, onBox } = changes
  const here = useSyncExternalStore(onHash, hashNow)
  const open = words.rows.find((row) => rowId(row.key) === here)
  const place = useMemo(() => placeIn(table, resource, terms), [table, resource, terms])
  const all = useMemo(() => inOrder(words.rows.map((row, i): Drawn => ({ row, cells: cellsOf(table, i, place) })), held), [words, table, place, held])
  const box = useRef<HTMLDivElement>(null)
  useAim(aim, box)
  const onPress = useKept(table, box)
  // (a way that led to a line, as from the page of a trial, leads the keyboard there too)
  const was = useRef(here)
  const arrived = useEffectEvent((line: string) => { if (document.activeElement === document.body || document.activeElement?.closest('a') !== null) onAim({ line, to: 'line' }) })
  useEffect(() => {
    if (was.current === here) return
    was.current = here
    if (open !== undefined) arrived(open.key)
  }, [here, open])
  const idle = checked?.state === 'good' ? warningsOf(checked.version).find((one) => one.idle !== undefined && one.row === open?.key) : undefined
  const lead = ({ line = '', spot, piece }: Found) => {
    const at = spot ?? piece
    openLine(rowId(line))
    // (what no card has is changed in the box of the conditions)
    const i = rowsIn(table).findIndex((row) => row['key'] === line)
    const isBoxed = at !== undefined && spot === undefined && i >= 0 && partsOfLine(table, i).conditions.some((one) => (at === one || at.startsWith(`${one}/`)) && !isCard(table, one))
    if (isBoxed) onBox(line, at)
    else onAim({ line, to: at === undefined ? 'line' : 'place', at })
  }
  return (
    <div ref={box} className="flex min-w-0 flex-col gap-4" onClickCapture={onPress} onChangeCapture={onPress}>
      {checked !== undefined && <Answer of={checked} lineOf={linesOf(words)} onAim={lead} />}
      {all.length === 0 && gone === undefined ? <p className="text-sm">{t('line.none-left')}</p> : (
        <LinesTable
          label={t('edit.lines')}
          all={all}
          place={place}
          opens={{
            key: open?.key,
            onToggle: (key) => { openLine(key === open?.key ? undefined : rowId(key)); onAim({ line: key, to: 'button' }) },
            changed,
            body: open !== undefined && (
              <section data-chosen tabIndex={-1} aria-label={open.title ?? open.name} className="@container min-w-0 scroll-mt-28 bg-muted/30 outline-none focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring">
                <Chosen key={open.key} row={open} table={table} base={base} onTitle={onTitle} idle={idle} changes={{ ...changes, onTake: (...taken) => { changes.onTake(taken[0], taken[1], taken[2], all.map(({ row }) => row.key)) } }} />
              </section>
            ),
          }}
          gone={gone === undefined ? undefined : {
            before: gone.before,
            says: (
              <output className="flex flex-wrap items-center justify-between gap-2 text-sm wrap-anywhere">
                <bdi>{t('line.gone', { name: gone.name })}</bdi>
                <Button type="button" variant="outline" size="sm" onClick={onUndo}>
                  <Undo2 aria-hidden="true" />
                  {t('expr.undo')}
                </Button>
              </output>
            ),
          }}
        />
      )}
      <AddALine changes={changes} onPress={onAdd} />
      <p className="text-sm text-muted-foreground">{`${t('rule.wins')} ${t('rule.otherwise')}`}</p>
    </div>
  )
}
/** Whether a condition is a comparison, whose boxes are in the line itself. */
const isCard = (table: unknown, at: string): boolean => { const node = literalAt(table, at); return typeof node === 'object' && node !== null && 'field' in node }

const LINE = 'flex min-w-0 flex-col gap-1 rounded-md border px-3 py-2 wrap-anywhere hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring aria-[current=true]:border-primary aria-[current=true]:bg-accent'

/** The lines of a table of values: what each gives and when, whose values are changed where they are read. */
export function Values({ words, table, base, changed, checked, onTitle, aim, onAim }: LinesProps) {
  const here = useSyncExternalStore(onHash, hashNow)
  const isLast = here === OTHERWISE && words.otherwise !== undefined
  const chosen = isLast ? undefined : (words.rows.find((row) => rowId(row.key) === here) ?? words.rows[0])
  const box = useRef<HTMLDivElement>(null)
  useAim(aim, box)
  const onPress = useKept(table, box)
  const link = (to: string, line: string | undefined) => ({ href: `#${encodeURIComponent(to)}`, onClick: () => { onAim({ line, to: 'line' }) } })
  return (
    <div ref={box} className="@container flex min-w-0 flex-col gap-4" onClickCapture={onPress}>
      {checked !== undefined && <Answer of={checked} lineOf={linesOf(words)} onAim={({ line, spot }) => { onAim({ line, to: spot === undefined ? 'line' : 'place', at: spot }) }} />}
      <div className="grid min-w-0 items-start gap-4 @3xl:grid-cols-[minmax(0,20rem)_minmax(0,1fr)]">
        <nav aria-label={t('edit.lines')} className="flex min-w-0 flex-col gap-4 text-sm">
          {words.pick !== undefined && <div className="text-muted-foreground"><Draw of={words.pick} /></div>}
          <ul className="flex flex-col gap-2">
            {words.rows.map((row) => (
              <li key={row.key}>
                <a {...link(rowId(row.key), row.key)} aria-current={row.key === chosen?.key ? 'true' : undefined} className={LINE}>
                  <span className="font-medium"><bdi>{calledLine(row)}</bdi>{changed.has(row.key) && <Badge variant="secondary" className="ml-2">{t('rule.row-changed')}</Badge>}</span>
                  {/* (its values are pressed in the line that is chosen, and not in a link) */}
                  <div className="flex flex-col gap-1 text-muted-foreground"><ChangingContext value={undefined}><Gives row={row} /></ChangingContext></div>
                </a>
              </li>
            ))}
          </ul>
          {words.otherwise !== undefined && <a {...link(OTHERWISE, undefined)} aria-current={isLast ? 'true' : undefined} className={LINE}><ChangingContext value={undefined}><Otherwise of={words.otherwise} /></ChangingContext></a>}
        </nav>
        <Card className="min-w-0 has-[>section:focus-visible]:ring-2 has-[>section:focus-visible]:ring-ring">
          <section data-chosen tabIndex={-1} aria-label={chosen === undefined ? t(words.otherwise === undefined ? 'edit.lines' : 'rule.rest-default') : (chosen.title ?? chosen.name)} className="outline-none">
            {chosen === undefined ? (
              <CardContent className="text-sm">{words.otherwise !== undefined ? <Otherwise of={words.otherwise} /> : <p>{t('line.none-left')}</p>}</CardContent>
            ) : (
              <>
                <CardHeader><CardTitle><h2 className="wrap-anywhere"><bdi>{calledLine(chosen)}</bdi></h2></CardTitle></CardHeader>
                <CardContent key={chosen.key} className="flex min-w-0 flex-col gap-5 pt-4 text-sm">
                  <TitleOf row={chosen} table={table} base={base} onTitle={onTitle} />
                  <div className="flex flex-col gap-3 leading-8 wrap-anywhere"><Gives row={chosen} /></div>
                  <Notes of={chosen.notes} className="border-t pt-3" />
                  {spotsOf(chosen).length === 0 && headOf(chosen) === 'gives' && <p className="text-muted-foreground">{t('edit.nothing-values')}</p>}
                  <Exact row={chosen} table={table} />
                </CardContent>
              </>
            )}
          </section>
        </Card>
      </div>
    </div>
  )
}
/** What the service said of a table, or of a flow, when it was asked, with nothing kept. It says that it can be saved, and never that it is right. */
export function Answer({ of, lineOf, onAim }: { of: Checked; /** What a line or a step is called, and its address; undefined for one that is not there. */ lineOf: (line: string | undefined) => { readonly name: string; readonly href: string } | undefined; /** A fault leads to its line and its value in it, or to its condition. */ onAim: (found: Found, event: MouseEvent) => void }) {
  if (of.state === 'busy') return <output className="text-sm text-muted-foreground">{t('edit.checking')}</output>
  if (of.state === 'good') {
    return (
      <>
        <output className="flex items-center gap-2 rounded-lg border px-4 py-3 text-sm font-medium">
          <CircleCheck aria-hidden="true" className="size-4 shrink-0" />
          {t('edit.can-be-saved')}
        </output>
        <Warnings version={of.version} />
      </>
    )
  }
  if (of.state === 'unknown') {
    return (
      <Alert role="alert">
        <CircleAlert aria-hidden="true" />
        <AlertTitle className="line-clamp-none">{t('edit.unchecked')}</AlertTitle>
        <AlertDescription>
          <ProblemPanel problem={of.problem} />
        </AlertDescription>
      </Alert>
    )
  }
  return (
    <Alert role="alert">
      <CircleAlert aria-hidden="true" />
      <AlertTitle className="line-clamp-none">{t('edit.cannot-be-saved')}</AlertTitle>
      <AlertDescription className="wrap-anywhere">
        <ul className="flex flex-col gap-1">
          {of.found.map((found) => {
            const { detail, line, spot, piece } = found
            const is = lineOf(line)
            return (
              <li key={`${spot ?? piece ?? line ?? ''} ${detail}`}>
                {is !== undefined && (
                  <a href={is.href} className="mr-2 inline-block min-w-6 py-1 font-medium underline underline-offset-4" onClick={(event) => { onAim(found, event) }}>
                    <bdi>{is.name}</bdi>
                  </a>
                )}
                <bdi>{detail}</bdi>
              </li>
            )
          })}
          {of.rest.map((detail) => (
            <li key={detail}>{detail}</li>
          ))}
        </ul>
      </AlertDescription>
    </Alert>
  )
}
/** The lines of a table by their keys. */
const linesOf = ({ rows }: TableWords) => (line: string | undefined) => { const row = rows.find(({ key }) => key === line); return row === undefined ? undefined : { name: calledLine(row), href: `#${encodeURIComponent(rowId(row.key))}` } }
