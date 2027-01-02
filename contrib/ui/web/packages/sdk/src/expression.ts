// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { isRecord } from './json.ts'

const operators = ['+', '-', '*', '/', 'min', 'max', 'round'] as const
type Operator = typeof operators[number]

/** This is the arithmetic subset of a numeric result in a FIRST value table. It grants no right to save. */
export interface ExpressionCapability {
  readonly contract: 'expression.v1'
  readonly context: 'decision.first.number'
  readonly revision: string
  readonly operators: readonly string[]
  readonly scale: number
  readonly maxLength: number
}

/** Resolve again from the current decision document after a change of caller or version. */
export function expressionCapability(control: unknown): ExpressionCapability | undefined {
  if (!isRecord(control) || control.method !== 'POST' || control.high_impact === true || typeof control.href !== 'string' ||
    !/\/decisions\/[^/?#]+\/evaluate$/.test(control.href)) return undefined
  const c = control.expression
  if (!isRecord(c) || c.contract !== 'expression.v1' || c.revision !== '1' || c.context !== 'decision.first.number' ||
    c.maxLength !== 1003 || c.scale !== 12) return undefined
  const ops: unknown = c.operators
  if (!Array.isArray(ops) || ops.length !== operators.length || !operators.every(op => ops.includes(op))) return undefined
  return { contract: c.contract, context: c.context, revision: c.revision, operators: [...operators], scale: c.scale, maxLength: c.maxLength }
}

export type NumberPreview = { readonly ok: true; readonly value: string } |
  { readonly ok: false; readonly phase: 'definition' | 'sample' | 'runtime'; readonly code: string; readonly pointer: string }

export type Decimal = { n: bigint; scale: number; fractionalLiteral?: boolean }
type Term = { kind: 'number'; value: Decimal } | { kind: 'ref'; name: string; integer: boolean; at: string } |
  { kind: 'call'; op: Operator; left: Term; right: Term; at: string }

class Fault extends Error {
  constructor(readonly phase: 'definition' | 'sample' | 'runtime', readonly code: string, readonly pointer: string) {
    super(code)
  }
}

function power(scale: number) { return 10n ** BigInt(scale) }

export function text({ n, scale }: Decimal): string {
  const digits = (n < 0n ? -n : n).toString().padStart(scale + 1, '0')
  const body = scale === 0 ? digits : digits.slice(0, -scale) + '.' + digits.slice(-scale)
  return (n < 0n ? '-' : '') + body
}

// The bound applies after *each* operation, even for a product divided down later.
function decimal(n: bigint, scale: number, at: string, phase: Fault['phase'] = 'runtime'): Decimal {
  while (scale > 0 && n % 10n === 0n) {
    n /= 10n
    scale--
  }
  const value = { n, scale }
  if (text(value).length > 1003) throw new Fault(phase, 'too_large', at)
  return value
}

export function numeric(value: unknown, at: string, phase: 'definition' | 'sample'): Decimal {
  // Accept only a JSON number, including one kept by parseJson. Never coerce numeric text.
  if (typeof value !== 'number' && (typeof value !== 'object' || value === null || isRecord(value) || Array.isArray(value))) {
    throw new Fault(phase, 'wrong_type', at)
  }
  const raw = JSON.stringify(value)
  const m = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(raw)
  if (!m) throw new Fault(phase, 'wrong_type', at)
  const fraction = m[3] ?? ''
  const scale = fraction.length - Number(m[4] ?? 0)
  // jsonb retains the fractional scale of literals, including trailing zeros.
  // JSON storage counts digits. The table reader also counts the sign and point.
  const digits = (m[2] ?? '') + fraction
  const places = Math.max(0, scale)
  if (Math.max(1, digits.length - scale) + places > 1000) throw new Fault(phase, 'too_large', at)
  const n = BigInt((m[1] ?? '') + digits) * power(Math.max(0, -scale))
  const bytes = Math.max(n.toString().replace(/^-/, '').length, 1 + places) + Number(n < 0n) + Number(places > 0)
  if (phase === 'definition' && bytes > 1000) throw new Fault(phase, 'too_large', at)
  return { ...decimal(n, places, at, phase), fractionalLiteral: places > 0 }
}

function integer(value: Decimal): boolean {
  return value.scale === 0 && BigInt.asIntN(64, value.n) === value.n
}

export function calculate(op: Operator, a: Decimal, b: Decimal, at: string): Decimal {
  const scale = Math.max(a.scale, b.scale)
  const x = a.n * power(scale - a.scale)
  const y = b.n * power(scale - b.scale)
  switch (op) {
    case '+': return decimal(x + y, scale, at)
    case '-': return decimal(x - y, scale, at)
    case '*': return decimal(a.n * b.n, a.scale + b.scale, at)
    case '/':
      if (y === 0n) throw new Fault('runtime', 'division_by_zero', at)
      return decimal(x * power(12) / y, 12, at)
    case 'min': return x < y ? a : b
    case 'max': return x > y ? a : b
    case 'round': {
      const places = Number(b.n)
      if (a.scale <= places) return a
      const divisor = power(a.scale - places)
      const q = a.n / divisor
      const rest = 2n * ((a.n < 0n ? -a.n : a.n) % divisor)
      const away = rest > divisor || (rest === divisor && q % 2n !== 0n)
      return decimal(away ? q + (a.n < 0n ? -1n : 1n) : q, places, at)
    }
  }
}

/** A pure, local cell trial. Sources come from the displayed version. Samples are keyed by full reference.
 * The server still judges the complete saved version and the caller's permissions. */
export function previewNumber(
  expression: unknown, sources: readonly { readonly ref: string; readonly type: string }[],
  sample: Readonly<Record<string, unknown>>, pointer = '', destination: 'int' | 'decimal' = 'decimal',
): NumberPreview {
  let count = 0
  function parse(node: unknown, at: string, depth: number): Term {
    // table, rows, row and then occupy four levels. Each operation
    // adds an object and an array. The reader rejects level 40.
    if (++count > 327 || depth > 17) throw new Fault('definition', 'too_large', at)
    if (!isRecord(node)) return { kind: 'number', value: numeric(node, at, 'definition') }
    const keys = Object.keys(node)
    const name = keys[0]
    if (!name || keys.length !== 1) throw new Fault('definition', 'wrong_type', at)
    const args = node[name]
    if (name === 'ref') {
      const matches = sources.filter(s => s.ref === args)
      const source = matches[0]
      if (typeof args !== 'string' || !/^\$input\.[a-z][a-z0-9_]*$/.test(args) || !source || matches.length !== 1) {
        throw new Fault('definition', 'unknown_path', at + '/ref')
      }
      if (source.type !== 'int' && source.type !== 'decimal') throw new Fault('definition', 'kind_mismatch', at + '/ref')
      return { kind: 'ref', name: args, integer: source.type === 'int', at: at + '/ref' }
    }
    const op = operators.find(k => k === name)
    if (!op || !Array.isArray(args) || args.length !== 2) throw new Fault('definition', 'wrong_type', at)
    const next = at + '/' + (op === '/' ? '~1' : op)
    const left = parse(args[0], next + '/0', depth + 1)
    const right = parse(args[1], next + '/1', depth + 1)
    if (op === 'round' && (right.kind !== 'number' || right.value.fractionalLiteral || right.value.scale !== 0 || right.value.n < 0n || right.value.n > 12n)) {
      throw new Fault('definition', 'wrong_type', next + '/1')
    }
    return { kind: 'call', op, left, right, at }
  }
  // Whole is a property of the declaration, independent of the particular sample.
  function whole(node: Term): boolean {
    if (node.kind === 'number') return !node.value.fractionalLiteral && node.value.scale === 0
    if (node.kind === 'ref') return node.integer
    return ['+', '-', '*'].includes(node.op) && whole(node.left) && whole(node.right)
  }
  function fold(node: Term): Term {
    if (node.kind !== 'call') return node
    const left = fold(node.left)
    const right = fold(node.right)
    if (node.op === '/' && right.kind === 'number' && right.value.n === 0n) throw new Fault('definition', 'division_by_zero', node.at)
    if (left.kind !== 'number' || right.kind !== 'number') return { ...node, left, right }
    try {
      return { kind: 'number', value: calculate(node.op, left.value, right.value, node.at) }
    } catch (e) {
      if (e instanceof Fault) throw new Fault('definition', e.code, e.pointer)
      throw e
    }
  }
  function run(node: Term): Decimal {
    if (node.kind === 'number') return node.value
    if (node.kind === 'call') return calculate(node.op, run(node.left), run(node.right), node.at)
    if (!Object.hasOwn(sample, node.name)) throw new Fault('sample', 'missing_input', node.at)
    const value = numeric(sample[node.name], node.at, 'sample')
    if (node.integer && (value.fractionalLiteral || !integer(value))) throw new Fault('sample', 'wrong_type', node.at)
    return value
  }
  try {
    const tree = parse(expression, pointer, 0)
    if (destination === 'int' && !whole(tree)) throw new Fault('definition', 'wrong_type', pointer)
    const value = run(fold(tree))
    if (destination === 'int' && !integer(value)) throw new Fault('runtime', 'wrong_type', pointer)
    return { ok: true, value: text(value) }
  } catch (e) {
    if (!(e instanceof Fault)) throw e
    return { ok: false, phase: e.phase, code: e.code, pointer: e.pointer }
  }
}
