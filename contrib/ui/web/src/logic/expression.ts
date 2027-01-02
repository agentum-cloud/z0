// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A formula spells one value. A numeric table narrows the grammar by its capability. Only the SDK computes it.
// Never coerce a JSON number through a JS number to edit, clone or compare it.
import { canonicalJson, keepsNumbers, parseJson, previewNumber, type ExpressionCapability } from '../sdk'
import { type Place, SUMS, isObject, precedence } from './words'

type Json = Readonly<Record<string, unknown>>
type Column = { readonly name: string; readonly type: 'int' | 'decimal' }
export type Source = Column & { readonly ref: string }
export interface Cell extends Column {
  readonly row: string
  readonly pointer: string
  readonly value: unknown
}
export interface Sheet {
  readonly sources: readonly Source[]
  readonly cells: readonly Cell[]
  readonly table: Json
  readonly rows: readonly Json[]
}
export type Samples = Readonly<Record<string, string>>

export const digits = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:e[+-]?\d+)?$/i
export const functions = new Map([['min', 2], ['max', 2], ['round', 2], ['abs', 1], ['trim', 1], ['length', 1], ['concat', 2], ['split_part', 3], ['fold', 1], ['date', 2], ['now', 1]])
export const operatorsFor = (place: Place) => [...Object.keys(SUMS), ...functions.keys()].filter(op => (op !== 'now' || !place.still) && (op !== 'date' || !!place.flow))
const only = (o: Json, keys: readonly string[]) => Object.keys(o).every((key) => keys.includes(key))
const names = (v: unknown): Column[] | undefined => {
  if (!Array.isArray(v)) return
  const list: Column[] = []
  for (const item of v) {
    if (!isObject(item) || !only(item, ['name', 'type'])) return
    const { name, type } = item
    if (typeof name !== 'string' || !/^[a-z][a-z0-9_]*$/.test(name) || (type !== 'int' && type !== 'decimal') || list.some((column) => column.name === name)) return
    list.push({ name, type })
  }
  return list
}

// Preserve operation order even for a+(b+c), since intermediate bounds count.
export function formula(value: unknown, depth = 0, labels?: ReadonlyMap<string, string>, priority = 0): string {
  if (depth > 24) return ''
  if (!isObject(value)) {
    const raw = JSON.stringify(value)
    if (digits.test(raw) && /e/i.test(raw)) {
      const expanded = previewNumber(value, [], {})
      return expanded.ok ? expanded.value : ''
    }
    return digits.test(raw) || typeof value === 'string' || typeof value === 'boolean' || value === null ? raw : ''
  }
  const entries = Object.entries(value)
  const first = entries[0]
  if (entries.length !== 1 || first === undefined) return ''
  const [op, args] = first
  if (op === 'ref' && typeof args === 'string') return labels === undefined ? args : (labels.get(args) ?? '')
  if (op === 'now' && typeof args === 'string') return `now(${JSON.stringify(args)})`
  const binary = precedence(op)
  if (!Array.isArray(args) || args.length !== (binary ? 2 : functions.get(op)) || op === 'now') return ''
  const parts = args.map((arg: unknown, i) => formula(arg, depth + 1, labels, binary && binary + i))
  if (parts.includes('')) return ''
  if (!binary) return `${op}(${parts.join(', ')})`
  const text = parts.join(` ${labels ? SUMS[op] ?? op : op} `)
  return binary < priority ? `(${text})` : text
}

