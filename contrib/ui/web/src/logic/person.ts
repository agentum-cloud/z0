// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Whose page this is. The browser has one session for all its tabs: when somebody else signs in from another tab, the next answer to this page is theirs,
// under a menu and columns that are not. The server marks the person of each page it gives in a cookie (contrib/ui/pages.go, a digest and no name), so a
// page that finds another mark than its own loads again, before it draws an answer and before it changes anything.
import { readCookie } from './mode'

const COOKIE = 'z0_person'

/** The mark of this page, read as it starts. */
const own = readCookie(COOKIE)

/** Whether somebody else has signed in since the page was loaded; if so it is on its way to being loaded again, and the caller does nothing more. */
export function anotherPerson(
  reload: () => void = () => {
    window.location.reload()
  },
): boolean {
  const now = readCookie(COOKIE)
  if (own === undefined || now === undefined || now === own) return false // (without a mark nothing is known, and a session that ended says so itself)
  reload()
  return true
}
