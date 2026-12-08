// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ReactNode, use, useEffect, useRef } from 'react'
import { Link } from '../components/link'
import { type MenuConfig, isAppPath } from '../config'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { PrefixContext } from '../router'
import { type Layout, cleanMenu, isCurrent, shellClasses, tabSplit } from './layout'
import { Menu } from './menu'

interface ShellProps {
  layout: Layout
  /** The menus of the page config; a link that leads out of the app is not drawn. */
  groups: readonly MenuConfig[]
  /** The path of the page shown, under the prefix. */
  path: string
  /** The path of the sign-out page (`config.logout`); a link is drawn only when it is there and is a path of the application. */
  logout?: string | undefined
  children: ReactNode
}

/** The destinations of a phone: a bar of tabs, and a sheet with the whole menu behind "More" when there are too many for the bar. */
function PhoneBar({ groups, path, logout }: { groups: readonly MenuConfig[]; path: string; logout: string | undefined }) {
  const sheet = useRef<HTMLDialogElement>(null)
  const { tabs, more } = tabSplit(groups.flatMap((group) => group.links), logout !== undefined)
  return (
    <>
      <nav aria-label={t('shell.tabs')} className="fixed inset-x-0 bottom-0 flex border-t border-border bg-background">
        {tabs.map((link) => (
          <Link
            key={link.path}
            to={link.path}
            aria-current={isCurrent(link, path) ? 'page' : undefined}
            className={cn('flex min-h-14 min-w-11 flex-1 items-center justify-center px-1 text-xs', isCurrent(link, path) && 'bg-muted font-semibold')}
          >
            {link.label}
          </Link>
        ))}
        {more && (
          <button
            type="button"
            aria-haspopup="dialog"
            onClick={() => sheet.current?.showModal()}
            className="flex min-h-14 min-w-11 flex-1 items-center justify-center px-1 text-xs"
          >
            {t('shell.more')}
          </button>
        )}
      </nav>
      <dialog ref={sheet} aria-label={t('shell.sections')} className="m-0 h-full max-h-none w-full max-w-none bg-background text-foreground backdrop:bg-foreground/50">
        <button type="button" onClick={() => sheet.current?.close()} className="min-h-11 min-w-11 px-3 text-sm">
          {t('shell.close')}
        </button>
        <Menu groups={groups} path={path} logout={logout} onNavigate={() => sheet.current?.close()} />
      </dialog>
    </>
  )
}

/**
 * The frame of every screen: a skip link first, the menu (sidebar, icon rail, or tabs and a sheet on a phone), and the one `main`, which
 * takes the focus when the page changes so a screen reader starts at the new page. It decides nothing about who may open what: the menu is
 * what the config offers, a page that is not in it still draws, and the API answers for it.
 */
export function Shell({ layout, groups, path, logout: address, children }: ShellProps) {
  const menu = cleanMenu(use(PrefixContext), groups)
  const logout = address !== undefined && isAppPath(address) ? address : undefined
  const classes = shellClasses(layout)
  const main = useRef<HTMLElement>(null)
  const shown = useRef(path)
  useEffect(() => {
    if (shown.current === path) return
    shown.current = path
    main.current?.focus()
  }, [path])

  return (
    <div className={classes.frame}>
      <a href="#main" className="sr-only focus:not-sr-only focus:fixed focus:left-2 focus:top-2 focus:z-50 focus:rounded-md focus:bg-background focus:p-3">
        {t('shell.skip')}
      </a>
      {layout !== 'phone' && (
        <aside className={classes.side}>
          <Menu groups={menu} path={path} compact={layout === 'rail'} logout={logout} />
        </aside>
      )}
      <main id="main" ref={main} tabIndex={-1} className={cn(classes.main, 'outline-none')}>
        {children}
      </main>
      {layout === 'phone' && <PhoneBar groups={menu} path={path} logout={logout} />}
    </div>
  )
}
