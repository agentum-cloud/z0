// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What was typed in a form, for the time the page is not there: the person is at the login because the session ended, or the page was loaded again. It is
// written as the page goes, in the storage of this one tab, which ends with the tab; it holds no secret and no file, and it is for the person who typed it:
// it goes when they sign out, and before anything is drawn for somebody else. One tab has one form, so there is one draft.
import { createContext } from 'react'
import { type Slot, type Values, changedIn } from './form'

/** The mark of the person of this page (`config.user.mark`), which `<App>` provides. */
export const PersonContext = createContext('')

const KEY = 'z0.draft'

/** The request that was sent, when nobody can say yet whether it was done. */
export interface Sent {
  /** Its Idempotency-Key. */
  readonly key: string
  /** The request as a text. */
  readonly request: string
}

export interface Draft {
  /** What the inputs held at first, and what was typed since. */
  readonly first: Values
  readonly now: Values
  readonly sent?: Sent
  /** The fields that were given a value which is not kept: a secret, a file. */
  readonly left: readonly string[]
  /** It was sent with such a value, and nobody can say whether it was done: sent again, it is another request. */
  readonly doubt: boolean
}

interface Kept extends Draft {
  readonly person: string
  /** The form it is of. */
  readonly form: string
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

function readKept(): Kept | undefined {
  const kept = storage((store) => JSON.parse(store.getItem(KEY) ?? 'null') as unknown)
  if (typeof kept !== 'object' || kept === null || !('person' in kept) || !('form' in kept) || typeof kept.person !== 'string' || typeof kept.form !== 'string') return undefined
  const sent = 'sent' in kept && typeof kept.sent === 'object' && kept.sent !== null && 'key' in kept.sent && 'request' in kept.sent ? { key: String(kept.sent.key), request: String(kept.sent.request) } : undefined
  return {
    person: kept.person,
    form: kept.form,
    first: texts('first' in kept ? kept.first : undefined),
    now: texts('now' in kept ? kept.now : undefined),
    left: 'left' in kept && Array.isArray(kept.left) ? kept.left.map(String) : [],
    doubt: 'doubt' in kept && kept.doubt === true,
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

const isSecret = ({ field, kind }: Slot): boolean => field.writeOnly === true || kind === 'file'

/** Keeps what was typed: the texts of the fields, and of a secret or a file only that there was one. Gives whether it is kept. */
export function keepDraft(person: string, form: string, slots: readonly Slot[], first: Values, now: Values, sent: Sent | undefined): boolean {
  if (signingOut) return false
  const plain = slots.filter((slot) => !isSecret(slot))
  const of = (values: Values): Values => Object.fromEntries(plain.map(({ field }) => [field.name, values[field.name] ?? '']))
  const left = changedIn(slots.filter(isSecret), first, now).map(({ field }) => field.name)
  // a request that held what is not kept cannot be sent again as it was, and its text is not kept either
  const kept: Kept = { person, form, first: of(first), now: of(now), left, doubt: sent !== undefined && left.length > 0, ...(sent === undefined || left.length > 0 ? {} : { sent }) }
  return (
    storage((store) => {
      store.setItem(KEY, JSON.stringify(kept))
      return true
    }) ?? false
  )
}
