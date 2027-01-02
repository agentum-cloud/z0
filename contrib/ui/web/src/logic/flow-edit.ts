// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A definition of a flow that is changed step by step. The definition is all there is: what is drawn is read from it each time, and a change gives another one. "If, else if, else"
// is no part of it but steps with a `when`, which the SDK reads and writes (`readBranches`, `writeBranches`); a change that would not be read again as it is drawn is not made, and
// says why.
import { t } from '../i18n'
import { type BranchStep, type FlowPart, type FlowStep, readBranches, readFlow, writeBranches } from '../sdk'
import { putAt } from './rule-edit'
import { isObject } from './words'

type Json = Readonly<Record<string, unknown>>
type Branch = Exclude<FlowPart, { readonly step: FlowStep }>

/** A step where it stands. */
export interface Here {
  /** Its name; its number where the name is none, or is that of another one too. */
  readonly key: string
  /** Its place among the steps of the definition. */
  readonly index: number
  readonly step: Json
  /** What it asks by itself: all of its `when`, or in an arm what it asks beside the condition of that. */
  readonly when: unknown
  readonly arm?: Arm
}
/** One way of a branch. */
export interface Arm {
  readonly key: string
  readonly part: number
  /** Its place among the arms: the else is the last. */
  readonly n: number
  readonly of: number
  readonly is: 'if' | 'else-if' | 'else'
  readonly when: unknown
  readonly hasElse: boolean
  /** What holds in it. */
  readonly holds: unknown
  /** The place of its first step among all steps. */
  readonly index: number
}
export type Item = { readonly part: number; readonly here: Here } | { readonly part: number; readonly arms: readonly { readonly arm: Arm; readonly steps: readonly Here[] }[] }

export const stepsIn = (definition: unknown): readonly unknown[] => (isObject(definition) && Array.isArray(definition['steps']) ? (definition['steps'] as unknown[]) : [])
const idOf = (step: unknown): string => (isObject(step) && typeof step['stepId'] === 'string' ? step['stepId'] : '')
export const without = (of: Json, name: string): Json => Object.fromEntries(Object.entries(of).filter(([one]) => one !== name))
const all = (members: readonly unknown[]): unknown => (members.length > 1 ? { all: members } : members[0])
const armsOf = ({ cases, otherwise }: Branch): readonly { readonly when?: FlowStep; readonly steps: readonly BranchStep[] }[] => [...cases, ...(otherwise.length > 0 ? [{ steps: otherwise }] : [])]
/** The conditions that hold in an arm: none of those before it, and its own. */
const headOf = ({ cases }: Branch, n: number): readonly unknown[] => [...cases.slice(0, n).map(({ when }) => ({ not: when })), ...(cases[n] === undefined ? [] : [cases[n].when])]

/** What is drawn of a definition, in its order; undefined for one whose steps are no list of steps. */
export function itemsIn(definition: unknown): readonly Item[] | undefined {
  const steps = stepsIn(definition)
  const parts = isObject(definition) ? readBranches(definition['steps']) : undefined
  const keyAt = (index: number): string => { const id = idOf(steps[index]); return id !== '' && steps.filter((one) => idOf(one) === id).length === 1 ? id : `#${String(index)}` }
  let index = 0
  return parts?.map((one, part): Item => {
    if ('step' in one) return { part, here: { key: keyAt(index), index: index++, step: one.step, when: one.step['when'] } }
    const mine = armsOf(one)
    return {
      part,
      arms: mine.map(({ when, steps: own }, n) => {
        const arm: Arm = { key: `arm:${keyAt(index)}`, part, n, of: mine.length, is: when === undefined ? 'else' : n === 0 ? 'if' : 'else-if', when, hasElse: one.otherwise.length > 0, holds: all(headOf(one, n)), index }
        return { arm, steps: own.map(({ also }): Here => ({ key: keyAt(index), index, step: steps[index++] as Json, when: all(also), arm })) }
      }),
    }
  })
}
export const heresIn = (items: readonly Item[]): readonly Here[] => items.flatMap((item) => ('here' in item ? [item.here] : item.arms.flatMap(({ steps }) => steps)))
export const armsIn = (items: readonly Item[]): readonly Arm[] => items.flatMap((item) => ('here' in item ? [] : item.arms.map(({ arm }) => arm)))

