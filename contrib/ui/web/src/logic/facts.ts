// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the config of the page says of the app that a screen far from the root asks for: its name, its own resources, and those of them that
// nobody may use yet, or not this person, which the server names to nobody but whoever may write their rules (closedFor of contrib/ui/menu.go).
import { createContext } from 'react'
import type { ServerConfig } from '../config'
import { t } from '../i18n'
import type { Doc } from '../sdk'
import { spaced, textOf, words } from './fields'

/** A resource of the app's own, and its list. */
export interface Own {
  readonly resource: string
  readonly path: string
  /** What the menu calls the list. */
  readonly label: string
  /** It is of the module that signs people in: a record of it that names a person makes nobody a member of anything. */
  readonly signIn?: boolean | undefined
}

export interface Facts {
  readonly server?: ServerConfig | undefined
  readonly name: string
  /** The documents of the release of z0 that runs; those of the newest where it has no name. */
  readonly docs: string
  /** The sign-in does not say what whoever comes is, a person, an AI or a program: a rule that asks for a person lets nobody in. */
  readonly unknown: boolean
  /** Those this person may list. */
  readonly own: readonly Own[]
  /** Those that have no rule in force, and those whose rule in force does not let this person list them: both for whoever may write a rule. */
  readonly closed: readonly Own[]
  readonly shut: readonly Own[]
  /** What the menu calls a list and one record of it, by the resource: what this person is told of, the system's too. */
  readonly called: ReadonlyMap<string, { readonly path: string; readonly label: string; readonly one: string }>
}

/** Where the documents of a release are: each page as it was when that was made. */
export const docsOf = (release = 'main'): string => `https://github.com/agentum-cloud/z0/blob/${release}/docs/`

export const EMPTY_FACTS: Facts = { name: '', docs: docsOf(), unknown: false, own: [], closed: [], shut: [], called: new Map() }
export const FactsContext = createContext(EMPTY_FACTS)

/** Every resource of the app's own that this person is told of. */
export const allOf = ({ own, closed, shut }: Facts): readonly Own[] => [...own, ...closed, ...shut]

/** The resource whose list has this path, as far as this person is told of it. */
export const resourceAt = ({ called }: Facts, path: string): string | undefined => [...called].find(([, link]) => link.path === path)?.[0]

/** The list of a resource nobody may use yet, for whoever may open it. */
export const closedAt = ({ closed }: Facts, path: string): Own | undefined => closed.find((one) => one.path === path)

/** The page on which the rule of a resource is chosen. */
export const choiceOfRule = (resource: string): string => `/decisions/new?${new URLSearchParams({ resource }).toString()}`

/** What the menu calls the list of a resource: the title of its rule. Its name in words, where this person is told of no such list; the two rules of the approvals, whose names are one word, by what they are of. */
export const titleOf = ({ called }: Facts, resource: string): string => called.get(resource)?.label ?? (resource === 'approval_request' ? t('rule.asking') : resource === 'approval' ? t('rule.saying-yes') : words(resource))

/** What a rule or a flow is called: by the title it was given, by what it rules, as the menu calls that, or by its name. (A flow rules nothing, so it needs no facts.) */
export function titleOfRule(rule: Doc, facts?: Facts): string {
  const [title, resource] = [textOf(rule, 'title'), textOf(rule, 'resource')]
  return title !== '' ? title : facts !== undefined && resource !== '' ? titleOf(facts, resource) : ruleName(rule)
}

export const ruleName = (rule: Doc): string => words(textOf(rule, 'name').replaceAll('-', '_'))

/** What one record of it is called in a sentence. */
export const oneOf = ({ called }: Facts, resource: string): string => called.get(resource)?.one ?? spaced(resource)

/** What its records are called together in a sentence: `many`, the words of its name, or in quotation marks a title that the application gave in place of it. */
export function manyIn({ called }: Facts, resource: string, many: string): string {
  const title = called.get(resource)?.label
  return title === undefined || title.toLocaleLowerCase() === many.toLocaleLowerCase() ? many : `“${title}”`
}
