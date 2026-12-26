// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { SidebarProvider, useSidebar } from '../components/ui/sidebar'
import { type MenuConfig, type UIConfig, isAppPath } from '../config'
import { t } from '../i18n'
import { BreakpointContext } from '../lib/use-mobile'
import { readCookie } from '../logic/mode'
import { goOver, isOver, leaveOver, onPersonsStep } from '../router'
import { CONTENT, Content, type Trail } from './content'
import { Finder } from './finder'
import { menuOf, placesOf } from './menu'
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
  const menu = useMemo(() => menuOf(menus, config.icons), [menus, config.icons])
  const places = useMemo(() => placesOf(menu), [menu])
  const [finding, setFinding] = useState(false)
  const way = (href: string | undefined) => (href !== undefined && isAppPath(href) ? href : undefined)
  return (
    <BreakpointContext value={config.breakpoint}>
      <SidebarProvider defaultOpen={(readCookie('sidebar_state') ?? String(window.innerWidth >= WIDE)) !== 'false'}>
        <a href={`#${CONTENT}`} className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-background focus:p-3 focus:ring-2 focus:ring-ring">
          {t('shell.skip')}
        </a>
        <MenuStep finding={finding} onFind={setFinding} />
        <AppSidebar
          name={config.name}
          user={config.user}
          account={way(config.account)}
          logout={way(config.logout)}
          menu={menu}
          path={place}
          onFind={
            places.length === 0
              ? undefined
              : () => {
                  setFinding(true)
                }
          }
        />
        <Content path={path} trail={trail}>
          {children}
        </Content>
        {places.length > 0 && <Finder places={places} open={finding} onOpen={setFinding} />}
      </SidebarProvider>
    </BreakpointContext>
  )
}

/** The menu of a phone, and the search there, lie over the page as a step of the history, so the back button closes them before it leaves the page. On a desk it leaves the page, and the search with it. */
function MenuStep({ finding, onFind }: { finding: boolean; onFind: (open: boolean) => void }) {
  const { isMobile, openMobile, setOpenMobile } = useSidebar()
  const open = isMobile && (openMobile || finding)
  useEffect(() => {
    leaveOver() // a page that was loaded again on that step has nothing over it, and Back would do nothing once
  }, [])
  useEffect(
    () =>
      onPersonsStep(() => {
        setOpenMobile(isMobile && isOver())
        onFind(false)
      }),
    [isMobile, setOpenMobile, onFind],
  )
  useEffect(() => {
    if (!open) return
    goOver()
    return leaveOver
  }, [open])
  return null
}