// ---- How deep a condition nests

/** The levels of `all`, `any` and `not` of a condition, as the service counts them. */
export function depthOf(node: unknown): number {
  if (!isObject(node)) return 0
  const inner = 'not' in node ? [node['not']] : [node['all'], node['any']].flatMap((one) => (Array.isArray(one) ? (one as unknown[]) : []))
  return inner.length === 0 ? 0 : 1 + Math.max(...inner.map(depthOf))
}
/** The most that the service takes (docs/policy-reference.md, "Conditions as data"). */
export const DEEPEST = 4
/** How deep the conditions come to be that a branch is written as. */
const deepestOf = (branch: Branch): number => Math.max(...armsOf(branch).flatMap(({ steps }, n) => steps.map(({ also }) => depthOf(all([...headOf(branch, n), ...also])))))

/** Which condition of a definition is written: that of a step, of an arm, of one more arm or of a new branch, what starts the flow, or what a wait is for. */
export interface Target {
  readonly to: 'when' | 'case' | 'else-if' | 'branch' | 'criteria' | 'until'
  /** The step, or the arm; of one more arm its branch, and of a new branch the place it has among the parts. */
  readonly key?: string
  readonly part?: number
}
/** Whether the save takes a condition there, as deep as it then comes to stand in what its steps ask. */
export function nests(definition: unknown, { to, key, part = -1 }: Target, when: unknown): boolean {
  const items = itemsIn(definition) ?? []
  const here = heresIn(items).find((one) => one.key === key)
  const arm = here?.arm ?? armsIn(items).find((one) => one.key === key)
  const branch = partsIn(definition)[arm?.part ?? part]
  if (to === 'branch') return 1 + depthOf(when) <= DEEPEST
  if (branch === undefined || 'step' in branch || to === 'criteria' || to === 'until') return depthOf(when) <= DEEPEST
  const c = when as FlowStep
  const one: BranchStep = { step: {}, also: [] }
  if (to === 'else-if') return deepestOf({ ...branch, cases: [...branch.cases, { when: c, steps: [one] }] }) <= DEEPEST
  return to === 'case' ? deepestOf({ ...branch, cases: branch.cases.map((each, i) => (i === arm?.n ? { ...each, when: c } : each)) }) <= DEEPEST : depthOf(all([...headOf(branch, arm?.n ?? 0), ...(isObject(when) && Array.isArray(when['all']) ? (when['all'] as unknown[]) : [when])])) <= DEEPEST
}

// ---- The changes

export type Edit = { readonly definition: unknown } | { readonly why: string }
/** Where a step is put: before the part of this number, or in an arm of it, before the step `n` of that. */
export interface Slot {
  readonly part: number
  readonly arm?: number
  readonly n?: number
}

const partsIn = (definition: unknown): readonly FlowPart[] => (isObject(definition) ? (readBranches(definition['steps']) ?? []) : [])
function written(definition: unknown, parts: readonly FlowPart[]): Edit {
  const was = partsIn(definition)
  if (parts.some((part, i) => 'cases' in part && part !== was[i] && deepestOf(part) > DEEPEST)) return { why: t('build.deep') }
  const steps = writeBranches(parts)
  return steps === undefined ? { why: t('build.as-other') } : { definition: { ...(definition as Json), steps } }
}
/** The definition with a branch that is another one now. */
function turned(definition: unknown, part: number, turn: (branch: Branch) => Branch): Edit {
  const parts = partsIn(definition)
  const one = parts[part]
  return one === undefined || 'step' in one ? { definition } : written(definition, parts.with(part, turn(one)))
}
const withArm = ({ cases, otherwise }: Branch, n: number, steps: readonly BranchStep[]): Branch => (cases[n] === undefined ? { cases, otherwise: steps } : { cases: cases.with(n, { ...cases[n], steps }), otherwise })
const at = (definition: unknown, index: number): Here | undefined => heresIn(itemsIn(definition) ?? []).find((one) => one.index === index)
const nIn = (definition: unknown, { index, arm }: Here): number => heresIn(itemsIn(definition) ?? []).filter((one) => one.arm?.key === arm?.key && one.arm !== undefined && one.index < index).length

