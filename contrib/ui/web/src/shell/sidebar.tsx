// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The menu of the app: its name, the search, the approvals, the sections the application has made, and at the foot "System" and the person. A section is open until
// the person closes it, and an entry with others under it is closed until the page is in it or the person opens it; both are remembered (logic/mode.ts). On a desk
// the menu folds to its icons, each with a tooltip, and an entry with others under it opens them in a panel beside it. On a phone it is a Sheet, and there a
// button has no tooltip: that of the button that takes the focus as the sheet opens, though hidden, took the first Escape for itself.
import { ChevronRight, Search, X } from 'lucide-react'
import { type ReactNode, use, useEffect, useId, useMemo, useRef, useState } from 'react'
import { Link } from '../components/link'
import { Button } from '../components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger } from '../components/ui/dropdown-menu'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  SidebarRail,
  SidebarSeparator,
  useSidebar,
} from '../components/ui/sidebar'
import type { UserConfig } from '../config'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { keepIfMoved } from '../lib/focus'
import { FactsContext } from '../logic/facts'
import { keepFold, readFolds } from '../logic/mode'
import { RULES } from '../logic/rule-read'
import { MOST_WAITING, useWaiting, useWaitingRules } from '../logic/waiting'
import { PrefixContext } from '../router'
import { CONTENT, focusContent } from './content'
import { type Menu, type Opener, type Place, initials, isCurrent, isInside, isOpener, letters } from './menu'
import { Person } from './person'
import { Picture } from './picture'
import { tip } from './tip'

interface AppSidebarProps {
  name: string
  user: UserConfig
  account: string | undefined
  logout: string | undefined
  menu: Menu
  /** The path of the page shown, under the prefix. */
  path: string
  /** Opens the search; there is none where there is no page to go to. */
  onFind: (() => void) | undefined
}

/** What every part of the menu asks: where the page is, whether only the icons are drawn, what is open, and what to do when a link was followed. */
interface Around {
  readonly path: string
  readonly folded: boolean
  readonly isOpen: (at: string, usual: boolean) => boolean
  readonly setOpen: (at: string, open: boolean) => void
  readonly onNavigate: () => void
  /** How many wait under each place, by its path: the rules with a version that nobody has put in force. */
  readonly waits: ReadonlyMap<string, number>
  /** The paths of the lists that nobody may use yet. */
  readonly closed: ReadonlySet<string>
}

/**
 * The bar at what the page is in, a border because the browser keeps one in the colours of a person's own contrast theme, where it takes every ground away. It is in the
 * colour of the text of the menu, which the theme holds apart from its ground.
 */
const BAR = 'before:pointer-events-none before:absolute before:inset-y-1.5 before:border-l-3 before:border-sidebar-foreground'
/** An entry grows with its name, and is stronger where the page is than where the pointer is. */
const ROW = 'h-auto min-h-8 hover:bg-sidebar-accent/60 data-[active=true]:font-semibold data-[active=true]:hover:bg-sidebar-accent [&>svg]:text-sidebar-foreground/70 data-[active=true]:[&>svg]:text-sidebar-foreground'

/** Brings the entry that the page is at into sight, which may be under the edge of a long menu: the `ref` of it alone, so it is called as one becomes that. */
const inSight = (entry: HTMLElement | null) => {
  const show = () => entry?.scrollIntoView({ block: 'nearest' })
  show()
  if (document.readyState !== 'complete') window.addEventListener('load', show, { once: true }) // (WebKit may start the page before it has its stylesheet, when nothing scrolls yet)
}

