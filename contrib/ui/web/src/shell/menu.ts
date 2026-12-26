// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the menu holds, as plain functions: the links a person may follow, how they stand, the one the page is under, and the letters of a name.
import { Inbox, type LucideIcon, Settings } from 'lucide-react'
import type { LinkConfig, MenuConfig } from '../config'
import { t } from '../i18n'
import { REQUESTS } from '../logic/approvals'
import { toHref } from '../router'

/** The menu a person is shown: a link whose path leads out of the app (`//host`, a scheme) is dropped, and so is a group left empty. */
export function cleanMenu(prefix: string, groups: readonly MenuConfig[]): MenuConfig[] {
  const inApp = (link: LinkConfig) => toHref(prefix, link.path) !== undefined
  return groups.map((group) => ({ ...group, links: group.links.filter(inApp) })).filter((group) => group.links.length > 0)
}

/** The icon of an entry: the drawing of one that the application names, or z0's own. */
export type Icon = string | LucideIcon
/** One place of the menu, which a link leads to. */
export interface Place {
  readonly path: string
  readonly label: string
  /** What the list is called wherever it stands: "Payments", for "All payments" under "Payments". */
  readonly title: string
  readonly icon?: Icon | undefined
}
/** An entry that opens, with places under it. `at` is where it stands, by which it is remembered as open (logic/mode.ts). */
export interface Opener {
  readonly at: string
  readonly label: string
  readonly icon?: Icon | undefined
  readonly places: readonly Place[]
}
/** A part of the menu: under a heading that folds, or with none. */
interface Section {
  readonly at: string
  readonly label: string
  readonly entries: readonly (Place | Opener)[]
}
export interface Menu {
  /** The approvals stand before everything else, for whoever may list them. */
  readonly approvals: Place | undefined
  readonly sections: readonly Section[]
  readonly system: Opener | undefined
}

export const isOpener = (entry: Place | Opener): entry is Opener => 'places' in entry

/** What a list is called under the entry that has its own name: "All payments" under "Payments". */
const under = (label: string, name: string): string => (label === name ? t('shell.all', { name: name.replace(/^\p{Lu}(?!\p{Lu})/u, (first) => first.toLocaleLowerCase()) }) : name)

/**
 * The menu as it is drawn, of the groups of the config. A group with an icon is an entry that opens, as in v0.7.0; one with a label alone is a section; the links
 * of neither, and the entries that open by themselves, stand together under no heading where nothing is between them.
 */
export function menuOf(groups: readonly MenuConfig[], icons: Readonly<Record<string, string>> = {}): Menu {
  const drawing = (name: string | undefined) => (name !== undefined && Object.hasOwn(icons, name) ? icons[name] : undefined)
  const place = ({ path, label, icon }: LinkConfig, parent = ''): Place => ({ path, label: under(parent, label), title: label, icon: drawing(icon) })
  let approvals: Place | undefined
  let system: Opener | undefined
  const sections: { at: string; label: string; entries: (Place | Opener)[] }[] = []
  for (const [i, { group, icon, system: isSystem, links }] of groups.entries()) {
    const at = String(i)
    if (isSystem) {
      const label = t('shell.system')
      const [asked, others] = [links.find(({ path }) => path === REQUESTS), links.filter(({ path }) => path !== REQUESTS)]
      if (asked !== undefined) approvals = { ...place(asked), icon: Inbox }
      if (others.length > 0) system = { at, label, icon: Settings, places: others.map((link) => place(link)) }
      continue
    }
    const isSection = group !== '' && icon === ''
    let section = sections.at(-1)
    if (section === undefined || isSection || section.label !== '') sections.push((section = { at, label: isSection ? group : '', entries: [] }))
    if (group !== '' && !isSection) {
      section.entries.push({ at, label: group, icon: drawing(icon), places: links.map((link) => place(link, group)) })
      continue
    }
    let last: { name: string; places: Place[] } | undefined
    for (const [j, link] of links.entries()) {
      const { submenu } = link
      if (submenu === undefined) section.entries.push(place(link))
      else if (submenu === last?.name) last.places.push(place(link, submenu))
      else {
        last = { name: submenu, places: [place(link, submenu)] }
        section.entries.push({ at: `${at}_${String(j)}`, label: submenu, icon: drawing(link.submenuIcon), places: last.places })
      }
      if (submenu === undefined) last = undefined
    }
  }
  return { approvals, sections, system }
}

/** A place, and what it stands under: "Money", "Payments". */
export interface Found extends Place {
  readonly within: readonly string[]
}
/** Every place of the menu, in its order. */
export function placesOf({ approvals, sections, system }: Menu): readonly Found[] {
  const of = (entry: Place | Opener, within: readonly string[]): readonly Found[] => (isOpener(entry) ? entry.places.map((place) => ({ ...place, icon: place.icon ?? entry.icon, within: [...within, entry.label] })) : [{ ...entry, within }])
  return [
    ...(approvals === undefined ? [] : of(approvals, [])),
    ...sections.flatMap(({ label, entries }) => entries.flatMap((entry) => of(entry, label === '' ? [] : [label]))),
    ...(system === undefined ? [] : of(system, [])),
  ]
}

/** The letters that are no other letter with an accent, as a person types them who has none of them on the keyboard. */
const LETTERS: Readonly<Record<string, string>> = { đ: 'd', ð: 'd', ħ: 'h', ı: 'i', ł: 'l', ø: 'o', ŧ: 't', ß: 'ss', æ: 'ae', œ: 'oe', þ: 'th' }
/** A text as it is searched: in small letters, with no accents. */
const plain = (text: string): string => text.toLocaleLowerCase().normalize('NFD').replace(/\p{M}/gu, '').replace(/[đðħıłøŧßæœþ]/g, (letter) => LETTERS[letter] ?? letter)
/** The places whose name has every word that was typed somewhere in it: first those whose name begins with the text, then those of which words begin so, each in the order of the menu. */
export function findPlaces(places: readonly Found[], typed: string): readonly Found[] {
  const text = plain(typed).trim()
  const words = text.split(/\s+/)
  const rank = ({ label, title }: Found): number => (plain(title).startsWith(text) ? 0 : words.every((word) => ` ${plain(label)}`.includes(` ${word}`)) ? 1 : 2)
  return places.filter(({ label }) => words.every((word) => plain(label).includes(word))).toSorted((a, b) => rank(a) - rank(b))
}

/** `aria-current` of a link: `page` on its own path only, `true` for the place the page is under (`/orders` on `/orders/42`), none otherwise. */
export function isCurrent(link: { readonly path: string }, path: string): 'page' | 'true' | undefined {
  if (path === link.path) return 'page'
  return path.startsWith(`${link.path}/`) ? 'true' : undefined
}

/** Whether the page is at one of the places of an entry. */
export const isInside = (entry: Place | Opener, path: string): boolean => (isOpener(entry) ? entry.places : [entry]).some((place) => isCurrent(place, path) !== undefined)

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
