// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The menu of the app, in the shape of the shadcn block `sidebar-07`: the name of the application, its own resources, the group "System" (closed at
// first), and the person at the foot. On a desk it folds to its icons, each with a tooltip; on a phone it is a Sheet, and there a button has none: the
// tooltip of the button that takes the focus as the sheet opens, though hidden, took the first Escape for itself.
import { ChevronRight, PanelsTopLeft, Settings2, Table2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link } from '../components/link'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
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
  useSidebar,
} from '../components/ui/sidebar'
import type { LinkConfig, MenuConfig, UserConfig } from '../config'
import { t } from '../i18n'
import { CONTENT } from './content'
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
          {menus
            .filter((menu) => !menu.system)
            .map((menu) => (
              <Places key={menu.group} menu={menu} path={path} onNavigate={close} />
            ))}
          {menus
            .filter((menu) => menu.system)
            .map((menu) => (
              <SystemGroup key={menu.group} links={menu.links} path={path} onNavigate={close} />
            ))}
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

/**
 * A group of the application's own pages and resources, one entry for each. The icon is the same for all pages, and for all resources: the server says of none what it is a picture of. Folded, the
 * menu would be that icon again and again, so there each has the first letters of its name.
 */
function Places({ menu, path, onNavigate }: { menu: MenuConfig; path: string; onNavigate: () => void }) {
  const { isMobile, state } = useSidebar()
  const folded = !isMobile && state === 'collapsed'
  return (
    <SidebarGroup>
      {menu.group !== '' && <SidebarGroupLabel>{menu.group}</SidebarGroupLabel>}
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

/** The resources that are not the application's own. Closed until the page is one of them, or the person opens it; folded to icons, its button opens the sidebar. */
function SystemGroup({ links, path, onNavigate }: { links: readonly LinkConfig[]; path: string; onNavigate: () => void }) {
  const { isMobile, state, setOpen: setSidebarOpen } = useSidebar()
  const folded = !isMobile && state === 'collapsed'
  const inside = links.some((link) => isCurrent(link, path) !== undefined)
  const [open, setOpen] = useState(inside)
  const [was, setWas] = useState(inside)
  if (inside !== was) {
    setWas(inside)
    if (inside) setOpen(true)
  }
  const toggle = (next: boolean) => {
    if (folded) setSidebarOpen(true)
    setOpen(folded || next)
  }
  return (
    <SidebarGroup>
      <SidebarMenu>
        <Collapsible asChild open={open} onOpenChange={toggle} className="group/collapsible">
          <SidebarMenuItem>
            <CollapsibleTrigger asChild>
              <SidebarMenuButton {...(isMobile ? {} : { tooltip: t('shell.system') })} isActive={inside && (folded || !open)}>
                <Settings2 aria-hidden="true" />
                <span>{t('shell.system')}</span>
                <ChevronRight aria-hidden="true" className="ml-auto transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
              </SidebarMenuButton>
            </CollapsibleTrigger>
            <CollapsibleContent>
              <SidebarMenuSub>
                {links.map((link) => (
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
      </SidebarMenu>
    </SidebarGroup>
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
