// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a person has set of the page itself, each in a cookie that this file writes. The colour mode, `light`, `dark` or `system` (the device decides), is in
// `z0_mode`, which the server reads when it serves the page (the class of `<html>`); the groups of the menu that were opened and closed are in `z0_menu`, which only the
// page reads. A cookie of these is a preference, never a credential: it is not HttpOnly so that the page can read it, it lives one year, and it is sent under
// the prefix of the pages only. The second file of the page that touches `document.cookie` (eslint.config.js).
export const MODES = ['light', 'dark', 'system'] as const
export type Mode = (typeof MODES)[number]

const COOKIE = 'z0_mode'
const YEAR = String(365 * 24 * 60 * 60)

const isMode = (value: string | undefined): value is Mode => MODES.some((mode) => mode === value)

/** The value of a cookie the page may read: one of this file, and whether the sidebar is open (`sidebar_state`, which the shadcn sidebar writes). */
export function readCookie(cookie: string): string | undefined {
  return document.cookie
    .split(';')
    .map((part) => part.trim().split('='))
    .find(([name]) => name === cookie)?.[1]
}

/** The mode in the cookie; anything else, and no cookie, is `system`. */
export function readMode(): Mode {
  const value = readCookie(COOKIE)
  return isMode(value) ? value : 'system'
}

const DARK_DEVICE = '(prefers-color-scheme: dark)'

/**
 * Puts the mode on the page without a reload. One mechanism drives the theme values and Tailwind's `dark:` variant: the class `dark` or
 * `light` of the root. In `system` the device decides which of the two (the page's own head script does the same before the first paint).
 */
export function applyMode(mode: Mode, root: HTMLElement = document.documentElement): void {
  const dark = mode === 'dark' || (mode === 'system' && matchMedia(DARK_DEVICE).matches)
  root.classList.toggle('dark', dark)
  root.classList.toggle('light', !dark)
}

/** Follows the device while the mode is `system`: the class changes when the setting of the device does. Returns the function that stops it. */
export function watchDevice(root: HTMLElement = document.documentElement): () => void {
  const query = matchMedia(DARK_DEVICE)
  const follow = () => {
    if (readMode() === 'system') applyMode('system', root)
  }
  query.addEventListener('change', follow)
  return () => {
    query.removeEventListener('change', follow)
  }
}

/** Keeps a preference for a year under the prefix of the pages. */
function keepCookie(name: string, value: string, prefix: string): void {
  const secure = location.protocol === 'https:' ? '; Secure' : ''
  document.cookie = `${name}=${value}; Path=${prefix}; Max-Age=${YEAR}; SameSite=Lax${secure}`
}

/** Remembers the mode, and applies it. */
export function setMode(mode: Mode, prefix: string): void {
  keepCookie(COOKIE, mode, prefix)
  applyMode(mode)
}

const MENU = 'z0_menu'

/** A place that folds: the number of a group in the menu, and of a submenu in it. */
const PLACE = /^(-?)(\d+(?:_\d+)?)$/

/**
 * What of the menu this person has opened (true) and closed (false), by its place in their menu. It is of the person whose mark (`user.mark`) is written with it, and
 * nobody else's: another menu has other groups at those places. No name of a group is written, for the browser keeps it after the person has gone.
 */
export function readFolds(mark: string): ReadonlyMap<string, boolean> {
  const [of, ...places] = (readCookie(MENU) ?? '').split('.')
  return new Map(of !== mark ? [] : places.flatMap((place) => {
    const [, closed, at] = PLACE.exec(place) ?? []
    return at === undefined ? [] : [[at, closed === ''] as const]
  }))
}

export function keepFold(mark: string, place: string, open: boolean, prefix: string): void {
  const folds = new Map(readFolds(mark)).set(place, open)
  keepCookie(MENU, [mark, ...[...folds].map(([at, isOpen]) => (isOpen ? at : `-${at}`))].join('.'), prefix)
}