/** Bounded grammar. Offsets count UTF-16 like selectionStart. */
export function parseFormula(text: string, capability?: ExpressionCapability, refs?: ReadonlyMap<string, string>, operators = capability?.operators): { ok: true; value: unknown } | { ok: false; at: number } {
  const token = /\s*("(?:[^"\\]|\\.)*"|\[(?:[^\]\\]|\\.)*\]|\$[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*){1,2}|[a-z_]+|(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?|[()+*/×÷−,-])/y
  const tokens: { value: string; at: number }[] = []
  let index = 0
  const next = () => tokens[index]?.value ?? ''
  const take = (s: string) => {
    if (next() !== s) throw new SyntaxError()
    index++
  }
  const combine = (op: string, a: unknown, b: unknown) => {
    if (operators && !operators.includes(op)) throw new SyntaxError()
    return { [op]: [a, b] }
  }
  const read = (depth: number, priority: number): unknown => {
    if (depth > 24) throw new SyntaxError()
    let value: unknown
    const word = next()
    if (word === '(') {
      take('(')
      value = read(depth + 1, 1)
      take(')')
    } else if (word === '-' && !digits.test(tokens[index + 1]?.value ?? '')) {
      take('-')
      value = combine('-', 0, read(depth + 1, 3))
    } else if (word === '-' || digits.test(word)) {
      if (word === '-') take('-')
      const n = next()
      const literal = (word === '-' ? '-' : '') + n
      if (literal.length > (capability?.maxLength ?? 1003) || !digits.test(literal)) throw new SyntaxError()
      value = parseJson(literal)
      take(n)
    } else if (word.startsWith('$') || word.startsWith('[')) {
      const ref = refs === undefined ? word : refs.get(word)
      if (!ref || (capability && !/^\$input\.[a-z][a-z0-9_]*$/.test(ref)) || (!refs && word.startsWith('['))) throw new SyntaxError()
      value = { ref }
      take(word)
    } else if (!capability && (word.startsWith('"') || ['null', 'true', 'false'].includes(word))) {
      value = parseJson(word)
      take(word)
    } else {
      const arity = functions.get(word)
      if (!arity || (operators && !operators.includes(word))) throw new SyntaxError()
      take(word)
      take('(')
      const args = Array.from({ length: arity }, (_, i) => {
        if (i > 0) take(',')
        return read(depth + 1, 1)
      })
      take(')')
      if (word === 'now' && typeof args[0] !== 'string') throw new SyntaxError()
      value = { [word]: word === 'now' ? args[0] : args }
    }
    while (precedence(next()) >= priority) {
      const op = next()
      take(op)
      // Precedence does not add a group. Counting it would reject the
      // parentheses printed around an already valid right-hand subtree.
      value = combine(op, value, read(depth, precedence(op) + 1))
    }
    return value
  }
  // Reopening prints full decimals and explicit grouping. A 327-node
  // binary tree has at most 164 signed leaves and 163 calls (four
  // punctuation/name tokens each). Allow that spelling within 256 KiB.
  const limit = 256 * 1024
  if (text.length > limit) return { ok: false, at: limit }
  const end = text.trimEnd().length
  while (token.lastIndex < end) {
    const start = token.lastIndex
    const word = token.exec(text)?.[1]
    if (!word || tokens.length === 1024) return { ok: false, at: start }
    tokens.push({ value: word === '×' ? '*' : word === '÷' ? '/' : word === '−' ? '-' : word, at: token.lastIndex - word.length })
  }
  try {
    const value = read(0, 1)
    if (index === tokens.length && formula(value) !== '') return { ok: true, value }
  } catch {
    /* The user keeps the full input, including the unfinished token. */
  }
  return { ok: false, at: tokens[index]?.at ?? end }
}

// Guards are preserved, including the position of every NOT. An unrecognized
// member anywhere in a row closes editing for the whole version.
function knownGuard(node: unknown, sources: readonly Source[], depth = 0): boolean {
  if (!isObject(node) || depth > 24) return false
  const keys = Object.keys(node)
  if (keys.length === 1) {
    if ('not' in node) return knownGuard(node['not'], sources, depth + 1)
    const sub = node['all'] ?? node['any']
    return Array.isArray(sub) && sub.length > 0 && sub.every((item) => knownGuard(item, sources, depth + 1))
  }
  if (keys.length !== 2 || !sources.some(({ ref }) => ref === node['field'])) return false
  const op = keys.find((k) => k !== 'field')
  if (!op || !['eq', 'ne', 'gt', 'gte', 'lt', 'lte'].includes(op)) return false
  const right = node[op]
  return digits.test(JSON.stringify(right)) || (isObject(right) && only(right, ['ref']) && sources.some(({ ref }) => ref === right['ref']))
}

