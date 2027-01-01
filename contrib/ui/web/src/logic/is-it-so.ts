// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Whether each condition of a line is so, for one request on one record. The service says it: it is asked of a table with a single line that allows when all of a list hold,
// each condition and each group by itself, and `near.failed` names those that do not. Nothing is worked out here: a group is only written flat (`clausesOf`).
//
// Two things make the list longer than the conditions. A condition on whoever asks that is not so would leave no line near at all, so each stands in an `any` beside a
// guard that fails. And one that cannot be told fails as one that is not so does, so its opposite is asked too: it is not so where that holds.
//
// A change is judged on the record as it is and as it will be, a line has to fit on both, and `near` is of the record on which it failed. So a change is asked about twice:
// with a guard that never holds, which fails on the record as it is, and with one that holds there and not on the record as it will be, for its version is another one.
// The whole of the line is what its conditions are together on each record, as the service judges a line: not so where one of them is not, and else not to be told where one
// cannot.
import type { PermissionAnswer } from '../sdk'
import { isChange } from './condition'
import { isUnsaid, literalAt, oppositeOf, partsOfLine, piecesIn } from './rule-edit'
import { inputsIn, inputsOf, isObject } from './words'

/** `before`, `after`: so on the record as it is and not on the one that the change leaves, or the other way round. `hidden`: it reads something that whoever tries it may not see. */
export type So = 'yes' | 'no' | 'before' | 'after' | 'unknown' | 'hidden'
/** All the conditions of the line together. */
export const WHOLE = ''

const GUARDS = { before: { field: '$request.at', gt: { now: '1h' } }, after: { field: 'version', eq: { ref: '$old.version' } } } as const
export type When = keyof typeof GUARDS
/** The most that is asked of one condition: one that comes to more is not asked about. */
const MOST = 64
/**
 * A condition as lists of comparisons: it is so where of each list one is. In the three values of the engine that is the same condition, and it nests no deeper than a list,
 * which is as deep as a change may be asked about. Undefined for one that comes to too many.
 */
function clausesOf(node: unknown): readonly (readonly unknown[])[] | undefined {
  const [word, of] = isObject(node) && Object.keys(node).length === 1 ? (Object.entries(node)[0] ?? []) : []
  if (word === 'not') return isObject(of) && 'field' in of ? [[oppositeOf(of)]] : clausesOf(oppositeOf(of))
  if ((word !== 'all' && word !== 'any') || !Array.isArray(of)) return [[node]]
  let all: readonly (readonly unknown[])[] = word === 'all' ? [] : [[]]
  for (const one of (of as unknown[]).map(clausesOf)) {
    if (one === undefined || (word === 'all' ? all.length + one.length : all.length * one.length) > MOST) return undefined
    all = word === 'all' ? [...all, ...one] : all.flatMap((before) => one.map((clause) => [...before, ...clause]))
  }
  return all
}

interface Asked {
  readonly at: string
  /** The places in the list of what is asked of it, and of its opposite. */
  readonly is: readonly number[]
  readonly isNot: readonly number[]
}
export interface Question {
  /** What is asked, by the record that it is about; `before` is also that of a request that changes none. */
  readonly tables: Readonly<Partial<Record<When, Readonly<Record<string, unknown>>>>>
  readonly asked: readonly Asked[]
  /** The conditions that nothing is asked of, for they read what may not be seen. */
  readonly hidden: readonly string[]
  /** The conditions that have to hold all of them. */
  readonly conditions: readonly string[]
}

/** A condition by what it says, wherever it stands. */
const markOf = (node: unknown): string => JSON.stringify(node)

/**
 * The question for the conditions of a line, for a request of this action; undefined where there is nothing to ask. What is still to be said is left out, and so is what
 * reads something that may not be seen (`unseen`, by its mark), with the groups they are in.
 */
