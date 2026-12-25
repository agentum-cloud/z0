// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { ArrowDownUp, ChevronLeft, ChevronRight, ChevronsLeft, Inbox, Plus, SearchX, TriangleAlert, X } from 'lucide-react'
import { type RefObject, use, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemScreen } from '../components/problem'
import { Button } from '../components/ui/button'
import { Skeleton } from '../components/ui/skeleton'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useRoom } from '../lib/use-room'
import { type Changes, changesOf, latest } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { MAX_COLUMNS, listColumns } from '../logic/columns'
import { clip } from '../logic/fields'
import { type Listed, type Place, placeAfter, placesOf, readList } from '../logic/list'
import { useLoad } from '../logic/load'
import type { Row } from '../logic/rows'
import { NOTHING, type Query, nextSort, paramLabel, queryOf, readAddress, setCursor, setSort, sortKeys, sortText, sorting, writeAddress } from '../logic/search'
import { keep, visitOf } from '../logic/visit'
import { PrefixContext, type Step, layerOf, navigate, stepNow, toHref, useLocation, useStep } from '../router'
import type { Hypermedia } from '../sdk'
import { type Change, ColumnMenu, ListToolbar } from './list-toolbar'
import { Cards, Grid } from './list-rows'

const read = (hm: Hypermedia, address: string, signal: AbortSignal) => readList(hm, address, visitOf(hm).bases, signal)

/** A page of the list on screen, and where it is. */
interface Shown {
  readonly listed: Listed
  readonly places: readonly Place[]
}

const FIRST: readonly Place[] = [{ cursor: '', start: 0 }]

const queryNow =() => new URLSearchParams(window.location.search)

/** What the last change of this step was, so that the next one of the same thing takes its place in the history: ten letters are one step back. */
function changeOf(step: Step): unknown {
  return typeof step.note === 'object' && step.note !== null && 'change' in step.note ? step.note.change : undefined
}

/** The rows with what became of each record since they were read. One that is not there any more is left out; every other stays in its place. */
function latestRows(changes: Changes, rows: readonly Row[]): readonly Row[] {
  if (changes.size === 0) return rows
  return rows.flatMap((row) => {
    const item = latest(changes, row.item)
    return item === undefined ? [] : [item === row.item ? row : { key: row.key, item }]
  })
}

