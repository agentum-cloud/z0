// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { ArrowDownUp, ChevronLeft, ChevronRight, ChevronsLeft, Inbox, Plus, SearchX, TriangleAlert, X } from 'lucide-react'
import { type ReactNode, type RefObject, use, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { Heading } from '../components/heading'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemScreen } from '../components/problem'
import { Button } from '../components/ui/button'
import { Skeleton } from '../components/ui/skeleton'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useRoom } from '../lib/use-room'
import { changesOf } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { MAX_COLUMNS, listColumns } from '../logic/columns'
import { clip } from '../logic/fields'
import { type Listed, type Place, placeAfter, placesOf, readList } from '../logic/list'
import { useLoad } from '../logic/load'
import { saidOf } from '../logic/names'
import { latestRows } from '../logic/rows'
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

const queryNow = () => new URLSearchParams(window.location.search)

/** What the last change of this step was, so that the next one of the same thing takes its place in the history: ten letters are one step back. */
function changeOf(step: Step): unknown {
  return typeof step.note === 'object' && step.note !== null && 'change' in step.note ? step.note.change : undefined
}

const NONE: readonly string[] = []

interface ListProps {
  plural: string
  title: string
  one: string
  at?: string
  /** None is made with a form, whatever the document offers. */
  noNew?: boolean | undefined
  /** What stands between the title and the list. */
  over?: ReactNode
}

/**
 * The list of a resource. What it shows is what its address says, and nothing else says it. `title` is what the menu calls the list, and `one` a record of it.
 * `at` is the path of the page of the application it stands on, whose address then says it; without one the page is the list's own.
 * It has the columns the application names, where it names some (`saidOf`).
 */
export function List({ plural, title, one, at, noNew = false, over }: ListProps) {
  const hm = useHypermedia()
  const said = saidOf(hm).get(`/${plural}`)?.columns ?? NONE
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
  useMemory(visit, step, at === undefined ? path : undefined, address, listed, loaded.state === 'failed', root)

  // A page that was turned begins at its top, where the focus is too: the button that turned it may be gone. A person who went on to another control
  // (the search box, with letters on their way) keeps the focus there.
  const turned = useRef(false)
  useLayoutEffect(() => {
    const element = results.current
    if (listed === undefined || !turned.current || element === null) return
    turned.current = false
    const { activeElement } = document
    // (a button that Safari presses takes no focus: what is around the list has it then)
    if (activeElement !== null && !activeElement.contains(element) && !element.contains(activeElement)) return
    element.focus({ preventScroll: true })
    if (element.getBoundingClientRect().top < 0) element.scrollIntoView()
  }, [listed])

  const go = (next: Query, note: object, replace = false) => {
    const href = toHref(prefix, writeAddress(at ?? path, next))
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
  const most = room === 'few' ? MAX_COLUMNS - 2 : room === 'some' ? MAX_COLUMNS - 1 : said.length > 0 ? said.length : MAX_COLUMNS // (where there is room, all the application names)
  const columns = useMemo(() => (basis === undefined ? [] : listColumns(basis.fields, basis.first, basis.seen, most, said)), [basis, most, said])
  // the first is always there: it is the way to the record, and what the person hid of another day may lead now
  const visible = useMemo(() => new Set(columns.filter(({ field, shown: first }, i) => i === 0 || (chosen[field.name] ?? first)).map(({ field }) => field.name)), [columns, chosen])
  const onColumn = (name: string, on: boolean) => {
    const next = { ...chosen, [name]: on }
    visit.columns.set(path, next)
    setChosen(next)
  }
  const onUsual = columns.every(({ field, shown: first }) => visible.has(field.name) === first) ? undefined : () => {
    visit.columns.delete(path)
    setChosen({})
  }

  const mayMake = basis?.create === true && !noNew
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
  const none = loaded.state === 'failed' || page === undefined || rows.length > 0 ? undefined : page.places.length > 1 || page.places[0]?.cursor !== '' ? NONE_HERE : filtered ? NONE_FOUND : mayMake ? NONE_FIRST : NONE_YET
  const order = can === undefined || basis === undefined || rows.length === 0 ? undefined : sortText(can, basis.fields, query)
  return (
    <section ref={root} data-list className="flex min-w-0 flex-1 flex-col gap-4">
      <Heading title={title} level={at === undefined ? 1 : 2}>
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
            {rows.length > 0 && <ColumnMenu columns={columns} visible={visible} onColumn={onColumn} onUsual={onUsual} />}
          </>
        )}
        {mayMake && <NewLink plural={plural} one={one} short={narrow} />}
      </Heading>
      {over}
      {basis === undefined && loaded.state === 'loading' && <Skeleton className={cn('h-9', !narrow && 'max-w-64')} />}
      {basis !== undefined && (basis.first.size > 0 || filtered) && <ListToolbar basis={basis} query={query} change={change} onReset={reset} resets={resets} narrow={narrow} />}
      {leftOut.length > 0 && can !== undefined && <LeftOut names={[...new Set(leftOut.map((name) => paramLabel(can, name)))]} />}
      <div ref={results} data-home tabIndex={-1} className="flex scroll-mt-4 flex-col gap-4 rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-ring">
        {loaded.state === 'loading' && page === undefined && <Loading narrow={narrow} />}
        {loaded.state === 'failed' && <ProblemScreen problem={loaded.problem} again={loaded.again} level={2} list={{ path, title }} />}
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
        {none !== undefined && (
          <div aria-busy={busy} className="transition-opacity aria-busy:opacity-50">
            <Notice
              icon={none.icon}
              title={t(none.title)}
              level={2}
              action={none === NONE_YET ? undefined : none === NONE_FIRST ? <NewLink plural={plural} one={one} short={false} /> : <Button variant="outline" onClick={none === NONE_HERE ? () => { turn(FIRST) } : reset}>{t(none === NONE_HERE ? 'list.first' : 'list.reset')}</Button>}
            >
              {t(none.hint)}
            </Notice>
          </div>
        )}
        <Foot page={loaded.state === 'failed' || rows.length === 0 ? undefined : page} said={loaded.state === 'failed' ? '' : page === undefined || busy ? t('list.loading') : none !== undefined ? t(none.title) : countOf(page)} busy={busy} onTurn={turn} />
      </div>
    </section>
  )
}

