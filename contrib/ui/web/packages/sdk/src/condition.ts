// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { calculate, integer, numeric, type Decimal } from './expression.ts'
import { isRecord, pointer } from './json.ts'

export interface ReadSite {
  readonly pointer: string
  readonly name: string
  readonly role: 'field' | 'ref' | 'direct'
}

type Sample = ReadonlyMap<string, Value>
type Value = Decimal | null | 'error'
type Term = (sample: Sample) => Value
type Truth = 'true' | 'false' | 'unknown'
type Predicate = (sample: Sample) => Truth
type Visit = (site: ReadSite) => void

// Only the arithmetic grammar shared with the numeric editor. No lookups or IO.
function term(node: unknown, path: string, visit: Visit, depth: number): Term {
  if (depth > 24) throw new RangeError()
  if (node === null) return () => null
  if (!isRecord(node)) {
    const value = numeric(node, path, 'definition')
    return () => value
  }
  if (Object.keys(node).length !== 1) throw new SyntaxError()
  if (typeof node.ref === 'string') return source(node.ref, path + '/ref', 'ref', visit)
  const op = Object.keys(node)[0]
  if (op !== '+' && op !== '-' && op !== '*' && op !== '/') throw new SyntaxError()
  const args = node[op]
  if (!Array.isArray(args) || args.length !== 2) throw new SyntaxError()
  const a = term(args[0], path + pointer(op, '0'), visit, depth + 1)
  const b = term(args[1], path + pointer(op, '1'), visit, depth + 1)
  return sample => {
    const x = a(sample)
    const y = b(sample)
    if (x === 'error' || y === 'error' || (op === '/' && y?.n === 0n)) return 'error'
    if (x === null || y === null) return null
    try {
      return calculate(op, x, y, path)
    } catch {
      return 'error'
    }
  }
}

function source(name: string, path: string, role: ReadSite['role'], visit: Visit): Term {
  if (!/^\$(?:steps\.[a-z][a-z0-9_]*|input)\.[a-z][a-z0-9_]*$/.test(name)) throw new SyntaxError()
  visit({ pointer: path, name, role })
  return sample => {
    const value = sample.get(name)
    if (value === undefined) throw new SyntaxError()
    return value
  }
}

function predicate(node: unknown, path: string, visit: Visit, depth = 0): Predicate {
  if (depth > 24 || !isRecord(node)) throw new SyntaxError()
  const keys = Object.keys(node)
  if (keys.length === 1) {
    const group = keys[0]
    if (group === 'not') {
      const sub = predicate(node.not, path + '/not', visit, depth + 1)
      return sample => {
        const result = sub(sample)
        return result === 'unknown' ? result : result === 'true' ? 'false' : 'true'
      }
    }
    if (group !== 'all' && group !== 'any') throw new SyntaxError()
    const items = node[group]
    if (!Array.isArray(items) || items.length === 0) throw new SyntaxError()
    const children = items.map((child: unknown, i) => predicate(child, path + pointer(group, String(i)), visit, depth + 1))
    return sample => {
      const values = children.map(child => child(sample))
      const decisive = group === 'all' ? 'false' : 'true'
      if (values.includes(decisive)) return decisive
      return values.includes('unknown') ? 'unknown' : group === 'all' ? 'true' : 'false'
    }
  }
  const op = keys.find(key => key !== 'field')
  if (keys.length !== 2 || typeof node.field !== 'string' || !op || !['eq', 'ne', 'gt', 'lt', 'gte', 'lte'].includes(op)) throw new SyntaxError()
  const left = source(node.field, path + '/field', 'field', visit)
  const right = term(node[op], path + pointer(op), visit, depth)
  const literalNull = node[op] === null
  if (literalNull && op !== 'eq' && op !== 'ne') throw new SyntaxError()
  return sample => {
    const x = left(sample)
    const y = right(sample)
    if (x === 'error' || y === 'error') return 'unknown'
    if (literalNull) return (x === null) === (op === 'eq') ? 'true' : 'false'
    if (x === null || y === null) return 'unknown'
    const a = x.n * 10n ** BigInt(y.scale)
    const b = y.n * 10n ** BigInt(x.scale)
    const yes = { eq: a === b, ne: a !== b, gt: a > b, lt: a < b, gte: a >= b, lte: a <= b }
    return yes[op as keyof typeof yes] ? 'true' : 'false'
  }
}

/** Local numeric sample only. A missing or malformed sample is distinct from a valid unknown result.
 * Constant arithmetic inputs of a policy are evaluated from the draft and cannot be overridden. */
export function inspectCondition(when: unknown, inputs?: unknown) {
  try {
    const reads: ReadSite[] = []
    const test = predicate(when, '', site => { reads.push(site) })
    const names = [...new Set(reads.map(site => site.name))]
    const fixed = new Map<string, Value>()
    const integers = new Set<string>()
    if (inputs !== undefined) {
      if (!Array.isArray(inputs)) return
      const declared = new Set<string>()
      for (const input of inputs) {
        if (!isRecord(input) || typeof input.name !== 'string') return
        const name = '$input.' + input.name
        if (declared.has(name)) return
        declared.add(name)
        if (!names.includes(name)) continue
        if (Object.keys(input).length !== 2) return
        if (Object.hasOwn(input, 'value')) {
          fixed.set(name, term(input.value, '', () => { throw new SyntaxError() }, 0)(new Map()))
        } else if (input.type === 'int') integers.add(name)
        else if (input.type !== 'decimal') return
      }
      if (names.some(name => !declared.has(name))) return
    }
    return {
      reads, sources: names.filter(name => !fixed.has(name)),
      trySample(sample: Readonly<Record<string, unknown>>): Truth | 'invalid' {
        try {
          const values = new Map(fixed)
          for (const name of names) {
            if (values.has(name)) continue
            if (!Object.hasOwn(sample, name)) return 'invalid'
            const raw = sample[name]
            const value = raw === null ? null : numeric(raw, name, 'sample')
            if (inputs !== undefined && (value === null || (integers.has(name) && (!integer(value) || value.fractionalLiteral)))) return 'invalid'
            values.set(name, value)
          }
          return test(values)
        } catch {
          return 'invalid'
        }
      },
    }
  } catch {
    return
  }
}

// A Flow value has a direct reference shorthand. Inside terms, only a ref reads a source.
export function flowValue(value: unknown, path: string, visit: Visit) {
  if (typeof value === 'string') {
    if (value.startsWith('$')) source(value, path, 'direct', visit)
    return
  }
  if (typeof value === 'boolean' || (isRecord(value) && Object.keys(value).length === 1 && Object.hasOwn(value, 'literal'))) return
  term(value, path, visit, 0)
}
