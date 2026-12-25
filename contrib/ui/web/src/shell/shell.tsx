// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react'
import { SidebarProvider } from '../components/ui/sidebar'
import { type MenuConfig, type UIConfig, isAppPath } from '../config'
import { t } from '../i18n'
import { BreakpointContext } from '../lib/use-mobile'
import { readCookie } from '../logic/mode'
import { CONTENT, Content, type Trail } from './content'
import { AppSidebar } from './sidebar'

interface ShellProps {
  config: UIConfig
  /** The menu of the person, already cleaned (`cleanMenu`). */
  menus: readonly MenuConfig[]
  /** The path of the page shown, under the prefix. */
  path: string
  /** The path the menu shows as the place of the page, when that is another. */
  place?: string | undefined
  trail: Trail
  children: ReactNode
}

/** The narrowest window with room for the open sidebar (256px), the edges of the page (48px) and a table (640px, lib/use-room.ts): in a narrower one it begins folded. */
const WIDE = 944

/**
 * The frame of every screen: a skip link first, the menu (a sidebar that folds to icons, or a sheet on a phone), a header and the page. It decides
 * nothing about who may open what: the menu is what the config offers, a page that is not in it still draws, and the API answers for it.
 */
export function Shell({ config, menus, path, place = path, trail, children }: ShellProps) {
  const way = (href: string | undefined) => (href !== undefined && isAppPath(href) ? href : undefined)
  return (
    <BreakpointContext value={config.breakpoint}>
      <SidebarProvider defaultOpen={(readCookie('sidebar_state') ?? String(window.innerWidth >= WIDE)) !== 'false'}>
        <a href={`#${CONTENT}`} className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-background focus:p-3 focus:ring-2 focus:ring-ring">
          {t('shell.skip')}
        </a>
        {/* the landmark alone: `contents` leaves the layout to the parts in it */}
        <aside aria-label={t('shell.sidebar')} className="contents">
          <AppSidebar name={config.name} user={config.user} account={way(config.account)} logout={way(config.logout)} menus={menus} path={place} />
        </aside>
        <Content path={path} trail={trail}>
          {children}
        </Content>
      </SidebarProvider>
    </BreakpointContext>
  )
}
