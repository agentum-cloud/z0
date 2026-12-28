// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { ChevronsUpDown, CircleUser, LogOut, type LucideIcon, Monitor, Moon, Sun } from 'lucide-react'
import { use, useState } from 'react'
import { Avatar, AvatarFallback } from '../components/ui/avatar'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from '../components/ui/dropdown-menu'
import { SidebarMenu, SidebarMenuButton, SidebarMenuItem, useSidebar } from '../components/ui/sidebar'
import type { UserConfig } from '../config'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { dropDraftForGood } from '../logic/drafts'
import { MODES, type Mode, readMode, setMode } from '../logic/mode'
import { PrefixContext } from '../router'
import { initials } from './menu'
import { tip } from './tip'

const LABELS: Readonly<Record<Mode, string>> = { light: 'mode.light', dark: 'mode.dark', system: 'mode.system' }
const ICONS: Readonly<Record<Mode, LucideIcon>> = { light: Sun, dark: Moon, system: Monitor }

/** The name and the address: cut where there is one line for each, and whole in the menu, which is where a cut one can be read. */
function Who({ name, detail, isWhole = false }: { name: string; detail: string | undefined; isWhole?: boolean }) {
  const long = isWhole ? 'wrap-anywhere' : 'truncate'
  return (
    <span className="grid min-w-0 flex-1 text-left text-sm leading-tight">
      <span className={cn('font-medium', long)}>{name}</span>
      {detail !== undefined && <span className={cn('text-xs text-muted-foreground', long)}>{detail}</span>}
    </span>
  )
}

/**
 * Who is signed in, and what is theirs: the page of their account and the way out, each when the application gave one, and light, dark or the device's
 * colours. Always in the sidebar, whatever the menu holds.
 */
export function Person({ user, account, logout }: { user: UserConfig; account: string | undefined; logout: string | undefined }) {
  const { isMobile } = useSidebar()
  const prefix = use(PrefixContext)
  const [mode, setChosen] = useState<Mode>(readMode)
  const choose = (value: string) => {
    const next = MODES.find((m) => m === value)
    if (next === undefined) return
    setChosen(next)
    setMode(next, prefix)
  }
  const name = user.name === '' ? t('shell.signed-in') : user.name
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <SidebarMenuButton size="lg" {...(isMobile ? {} : { tooltip: tip(name) })} className="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground">
              <Avatar className="rounded-lg" aria-hidden="true">
                <AvatarFallback className="rounded-lg border border-sidebar-border bg-background font-medium text-foreground">{initials(name)}</AvatarFallback>
              </Avatar>
              <Who name={name} detail={user.detail} />
              <ChevronsUpDown aria-hidden="true" className="ml-auto size-4" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent className="w-(--radix-dropdown-menu-trigger-width) min-w-56 rounded-lg" side={isMobile ? 'top' : 'right'} align="end" sideOffset={4}>
            <DropdownMenuLabel className="font-normal"><Who name={name} detail={user.detail} isWhole /></DropdownMenuLabel>
            <DropdownMenuSeparator />
            {account !== undefined && (
              <>
                <DropdownMenuItem asChild>
                  {/* a plain anchor: the page is the application's, and not one of the router's */}
                  <a href={account}>
                    <CircleUser aria-hidden="true" />
                    {t('shell.account')}
                  </a>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
              </>
            )}
            <DropdownMenuLabel className="text-xs text-muted-foreground">{t('mode.label')}</DropdownMenuLabel>
            <DropdownMenuRadioGroup value={mode} onValueChange={choose} aria-label={t('mode.label')}>
              {MODES.map((m) => {
                const Icon = ICONS[m]
                return (
                  <DropdownMenuRadioItem
                    key={m}
                    value={m}
                    onSelect={(event) => {
                      event.preventDefault() // the menu stays: whoever compares two looks at the page between them
                    }}
                  >
                    <Icon aria-hidden="true" className="text-muted-foreground" />
                    {t(LABELS[m])}
                  </DropdownMenuRadioItem>
                )
              })}
            </DropdownMenuRadioGroup>
            {logout !== undefined && (
              <>
                <DropdownMenuSeparator />
                {/* a plain form: the browser posts it to the path of the application that ends the session, and no script does */}
                <form method="post" action={logout} role="none">
                  <DropdownMenuItem
                    asChild
                    className="w-full"
                    onSelect={(event) => {
                      event.preventDefault() // the menu stays until the next page is there: a form that is gone from the page is not sent
                    }}
                  >
                    <button type="submit" onClick={dropDraftForGood}>
                      <LogOut aria-hidden="true" />
                      {t('shell.logout')}
                    </button>
                  </DropdownMenuItem>
                </form>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