export function AppSidebar({ name, user, account, logout, menu, path, onFind }: AppSidebarProps) {
  const { isMobile, state, setOpenMobile } = useSidebar()
  const folded = !isMobile && state === 'collapsed'
  const close = () => {
    setOpenMobile(false)
  }
  const rules = useWaitingRules(path) ?? 0
  const waits = useMemo(() => new Map([[RULES, rules]]), [rules])
  const { closed: none } = use(FactsContext)
  const closed = useMemo(() => new Set(none.map((one) => one.path)), [none])
  const around: Around = { path, folded, ...useFolds(menu, path, user.mark), onNavigate: close, waits, closed }
  const { approvals, sections, system } = menu
  const sidebar = (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <div className="flex items-center gap-1">
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton asChild size="lg" className="h-auto min-h-12" {...(isMobile ? {} : { tooltip: tip(name) })}>
                <Link to="/" onNavigate={close}>
                  <span aria-hidden="true" className="flex aspect-square size-8 shrink-0 items-center justify-center rounded-lg bg-sidebar-primary text-sm font-semibold text-sidebar-primary-foreground">
                    {initials(name)}
                  </span>
                  <Name className="font-semibold">{name}</Name>
                </Link>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
          {isMobile && (
            <Button variant="ghost" size="icon" className="pointer-coarse:size-11" aria-label={t('shell.close')} onClick={close}>
              <X aria-hidden="true" />
            </Button>
          )}
        </div>
        {onFind !== undefined && <Find onFind={onFind} />}
      </SidebarHeader>
      <nav aria-label={t('shell.menu')} className="flex min-h-0 flex-1 flex-col">
        <SidebarContent className="gap-0 overscroll-contain group-data-[collapsible=icon]:overflow-x-hidden group-data-[collapsible=icon]:overflow-y-auto">
          {approvals !== undefined && (
            <SidebarGroup className="py-1">
              <SidebarMenu>
                <Approvals place={approvals} {...around} />
              </SidebarMenu>
            </SidebarGroup>
          )}
          {sections.map((section, i) => (
            <Section key={section.at} {...section} hasLine={folded ? i > 0 || approvals !== undefined : i > 0 && section.label === ''} around={around} />
          ))}
        </SidebarContent>
        {system !== undefined && (
          <SidebarMenu className="border-t border-sidebar-border p-2">
            <Opens opener={system} {...around} atTheFoot />
          </SidebarMenu>
        )}
      </nav>
      <SidebarFooter className={cn(system !== undefined && 'pt-0')}>
        <Person user={user} account={account} logout={logout} />
      </SidebarFooter>
      <SidebarRail aria-label={t('shell.toggle')} title={t('shell.toggle')} />
      {isMobile && <ReturnFocus />}
    </Sidebar>
  )
  // the landmark alone: `contents` leaves the layout to the parts in it. On a phone the sheet is the landmark, and there is none while it is closed.
  return isMobile ? sidebar : (
    <aside aria-label={t('shell.sidebar')} className="contents">
      {sidebar}
    </aside>
  )
}

/** What is open and what is not, by its place in the menu: as this person has left it, and what the page is in, which opens as the person comes to it. */
function useFolds({ sections, system }: Menu, path: string, mark: string): Pick<Around, 'isOpen' | 'setOpen'> {
  const prefix = use(PrefixContext)
  const over = [
    ...sections.flatMap(({ at, entries }) => entries.filter((entry) => isInside(entry, path)).flatMap((entry) => [at, ...(isOpener(entry) ? [entry.at] : [])])),
    ...(system !== undefined && isInside(system, path) ? [system.at] : []),
  ]
  const here = over.join(' ')
  const opened = (folds: ReadonlyMap<string, boolean>) => new Map([...folds, ...over.map((at) => [at, true] as const)])
  const [folds, setFolds] = useState(() => opened(readFolds(mark)))
  const [was, setWas] = useState(here)
  if (here !== was) {
    setWas(here)
    setFolds(opened(folds))
  }
  return {
    isOpen: (at, usual) => folds.get(at) ?? usual,
    setOpen(at, open) {
      setFolds(new Map(folds).set(at, open))
      keepFold(mark, at, open, prefix) // (what the page has opened by itself is not kept)
    },
  }
}

/** The name of an entry, on as many lines as it takes; where only the icons are drawn it is for a screen reader. (No `span`: the button of the shadcn sidebar cuts its last one.) */
const Name = ({ className, children }: { className?: string; children: string }) => <bdi className={cn('min-w-0 flex-1 wrap-anywhere group-data-[collapsible=icon]:sr-only', className)}>{children}</bdi>