/**
 * Keeps the list as the person leaves it (its rows, how far it was scrolled, the row that was opened) and puts it back when they come back to this step.
 * A list that could not be read (`failed`) is not kept. `path` is that of a list with a page of its own, to which the records it leads to lead back.
 */
function useMemory(visit: ReturnType<typeof visitOf>, step: Step, path: string | undefined, address: string, listed: Listed | undefined, failed: boolean, root: RefObject<HTMLElement | null>) {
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
    if (path !== undefined) visit.last.set(path, { path: address, step })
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

/** How many rows stand for those to come: as many as a large window has room for, so that nothing under them is there to be moved. */
const ROWS = Array.from({ length: 20 }, (_, i) => i)

/** The place of the list while its first page is on its way, of the size it will have: the headers of a table and its rows, or the cards of a phone. */
function Loading({ narrow }: { narrow: boolean }) {
  return (
    <div className="divide-y overflow-hidden rounded-lg border bg-card">
      {!narrow && <div className="h-10 bg-muted/50" />}
      {ROWS.slice(narrow ? 12 : 0).map((row) => (
        <div key={row} className={cn('flex items-center px-4', narrow ? 'h-29' : 'h-11')}>
          <Skeleton className={cn('h-4', row % 3 === 0 ? 'w-1/2' : row % 3 === 1 ? 'w-2/3' : 'w-3/5')} />
        </div>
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

/** What is said of a page with no rows: of a list with none, to whoever may add one and to whoever may not, of one whose filters leave none, and of one further down. */
const NONE_FIRST = { icon: Inbox, title: 'list.empty', hint: 'list.empty-first' } as const
const NONE_YET = { icon: Inbox, title: 'list.empty', hint: 'list.empty-hint' } as const
const NONE_FOUND = { icon: SearchX, title: 'list.nothing', hint: 'list.nothing-hint' } as const
const NONE_HERE = { icon: Inbox, title: 'list.nothing-later', hint: 'list.nothing-later-hint' } as const

/** How many rows there are as far as is known. The API gives no total and no number of a page, so none is said. */
function countOf({ listed, places }: Shown): string {
  const start = places.at(-1)?.start
  const count = listed.rows.length
  if (start === undefined) return t('list.somewhere', { count })
  const after = placeAfter(places, listed)
  if (places.length === 1 && after === undefined) return t('list.count', { count })
  return `${count === 1 ? t('list.row', { at: start + 1 }) : t('list.rows', { from: start + 1, to: start + count })} ${t(after === undefined ? 'list.last' : 'list.more')}`
}

/**
 * What the list says of itself under its rows, and the ways to the other pages (`page`: of the one with rows on screen). The words stand in one element that is
 * always there, seen or not: a screen reader passes over one that comes with its text in it, and a search that finds nothing has to be heard too.
 */
function Foot({ page, said, busy, onTurn }: { page: Shown | undefined; said: string; busy: boolean; onTurn: (places: readonly Place[] | undefined) => void }) {
  const places = page?.places ?? FIRST
  const after = page === undefined ? undefined : placeAfter(places, page.listed)
  const before = places.length > 1 ? places.slice(0, -1) : undefined
  const alone = before === undefined && after === undefined && places.at(-1)?.start !== undefined
  // Not `disabled` while a page loads: a focused button that becomes disabled loses the focus, and a keyboard user the place. A press is passed over then.
  const button = { variant: 'outline', size: 'sm', 'aria-disabled': busy, className: 'aria-disabled:opacity-50' } as const
  return (
    <div className={page === undefined ? 'sr-only' : 'flex min-h-8 flex-wrap items-center justify-between gap-x-4 gap-y-2'}>
      <output className="text-sm text-muted-foreground">{said}</output>
      {page !== undefined && !alone && (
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
