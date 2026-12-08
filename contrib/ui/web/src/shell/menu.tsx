// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef } from 'react'
import { Link } from '../components/link'
import type { MenuConfig } from '../config'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { glyph, isCurrent } from './layout'

/** Where an arrow key, Home or End takes the focus, among `count` links, from the one at `index`. */
function nextIndex(key: string, index: number, count: number): number | undefined {
  switch (key) {
    case 'ArrowDown':
      return (index + 1) % count
    case 'ArrowUp':
      return (index - 1 + count) % count
    case 'Home':
      return 0
    case 'End':
      return count - 1
    default:
      return undefined
  }
}

interface MenuProps {
  /** Already cleaned (`cleanMenu`): every path is a path of the app. */
  groups: readonly MenuConfig[]
  /** The path of the page shown, under the prefix. */
  path: string
  /** The icon rail: a glyph for each link, the label kept for a screen reader and as the title. */
  compact?: boolean
  /** The path of the sign-out page, already checked: drawn as a plain anchor (the browser follows it, the router does not). */
  logout?: string | undefined
  onNavigate?: () => void
}

/** The menu of the viewer: one list of links for each group. Tab goes through the links; the arrows, Home and End move between them. */
export function Menu({ groups, path, compact = false, logout, onNavigate }: MenuProps) {
  const nav = useRef<HTMLElement>(null)
  useEffect(() => {
    const element = nav.current
    if (element === null) return undefined
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return
      const links = Array.from(element.querySelectorAll<HTMLAnchorElement>('a[href]'))
      const index = links.findIndex((link) => link === document.activeElement)
      const to = index < 0 ? undefined : nextIndex(event.key, index, links.length)
      if (to === undefined) return
      event.preventDefault()
      links[to]?.focus()
    }
    element.addEventListener('keydown', onKeyDown)
    return () => {
      element.removeEventListener('keydown', onKeyDown)
    }
  }, [])

  return (
    <nav ref={nav} aria-label={t('shell.menu')} className="flex flex-col gap-4 p-2">
      {groups.map((group) => (
        <section key={group.group}>
          {group.group !== '' && <h2 className={cn('px-3 text-xs font-semibold text-muted-foreground', compact && 'sr-only')}>{group.group}</h2>}
          <ul className="flex flex-col gap-1">
            {group.links.map((link) => (
              <li key={link.path}>
                <Link
                  to={link.path}
                  title={compact ? link.label : undefined}
                  aria-current={isCurrent(link, path) ? 'page' : undefined}
                  onNavigate={onNavigate}
                  className={cn(
                    'flex min-h-11 items-center gap-2 rounded-md px-3 text-sm hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring',
                    compact && 'justify-center px-0',
                    isCurrent(link, path) && 'bg-muted font-semibold',
                  )}
                >
                  {compact && <span aria-hidden="true">{glyph(link.label)}</span>}
                  <span className={cn(compact && 'sr-only')}>{link.label}</span>
                </Link>
              </li>
            ))}
          </ul>
        </section>
      ))}
      {logout !== undefined && (
        <a
          href={logout}
          title={compact ? t('shell.logout') : undefined}
          className={cn('flex min-h-11 items-center gap-2 rounded-md px-3 text-sm hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring', compact && 'justify-center px-0')}
        >
          {compact && <span aria-hidden="true">{glyph(t('shell.logout'))}</span>}
          <span className={cn(compact && 'sr-only')}>{t('shell.logout')}</span>
        </a>
      )}
    </nav>
  )
}
