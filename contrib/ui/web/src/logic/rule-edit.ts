// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A value of a rule that is changed where it is read. The words (words.ts) say where each literal is; here it is put in the place of the one that was there, and
// nothing else of the table is touched. What is typed is read as a form reads it (form.ts), and a literal keeps its kind: a number stays one, and a text a text.
import { t } from '../i18n'
import { type FieldProblem, canonicalJson, parseJson } from '../sdk'
import { numberText } from './fields'
import { type Held, faultOf, read, slotOf, valuesOf } from './form'
import { type Phrase, type RowWords, type Spot, type TableWords, inputsIn, inputsOf, isObject, rowsIn } from './words'

const stepsOf = (at: string): readonly string[] => at.split('/').slice(1).map((step) => step.replaceAll('~1', '/').replaceAll('~0', '~'))

/** What is at a place; undefined where there is nothing. */
export const literalAt = (table: unknown, at: string): unknown => stepsOf(at).reduce<unknown>((node, step) => (typeof node === 'object' && node !== null && Object.hasOwn(node, step) ? (node as Readonly<Record<string, unknown>>)[step] : undefined), table)

/** The table with another value at a place, and the rest of it as it was; undefined takes the member away. A place that is not there changes nothing. */
export function putAt(table: unknown, at: string, value: unknown): unknown {
  const put = (node: unknown, [step, ...more]: readonly string[]): unknown => {
    if (step === undefined) return value
    if (Array.isArray(node)) return Object.hasOwn(node, step) ? node.map((one: unknown, i) => (String(i) === step ? put(one, more) : one)) : node
    if (!isObject(node) || (more.length > 0 && !Object.hasOwn(node, step))) return node
    const next = put(node[step], more)
    return next === undefined ? Object.fromEntries(Object.entries(node).filter(([name]) => name !== step)) : { ...node, [step]: next }
  }
  return put(table, stepsOf(at))
}

export const sameTable = (a: unknown, b: unknown): boolean => canonicalJson(a ?? null) === canonicalJson(b ?? null)

// ---- What a box holds of a literal, and the literal it makes

const SPAN = { h: 3_600_000, m: 60_000, s: 1000 } as const
/** The milliseconds of a length of time of the grammar, `-72h`, without its sign. */
const spanOf = (text: string): number => [...text.matchAll(/(\d+)([hms])/g)].reduce((sum, [, n, unit]) => sum + Number(n) * SPAN[unit as keyof typeof SPAN], 0)

const slotFor = ({ is, type }: Spot) => slotOf({ name: 'value', type: is === 'number' ? (type === 'int' ? 'int' : 'decimal') : is === 'date' || is === 'time' ? is : 'string' })

/** What the box of a literal holds at first. */
export function heldOf(spot: Spot, literal: unknown): string {
  if (spot.is === 'span') return String(spanOf(String(literal)))
  if (spot.is === 'seconds') return String(Number(literal) * SPAN.s)
  if (typeof literal === 'string' && spot.is !== 'date' && spot.is !== 'time') return literal
  if (typeof literal !== 'string') return JSON.stringify(literal)
  const held: Held | undefined = valuesOf([{ ...slotFor(spot), begins: literal }])['value']
  return typeof held === 'string' ? held : ''
}

/** What is typed, as the literal it makes, or what is wrong with it. Left as it was, it is the literal that was there. */
export function taken(spot: Spot, held: string, literal: unknown): { readonly value: unknown } | { readonly fault: string } {
  const first = heldOf(spot, literal)
  if (held === first) return { value: literal }
  if (spot.is === 'yes') return { value: held === 'true' }
  if (spot.is === 'choice' || spot.is === 'who' || spot.is === 'record') return { value: held }
  if (spot.is === 'span' || spot.is === 'seconds') {
    const ms = /^\d+$/.test(held) ? Number(held) : Number.NaN
    if (!Number.isSafeInteger(ms) || ms % SPAN.s !== 0 || (spot.is === 'span' && ms === 0)) return { fault: t('edit.fault-span') }
    if (spot.is === 'seconds') return { value: ms / SPAN.s }
    const [h, m, s] = [Math.floor(ms / SPAN.h), Math.floor((ms % SPAN.h) / SPAN.m), (ms % SPAN.m) / SPAN.s]
    return { value: `${/^[+-]/.exec(String(literal))?.[0] ?? ''}${h > 0 ? `${String(h)}h` : ''}${m > 0 ? `${String(m)}m` : ''}${s > 0 ? `${String(s)}s` : ''}` }
  }
  const slot = slotFor(spot)
  const fault = held === '' ? t('check.required') : faultOf(slot, held, first)
  if (fault !== undefined) return { fault }
  if (spot.is !== 'number') return { value: spot.is === 'text' ? held : read(slot, held).value }
  try {
    // (by its digits, whatever the type of the field is: a number of JavaScript would not hold them all)
    return { value: parseJson(String(read(slotOf({ name: 'value', type: 'decimal' }), held).value)) }
  } catch {
    return { fault: t('check.json-number') }
  }
}

