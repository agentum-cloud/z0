// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { calculate, numeric, text } from './expression.ts'
import { isRecord, parseJson } from './json.ts'

export interface ComputeStep {
  readonly stepId: string
  readonly compute: Readonly<Record<string, unknown>>
  readonly when?: unknown
  readonly end?: unknown
}

interface Source {
  readonly field: string
  readonly kind: string
  readonly list?: string | undefined
  readonly among?: readonly string[] | undefined
}

export interface ComputeCell extends Source {
  readonly name: string
  /** JSON text (including quotes on strings), or unknown, hidden or error. */
  readonly result: string
}

const number = (value: unknown) => numeric(value, '', 'sample')
const scalar = (value: unknown): string => {
  if (value === null) return 'null'
  if (typeof value === 'boolean') return 'bool'
  if (typeof value === 'string') return 'string'
  return numeric(value, '', 'definition').scale === 0 ? 'int' : 'decimal'
}

type Answer = Omit<ComputeCell, 'field' | 'name'>
const invalid: Answer = { kind: '', result: 'error' }
const missing: Answer = { kind: '', result: 'hidden' }
const numbers = ['int', 'decimal']
const strings = ['string', 'email']
const kinds = new Map<string, readonly string[][]>([
  ...['+', '-', '*', '/', 'round', 'min', 'max'].map(op => [op, [numbers, numbers]] as const),
  ['abs', [numbers]], ['length', [strings]], ['trim', [strings]], ['fold', [strings]],
  ['concat', [strings, strings]], ['split_part', [strings, strings, numbers]], ['date', [['time'], strings]],
])

// A local sample cannot predict the instant of a run or the app's search fold.
function apply(op: string, [a, b, c]: readonly unknown[]): string {
  if (op === '/' && b !== null && number(b).n === 0n) return 'error'
  if (op === 'split_part' && (b === '' || (c !== null && (number(c).scale !== 0 || number(c).n < 1n || number(c).n > 2147483647n)))) return 'error'
  if (op === 'date' && b !== null) {
    if (typeof b !== 'string' || b === 'Local' || /^[+-]/.test(b)) return 'error'
    const day = new Intl.DateTimeFormat('sv-SE', { timeZone: b, dateStyle: 'short' })
    return a === null ? 'null' : typeof a === 'string' ? JSON.stringify(day.format(new Date(a))) : 'error'
  }
  if (a === null || b === null || c === null) return 'null'
  if (typeof a === 'string') {
    const size = (s: string) => Array.from(s).length
    switch (op) {
      case 'fold': return 'unknown'
      case 'trim': return JSON.stringify(a.replace(/^ +| +$/g, ''))
      case 'concat': {
        if (typeof b !== 'string') return 'error'
        const joined = a + b
        return size(joined) > 4000 ? 'error' : JSON.stringify(joined)
      }
      case 'split_part': return typeof b === 'string' ? JSON.stringify(a.split(b)[Number(c) - 1] ?? '') : 'error'
      case 'length': return String(size(a))
      default: return 'error'
    }
  }
  switch (op) {
    case 'abs': return text(number(a)).replace(/^-/, '')
    case '+': case '-': case '*': case '/': case 'round': case 'min': case 'max':
      return text(calculate(op, number(a), number(b), ''))
    default: return 'error'
  }
}

function call(op: string, args: readonly Answer[]): Answer {
  const types = kinds.get(op)
  if (!types || args.length !== types.length) return invalid
  if (args.some(a => !a.kind && a.result === 'hidden')) return missing
  if (args.some(({ kind }, i) => kind !== 'null' && !types[i]?.includes(kind))) return invalid
  const kind = op === 'date' ? 'date' : ['concat', 'trim', 'fold', 'split_part'].includes(op) ? 'string'
    : 'decimal'
  const results = args.map(a => a.result)
  if (results.includes('hidden')) return { kind, result: 'hidden' }
  if (results.includes('error')) return { kind, result: 'error' }
  if (results.includes('unknown')) return { kind, result: 'unknown' }
  try {
    return { kind, result: apply(op, results.map(parseJson)) }
  } catch {
    return { kind, result: 'error' }
  }
}

/** Inspect each cell against the same pre-step scope. An empty kind means the source or expression is not understood. */
export function computeFields(step: ComputeStep, scope: readonly Source[], sample: Readonly<Record<string, unknown>> = {}): readonly ComputeCell[] {
  const sources = new Map(scope.map(one => [one.field, one]))
  function read(value: unknown, depth: number): Answer {
    if (depth > 17) return invalid
    const direct = !depth && typeof value === 'string' && value.startsWith('$')
    if (!direct && !isRecord(value)) {
      if (typeof value === 'string' && (value.includes('\0') || /[\p{Cs}]/u.test(value) || new TextEncoder().encode(value).length > 1024)) return invalid
      return { kind: scalar(value), result: JSON.stringify(value) }
    }
    const [[op, arg] = [], more] = direct ? [['ref', value]] : Object.entries(value)
    if (!op || more) return invalid
    if (op === 'literal' && !depth && !isRecord(arg)) return read(arg, 1)
    if (op === 'ref' && typeof arg === 'string') {
      const source = sources.get(arg)
      if (!source || arg.startsWith('$steps.' + step.stepId + '.')) return missing
      const { kind, among, list } = source
      if (kind === 'json' || kind === 'file') return invalid
      const present = Object.hasOwn(sample, arg)
      const result = present && sample[arg] === undefined ? 'hidden' : kind === 'null' ? 'null' : present ? JSON.stringify(sample[arg]) : 'unknown'
      return { kind, among, list, result }
    }
    if (op === 'now' && typeof arg === 'string' && /^[+-]?(?:\d{1,10}[hms])+$/.test(arg)) {
      let seconds = 0
      for (const [, n, unit] of arg.matchAll(/(\d+)([hms])/g)) seconds += Number(n) * (unit === 'h' ? 3600 : unit === 'm' ? 60 : 1)
      if (seconds <= 10 * 365 * 86400) return { kind: 'time', result: 'unknown' }
    }
    if (!Array.isArray(arg) || (op === 'round' && (!Number.isInteger(arg[1]) || arg[1] < 0 || arg[1] > 12))) return invalid
    const args = arg.map((one: unknown) => read(one, depth + 1))
    if (op === 'date' && typeof arg[0] === 'string' && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)$/.test(arg[0]) && Number.isFinite(Date.parse(arg[0]))) {
      args[0] = { kind: 'time', result: JSON.stringify(arg[0]) }
    }
    return call(op, args)
  }
  return Object.entries(step.compute).map(([name, value]) => {
    let answer: Answer
    try { answer = read(value, 0) } catch { answer = invalid }
    return { ...answer, name, field: '$steps.' + step.stepId + '.' + name }
  })
}
