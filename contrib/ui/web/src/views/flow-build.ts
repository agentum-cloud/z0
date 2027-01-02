// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the parts of the page on which a flow is changed are given (flow-edit.tsx): the definition as it is now, what is read of it, and the ways to change it.
import { createContext, use, useState } from 'react'
import { t } from '../i18n'
import { type Edit, type Here, type Item, type Target, armsIn, freeName, heresIn, isGiven, itemsIn } from '../logic/flow-edit'
import type { FlowFault } from '../logic/flow-faults'
import { type FlowName, keeping, namesAtStart, namesBefore, namesWaited } from '../logic/flow-names'
import type { FlowPages } from '../logic/flow-read'
import { type FlowTerms, calledStep, flowPlace, startedBy, triggerOf } from '../logic/flow-words'
import { spaced, textOf, words } from '../logic/fields'
import { type Place, isObject } from '../logic/words'
import { type FlowDraft, canonicalJson } from '../sdk'

/** What starts the flow is chosen as a step is; no step has this key. */
export const START = 'start:'
/** Where the keyboard goes on: at the card of what is chosen, at the button that moved it, in its form, or at a place of the definition in it. */
export type Aim = { readonly to: 'card' | 'form' } | { readonly to: 'move'; readonly by: 1 | -1 } | { readonly to: 'place'; readonly at: string }
export interface Then {
  /** What is chosen then. */
  readonly chosen?: string
  readonly aim?: Aim
  /** What a screen reader hears of it. */
  readonly said?: string
  /** The names that may be read by now: what a step has to keep for them, it keeps. */
  readonly names?: readonly FlowName[]
  /** A step has another name in every place, for it does something else now. */
  readonly renamed?: readonly [from: string, to: string]
  /** It is one more letter of what is typed there. */
  readonly typed?: string
}

export interface Build {
  /** The id of the flow, which is its account. */
  readonly flow: string
  readonly text: string
  readonly definition: unknown
  readonly draft: FlowDraft
  readonly app: FlowPages
  readonly items: readonly Item[]
  readonly faults: readonly FlowFault[]
  readonly chosen: string
  readonly onChoose: (key: string, aim?: Aim) => void
  /** Another definition, or why there is none. */
  readonly onEdit: (edit: Edit, then?: Then) => void
  /** Another text, as somebody wrote it. */
  readonly onText: (text: string, then?: Then) => void
  readonly onRename: (from: string, to: string) => void
  readonly onBox: (target: Target) => void
  /** Asks before something goes. */
  readonly onAsk: (question: { readonly title: string; readonly body: readonly string[]; readonly yes: string; readonly run: () => void }) => void
  /** To another page; what was changed is kept in the tab, or asked about. */
  readonly onAway: (to: string) => void
}
// Keep unfinished JSON across a change of card or window size.
export const PendingJson = createContext<{
  readonly edits: ReadonlyMap<string, string>
  readonly write: (key: string, value?: string) => void
} | undefined>(undefined)

export const BuildContext = createContext<Build | undefined>(undefined)
export function useBuild(): Build {
  const build = use(BuildContext)
  if (build === undefined) throw new Error('a part of a flow stands on its page')
  return build
}

/**
 * The number of a box that holds a text of its own while somebody types in it, and what it gave last: where the definition has another value there, whoever changed it, the box
 * begins anew with that (as its `key`).
 */
export function useOwn(value: unknown): readonly [turn: number, gives: (value: unknown) => void] {
  const now = canonicalJson(value ?? null)
  const [own, setOwn] = useState({ gave: now, turn: 0 })
  if (own.gave !== now) setOwn({ gave: now, turn: own.turn + 1 })
  return [own.turn, (next) => { setOwn({ ...own, gave: canonicalJson(next ?? null) }) }]
}
/** What is chosen after an edit that makes an arm: its first step, which is still to be said. */
export function firstNew(items: readonly Item[], edit: Edit): Then {
  const was = new Set(heresIn(items).map(({ key }) => key))
  const first = 'why' in edit ? undefined : heresIn(itemsIn(edit.definition) ?? []).find(({ key }) => !was.has(key))
  return { aim: { to: 'form' }, ...(first === undefined ? {} : { chosen: first.key }) }
}

