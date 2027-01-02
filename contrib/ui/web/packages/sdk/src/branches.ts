// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { canonicalJson, isRecord } from './json.ts'
import { conditionReads } from './references.ts'

// "If, else if, else" is no part of a definition: it is plain steps, one after another, whose `when` are `c1`, `all[not c1, c2]` and `all[not c1, not c2]`.

/** A step as a definition has it. */
export type FlowStep = Readonly<Record<string, unknown>>

/** A step of a branch: the step with no `when`, and what it asks beside the condition of its case. */
export interface BranchStep {
  readonly step: FlowStep
  readonly also: readonly unknown[]
}

export interface Branch {
  /** In the order they are asked: the first whose condition is true runs. */
  readonly cases: readonly { readonly when: FlowStep; readonly steps: readonly BranchStep[] }[]
  /** The steps of the else, none where there is no else. */
  readonly otherwise: readonly BranchStep[]
}

export type FlowPart = { readonly step: FlowStep } | Branch

const same = (a: unknown, b: unknown) => canonicalJson(a) === canonicalJson(b)
const plain = (step: FlowStep): FlowStep => Object.fromEntries(Object.entries(step).filter(([key]) => key !== 'when'))

function withWhen(step: FlowStep, members: readonly unknown[]): FlowStep {
  const when = ['when', members.length === 1 ? members[0] : { all: members }]
  const entries = Object.entries(step)
  entries.splice(entries.findIndex(([key]) => key === 'stepId') + 1, 0, when as [string, unknown])
  return Object.fromEntries(entries)
}

/** The members of `when` behind those of `head`, if it begins with them: one member stands as it is, and more of them in an `all`. */
function behind(when: unknown, head: readonly unknown[]): readonly unknown[] | undefined {
  if (head.length === 1 && same(when, head[0])) return []
  if (!isRecord(when) || Object.keys(when).length !== 1 || !Array.isArray(when.all)) return
  const members: readonly unknown[] = when.all
  if (members.length < 2 || members.length < head.length || !head.every((c, i) => same(c, members[i]))) return
  return members.slice(head.length)
}

const readsNow = (x: unknown): boolean => Array.isArray(x) ? x.some(readsNow) : isRecord(x) && (Object.hasOwn(x, 'now') || Object.values(x).some(readsNow))

/** Whether a condition can choose a case of these steps: it reads no `now`, which each step has of its own, and nothing that one of them leaves. */
function chooses(when: unknown, steps: readonly BranchStep[]): boolean {
  let free = !readsNow(when)
  try {
    conditionReads(when, '', ({ name }) => {
      free &&= !steps.some(({ step }) => typeof step.stepId === 'string' && name.startsWith('$steps.' + step.stepId + '.'))
    })
  } catch {
    return false
  }
  return free
}

/** The branch that begins at the step i, and the step after it. */
function branchAt(steps: readonly FlowStep[], i: number): { readonly branch: Branch; readonly next: number } | undefined {
  const cases: { when: FlowStep; steps: BranchStep[] }[] = []
  const otherwise: BranchStep[] = []
  let nots: readonly unknown[] = []
  let arm = otherwise
  let next = i
  for (; next < steps.length; next++) {
    const step = steps[next]
    if (step === undefined || !isRecord(step.when)) break
    const last = cases.at(-1)
    const also = last && behind(step.when, arm === otherwise ? nots : [...nots, last.when])
    if (also) {
      arm.push({ step: plain(step), also })
      continue
    }
    if (last && arm === otherwise) break
    const head = last ? [...nots, { not: last.when }] : []
    const more = last ? behind(step.when, head) : [step.when]
    if (more === undefined || more.length > 1) break // a case begins with a step that has its condition and no more
    nots = head
    const [when] = more
    if (when === undefined) arm = otherwise
    else if (isRecord(when)) cases.push({ when, steps: arm = [] })
    else break
    arm.push({ step: plain(step), also: [] })
  }
  const all = [...cases.flatMap(c => c.steps), ...otherwise]
  if (cases.length + Number(otherwise.length > 0) < 2 || !cases.every(c => chooses(c.when, all))) return
  // the step right behind it whose `when` is the not of a case, or an `all` with one, is an arm written in another way: then the whole is plain steps. A not that stands
  // deeper, in an `any` too, and a step further on are no arm.
  const after = steps[next]?.when
  const members = isRecord(after) && Array.isArray(after.all) ? after.all : [after]
  return cases.some(c => members.some(m => same(m, { not: c.when }))) ? undefined : { branch: { cases, otherwise }, next }
}

/** The branches in a list of steps, of a definition or of the body of an each, and the plain steps between them, in their order. Steps that are not written exactly as
 * `writeBranches` writes them are plain steps, a branch in a branch too. Undefined for what is no list of steps. */
export function readBranches(steps: unknown): FlowPart[] | undefined {
  if (!Array.isArray(steps) || !steps.every(isRecord)) return
  const out: FlowPart[] = []
  for (let i = 0; i < steps.length;) {
    const found = branchAt(steps, i)
    const step = steps[i]
    if (found) out.push(found.branch)
    else if (step) out.push({ step })
    i = found?.next ?? i + 1
  }
  return out
}

/**
 * The steps of these parts, every `when` of a branch written anew. To add, take away, move or change a case, change the lists and write them again. A branch that
 * is left with one case and no else becomes plain steps with that condition.
 *
 * Undefined for parts that would not be read again as they are: a case with no step, or one whose first step has an `also`; a condition that reads `now` or a
 * step of its own branch; a step of a branch that has a `when` of its own; and a part that, where it stands, would be taken into the branch beside it.
 *
 * It does not count the levels of a condition, of which the service takes four: a case has at most two where another case follows, three with an else alone, and
 * an `also` adds the level of its `all`.
 */
export function writeBranches(parts: readonly FlowPart[]): FlowStep[] | undefined {
  const want: FlowPart[] = []
  const steps: FlowStep[] = []
  for (const part of parts) {
    if ('step' in part) {
      want.push({ step: part.step })
      steps.push(part.step)
      continue
    }
    const nots: unknown[] = []
    const arms = part.cases.map(({ when, steps: own }) => {
      const head = [...nots, when]
      nots.push({ not: when })
      return { head, own }
    })
    if (part.otherwise.length > 0) arms.push({ head: nots, own: part.otherwise })
    if (part.cases.length === 0 || arms.some(({ own }) => own.length === 0 || own[0]?.also.length !== 0 || own.some(({ step }) => Object.hasOwn(step, 'when')))) return
    const written = arms.flatMap(({ head, own }) => own.map(({ step, also }) => withWhen(step, [...head, ...also])))
    steps.push(...written)
    want.push(...(arms.length > 1 ? [part] : written.map(step => ({ step }))))
  }
  return same(readBranches(steps), want) ? steps : undefined
}