/** The list of a resource. What it shows is what its address says, and nothing else says it. `title` is what the menu calls the list, and `one` a record of it. */
export function List({ plural, title, one }: { plural: string; title: string; one: string }) {
  const hm = useHypermedia()
  const visit = visitOf(hm)
  const prefix = use(PrefixContext)
  const step = useStep()
  const search = queryOf(useLocation())
  const path = `/${plural}`
  const address = search === '' ? path : `${path}?${search}`
  const left = visit.kept.get(step.name)
  const loaded = useLoad(address, read, left?.path === address ? left.listed : undefined)
  const listed = loaded.state === 'ready' ? loaded.data : undefined

  const [shown, setShown] = useState<Shown>()
  const known = visit.bases.get(path)
  const can = known?.can
  const { query, dropped } = useMemo(() => (can === undefined ? { query: NOTHING, dropped: [] } : readAddress(can, new URLSearchParams(search))), [can, search])
  if (listed !== undefined && shown?.listed !== listed) setShown({ listed, places: placesOf(step.note, listed.refused ? undefined : query.cursor) })
  if (loaded.state === 'failed' && shown !== undefined) setShown(undefined) // the rows of before may not be this person's any more: "Try again" does not bring them back
  const page = shown // the page of before stays until the next one is here
  const basis = known ?? page?.listed.basis

  const root = useRef<HTMLElement>(null)
  const results = useRef<HTMLDivElement>(null)
  const room = useRoom(root)
  const narrow = room === 'none'
  useMemory(visit, step, path, address, listed, loaded.state === 'failed', root)

  // A page that was turned begins at its top, where the focus is too: the button that turned it may be gone. A person who went on to another control
  // (the search box, with letters on their way) keeps the focus there.
  const turned = useRef(false)
  useLayoutEffect(() => {
    const element = results.current
    if (listed === undefined || !turned.current || element === null) return
    turned.current = false
    const { activeElement } = document
    if (activeElement !== document.body && !element.contains(activeElement)) return
    element.focus({ preventScroll: true })
    if (element.getBoundingClientRect().top < 0) element.scrollIntoView()
  }, [listed])

  const go = (next: Query, note: object, replace = false) => {
    const href = toHref(prefix, writeAddress(path, next))
    if (href === undefined || href === window.location.pathname + window.location.search) return
    const layer = narrow ? layerOf(stepNow()) : undefined
    navigate(href, layer === undefined ? { replace, note } : { replace: true, note: { ...note, layer } }) // all that is changed in the sheet is one step back
  }
  const change: Change = (what, next) => {
    if (can !== undefined) go(next(readAddress(can, queryNow()).query), { change: what }, changeOf(stepNow()) === what)
  }
  const turn = (places: readonly Place[] | undefined) => {
    const cursor = places?.at(-1)?.cursor
    if (cursor === undefined || busy) return
    turned.current = true
    go(setCursor(query, cursor === '' ? undefined : cursor), { places })
  }
  const [resets, setResets] = useState(0)
  const reset = () => {
    setResets((n) => n + 1) // a new search box: letters typed a moment ago are not asked for after the reset
    go({ ...NOTHING, ...(query.sort === undefined ? {} : { sort: query.sort }) }, { change: 'reset' })
    results.current?.focus({ preventScroll: true })
  }

  const [chosen, setChosen] = useState(() => visit.columns.get(path) ?? {})
  const columns = useMemo(() => (basis === undefined ? [] : listColumns(basis.fields, basis.first, basis.seen, MAX_COLUMNS - (room === 'few' ? 2 : room === 'some' ? 1 : 0))), [basis, room])
  const visible = useMemo(() => new Set(columns.filter(({ field, shown: first }) => chosen[field.name] ?? first).map(({ field }) => field.name)), [columns, chosen])
  const onColumn = (name: string, on: boolean) => {
    const next = { ...chosen, [name]: on }
    visit.columns.set(path, next)
    setChosen(next)
  }

  const busy = loaded.state === 'loading' && page !== undefined
  const filtered = query.filters.size > 0
  const leftOut = listed?.refused === true ? [...dropped, 'cursor'] : dropped
  const open = (key: string) => {
    const kept = visit.kept.get(step.name)
    if (kept !== undefined) kept.opened = key
  }
  const changes = changesOf(hm)
  const became = useSyncExternalStore(changes.subscribe, changes.get)
  const asRead = page?.listed.rows
  const rows = useMemo(() => latestRows(became, asRead ?? []), [became, asRead])
  const draw = { plural, title, fields: basis?.fields ?? [], rows, columns, visible, busy, onOpen: open }
  const order = can === undefined || basis === undefined || rows.length === 0 ? undefined : sortText(can, basis.fields, query)
  return (
    <section ref={root} className="flex min-w-0 flex-1 flex-col gap-4">
      <div className="flex min-h-8 items-start justify-between gap-4">
        <h1 className="min-w-0 text-2xl font-semibold tracking-tight break-words">
          <bdi>{title}</bdi>
        </h1>
        <div className="flex min-h-8 shrink-0 items-center gap-2">
          {/* it is seldom the order of a column in sight, so no header can say it */}
          {order !== undefined && (
            <p className="flex items-center gap-1.5 text-sm text-muted-foreground">
              <ArrowDownUp aria-hidden="true" className="size-3.5" />
              {order}
            </p>
          )}
          {!narrow && (
            <>
              {/* here and not after the filters, where it stood on a line of its own when they filled theirs */}
              {filtered && (
                <Button variant="ghost" size="sm" onClick={reset}>
                  {t('list.reset')}
                  <X aria-hidden="true" />
                </Button>
              )}
              {rows.length > 0 && <ColumnMenu columns={columns} visible={visible} onColumn={onColumn} />}
            </>
          )}
          {basis?.create === true && <NewLink plural={plural} one={one} short={narrow} />}
        </div>
      </div>
      {basis !== undefined && (basis.first.size > 0 || filtered) && <ListToolbar basis={basis} query={query} change={change} onReset={reset} resets={resets} narrow={narrow} />}
      {leftOut.length > 0 && can !== undefined && <LeftOut names={[...new Set(leftOut.map((name) => paramLabel(can, name)))]} />}
      <div ref={results} data-home tabIndex={-1} className="flex scroll-mt-4 flex-col gap-4 rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-ring">
        {loaded.state === 'loading' && page === undefined && <Loading />}
        {loaded.state === 'failed' && <ProblemScreen problem={loaded.problem} again={loaded.again} level={2} />}
        {loaded.state !== 'failed' && page !== undefined && rows.length > 0 && (
          <>
            {narrow ? (
              <Cards {...draw} />
            ) : (
              <Grid
                {...draw}
                sorts={can === undefined ? [] : sortKeys(can)}
                sort={can === undefined ? undefined : sorting(can, query)}
                onSort={(field) => {
                  change(`sort ${field.name}`, (now) => (can === undefined ? now : setSort(now, nextSort(can, now, field))))
                }}
              />
            )}
          </>
        )}
        {loaded.state !== 'failed' && page !== undefined && rows.length === 0 && <Nothing filtered={filtered} later={page.places.length > 1 || page.places[0]?.cursor !== ''} busy={busy} onReset={reset} onFirst={() => { turn(FIRST) }} />}
        {loaded.state !== 'failed' && page !== undefined && rows.length > 0 && <Pager page={page} busy={busy} onTurn={turn} />}
      </div>
    </section>
  )
}

