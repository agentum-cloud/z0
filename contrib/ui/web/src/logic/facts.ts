// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the config of the page says of the app that a screen far from the root asks for: its name, its own resources, and those of them that
// nobody may use yet, or not this person, which the server names to nobody but whoever may write their rules (closedFor of contrib/ui/menu.go).
import { createContext } from 'react'

/** A resource of the app's own, and its list. */
export interface Own {
  readonly resource: string
  readonly path: string
  /** What the menu calls the list. */
  readonly label: string
}

export interface Facts {
  readonly name: string
  /** The sign-in does not say what whoever comes is, a person, an AI or a program: a rule that asks for a person lets nobody in. */
  readonly unknown: boolean
  /** Those this person may list. */
  readonly own: readonly Own[]
  /** Those that have no rule in force, and those whose rule in force does not let this person list them: both for whoever may write a rule. */
  readonly closed: readonly Own[]
  readonly shut: readonly Own[]
}

export const FactsContext = createContext<Facts>({ name: '', unknown: false, own: [], closed: [], shut: [] })

/** Every resource of the app's own that this person is told of. */
export const allOf = ({ own, closed, shut }: Facts): readonly Own[] => [...own, ...closed, ...shut]

/** The list of a resource nobody may use yet, for whoever may open it. */
export const closedAt = ({ closed }: Facts, path: string): Own | undefined => closed.find((one) => one.path === path)

/** The page on which the rule of a resource is chosen. */
export const choiceOfRule = (resource: string): string => `/decisions/new?${new URLSearchParams({ resource }).toString()}`
