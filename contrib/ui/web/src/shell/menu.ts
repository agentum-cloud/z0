// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the menu holds, as plain functions: the links a person may follow, the one the page is under, and the letters of a name.
import type { LinkConfig, MenuConfig } from '../config'
import { toHref } from '../router'

/** The menu a person is shown: a link whose path leads out of the app (`//host`, a scheme) is dropped, and so is a group left empty. */
export function cleanMenu(prefix: string, groups: readonly MenuConfig[]): MenuConfig[] {
  const inApp = (link: LinkConfig) => toHref(prefix, link.path) !== undefined
  return groups.map((group) => ({ ...group, links: group.links.filter(inApp) })).filter((group) => group.links.length > 0)
}

/** `aria-current` of a link: `page` on its own path only, `true` for the place the page is under (`/orders` on `/orders/42`), none otherwise. */
export function isCurrent(link: LinkConfig, path: string): 'page' | 'true' | undefined {
  if (path === link.path) return 'page'
  return path.startsWith(`${link.path}/`) ? 'true' : undefined
}

const wordsOf = (name: string): string[] => name.split('@', 1).join('').split(/[\s._-]+/).filter((word) => word !== '')

/** The letters an avatar shows for a name: the first of the first word and of the last ("Ada Lovelace" is "AL"), whole characters, in capitals. */
export function initials(name: string): string {
  const words = wordsOf(name)
  const ends = words.length > 1 ? [words[0], words.at(-1)] : words
  return ends.map((word) => Array.from(word ?? '')[0] ?? '').join('').toLocaleUpperCase()
}

/** The letters a list has in the folded menu: of one word its first two ("Orders" is "Or"), so that Customers and Contacts are not the same; of more, as an avatar. */
export function letters(name: string): string {
  const [word = '', ...others] = wordsOf(name)
  if (others.length > 0) return initials(name)
  const [first = '', second = ''] = Array.from(word)
  return first.toLocaleUpperCase() + second
}
