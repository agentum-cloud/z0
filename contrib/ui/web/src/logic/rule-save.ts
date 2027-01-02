// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the save of a version would say, with nothing kept: a dry run of it (`/batch`).
import { type Hypermedia, type Problem, isWrite } from '../sdk'
import { displayProblem, unreachable } from './load'

/** `faults`: what is wrong with what is saved is in the problem; else it was not asked, or not answered. */
export type WouldSave = { readonly ok: true; readonly record: object } | { readonly ok: false; readonly faults: boolean; readonly problem: Problem }

export async function wouldSave(hm: Hypermedia, body: { readonly decision_id: string; readonly table: unknown } | { readonly flow_id: string; readonly definition: unknown }): Promise<WouldSave> {
  const not = (problem: Problem, faults = false): WouldSave => ({ ok: false, faults, problem })
  try {
    const entry = await hm.get('/')
    const control = entry.ok ? entry.data._controls?.['batch'] : undefined
    if (!entry.ok || control === undefined || !isWrite(control)) return not(entry.ok ? unreachable() : displayProblem(entry))
    const answer = await hm.batch(control, [{ resource: 'flow_id' in body ? 'flow_versions' : 'decision_versions', op: 'create', body }], { dry_run: true })
    if (answer.ok) return { ok: true, record: answer.data[0]?.record ?? {} }
    const faults = (answer.problem.errors?.length ?? 0) > 0
    return not(faults ? answer.problem : displayProblem(answer), faults)
  } catch {
    return not(unreachable())
  }
}