const MOST_OF_A_NAME = 40
/** A name as the definition takes one, of the words that somebody typed: "Chờ duyệt" is `cho_duyet`. Empty where nothing of it can be written so. */
export const nameOfWords = (words: string): string => words.normalize('NFD').replace(/\p{M}/gu, '').replace(/đ/gi, 'd').toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^[^a-z]+|_+$/g, '').slice(0, MOST_OF_A_NAME).replace(/_+$/, '')
/** A name that no step of the definition has. (`undo` is kept by the service.) */
export function freeName(definition: unknown, words: string): string {
  const taken = new Set([...(readFlow(JSON.stringify(definition))?.steps ?? stepsIn(definition).map(idOf)), 'undo'])
  const name = nameOfWords(words) || STUB
  const numbered = (n: number): string => { const end = `_${String(n)}`; const one = name.slice(0, MOST_OF_A_NAME - end.length) + end; return taken.has(one) ? numbered(n + 1) : one }
  return taken.has(name) ? numbered(2) : name
}
const STUB = 'step'
/** Whether a name is the one that a step begins with and not somebody's: that of what it does, or of none yet. */
export const isGiven = (id: string, does: string): boolean => { const bare = id.replace(/_\d+$/, ''); return [STUB, nameOfWords(does)].some((name) => bare === name || (bare !== id && bare.length > MOST_OF_A_NAME / 2 && name.startsWith(bare))) }
/** A step of which nobody has said yet what it does: it has a name alone, and no save takes it. */
const stubFor = (definition: unknown, ...also: readonly string[]): FlowStep => ({ stepId: freeName({ steps: [...stepsIn(definition), ...also.map((stepId) => ({ stepId }))] }, STUB) })
const begun = (definition: unknown, ...also: readonly string[]): BranchStep => ({ step: stubFor(definition, ...also), also: [] })

export function insertStep(definition: unknown, { part, arm, n = 0 }: Slot, step: FlowStep): Edit {
  const parts = partsIn(definition)
  if (arm === undefined) return written(definition, parts.toSpliced(part, 0, { step }))
  return turned(definition, part, (branch) => withArm(branch, arm, (armsOf(branch)[arm]?.steps ?? []).toSpliced(n, 0, { step, also: [] })))
}
/** Without a step. An arm is never empty: where nothing is left of it, or the next step asks for more than the arm does, a step that is still to be said stands first. */
export function removeStep(definition: unknown, index: number): Edit {
  const here = at(definition, index)
  if (here?.arm === undefined) return { definition: { ...(definition as Json), steps: stepsIn(definition).filter((_, i) => i !== index) } }
  const [{ part, n }, k] = [here.arm, nIn(definition, here)]
  return turned(definition, part, (branch) => {
    const left = (armsOf(branch)[n]?.steps ?? []).filter((_, i) => i !== k)
    return withArm(branch, n, left[0]?.also.length === 0 ? left : [begun(definition), ...left])
  })
}
/** The definition with another condition of a step alone. Undefined is none. */
export function setWhen(definition: unknown, index: number, when: unknown): Edit {
  const here = at(definition, index)
  if (here === undefined) return { definition }
  if (here.arm === undefined) {
    const { stepId, ...more } = without(here.step, 'when')
    const step = when === undefined ? { stepId, ...more } : 'when' in here.step ? { ...here.step, when } : { stepId, when, ...more }
    return depthOf(when) > DEEPEST ? { why: t('build.deep') } : written(definition, partsIn(definition).with(partOf(definition, index), { step }))
  }
  const [{ part, n }, k] = [here.arm, nIn(definition, here)]
  const also = when === undefined ? [] : isObject(when) && Array.isArray(when['all']) ? (when['all'] as unknown[]) : [when]
  return turned(definition, part, (branch) => withArm(branch, n, (armsOf(branch)[n]?.steps ?? []).map((one, i) => (i === k ? { ...one, also } : one))))
}
const partOf = (definition: unknown, index: number): number => (itemsIn(definition) ?? []).findIndex((item) => 'here' in item && item.here.index === index)