/** What stands before the name: the icon, and where only the icons are drawn the first letters of a name that has none. */
function Mark({ of: { icon, label }, folded }: { of: Place | Opener; folded: boolean }) {
  if (icon !== undefined || !folded) return <Picture of={icon} />
  return (
    <span aria-hidden="true" className="w-4 shrink-0 text-center text-xs font-medium tracking-tighter">
      {letters(label)}
    </span>
  )
}

/** The search, as a box that opens the real one (finder.tsx). */
function Find({ onFind }: { onFind: () => void }) {
  const { isMobile } = useSidebar()
  const isMac = /Mac|iPhone|iPad/.test(navigator.userAgent)
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <SidebarMenuButton
          variant="outline"
          aria-keyshortcuts="Meta+K Control+K"
          onClick={onFind}
          className="text-muted-foreground group-data-[collapsible=icon]:bg-transparent group-data-[collapsible=icon]:shadow-none"
          {...(isMobile ? {} : { tooltip: tip(t('shell.search')) })}
        >
          <Search aria-hidden="true" />
          <Name>{t('shell.search')}</Name>
          {!isMobile && (
            <kbd aria-hidden="true" className="rounded-sm border px-1 font-sans text-xs group-data-[collapsible=icon]:hidden pointer-coarse:hidden">
              {t(isMac ? 'shell.search-key-mac' : 'shell.search-key')}
            </kbd>
          )}
        </SidebarMenuButton>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}

/** That nobody may use a list yet, behind its name, for whoever can open it: a word, and no colour that has to be known. */
const NotYet = () => <span className="shrink-0 text-xs font-normal text-sidebar-foreground/80 group-data-[collapsible=icon]:sr-only">{t('closed.mark')}</span>

/** An entry that leads to a page; `more` stands behind its name, and `says` is that name with it, for whoever does not see it. */
function Leads({ place, path, folded, onNavigate, closed, more = closed.has(place.path) ? <NotYet /> : undefined, says }: Around & { place: Place; more?: ReactNode; says?: string | undefined }) {
  const { isMobile } = useSidebar()
  const current = isCurrent(place, path)
  return (
    <SidebarMenuItem ref={current === undefined ? undefined : inSight} className={cn(current !== undefined && [BAR, 'before:-left-2'])}>
      <SidebarMenuButton asChild isActive={current !== undefined} className={ROW} {...(isMobile ? {} : { tooltip: tip(says ?? (closed.has(place.path) ? `${place.label}, ${t('closed.mark')}` : place.label)) })}>
        <Link to={place.path} aria-label={says} aria-current={current} onNavigate={onNavigate}>
          <Mark of={place} folded={folded} />
          <Name>{place.label}</Name>
          {/* (the space parts the two words, which stand in the name of the link as they are seen) */}
          {more !== undefined && ' '}
          {more}
        </Link>
      </SidebarMenuButton>
    </SidebarMenuItem>
  )
}

/** How many wait, behind the name of where they do. */
const Count = ({ children }: { children: ReactNode }) => (
  <span className="min-w-5 shrink-0 rounded-full border border-transparent bg-sidebar-primary px-1.5 text-center text-xs font-semibold text-sidebar-primary-foreground tabular-nums">{children}</span>
)

/** The same at an icon alone. */
const Dot = () => <span aria-hidden="true" className="absolute top-0.5 right-0.5 size-2 rounded-full border-4 border-sidebar-primary" />

/** What a place is called for whoever does not see the number behind it. */
const saysWaiting = (name: string, count: number): string | undefined => (count === 0 ? undefined : t('shell.rules-wait', { name, count }))

/** The approvals, with how many wait for this person; none is said when there is none, or when nobody can say. */
function Approvals(around: Around & { place: Place }) {
  const count = useWaiting(around.path) ?? 0
  const isMany = count > MOST_WAITING
  const name = around.place.label
  return (
    <Leads
      {...around}
      says={count === 0 ? undefined : isMany ? t('shell.waiting-more', { name, most: MOST_WAITING }) : t('shell.waiting', { name, count })}
      // (each is drawn with a border, which a contrast theme keeps)
      more={
        count === 0 ? undefined : around.folded ? (
          <Dot />
        ) : (
          <Count>{isMany ? t('shell.more', { most: MOST_WAITING }) : count}</Count>
        )
      }
    />
  )
}