/**
 * Keeps the list as the person leaves it (its rows, how far it was scrolled, the row that was opened) and puts it back when they come back to this step.
 * A list that could not be read (`failed`) is not kept.
 */
function useMemory(visit: ReturnType<typeof visitOf>, step: Step, path: string, address: string, listed: Listed | undefined, failed: boolean, root: RefObject<HTMLElement | null>) {
  const { name } = step
  useLayoutEffect(() => {
    const kept = visit.kept.get(name)
    if (kept?.path === address) {
      window.scrollTo(0, kept.y)
      for (const link of root.current?.querySelectorAll<HTMLElement>('a[data-row]') ?? []) if (link.dataset['row'] === kept.opened) link.focus({ preventScroll: true })
    }
    const scrolled = () => {
      const now = visit.kept.get(name)
      if (now?.path === address) now.y = window.scrollY
    }
    window.addEventListener('scroll', scrolled, { passive: true })
    return () => {
      window.removeEventListener('scroll', scrolled)
    }
  }, [visit, name, address, root])
  useEffect(() => {
    visit.last.set(path, { path: address, step })
    const before = visit.kept.get(step.name)
    if (failed) visit.kept.delete(step.name)
    // (the row that was opened is still the one when the rows were read again behind it)
    else if (listed !== undefined && before?.listed !== listed) keep(visit, step.name, { ...(before?.path === address ? before : {}), path: address, listed, y: window.scrollY })
  }, [visit, step, path, address, listed, failed])
}

/** The way to the form of a new record; `short` where there is no room for what it is. */
function NewLink({ plural, one, short }: { plural: string; one: string; short: boolean }) {
  return (
    <Button asChild size="sm">
      <Link to={`/${plural}/new`} aria-label={t('form.new', { one })}>
        <Plus aria-hidden="true" />
        {short ? t('form.new-short') : t('form.new', { one: clip(one, 24) })}
      </Link>
    </Button>
  )
}

const BARS = ['w-1/3', 'w-full', 'w-11/12', 'w-4/5', 'w-5/6', 'w-2/3']

