// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Whether each condition of a line is so, for one request on one record. The service says it, in one answer: it is asked of a table with a single line that allows when
// all of a list hold, each condition and each group by itself, and `near.failed` names those that do not. Nothing is worked out here.
//
// Two things make the list longer than the conditions. A condition on whoever asks that is not so would leave no line near at all, so each stands in an `any` beside a
// comparison that never holds. And one that cannot be told fails as one that is not so does, so its opposite is asked too: it is not so where that holds. The whole of
// the line is what its conditions are together, as the service judges a line: not so where one of them is not, and else not to be told where one cannot.
import type { PermissionAnswer } from '../sdk'
import { isUnsaid, levels, oppositeOf, partsOfLine, piecesIn, literalAt } from './rule-edit'
import { inputsIn, inputsOf, isObject } from './words'

/** `hidden`: it reads something that whoever tries it may not see. */
export type So = 'yes' | 'no' | 'unknown' | 'hidden'
/** All the conditions of the line together. */
export const WHOLE = ''

const NEVER = { field: '$request.at', gt: { now: '1h' } }
const membersOf = (node: unknown, word: 'all' | 'any'): readonly unknown[] | undefined => (isObject(node) && Object.keys(node).length === 1 && Array.isArray(node[word]) ? (node[word] as unknown[]) : undefined)
const orNever = (node: unknown): unknown => ({ any: [...(membersOf(node, 'any') ?? [node]), NEVER] })
/** How deep the condition of a line may nest at all, where it is the only one (docs/policy-reference.md). */
const DEEPEST = 4

interface Asked {
  readonly at: string
  /** The places in the list of what is asked of it, and of its opposite. */
  readonly is: number
  readonly isNot: readonly number[]
}
export interface Question {
  readonly table: Readonly<Record<string, unknown>>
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
  const list: unknown[] = [{ field: '$request.action', eq: action }, NEVER]
  const ask = (node: unknown): number => list.push(orNever(node)) - 1
  const fits = (node: unknown) => 1 + levels(orNever(node)) <= DEEPEST
  const asked: Asked[] = []
  for (const { at, node } of pieces) {
    if (isUnsaid(node) || isUnseen(node) || !fits(node)) continue
    const opposite = oppositeOf(node)
    const isNot = membersOf(opposite, 'all') ?? [opposite]
    asked.push({ at, is: ask(node), isNot: isNot.every(fits) ? isNot.map(ask) : [] })
  }
  const hidden = pieces.filter(({ node }) => isUnseen(node)).map(({ at }) => at)
  if (asked.length === 0) return undefined
  const inputs = inputsIn(table)
  const read = new Set(inputsOf(inputs, list))
  return {
    asked,
    hidden,
    conditions,
    table: {
      hit: 'PRIORITY',
      inputs: [...inputs].filter(([name]) => read.has(name)).map(([name, value]) => ({ name, value })),
      outputs: [{ name: 'effect', values: ['deny', 'allow'] }],
      default: { effect: 'deny' },
      rows: [{ key: 'line', when: { all: list }, then: { effect: 'allow' } }],
    },
  }
}

const placeOf = (pointer: string): number => Number(/^\/rows\/0\/when\/all\/(\d+)(?:\/|$)/.exec(pointer)?.[1] ?? Number.NaN)

/** What the answer says of each condition, by its place. */
export function soOf({ asked, hidden, conditions }: Question, answer: PermissionAnswer | undefined): ReadonlyMap<string, So> {
  const said = new Map<string, So>(hidden.map((at) => [at, 'hidden']))
  if (answer?.near === undefined) return said
  const failed = new Set(answer.near.failed.map(placeOf))
  for (const { at, is, isNot } of asked) said.set(at, !failed.has(is) ? 'yes' : isNot.length > 0 && !isNot.some((one) => failed.has(one)) ? 'no' : 'unknown')
  const all = conditions.map((at) => said.get(at))
  const whole = all.includes('no') ? 'no' : all.includes('hidden') ? 'hidden' : all.includes(undefined) ? undefined : all.includes('unknown') ? 'unknown' : 'yes'
  if (whole !== undefined) said.set(WHOLE, whole)
  return said
}

/** The mark of the condition that a refusal names (`not_shown`, `list_not_shown`), the smallest one that was asked there. */
export function unseenIn({ asked }: Question, table: unknown, pointer: string): string | undefined {
  const at = asked.find(({ is, isNot }) => is === placeOf(pointer) || isNot.includes(placeOf(pointer)))?.at
  return at === undefined ? undefined : markOf(literalAt(table, at))
}
