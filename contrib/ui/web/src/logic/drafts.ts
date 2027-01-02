// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What was typed in a form, for the time the page is not there: the person is at the login because the session ended, or the page was loaded again. It is
// written as the page goes, in the storage of this one tab, which ends with the tab (a browser that opens a closed tab again gives it back); it holds no
// secret and no file, and it is for the person who typed it: it goes when they sign out, and before anything is drawn for somebody else. One tab has one
// form, so there is one draft. A rule or a flow that is changed on its own page has one besides, each its own: it is kept as it is changed, and stays while other pages are open.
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
  dropRuleDraftsOfOthers(undefined)
  dropTrialsOfOthers(undefined)
  signingOut = true
  const stays = () => {
    signingOut = false
    window.removeEventListener('pointerdown', stays, true)
    window.removeEventListener('keydown', stays, true)
  }
  window.addEventListener('pointerdown', stays, true)
  window.addEventListener('keydown', stays, true)
}

/** Takes away the drafts of anybody but this person, whatever page they open. */
export function dropDraftOfOthers(person: string): void {
  if (readKept()?.person !== person) dropDraft()
  dropRuleDraftsOfOthers(person)
  dropTrialsOfOthers(person)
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

// ---- The rules that are being changed: one draft for each, and all of them of one person

const RULES_KEY = 'z0.rule-drafts'

export interface RuleDraft {
  /** The version it started from, and the one that was in force then, or that the person has been told of since. */
  readonly from: string
  readonly inForce: string
  /** The table as its text, which keeps every digit; of a flow its definition. */
  readonly table: string
  /** It is of a flow. */
  readonly flow?: true
  readonly reason: string
  /** What stands in the box of a value that is open: its place, and what was typed. */
  readonly typing?: { readonly at: string; readonly held: string }
  /** What stands in the box of the conditions of a line, which is open: the line, the condition that is open in it, and the table with what was changed there. */
  readonly box?: { readonly line: string; readonly at: string; readonly table: string; /** What is counted, in the box that is open over it. */ readonly count?: string }
  /** What is counted, in the box that is open on the page itself. */
  readonly count?: string
  /** Whom somebody chose, by the line that waits for a yes: who may ask for it too, and who may give it. */
  readonly yeses?: string
  /** What is known of the lines that were made here and not saved yet, by their keys. */
  readonly fresh?: string
  /** Lines were put in it on the page of another rule, and nobody has seen them yet: alone, or beside what was changed there before. */
  readonly made?: 'new' | 'beside'
  /** The key of the first of them, which the way to the rule leads to. */
  readonly line?: string
  /** Each of those lines as it was made, as the text of a list, with what it was made for. */
  readonly ready?: string
  /** What the rule is called, for a page that says what is not saved yet. */
  readonly name?: string
  readonly sent?: Sent
}

const textIn = (value: object, name: string): string => {
  const one = Object.hasOwn(value, name) ? (value as Readonly<Record<string, unknown>>)[name] : undefined
  return typeof one === 'string' ? one : ''
}

function ruleDrafts(person: string): Readonly<Record<string, unknown>> {
  const kept = storage((store) => JSON.parse(store.getItem(RULES_KEY) ?? 'null') as unknown)
  if (typeof kept !== 'object' || kept === null || !('person' in kept) || kept.person !== person || !('rules' in kept) || typeof kept.rules !== 'object' || kept.rules === null) return {}
  return kept.rules as Readonly<Record<string, unknown>>
}

/** What this person has changed of a rule and not saved. */
export function ruleDraftOf(person: string, rule: string): RuleDraft | undefined {
  const all = ruleDrafts(person)
  const kept = Object.hasOwn(all, rule) ? all[rule] : undefined
  if (typeof kept !== 'object' || kept === null || textIn(kept, 'table') === '') return undefined
  const typing = 'typing' in kept && typeof kept.typing === 'object' && kept.typing !== null ? { at: textIn(kept.typing, 'at'), held: textIn(kept.typing, 'held') } : undefined
  const box = 'box' in kept && typeof kept.box === 'object' && kept.box !== null ? { line: textIn(kept.box, 'line'), at: textIn(kept.box, 'at'), table: textIn(kept.box, 'table'), ...(textIn(kept.box, 'count') === '' ? {} : { count: textIn(kept.box, 'count') }) } : undefined
  const sent = 'sent' in kept ? sentIn(kept.sent) : undefined
  return { from: textIn(kept, 'from'), inForce: textIn(kept, 'inForce'), table: textIn(kept, 'table'), reason: textIn(kept, 'reason'), ...('flow' in kept && kept.flow === true ? { flow: true as const } : {}), ...(typing === undefined ? {} : { typing }), ...(box === undefined ? {} : { box }), ...(textIn(kept, 'fresh') === '' ? {} : { fresh: textIn(kept, 'fresh') }), ...(textIn(kept, 'count') === '' ? {} : { count: textIn(kept, 'count') }), ...(textIn(kept, 'yeses') === '' ? {} : { yeses: textIn(kept, 'yeses') }), ...(textIn(kept, 'made') === '' ? {} : { made: textIn(kept, 'made') === 'new' ? ('new' as const) : ('beside' as const) }), ...(textIn(kept, 'line') === '' ? {} : { line: textIn(kept, 'line') }), ...(textIn(kept, 'ready') === '' ? {} : { ready: textIn(kept, 'ready') }), ...(textIn(kept, 'name') === '' ? {} : { name: textIn(kept, 'name') }), ...(sent === undefined ? {} : { sent }) }
}

/** The rules that this person has changed in this tab and not saved, but this one and the flows, by what they are called. */
export const ruleDraftsBeside = (person: string, rule: string): readonly { readonly rule: string; readonly name: string; readonly line: string }[] =>
  Object.keys(ruleDrafts(person)).filter((id) => id !== rule && ruleDraftOf(person, id)?.flow !== true).map((id) => { const { name = '', line = '' } = ruleDraftOf(person, id) ?? {}; return { rule: id, name, line } })

function writeRules(person: string, all: readonly (readonly [string, unknown])[]): boolean {
  return (
    storage((store) => {
      if (all.length === 0) store.removeItem(RULES_KEY)
      else store.setItem(RULES_KEY, JSON.stringify({ person, rules: Object.fromEntries(all) }))
      return true
    }) ?? false
  )
}
/** Keeps the drafts of several rules, all of them or none: what was kept before is then as it was. */
export const keepRuleDrafts = (person: string, some: ReadonlyMap<string, RuleDraft>): boolean => !signingOut && writeRules(person, [...Object.entries(ruleDrafts(person)).filter(([id]) => !some.has(id)), ...some])

/**
 * Keeps what was changed of a rule, or with no draft takes away what was kept: it was saved, or thrown away. Gives whether it is kept. One that cannot be written
 * takes the one before with it, for that would come back as if it were the last.
 */
export function keepRuleDraft(person: string, rule: string, draft: RuleDraft | undefined): boolean {
  if (signingOut) return false
  const others = Object.entries(ruleDrafts(person)).filter(([id]) => id !== rule)
  if (draft !== undefined && writeRules(person, [...others, [rule, draft]])) return true
  if (!writeRules(person, others)) writeRules(person, [])
  return false
}

function dropRuleDraftsOfOthers(person: string | undefined): void {
  storage((store) => {
    if (person === undefined || Object.keys(ruleDrafts(person)).length === 0) store.removeItem(RULES_KEY)
  })
}

// ---- What was chosen and typed to try a rule: of the rule that was tried last, and never in the place of the draft of the rule itself

const TRIAL_KEY = 'z0.trial'

function trialKept(): { readonly person: string; readonly rule: string; readonly text: string } | undefined {
  const kept = storage((store) => JSON.parse(store.getItem(TRIAL_KEY) ?? 'null') as unknown)
  return typeof kept === 'object' && kept !== null ? { person: textIn(kept, 'person'), rule: textIn(kept, 'rule'), text: textIn(kept, 'text') } : undefined
}

export function trialOf(person: string, rule: string): string | undefined {
  const kept = trialKept()
  return kept?.person === person && kept.rule === rule ? kept.text : undefined
}

export function keepTrial(person: string, rule: string, text: string): void {
  if (signingOut) return
  storage((store) => {
    store.setItem(TRIAL_KEY, JSON.stringify({ person, rule, text }))
  })
}

function dropTrialsOfOthers(person: string | undefined): void {
  if (person !== undefined && trialKept()?.person === person) return
  storage((store) => {
    store.removeItem(TRIAL_KEY)
  })
}
