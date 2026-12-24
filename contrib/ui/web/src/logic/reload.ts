// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The reload that follows a 401: the session ended, so the page asks the server again and the server sends the person to the login. A
// service that keeps answering 401 to a page it admitted would reload the page for ever, so the reload has a guard.

/** The shortest time between two reloads; a 401 inside it is shown as the problem it is. */
export const RELOAD_WINDOW_MS = 10_000

const KEY = 'z0.reloaded'

/**
 * Reloads, unless the page reloaded less than `windowMs` ago. The time of the last reload is the only thing kept. A stored time ahead of
 * `now` (a clock set back) counts as inside the window, so the guard errs towards showing the problem. Returns whether it reloaded.
 */
export function reloadGuarded(store: Pick<Storage, 'getItem' | 'setItem'>, now: number, reload: () => void, windowMs: number = RELOAD_WINDOW_MS): boolean {
  const last = Number(store.getItem(KEY))
  if (now - last < windowMs) return false
  store.setItem(KEY, String(now)) // written before the reload: a reload that comes back with a 401 finds it
  reload()
  return true
}

/**
 * What the shell does when the API says there is no session. When the browser keeps no time of the last reload (storage refused) there is
 * no guard, so there is no reload: the screen shows the 401 problem.
 */
export function reloadToSignIn(
  reload: () => void = () => {
    window.location.reload()
  },
): boolean {
  try {
    // only the time of the last reload is kept here, never a draft, a token or a word of the person (eslint.config.js lists this one file)
    return reloadGuarded(window.sessionStorage, Date.now(), reload)
  } catch {
    return false
  }
}