/**
 * A part of the menu, under its heading when it has one. Where only the icons are drawn a line stands in place of the heading (`hasLine`), and nothing of it is
 * folded away. One with no heading has the line too, or it would seem to be of the section before it.
 */
function Section({ at, label, entries, hasLine, around }: Menu['sections'][number] & { hasLine: boolean; around: Around }) {
  const id = useId()
  const { path, folded, isOpen, setOpen } = around
  const isTitled = label !== ''
  const open = folded || !isTitled || isOpen(at, true)
  const isHere = !open && entries.some((entry) => isInside(entry, path))
  return (
    <>
      {hasLine && <SidebarSeparator className={cn(folded ? 'mx-auto data-[orientation=horizontal]:w-5' : 'my-1 data-[orientation=horizontal]:w-auto')} />}
      <SidebarGroup className="py-1">
        {isTitled && !folded && (
          <div className={cn('relative', isHere && [BAR, 'before:-left-2'])}>
            <SidebarGroupLabel asChild className={cn('group/heading h-auto min-h-8 w-full gap-1 py-1 text-left hover:bg-sidebar-accent/60', isHere && 'font-semibold text-sidebar-foreground')}>
              <button
                type="button"
                id={id}
                data-sidebar="section"
                aria-expanded={open}
                aria-current={isHere ? 'true' : undefined}
                onClick={() => {
                  setOpen(at, !open)
                }}
              >
                <Name>{label}</Name>
                {/* (an open one is a word over its entries, and folds for whoever goes to it) */}
                <Chevron open={open} className={open && 'opacity-0 transition-opacity group-hover/heading:opacity-100 group-focus-visible/heading:opacity-100 pointer-coarse:opacity-100'} />
              </button>
            </SidebarGroupLabel>
          </div>
        )}
        {open && (
          <SidebarMenu className="gap-0.5" {...(isTitled ? (folded ? { 'aria-label': label } : { 'aria-labelledby': id }) : {})}>
            {entries.map((entry) => (isOpener(entry) ? <Opens key={entry.at} opener={entry} {...around} /> : <Leads key={entry.path} place={entry} {...around} />))}
          </SidebarMenu>
        )}
      </SidebarGroup>
    </>
  )
}

const Chevron = ({ open, className }: { open: boolean; className?: string | false }) => <ChevronRight aria-hidden="true" className={cn('ml-auto transition-transform duration-200 group-data-[collapsible=icon]:hidden', open && 'rotate-90', className)} />

/** An entry with others under it: they open below it, or in a panel beside it where only the icons are drawn. At the foot they take a part of the height and scroll there. */
function Opens({ opener, atTheFoot = false, ...around }: Around & { opener: Opener; atTheFoot?: boolean }) {
  const id = useId()
  const { at, label, places } = opener
  const { path, folded, isOpen, setOpen } = around
  if (folded) return <Panel opener={opener} {...around} />
  const open = isOpen(at, false)
  const isIn = isInside(opener, path)
  const isHere = isIn && !open
  const hasIcons = places.some(({ icon }) => icon !== undefined)
  /** Under a closed entry its number says what is under it. */
  const inside = open ? 0 : places.reduce((sum, place) => sum + (around.waits.get(place.path) ?? 0), 0)
  return (
    <SidebarMenuItem className={cn(isHere && [BAR, 'before:top-1.5 before:-left-2'])}>
      <SidebarMenuButton
        aria-label={saysWaiting(label, inside)}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        aria-current={isHere ? 'true' : undefined}
        isActive={isHere}
        className={cn(ROW, isIn && 'font-semibold')}
        onClick={() => {
          setOpen(at, !open)
        }}
      >
        <Mark of={opener} folded={false} />
        <Name>{label}</Name>
        {inside > 0 && ' '}
        {inside > 0 && <Count>{inside}</Count>}
        <Chevron open={open} />
      </SidebarMenuButton>
      {open && (
        <SidebarMenuSub id={id} aria-label={label} data-goes-on={atTheFoot || undefined} className={cn('mr-0 gap-0.5 pr-0', atTheFoot && 'max-h-[30svh] overflow-y-auto overscroll-contain')}>
          {places.map((place) => {
            const current = isCurrent(place, path)
            const count = around.waits.get(place.path) ?? 0
            return (
              <SidebarMenuSubItem key={place.path} ref={current === undefined ? undefined : inSight} className={cn(current !== undefined && [BAR, 'before:-left-2.5'])}>
                <SidebarMenuSubButton asChild isActive={current !== undefined} className={cn(ROW, 'min-h-7 py-1')}>
                  <Link to={place.path} aria-label={saysWaiting(place.label, count)} aria-current={current} onNavigate={around.onNavigate}>
                    {hasIcons && <Picture of={place.icon} />}
                    <Name>{place.label}</Name>
                    {count > 0 && ' '}
                    {count > 0 && <Count>{count}</Count>}
                    {around.closed.has(place.path) && ' '}
                    {around.closed.has(place.path) && <NotYet />}
                  </Link>
                </SidebarMenuSubButton>
              </SidebarMenuSubItem>
            )
          })}
        </SidebarMenuSub>
      )}
    </SidebarMenuItem>
  )
}

