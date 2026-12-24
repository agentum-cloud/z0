// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The colour mode the person chose: `light`, `dark` or `system` (the device decides). It is kept in the cookie `z0_mode`, which this file
// writes and the server reads when it serves the page (the class of `<html>`). The cookie is a preference, never a credential: it is not
// HttpOnly so that the page can read it, it lives one year, and it is sent under the prefix of the pages only. The second file of the page
// that touches `document.cookie` (eslint.config.js).
export const MODES = ['light', 'dark', 'system'] as const
export type Mode = (typeof MODES)[number]

const COOKIE = 'z0_mode'
const YEAR = String(365 * 24 * 60 * 60)

const isMode = (value: string | undefined): value is Mode => MODES.some((mode) => mode === value)

/** The value of a cookie the page may read: the mode, and whether the sidebar is open (`sidebar_state`, which the shadcn sidebar writes). */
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

/** Remembers the mode for a year under the prefix of the pages, and applies it. */
export function setMode(mode: Mode, prefix: string): void {
  const secure = location.protocol === 'https:' ? '; Secure' : ''
  document.cookie = `${COOKIE}=${mode}; Path=${prefix}; Max-Age=${YEAR}; SameSite=Lax${secure}`
  applyMode(mode)
}
