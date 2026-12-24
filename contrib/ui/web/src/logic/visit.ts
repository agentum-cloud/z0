// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page remembers of its lists for as long as it is open (store.ts): a load of the page begins with nothing.
import type { Step } from '../router'
import type { Basis, Listed } from './list'
import { perClient } from './store'

/** A list as it was left at one step of the browser's history. */
interface Kept {
  readonly path: string
  readonly listed: Listed
  /** How far the page was scrolled. */
  y: number
  /** The key of the row that was opened last, which takes the focus when the person comes back. */
  opened?: string
}

export interface Visit {
  /** What the first page of each list said of it, by its path (`/orders`). */
  readonly bases: Map<string, Basis>
  /** The lists as they were left, by the step. */
  readonly kept: Map<string, Kept>
  /** Where each list was last, by its path: the way back to it from a record. */
  readonly last: Map<string, { readonly path: string; readonly step: Step }>
  /** The columns the person showed or hid, by the path of the list. */
  readonly columns: Map<string, Readonly<Record<string, boolean>>>
}

export const visitOf = perClient((): Visit => ({ bases: new Map(), kept: new Map(), last: new Map(), columns: new Map() }))

/** The most lists kept as they were left: the oldest goes first, and a step further back reads its list again. */
const MAX_KEPT = 20

export function keep(visit: Visit, step: string, kept: Kept): void {
  visit.kept.delete(step)
  visit.kept.set(step, kept)
  const [oldest] = visit.kept.keys()
  if (visit.kept.size > MAX_KEPT && oldest !== undefined) visit.kept.delete(oldest)
}
