// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The menu of the app, in the shape of the shadcn block `sidebar-07`: the name of the application, its pages, the groups it has made of its resources, those that are in
// none, the group "System", and the person at the foot. A group is closed until the page is in it or the person opens it, which is remembered (logic/mode.ts). On a desk it folds to its icons, each with a tooltip; on a phone it is a Sheet, and there a button has none: the
// tooltip of the button that takes the focus as the sheet opens, though hidden, took the first Escape for itself.
import { ChevronRight, PanelsTopLeft, Settings2, Table2 } from 'lucide-react'
import { use, useEffect, useState } from 'react'
import { Link } from '../components/link'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  SidebarRail,
  useSidebar,
} from '../components/ui/sidebar'
import type { MenuConfig, UserConfig } from '../config'
import { t } from '../i18n'
import { keepOpenGroup, readOpenGroups } from '../logic/mode'
import { PrefixContext } from '../router'
import { CONTENT } from './content'
import { ICONS } from './icons'
import { initials, isCurrent, letters } from './menu'
import { Person } from './person'

interface AppSidebarProps {
  name: string
  user: UserConfig
  account: string | undefined
  logout: string | undefined
  /** Already cleaned (`cleanMenu`): every path is a path of the app. */
  menus: readonly MenuConfig[]
  /** The path of the page shown, under the prefix. */
  path: string
}

export function AppSidebar({ name, user, account, logout, menus, path }: AppSidebarProps) {
  const { isMobile, setOpenMobile } = useSidebar()
  const close = () => {
    setOpenMobile(false)
  }
  const groups = useGroups(menus, path, user.mark)
  const first = menus.findIndex(folds) // (before the groups stand the pages of the application, behind them its resources that are in none)
  const places = (some: readonly MenuConfig[]) => some.map((menu) => !folds(menu) && <Places key={menu.links[0]?.path} menu={menu} path={path} onNavigate={close} />)
  const folding = (which: (menu: MenuConfig) => boolean) => {
    const drawn = menus.flatMap((menu, place) => (which(menu) ? [<Group key={menu.system ? 'system' : `of ${menu.group}`} menu={menu} path={path} open={groups.open.has(place)} onOpen={(open) => { groups.set(place, open) }} onNavigate={close} />] : []))
    return drawn.length > 0 && (
      <SidebarGroup>
        <SidebarMenu>{drawn}</SidebarMenu>
      </SidebarGroup>
    )
  }
  return (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton asChild size="lg" {...(isMobile ? {} : { tooltip: name })}>
              <Link to="/" onNavigate={close}>
                <span aria-hidden="true" className="flex aspect-square size-8 shrink-0 items-center justify-center rounded-lg bg-sidebar-primary text-sm font-semibold text-sidebar-primary-foreground">
                  {initials(name)}
                </span>
                <span className="font-semibold">{name}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        <nav aria-label={t('shell.menu')} className="flex flex-col gap-2">
          {places(menus.slice(0, first))}
          {folding((menu) => folds(menu) && !menu.system)}
          {places(menus.slice(first))}
          {folding((menu) => menu.system)}
        </nav>
      </SidebarContent>
      <SidebarFooter>
        <Person user={user} account={account} logout={logout} />
      </SidebarFooter>
      <SidebarRail aria-label={t('shell.toggle')} title={t('shell.toggle')} />
      {isMobile && <ReturnFocus />}
    </Sidebar>
  )
}

/** Whether a group of the menu is a heading that opens; the application's resources that it has put in none stand open. */
const folds = (menu: MenuConfig): boolean => menu.system || menu.group !== ''

