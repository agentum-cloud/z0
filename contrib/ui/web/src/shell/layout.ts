// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the shell draws at each width, as plain functions (a test needs no layout engine): the size class, its classes, the menu a person may
// see, and what goes into the bottom tabs of a phone. Design cards 03-layouts and 04-menus: the sidebar on a wide screen, the icon rail at
// 900 px and below, and at 600 px and below a bottom tab bar of five destinations whose fifth is "More", which opens the whole menu.
import { useSyncExternalStore } from 'react'
import type { LinkConfig, MenuConfig } from '../config'
import { toHref } from '../router'

export type Layout = 'wide' | 'rail' | 'phone'

/** A width of this many pixels and below is a phone. */
export const PHONE_MAX = 600
/** A width of this many pixels and below, above the phone's, is the rail. */
export const RAIL_MAX = 900
/** A phone has at most this many destinations in the bar; with more, the last place is "More". */
export const TABS = 5

export function layoutFor(width: number): Layout {
  if (width <= PHONE_MAX) return 'phone'
  return width <= RAIL_MAX ? 'rail' : 'wide'
}

export interface ShellClasses {
  readonly frame: string
  readonly side: string
  readonly main: string
}

const MAIN = 'min-w-0 flex-1'

// Sidebar 15rem, rail 3.5rem, a 16px gutter on a phone; the room under the content is the tab bar's.
const CLASSES: Record<Layout, ShellClasses> = {
  wide: { frame: 'flex min-h-screen', side: 'w-60 shrink-0 border-r border-border', main: `${MAIN} px-6 py-4` },
  rail: { frame: 'flex min-h-screen', side: 'w-14 shrink-0 border-r border-border', main: `${MAIN} px-6 py-4` },
  phone: { frame: 'flex min-h-screen flex-col', side: 'hidden', main: `${MAIN} px-4 pb-20 pt-4` },
}

export function shellClasses(layout: Layout): ShellClasses {
  return CLASSES[layout]
}

/** The menu a person is shown: a link whose path leads out of the app (`//host`, a scheme) is dropped, and so is a group left empty. */
export function cleanMenu(prefix: string, groups: readonly MenuConfig[]): MenuConfig[] {
  const inApp = (link: LinkConfig) => toHref(prefix, link.path) !== undefined
  return groups.map((group) => ({ group: group.group, links: group.links.filter(inApp) })).filter((group) => group.links.length > 0)
}

/**
 * The links of the bottom bar and whether a "More" button takes the last place. With `reserve` (the sheet holds something the bar does not,
 * the sign-out link) "More" is always there, so the bar keeps one place for it.
 */
export function tabSplit(links: readonly LinkConfig[], reserve = false): { tabs: readonly LinkConfig[]; more: boolean } {
  return links.length <= TABS && !reserve ? { tabs: links, more: false } : { tabs: links.slice(0, TABS - 1), more: true }
}

/** The first character a rail shows for a label: one whole character, not half of a surrogate pair. */
export function glyph(label: string): string {
  return (Array.from(label)[0] ?? '').toUpperCase()
}

/** `aria-current` of a link: `page` on its own path only, `true` for the place the page is under (`/orders` on `/orders/42`), none otherwise. */
export function isCurrent(link: LinkConfig, path: string): 'page' | 'true' | undefined {
  if (path === link.path) return 'page'
  return path.startsWith(`${link.path}/`) ? 'true' : undefined
}

const queries = [`(max-width: ${String(PHONE_MAX)}px)`, `(max-width: ${String(RAIL_MAX)}px)`] as const

function subscribe(listener: () => void): () => void {
  const lists = queries.map((query) => window.matchMedia(query))
  for (const list of lists) list.addEventListener('change', listener)
  return () => {
    for (const list of lists) list.removeEventListener('change', listener)
  }
}

function snapshot(): Layout {
  const [phone, rail] = queries.map((query) => window.matchMedia(query).matches)
  if (phone === true) return 'phone'
  return rail === true ? 'rail' : 'wide'
}

/** The size class of the window now; it follows the window, with the same two widths as `layoutFor`. */
export function useLayout(): Layout {
  return useSyncExternalStore(subscribe, snapshot, () => 'wide')
}