/** The place of the list while its first page is on its way. */
function Loading() {
  return (
    <div className="flex flex-col gap-3 rounded-lg border bg-card p-4">
      <output className="sr-only">{t('list.loading')}</output>
      {BARS.map((width) => (
        <Skeleton key={width} className={cn('h-5', width)} />
      ))}
    </div>
  )
}

/** The most names of what was left out that are said. */
const MAX_SAID = 5

/** `role="alert"`: it is there as soon as the list is, and a screen reader passes over a `status` that comes with its text in it. */
function LeftOut({ names }: { names: readonly string[] }) {
  return (
    <p role="alert" className="flex items-start gap-2 text-sm text-warning">
      <TriangleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <bdi className="min-w-0 wrap-anywhere">{t('list.left-out', { names: names.slice(0, MAX_SAID).map((name) => clip(name, 40)).join(', ') })}</bdi>
    </p>
  )
}

function Nothing({ filtered, later, busy, onReset, onFirst }: { filtered: boolean; later: boolean; busy: boolean; onReset: () => void; onFirst: () => void }) {
  const [icon, title, hint, action] = later
    ? [Inbox, 'list.nothing-later', 'list.nothing-later-hint', <Button key="first" variant="outline" onClick={onFirst}>{t('list.first')}</Button>] as const
    : filtered
      ? [SearchX, 'list.nothing', 'list.nothing-hint', <Button key="reset" variant="outline" onClick={onReset}>{t('list.reset')}</Button>] as const
      : [Inbox, 'list.empty', 'list.empty-hint', undefined] as const
  return (
    <div aria-busy={busy} className="transition-opacity aria-busy:opacity-50">
      <output className="sr-only">{t(busy ? 'list.loading' : title)}</output>
      <Notice icon={icon} title={t(title)} level={2} action={action}>
        {t(hint)}
      </Notice>
    </div>
  )
}

/** How many rows there are as far as is known, and the ways to the other pages. The API gives no total and no number of a page, so none is said. */
function Pager({ page, busy, onTurn }: { page: Shown; busy: boolean; onTurn: (places: readonly Place[] | undefined) => void }) {
  const { listed, places } = page
  const after = placeAfter(places, listed)
  const before = places.length > 1 ? places.slice(0, -1) : undefined
  const start = places.at(-1)?.start
  const count = listed.rows.length
  const alone = before === undefined && after === undefined
  const said =
    start === undefined
      ? t('list.somewhere', { count })
      : alone
        ? t('list.count', { count })
        : `${count === 1 ? t('list.row', { at: start + 1 }) : t('list.rows', { from: start + 1, to: start + count })} ${t(after === undefined ? 'list.last' : 'list.more')}`
  // Not `disabled` while a page loads: a focused button that becomes disabled loses the focus, and a keyboard user the place. A press is passed over then.
  const button = { variant: 'outline', size: 'sm', 'aria-disabled': busy, className: 'aria-disabled:opacity-50' } as const
  return (
    <div className="flex min-h-8 flex-wrap items-center justify-between gap-x-4 gap-y-2">
      <output className="text-sm text-muted-foreground">{busy ? t('list.loading') : said}</output>
      {!(alone && start !== undefined) && (
        <nav aria-label={t('list.pages')} className="flex items-center gap-2">
          {places[0]?.cursor !== '' && (
            <Button {...button} onClick={() => { onTurn(FIRST) }}>
              <ChevronsLeft aria-hidden="true" />
              {t('list.first')}
            </Button>
          )}
          {before !== undefined && (
            <Button {...button} onClick={() => { onTurn(before) }}>
              <ChevronLeft aria-hidden="true" />
              {t('list.previous')}
            </Button>
          )}
          {after !== undefined && (
            <Button {...button} onClick={() => { onTurn(after) }}>
              {t('list.next')}
              <ChevronRight aria-hidden="true" />
            </Button>
          )}
        </nav>
      )}
    </div>
  )
}
