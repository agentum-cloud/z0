// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is different between two JSON values, exactly: each place that is not the same, in the document's own words, with the value it has now and the one it
// would have. Sentences help a person to read a change and may say two values with one word; this list hides nothing, because the two are made of it: put on
// the first value, it gives the second.
import { canonicalJson } from '../sdk'
import { reveal } from './looks'
import { isObject } from './words'

/** One step to a place: the name of a member, the key of a record in a list that goes by keys, or a place in any other list. */
type Step = string | number
export interface Leaf {
  readonly at: readonly Step[]
  /** The value now, and the one it would be; one of them is absent where there is nothing. */
  readonly before?: unknown
  readonly after?: unknown
  /** The two are the keys of a list, which stand in another order. */
  readonly order?: true
  /** The new value is one that nobody may see again. */
  readonly sealed?: true
  /** Whether there is a value now is not told. */
  readonly unsure?: true
}

/** The lists whose records go by a name of their own, and the member that has it. */
const KEYED: Readonly<Record<string, string>> = { rows: 'key', inputs: 'name', steps: 'stepId' }

const own = (value: Readonly<Record<string, unknown>>, name: string): unknown => (Object.hasOwn(value, name) ? value[name] : undefined)
const both = (a: Iterable<string>, b: Iterable<string>): readonly string[] => [...new Set([...a, ...b])]

/** The records of a list by their keys; undefined when one has none, or two have the same. */
function byKey(list: readonly unknown[], at: readonly Step[]): ReadonlyMap<string, unknown> | undefined {
  const name = own(KEYED, String(at.at(-1)))
  if (typeof name !== 'string') return undefined
  const keys = list.map((one) => (isObject(one) ? own(one, name) : undefined))
  return keys.every((key) => typeof key === 'string') && new Set(keys).size === keys.length ? new Map(keys.map((key, i) => [key, list[i]])) : undefined
}

export function exactly(before: unknown, after: unknown, at: readonly Step[] = []): readonly Leaf[] {
  if (isObject(before) && isObject(after)) return both(Object.keys(before), Object.keys(after)).flatMap((name) => exactly(own(before, name), own(after, name), [...at, name]))
  if (Array.isArray(before) && Array.isArray(after)) {
    const [was, will] = [byKey(before, at), byKey(after, at)]
    if (was === undefined || will === undefined) return Array.from({ length: Math.max(before.length, after.length) }, (_, i) => exactly(before[i], after[i], [...at, i])).flat()
    const keys = both(was.keys(), will.keys())
    const [now, then] = [keys.filter((key) => will.has(key)), [...will.keys()]]
    return [...keys.flatMap((key) => exactly(was.get(key), will.get(key), [...at, key])), ...(canonicalJson(now) === canonicalJson(then) ? [] : [{ at, before: [...was.keys()], after: then, order: true as const }])]
  }
  return canonicalJson(before) === canonicalJson(after) ? [] : [{ at, before, after }]
}

/** A value of a `json` field once a merge patch (RFC 7396) is put on it, which is what an edit does to one. */
export function patched(before: unknown, patch: unknown): unknown {
  if (!isObject(patch)) return patch
  const was = isObject(before) ? before : {}
  return Object.fromEntries(both(Object.keys(was), Object.keys(patch)).flatMap((name) => (!Object.hasOwn(patch, name) ? [[name, was[name]]] : patch[name] === null ? [] : [[name, patched(own(was, name), patch[name])]])))
}

const escaped = (char: string): string => char.replace(/[^]/g, (unit) => `\\u${unit.charCodeAt(0).toString(16).padStart(4, '0')}`)

/** A value as its JSON, with room between its parts and what nobody would see as an escape: read as JSON, it is the value again. */
export function textOfValue(value: unknown): string {
  const text = reveal(canonicalJson(value).replace(/("(?:[^"\\]|\\.)*")|([,:])/g, (_, said?: string, mark = '') => said ?? `${String(mark)} `), escaped)
  return text === text.normalize('NFC') ? text : text.replace(/\P{ASCII}/gu, escaped)
}

/** A place as a person writes it: `when.all[1].gt`. */
export const textOfPlace = (at: readonly Step[]): string => at.map((step, i) => (typeof step === 'number' ? `[${String(step)}]` : /^[\w$-]+$/.test(step) ? `${i === 0 ? '' : '.'}${step}` : `[${textOfValue(step)}]`)).join('')