export function numericSheet(table: unknown, capability: ExpressionCapability): Sheet | undefined {
  if (!keepsNumbers || !isObject(table) || !only(table, ['hit', 'inputs', 'outputs', 'rows', 'default']) || table['hit'] !== 'FIRST') return
  const inputs = names(table['inputs'] === undefined ? [] : table['inputs'])
  const outputs = names(table['outputs'])
  if (inputs === undefined || !outputs?.length || !Array.isArray(table['rows'])) return
  const sources = inputs.map((column) => ({ ...column, ref: `$input.${column.name}` }))
  const rows: Json[] = []
  const cells: Cell[] = []
  const namesOfOutputs = outputs.map(({ name }) => name)
  const fallback = table['default']
  if (fallback !== undefined && (!isObject(fallback) || !only(fallback, namesOfOutputs) || !outputs.every(({ name }) => digits.test(JSON.stringify(fallback[name]))))) return
  for (const row of table['rows']) {
    if (
      !isObject(row) ||
      !only(row, ['key', 'title', 'when', 'then']) ||
      typeof row['key'] !== 'string' ||
      !row['key'] ||
      !isObject(row['then']) ||
      !only(row['then'], namesOfOutputs)
    )
      return
    if (row['when'] !== undefined && !knownGuard(row['when'], sources)) return
    for (const output of outputs) {
      const value = row['then'][output.name]
      const parsed = parseFormula(formula(value), capability)
      if (!parsed.ok || canonicalJson(parsed.value) !== canonicalJson(value)) return
      const pointer = `/table/rows/${String(rows.length)}/then/${output.name}`
      const test = previewNumber(value, sources, {}, pointer, output.type)
      if (!test.ok && test.phase === 'definition') return
      cells.push({ ...output, row: row['key'], pointer, value })
    }
    rows.push(row)
  }
  return cells.length === 0 ? undefined : { table, rows, cells, sources }
}

export function changedTable(sheet: Sheet, cell: Cell, value: unknown): Json {
  return {
    ...sheet.table,
    rows: sheet.rows.map((row) => (row['key'] === cell.row && isObject(row['then']) ? { ...row, then: { ...row['then'], [cell.name]: value } } : row)),
  }
}

export function typedSamples(sources: readonly { name: string; ref: string; type: string }[], samples: Samples, capability?: ExpressionCapability) {
  const trial: Record<string, unknown> = {}
  const inputs: Record<string, unknown> = {}
  const invalid = new Set<string>()
  for (const { ref, name, type } of sources) {
    const text = samples[ref]?.trim()
    if (!text) continue
    try {
      const value = parseJson(text)
      const valid = type === 'decimal' || type === 'int'
        ? text.length <= (capability?.maxLength ?? 1003) && digits.test(text) && previewNumber(value, [], {}, '', type).ok
        : typeof value === (type === 'bool' ? 'boolean' : 'string')
      if (!valid && (capability || value !== null)) invalid.add(ref)
      else { inputs[name] = value; trial[ref] = value }
    } catch { invalid.add(ref) }
  }
  return { trial, inputs, invalid }
}

/** A quick change replaces just a numeric leaf. The path of the leaf comes
 * from this tree, never from a string search for the original amount. */
export function quickEdit(value: unknown, labels?: ReadonlyMap<string, string>): readonly { path: string; text: string; replace: (next: string) => string }[] {
  const leaves: { path: string; text: string; replace: (next: string) => string }[] = []
  const visit = (node: unknown, path: string, print: (next: string) => string) => {
    if (typeof node === 'object' && node !== null && 'ref' in node) return
    const raw = formula(node)
    if (digits.test(raw)) {
      leaves.push({ path, text: raw, replace: print })
      return
    }
    if (typeof node !== 'object' || node === null) return
    const member = Object.entries(node)[0]
    if (!member || !Array.isArray(member[1])) return
    const op = member[0]
    const args: readonly unknown[] = member[1]
    const wrap = (a: string, b: string) => print(op.length === 1 ? `(${a} ${op} ${b})` : `${op}(${a}, ${b})`)
    visit(args[0], path + '/left', (next) => wrap(next, formula(args[1], 1, labels, 3)))
    visit(args[1], path + '/right', (next) => wrap(formula(args[0], 1, labels, 3), next))
  }
  visit(value, 'term', (text) => text)
  return leaves
}