/** What is under an entry of the folded menu: a menu beside its icon, with the arrows, Escape and the focus of one. */
function Panel({ opener, path, onNavigate, waits, closed }: Around & { opener: Opener }) {
  const gone = useRef(false)
  const { label, places } = opener
  const isHere = isInside(opener, path)
  const inside = places.reduce((sum, place) => sum + (waits.get(place.path) ?? 0), 0)
  const says = saysWaiting(label, inside)
  return (
    <SidebarMenuItem className={cn(isHere && [BAR, 'before:-left-2'])}>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <SidebarMenuButton tooltip={tip(says ?? label)} aria-label={says} isActive={isHere} aria-current={isHere ? 'true' : undefined} className={ROW}>
            <Mark of={opener} folded />
            <Name>{label}</Name>
            {inside > 0 && <Dot />}
          </SidebarMenuButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side="right"
          align="start"
          sideOffset={10}
          collisionPadding={8}
          className="max-w-72 min-w-44"
          onCloseAutoFocus={(event) => {
            if (!gone.current) {
              keepIfMoved(event) // the icon has the focus again
              return
            }
            gone.current = false
            event.preventDefault()
            focusContent()
          }}
        >
          <DropdownMenuLabel className="text-xs text-muted-foreground">{label}</DropdownMenuLabel>
          {places.map((place) => {
            const current = isCurrent(place, path)
            return (
              <DropdownMenuItem key={place.path} asChild className={cn(current !== undefined && [BAR, 'bg-accent font-semibold before:left-0 before:border-popover-foreground'])}>
                <Link
                  to={place.path}
                  aria-label={saysWaiting(place.label, waits.get(place.path) ?? 0)}
                  aria-current={current}
                  onNavigate={() => {
                    gone.current = true
                    onNavigate()
                  }}
                >
                  <bdi className="min-w-0 wrap-anywhere">{place.label}</bdi>
                  {(waits.get(place.path) ?? 0) > 0 && ' '}
                  {(waits.get(place.path) ?? 0) > 0 && <Count>{waits.get(place.path)}</Count>}
                  {closed.has(place.path) && <span className="ml-auto text-xs text-muted-foreground">{t('closed.mark')}</span>}
                </Link>
              </DropdownMenuItem>
            )
          })}
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
  )
}

/**
 * Gives the focus back when the sheet has gone: to the button that opened it, or to the new page when a link of it was followed. Radix gives it to the
 * trigger of the dialog, and the sheet of the shadcn sidebar has none (its button only sets a state), so the focus fell to the top of the page.
 */
function ReturnFocus() {
  const [from] = useState(() => window.location.pathname)
  useEffect(
    () => () => {
      // after the dialog has let go of the focus and of the page behind it, which it does in this same tick
      setTimeout(() => {
        if (document.querySelector('[data-mobile="true"]') !== null) return // still there: a second mount in development
        const target = window.location.pathname === from ? '[data-sidebar="trigger"]' : `#${CONTENT}`
        document.querySelector<HTMLElement>(target)?.focus()
      })
    },
    [from],
  )
  return null
}