/** One more branch, with a step still to be said in the if and in the else. */
export function addBranch(definition: unknown, part: number, when: unknown): Edit {
  const first = begun(definition)
  return written(definition, partsIn(definition).toSpliced(part, 0, { cases: [{ when: when as FlowStep, steps: [first] }], otherwise: [begun(definition, idOf(first.step))] }))
}
export const addCase = (definition: unknown, part: number, when: unknown): Edit => turned(definition, part, ({ cases, otherwise }) => ({ cases: [...cases, { when: when as FlowStep, steps: [begun(definition)] }], otherwise }))
export const addElse = (definition: unknown, part: number): Edit => turned(definition, part, ({ cases }) => ({ cases, otherwise: [begun(definition)] }))
export const setCase = (definition: unknown, { part, n }: Pick<Arm, 'part' | 'n'>, when: unknown): Edit => turned(definition, part, ({ cases, otherwise }) => ({ cases: cases.map((one, i) => (i === n ? { ...one, when: when as FlowStep } : one)), otherwise }))
/** The arm stands one earlier, or later: the first whose condition is so runs. */
export const moveCase = (definition: unknown, { part, n }: Pick<Arm, 'part' | 'n'>, by: 1 | -1): Edit => turned(definition, part, ({ cases, otherwise }) => { const one = cases[n]; return one === undefined ? { cases, otherwise } : { cases: cases.toSpliced(n, 1).toSpliced(n + by, 0, one), otherwise } })
/** Without an arm and its steps. Where the else alone is left, its steps run always, or as each of them asks. */
export function removeArm(definition: unknown, { part, n }: Pick<Arm, 'part' | 'n'>): Edit {
  const parts = partsIn(definition)
  const one = parts[part]
  if (one === undefined || 'step' in one) return { definition }
  const branch: Branch = { cases: one.cases.filter((_, i) => i !== n), otherwise: n < one.cases.length ? one.otherwise : [] }
  if (branch.cases.length > 0) return written(definition, parts.with(part, branch))
  return written(definition, parts.toSpliced(part, 1, ...branch.otherwise.map(({ step: { stepId, ...more }, also }): FlowPart => ({ step: { stepId, ...(also.length === 0 ? {} : { when: all(also) }), ...more } }))))
}

/** What a step is, but for its name and its condition. */
export const setStep = (definition: unknown, index: number, step: Json): unknown => putAt(definition, `/steps/${String(index)}`, step)
/** The definition with what starts it; undefined is somebody, by hand. */
export const setTrigger = (definition: unknown, trigger: unknown): unknown => { const more = without(definition as Json, 'trigger'); return trigger === undefined ? more : { trigger, ...more } }

/** The steps that read one of these, each once, themselves left out. */
export function readersOf(definition: unknown, names: readonly string[]): readonly string[] {
  const steps = stepsIn(definition)
  const reads = readFlow(JSON.stringify(definition))?.reads ?? []
  const readers = reads.flatMap(({ name, pointer }) => (names.some((id) => name.startsWith(`$steps.${id}.`)) ? [idOf(steps[Number(pointer.split('/')[2])])] : []))
  return [...new Set(readers)].filter((id) => !names.includes(id))
}