export function questionOf(table: unknown, i: number, action: string, unseen: ReadonlySet<string>): Question | undefined {
  const { conditions } = partsOfLine(table, i)
  // (what is inside a group before the group: a refusal names the first that reads what may not be seen)
  const pieces = conditions.flatMap((at) => piecesIn(literalAt(table, at), at).toReversed())
  const isUnseen = (node: unknown) => piecesIn(node, '').some((one) => unseen.has(markOf(one.node)))
  const list: (readonly unknown[])[] = []
  const ask = (clause: readonly unknown[]): number => list.push(clause) + 1 // (behind the action and the guard)
  const asked: Asked[] = []
  for (const { at, node } of pieces) {
    if (isUnsaid(node) || isUnseen(node)) continue
    const [is, isNot] = [clausesOf(node), clausesOf(oppositeOf(node))]
    if (is !== undefined && isNot !== undefined) asked.push({ at, is: is.map(ask), isNot: isNot.map(ask) })
  }
  const hidden = pieces.filter(({ node }) => isUnseen(node)).map(({ at }) => at)
  if (asked.length === 0) return hidden.length === 0 ? undefined : { asked, hidden, conditions, tables: {} }
  const inputs = inputsIn(table)
  const read = new Set(inputsOf(inputs, list))
  const tableOf = (when: When) => ({
    hit: 'PRIORITY',
    inputs: [...inputs].filter(([name]) => read.has(name)).map(([name, value]) => ({ name, value })),
    outputs: [{ name: 'effect', values: ['deny', 'allow'] }],
    default: { effect: 'deny' },
    rows: [{ key: 'line', when: { all: [{ field: '$request.action', eq: action }, GUARDS[when], ...list.map((clause) => ({ any: [...clause, GUARDS[when]] }))] }, then: { effect: 'allow' } }],
  })
  return { asked, hidden, conditions, tables: { before: tableOf('before'), ...(isChange(action) ? { after: tableOf('after') } : {}) } }
}

const placeOf = (pointer: string): number => Number(/^\/rows\/0\/when\/all\/(\d+)(?:\/|$)/.exec(pointer)?.[1] ?? Number.NaN)

/** What one answer says of each condition, by its place. */
function onOne({ asked, hidden, conditions }: Question, answer: PermissionAnswer | undefined): ReadonlyMap<string, So> {
  const said = new Map<string, So>(hidden.map((at) => [at, 'hidden']))
  const failed = answer?.near === undefined ? undefined : new Set(answer.near.failed.map(placeOf))
  const holds = (places: readonly number[]) => failed !== undefined && !places.some((one) => failed.has(one))
  // (an answer that names no line has not judged it)
  if (answer !== undefined) for (const { at, is, isNot } of asked) said.set(at, holds(is) ? 'yes' : holds(isNot) ? 'no' : 'unknown')
  const all = conditions.map((at) => said.get(at))
  const whole = all.includes('no') ? 'no' : all.includes('hidden') ? 'hidden' : all.includes(undefined) ? undefined : all.includes('unknown') ? 'unknown' : 'yes'
  if (whole !== undefined) said.set(WHOLE, whole)
  return said
}

/** What the answers say of each condition, by its place: of a change nothing is said before both are there. */
export function soOf(question: Question, answers: Readonly<Partial<Record<When, PermissionAnswer | undefined>>>): ReadonlyMap<string, So> {
  const first = onOne(question, answers.before)
  if (question.tables.after === undefined) return first
  if (answers.after?.effect === 'allow') return first // (the change writes nothing, and there is one record alone)
  const then = onOne(question, answers.after)
  return new Map(
    [...first].flatMap(([at, was]): (readonly [string, So])[] => {
      const will = then.get(at)
      if (will === undefined) return []
      return [[at, was === will ? was : was === 'yes' && will === 'no' ? 'before' : was === 'no' && will === 'yes' ? 'after' : was === 'hidden' || will === 'hidden' ? 'hidden' : 'unknown']]
    }),
  )
}

/** The mark of the condition that a refusal names (`not_shown`, `list_not_shown`), the smallest one that was asked there. */
export function unseenIn({ asked }: Question, table: unknown, pointer: string): string | undefined {
  const at = asked.find(({ is, isNot }) => [...is, ...isNot].includes(placeOf(pointer)))?.at
  return at === undefined ? undefined : markOf(literalAt(table, at))
}
