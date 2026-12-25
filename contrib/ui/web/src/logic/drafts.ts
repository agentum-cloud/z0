// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What was typed in a form, for the time the page is not there: the person is at the login because the session ended, or the page was loaded again. It is
// written as the page goes, in the storage of this one tab, which ends with the tab (a browser that opens a closed tab again gives it back); it holds no
// secret and no file, and it is for the person who typed it: it goes when they sign out, and before anything is drawn for somebody else. One tab has one
// form, so there is one draft.
import { createContext } from 'react'
import { type Slot, type Values, changedIn, isSame } from './form'
import type { Sent } from './run'

/** The mark of the person of this page (`config.user.mark`), which `<App>` provides. */
export const PersonContext = createContext('')

const KEY = 'z0.draft'

interface Draft {
  /** What the inputs held at first, and what was typed since. */
  readonly first: Values
  readonly now: Values
  /** The request that was sent and is not known to be done; of one that held a secret or a file, only that there was one. */
  readonly sent?: Sent
  /** The fields that were given a value which is not kept: a secret, a file. */
  readonly left: readonly string[]
}

interface Kept extends Draft {
  readonly person: string
  /** The form it is of. */
  readonly form: string
  /** The address of the page it was left on. */
  readonly page: string
}

// The storage may be refused by the browser; then there is no draft, and the page asks before it is left all the same.
function storage<T>(ask: (store: Storage) => T): T | undefined {
  try {
    return ask(window.sessionStorage)
  } catch {
    return undefined
  }
}

const texts = (value: unknown): Values => (typeof value === 'object' && value !== null ? Object.fromEntries(Object.entries(value).filter((entry): entry is [string, string] => typeof entry[1] === 'string')) : {})

function sentIn(value: unknown): Sent | undefined {
  if (typeof value !== 'object' || value === null || !('request' in value)) return undefined
  return { key: 'key' in value ? String(value.key) : undefined, request: String(value.request), doubt: 'doubt' in value && value.doubt === true, hidden: 'hidden' in value && value.hidden === true, at: 'at' in value ? Number(value.at) : 0 }
}

function readKept(): Kept | undefined {
  const kept = storage((store) => JSON.parse(store.getItem(KEY) ?? 'null') as unknown)
  if (typeof kept !== 'object' || kept === null || !('person' in kept) || !('form' in kept) || typeof kept.person !== 'string' || typeof kept.form !== 'string') return undefined
  const sent = 'sent' in kept ? sentIn(kept.sent) : undefined
  return {
    person: kept.person,
    form: kept.form,
    page: 'page' in kept ? String(kept.page) : '',
    first: texts('first' in kept ? kept.first : undefined),
    now: texts('now' in kept ? kept.now : undefined),
    left: 'left' in kept && Array.isArray(kept.left) ? kept.left.map(String) : [],
    ...(sent === undefined ? {} : { sent }),
  }
}

export function dropDraft(): void {
  storage((store) => {
    store.removeItem(KEY)
  })
}

let signingOut = false

/** The person signs out: nothing they typed stays, and the page that goes now keeps nothing. Should they stay after all, their next key or press says so. */
export function dropDraftForGood(): void {
  dropDraft()
  signingOut = true
  const stays = () => {
    signingOut = false
    window.removeEventListener('pointerdown', stays, true)
    window.removeEventListener('keydown', stays, true)
  }
  window.addEventListener('pointerdown', stays, true)
  window.addEventListener('keydown', stays, true)
}

/** Takes away the draft of anybody but this person, whatever page they open. */
export function dropDraftOfOthers(person: string): void {
  if (readKept()?.person !== person) dropDraft()
}

/** What this person had typed in this form when the page went away, if they had. */
export function draftOf(person: string, form: string): Draft | undefined {
  const kept = readKept()
  return kept?.person === person && kept.form === form ? kept : undefined
}

/** The name of the form of an action, by the `self` link of the record. That of a page is its path, which has no space. */
export const formOf = (self: string, action: string): string => `${self} ${action}`

/** What this person had typed in the dialog of an action, when it was on this very page. */
export function draftOfAction(person: string): { readonly self: string; readonly action: string; readonly typed: Values } | undefined {
  const kept = readKept()
  const [self = '', action] = kept?.form.split(' ') ?? []
  return kept?.person === person && action !== undefined && kept.page === pageNow() ? { self, action, typed: typedIn(kept) } : undefined
}

const pageNow = (): string => window.location.pathname + window.location.search

/** The texts of a draft that a person gave. */
export function typedIn({ first, now }: Draft): Values {
  return Object.fromEntries(Object.entries(now).filter(([name, held]) => held !== '' && !isSame(first[name], held)))
}

/** Whether a field is one whose value no storage may keep. */
export const isHidden = ({ field, kind }: Slot): boolean => field.writeOnly === true || kind === 'file'

/** Keeps what was typed: the texts of the fields, and of a secret or a file only that there was one. Gives whether it is kept. */
export function keepDraft(person: string, form: string, slots: readonly Slot[], first: Values, now: Values, sent: Sent | undefined): boolean {
  if (signingOut) return false
  const plain = slots.filter((slot) => !isHidden(slot))
  const of = (values: Values): Values => Object.fromEntries(plain.map(({ field }) => [field.name, values[field.name] ?? '']))
  const left = [...new Set(changedIn(slots.filter(isHidden), first, now).map(({ field }) => field.name))]
  // whether the request held what is not kept was known when it was sent: its field may hold something else by now
  const kept: Kept = { person, form, page: pageNow(), first: of(first), now: of(now), left, ...(sent === undefined ? {} : { sent: sent.hidden ? { ...sent, key: '', request: '' } : sent }) }
  return (
    storage((store) => {
      store.setItem(KEY, JSON.stringify(kept))
      return true
    }) ?? false
  )
}