/** What is wrong at a place of the definition, and in it. */
export const faultsAt = (faults: readonly FlowFault[], at: string): readonly FlowFault[] => faults.filter((one) => one.at === at || one.at.startsWith(`${at}/`))
export const isIn = (place: string, at: string): boolean => place === at || place.startsWith(`${at}/`)

/** What a step does, in the words that it is named by at first. */
export function doesOf(step: Here['step'], terms: FlowTerms): string {
  const wait = step['wait']
  if (isObject(wait)) return t('flow.wait-for', { one: spaced(isObject(wait['record']) ? textOf(wait['record'], 'resource') : t('form.one')) })
  return 'delay' in step ? t('build.a-while') : typeof step['operationId'] === 'string' && step['operationId'] !== '' ? calledStep(step['operationId'], terms) : ''
}
/** The name that a step has now that it does something else: a name that somebody gave it stays. */
export const nameFor = (definition: unknown, before: Here['step'], now: Here['step'], terms: FlowTerms): string => {
  const id = String(before['stepId'])
  return isGiven(id, doesOf(before, terms)) ? freeName({ steps: [...(isObject(definition) && Array.isArray(definition['steps']) ? (definition['steps'] as unknown[]) : []).filter((one) => !isObject(one) || one['stepId'] !== id)] }, doesOf(now, terms)) : id
}
export type Makes = 'call' | 'wait' | 'delay'
/** A step of a kind, with what there is to begin with: the record that started the flow, and a length of time. */
export function made(definition: unknown, kind: Makes): Here['step'] {
  const resource = startedBy(triggerOf(definition))
  const record = resource === '' ? {} : { record: { resource, id: '$input.id' } }
  return kind === 'call' ? { operationId: '' } : kind === 'delay' ? { delay: '24h' } : { wait: { ...record, timeout: '72h' }, expect: ['wait_timeout'] }
}

/** The flow as it is read, with nothing that changes it. */
export type Reading = Pick<Build, 'app' | 'definition' | 'draft' | 'items'>
/** What a condition of the flow may read where it stands, and what its names are called there. */
export function readsAt({ app, definition, draft, items }: Reading, { to, key, part }: Target): { readonly names: readonly FlowName[]; readonly place: Place } {
  const heres = heresIn(items)
  const here = heres.find((one) => one.key === key)
  const arms = armsIn(items)
  const startOf = (of: number | undefined): number => { const item = items.find((one) => one.part === of); return item === undefined ? heres.length : 'here' in item ? item.here.index : (item.arms[0]?.arm.index ?? 0) }
  const waited = to === 'until' && isObject(here?.step['wait']) && isObject(here.step['wait']['record']) ? String(here.step['wait']['record']['resource']) : undefined
  // (what an arm asks is asked by the arms behind it too, and by steps of which each has a moment of its own)
  const names = waited !== undefined ? namesWaited(app, waited) : to === 'criteria' ? namesAtStart(app, definition) : to === 'when' ? namesBefore(app, definition, draft, here?.index ?? 0, here?.arm?.holds, here?.step['when']) : namesBefore(app, definition, draft, startOf(to === 'case' ? arms.find((one) => one.key === key)?.part : part), undefined)
  const place = flowPlace(keeping(definition, names, () => true), app.terms, waited ?? startedBy(triggerOf(definition)))
  return { names, place: to === 'when' || to === 'criteria' ? place : { ...place, still: true } }
}

/** What a step is called, and an arm. */
export const calledKey = (key: string): string => (key.startsWith('#') ? t('build.step-number', { n: Number(key.slice(1)) + 1 }) : words(key))
