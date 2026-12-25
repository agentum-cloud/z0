// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Conditions as a rule may have them, made by a seed, and one that differs from another in one place: the tests of the words, and of what a page shows of a change.
export type Json = Readonly<Record<string, unknown>>
export const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value)

/** Conditions of every shape of the grammar, by a seed, so that a failure can be made again. `more` are comparisons a test adds. */
export function generator(seed: number, more: readonly ((pick: <T>(from: readonly T[]) => T) => Json)[] = []) {
  let state = seed
  const next = (n: number): number => {
    state = (state * 1_103_515_245 + 12_345) % 2_147_483_648
    return state % n
  }
  const pick = <T>(from: readonly T[]): T => from[next(from.length)] as T
  let count = 0
  /** Another number and another text each time, so that each can be looked for. */
  const number = () => 1000 + ++count
  const text = () => `word${String(++count)}`
  const scalar = (): unknown => pick([number, text, () => ({ now: `-${String(1 + next(90))}h` }), () => ({ ref: '$record.text' }), () => ({ '+': [number(), { ref: '$input.n' }] }), () => ({ round: [{ ref: '$input.n' }, 2] }), () => ({ max: [number(), number()] })])()
  const set = (): unknown => pick([() => ({ set: [text(), text()] }), () => ({ union: [{ set: [text()] }, { ref: '$actor.via' }] }), () => ({ ref: '$request.writers' })])()
  const atom = (): Json => {
    if (more.length > 0 && next(3) === 0) return pick(more)(pick)
    const field = pick(['id', 'verdict', 'discount_pct', 'text', '$old.text', '$new.text', '$record.text', '$input.n', '$input.sum', '$request.at', 'created_by', '$request.handler', '$actor.id'])
    return pick([() => ({ field, [pick(['eq', 'ne', 'gt', 'gte', 'lt', 'lte'])]: scalar() }), () => ({ field, [pick(['in', 'not_in'])]: [text(), text(), number()] }), () => ({ field, [pick(['eq', 'ne'])]: null }), () => ({ field: pick(['$request.writers', '$actor.via', 'created_via']), [pick(['intersects', 'subset', 'superset'])]: set() }), () => ({ field: '$request.scopes', [pick(['has', 'lacks'])]: text() })])()
  }
  const condition = (depth: number): Json => (depth === 0 || next(3) === 0 ? atom() : pick([() => ({ all: Array.from({ length: 1 + next(3) }, () => condition(depth - 1)) }), () => ({ any: Array.from({ length: 1 + next(3) }, () => condition(depth - 1)) }), () => ({ not: condition(depth - 1) })])())
  return { condition, next, pick }
}

export const INPUTS = [{ name: 'n', value: { count: { resource: 'staff_member' } } }, { name: 'sum', value: { sum: { resource: 'invoice_line', field: 'amount', where: { field: 'quote_id', eq: { ref: '$record.id' } } } } }]

/** The comparisons of a condition, each with the way to it. */
export function atomsIn(node: unknown, path: readonly (string | number)[] = []): { readonly path: readonly (string | number)[]; readonly atom: Json }[] {
  if (Array.isArray(node)) return node.flatMap((item, i) => atomsIn(item, [...path, i]))
  if (!isObject(node)) return []
  if ('field' in node) return [{ path, atom: node }]
  return Object.entries(node).flatMap(([name, value]) => atomsIn(value, [...path, name]))
}
export function put(node: unknown, [step, ...more]: readonly (string | number)[], value: unknown): unknown {
  if (step === undefined) return value
  if (Array.isArray(node)) return node.map((item, i) => (i === step ? put(item, more, value) : item) as unknown)
  return isObject(node) ? { ...node, [step]: put(node[step], more, value) } : node
}

export const FLIP: Readonly<Record<string, readonly string[]>> = { eq: ['ne'], ne: ['eq'], gt: ['gte', 'lt', 'lte'], gte: ['gt', 'lt', 'lte'], lt: ['gt', 'gte', 'lte'], lte: ['gt', 'gte', 'lt'], in: ['not_in'], not_in: ['in'], has: ['lacks'], lacks: ['has'], intersects: ['subset', 'superset'], subset: ['intersects', 'superset'], superset: ['intersects', 'subset'] }

/** The conditions that are `when` with another comparison, another value or another one of `others` in one place. */
export function neighbours(when: Json, { next }: Pick<ReturnType<typeof generator>, 'next'>, others: (atom: Json) => readonly Json[] = () => []): readonly Json[] {
  const all = atomsIn(when)
  const found = all[next(all.length)]
  if (found === undefined) return []
  const { field, ...rest } = found.atom
  const [op = ''] = Object.keys(rest)
  const right = rest[op]
  const changed = [...(FLIP[op] ?? []).filter((flipped) => right !== null || ['eq', 'ne'].includes(flipped)).map((flipped) => ({ field, [flipped]: right })), ...(typeof right === 'number' ? [{ field, [op]: right + 1 }] : []), ...others(found.atom)]
  return changed.map((atom) => put(when, found.path, atom)).filter(isObject)
}