// ---- What a place belongs to

export const rowAt = (i: number): string => `/rows/${String(i)}`
/** The name of the input that a place is in. */
function inputAt(table: unknown, at: string): string | undefined {
  const [list, i = ''] = stepsOf(at)
  const name = list === 'inputs' ? literalAt(table, `/inputs/${i}/name`) : undefined
  return typeof name === 'string' ? name : undefined
}
/** The keys of the lines that a place says something in: its own, or those of every line that reads the input it is in. */
export function linesAt(table: unknown, at: string): readonly string[] {
  const input = inputAt(table, at)
  const inputs = inputsIn(table)
  if (input === undefined) return rowsIn(table).filter((_, i) => at === rowAt(i) || at.startsWith(`${rowAt(i)}/`)).map((row) => String(row['key']))
  return rowsIn(table).filter((row) => inputsOf(inputs, row).includes(input)).map((row) => String(row['key']))
}

/** The literals a sentence, or what stands under it, can be changed in. */
export const spotsIn = (phrases: readonly Phrase[]): readonly Spot[] => phrases.flat().flatMap((part) => (typeof part === 'string' || part.kind === 'input' || part.spot === undefined ? [] : [part.spot]))
export const spotsOf = ({ words, notes }: RowWords): readonly Spot[] => spotsIn([words, ...notes.map((note) => note.words)])

/** The lines that say another thing than in the table it began with, themselves or through what they read. */
export function changedLines(before: unknown, now: unknown): ReadonlySet<string> {
  const said = (table: unknown) => {
    const inputs = inputsIn(table)
    return new Map(rowsIn(table).map((row) => [String(row['key']), canonicalJson([row, inputsOf(inputs, row).map((name) => inputs.get(name) ?? null)])]))
  }
  const was = said(before)
  return new Set([...said(now)].filter(([key, text]) => was.get(key) !== text).map(([key]) => key))
}

/** The digits of a text with no mark between its thousands, "over 1,000" as "over 1000". */
const unmarked = (text: string): string => text.replace(/(\d)[.,' \u00a0\u202f](?=\d{3}(?!\d))/g, '$1')
/** The number that a name still says after it was changed in its line: a name is never changed with it. */
export function stillSaid(name: string, spots: readonly Spot[], before: unknown, now: unknown): string | undefined {
  for (const { at, is } of spots) {
    const [was, will] = [literalAt(before, at), literalAt(now, at)]
    if (is !== 'number' || was === undefined || sameTable(was, will)) continue
    const digits = JSON.stringify(was)
    if (new RegExp(`(?<![\\d.,])${digits.replaceAll('.', '[.,]')}(?![\\d]|[.,]\\d)`).test(unmarked(name))) return numberText(digits)
  }
  return undefined
}

// ---- What the service found

/** A fault of the table, in the service's words, with the line and the value it is of. */
export interface Found {
  readonly detail: string
  /** The key of the line. */
  readonly line?: string | undefined
  /** The place of the value, when it is of one that can be changed. */
  readonly spot?: string | undefined
}

/** The faults that a refusal names in the table, each at the longest place there is on the page: a value, else its line. `rest` are those of anything else. */
export function foundIn(errors: readonly FieldProblem[], table: unknown, { rows }: TableWords): { readonly found: readonly Found[]; readonly rest: readonly string[] } {
  const spots = rows.flatMap(spotsOf)
  const isIn = (at: string, place: string) => at === place || at.startsWith(`${place}/`)
  const of = errors.map(({ field = '', detail }) => ({ detail, at: isIn(field, '/table') ? field.slice('/table'.length) : undefined }))
  return {
    found: of.flatMap(({ detail, at }) => {
      if (at === undefined) return []
      const over = spots.filter((spot) => isIn(at, spot.at)).toSorted((a, b) => b.at.length - a.at.length)
      const under = [...new Set(spots.filter((spot) => isIn(spot.at, at)).map((spot) => spot.at))]
      const spot = over[0]?.at ?? (under.length === 1 && literalAt(table, at) !== undefined && !/^\/rows\/\d+$/.test(at) ? under[0] : undefined)
      return [{ detail, line: linesAt(table, spot ?? at)[0], spot }]
    }),
    rest: of.filter(({ at }) => at === undefined).map(({ detail }) => detail),
  }
}