/** Which groups are open, by their place in the menu: those this person has left open, and the one the page is in, which opens as the person comes to it. */
function useGroups(menus: readonly MenuConfig[], path: string, mark: string): { readonly open: ReadonlySet<number>; readonly set: (place: number, open: boolean) => void } {
  const prefix = use(PrefixContext)
  const inside = menus.findIndex((menu) => menu.links.some((link) => isCurrent(link, path) !== undefined))
  const [open, setOpen] = useState(() => new Set([...readOpenGroups(mark), inside]))
  const [was, setWas] = useState(inside)
  if (inside !== was) {
    setWas(inside)
    setOpen(new Set(open).add(inside))
  }
  return {
    open,
    set(place, next) {
      const now = new Set(open)
      if (next) now.add(place)
      else now.delete(place)
      setOpen(now)
      keepOpenGroup(mark, place, next, prefix) // (what the page has opened by itself is not kept)
    },
  }
}

/**
 * The application's own pages, and its resources that stand in no group, one entry for each. The icon is the same for all pages, and for all resources: the server says of none what it is a picture of. Folded, the
 * menu would be that icon again and again, so there each has the first letters of its name.
 */
function Places({ menu, path, onNavigate }: { menu: MenuConfig; path: string; onNavigate: () => void }) {
  const { isMobile, state } = useSidebar()
  const folded = !isMobile && state === 'collapsed'
  return (
    <SidebarGroup>
      <SidebarMenu>
        {menu.links.map((link) => (
          <SidebarMenuItem key={link.path}>
            <SidebarMenuButton asChild isActive={isCurrent(link, path) !== undefined} {...(isMobile ? {} : { tooltip: link.label })}>
              <Link to={link.path} aria-current={isCurrent(link, path)} onNavigate={onNavigate}>
                {folded ? (
                  <span aria-hidden="true" className="w-4 shrink-0 text-center text-xs font-medium tracking-tighter">
                    {letters(link.label)}
                  </span>
                ) : link.one === '' ? (
                  <PanelsTopLeft aria-hidden="true" />
                ) : (
                  <Table2 aria-hidden="true" />
                )}
                <span>{link.label}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        ))}
      </SidebarMenu>
    </SidebarGroup>
  )
}

interface GroupProps {
  menu: MenuConfig
  path: string
  open: boolean
  onOpen: (open: boolean) => void
  onNavigate: () => void
}

/** A group of the menu, whose button opens it; where the menu is folded to icons it opens the sidebar too. A group with no icon has the first letters of its name there. */
function Group({ menu, path, open, onOpen, onNavigate }: GroupProps) {
  const { isMobile, state, setOpen: setSidebarOpen } = useSidebar()
  const folded = !isMobile && state === 'collapsed'
  const inside = menu.links.some((link) => isCurrent(link, path) !== undefined)
  const label = menu.system ? t('shell.system') : menu.group
  const Icon = menu.system ? Settings2 : ICONS[menu.icon]
  return (
    <Collapsible
      asChild
      open={open}
      onOpenChange={(next) => {
        if (folded) setSidebarOpen(true)
        onOpen(folded || next)
      }}
      className="group/collapsible"
    >
      <SidebarMenuItem>
        <CollapsibleTrigger asChild>
          <SidebarMenuButton {...(isMobile ? {} : { tooltip: label })} isActive={inside && (folded || !open)}>
            {Icon !== undefined ? (
              <Icon aria-hidden="true" />
            ) : (
              folded && (
                <span aria-hidden="true" className="w-4 shrink-0 text-center text-xs font-medium tracking-tighter">
                  {letters(label)}
                </span>
              )
            )}
            <span className="truncate">{label}</span>
            <ChevronRight aria-hidden="true" className="ml-auto transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </SidebarMenuButton>
        </CollapsibleTrigger>
        <CollapsibleContent>
          <SidebarMenuSub>
            {menu.links.map((link) => (
              <SidebarMenuSubItem key={link.path}>
                <SidebarMenuSubButton asChild isActive={isCurrent(link, path) !== undefined}>
                  <Link to={link.path} aria-current={isCurrent(link, path)} onNavigate={onNavigate}>
                    <span>{link.label}</span>
                  </Link>
                </SidebarMenuSubButton>
              </SidebarMenuSubItem>
            ))}
          </SidebarMenuSub>
        </CollapsibleContent>
      </SidebarMenuItem>
    </Collapsible>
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
