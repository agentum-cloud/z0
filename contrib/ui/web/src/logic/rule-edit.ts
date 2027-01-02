// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A table that is changed by its places, JSON Pointers: a value where it is read, the conditions of a line, the actions it is about, and the lines themselves. Nothing
// else of the table is touched. The words (words.ts) say where each literal is. What is typed is read as a form reads it (form.ts), and a literal keeps its kind: a
// number stays one, and a text a text.
import { t } from '../i18n'
import { type FieldProblem, canonicalJson, parseJson } from '../sdk'
import { numberText } from './fields'
import { type Held, decimalOf, faultOf, read, slotOf, valuesOf as heldIn } from './form'
import { NEUTRAL, OPPOSITE, type Phrase, type RowWords, type Spot, type TableWords, inputsIn, inputsOf, isNeutral, isObject, isWaiting, rowsIn, shape } from './words'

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

const splitAt = (at: string): readonly [holder: string, step: string] => [at.slice(0, at.lastIndexOf('/')), at.slice(at.lastIndexOf('/') + 1)]
const listAt = (table: unknown, at: string): readonly unknown[] => {
  const list = literalAt(table, at)
  return Array.isArray(list) ? list : []
}

/** The table with one more in the list at a place, before the one that is `i`th now. */
export const insertAt = (table: unknown, list: string, i: number, value: unknown): unknown => putAt(table, list, [...listAt(table, list).slice(0, i), value, ...listAt(table, list).slice(i)])

/** The table without what is at a place. A group of conditions that has nothing left in it goes too, and a `not` with what it is over; one with a single member stays as it is. */
export function takeAt(table: unknown, at: string): unknown {
  const [holder, step] = splitAt(at)
  if (step === 'not') return takeAt(table, holder)
  if (!Array.isArray(literalAt(table, holder))) return putAt(table, at, undefined)
  const left = listAt(table, holder).filter((_, i) => String(i) !== step)
  const [group, word] = splitAt(holder)
  return left.length === 0 && (word === 'all' || word === 'any') ? takeAt(table, group) : putAt(table, holder, left)
}

/** The same again, as another object: no object is in two places of a table. */
const again = (value: unknown): unknown => parseJson(JSON.stringify(value))

export const sameTable = (a: unknown, b: unknown): boolean => canonicalJson(a ?? null) === canonicalJson(b ?? null)

// ---- What a box holds of a literal, and the literal it makes

const SPAN = { h: 3_600_000, m: 60_000, s: 1000 } as const
/** The milliseconds of a length of time of the grammar, `-72h`, without its sign. */
const spanOf = (text: string): number => [...text.matchAll(/(\d+)([hms])/g)].reduce((sum, [, n, unit]) => sum + Number(n) * SPAN[unit as keyof typeof SPAN], 0)

/** The largest whole number that a field of one holds. */
const LONGEST = 2n ** 63n - 1n
/** The texts that have a form of their own. */
const FORMS: ReadonlySet<string> = new Set(['email', 'phone', 'url', 'domain', 'ip', 'cidr'])
const slotFor = ({ is, type = '', scale }: Spot) => slotOf({ name: 'value', type: is === 'number' ? (type === 'int' ? 'int' : 'decimal') : is === 'date' || is === 'time' ? is : FORMS.has(type) ? type : 'string', ...(scale === undefined ? {} : { scale }) })

/** What the box of a literal holds at first. */
export function heldOf(spot: Spot, literal: unknown): string {
  if (spot.is === 'span') return String(spanOf(String(literal)))
  if (spot.is === 'seconds') return String(Number(literal) * SPAN.s)
  if (typeof literal === 'string' && spot.is !== 'date' && spot.is !== 'time') return literal
  if (typeof literal !== 'string') return JSON.stringify(literal)
  const held: Held | undefined = heldIn([{ ...slotFor(spot), begins: literal }])['value']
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
  if (slot.kind === 'int') {
    const whole = BigInt(decimalOf(held, true)?.text ?? '0')
    if (BigInt.asIntN(64, whole) !== whole) return { fault: whole < 0n ? t('check.too-small', { min: numberText(String(-LONGEST - 1n)) }) : t('check.too-large', { max: numberText(String(LONGEST)) }) }
  }
  if (spot.is !== 'number') return { value: spot.is === 'text' && slot.field.type === 'string' ? held : read(slot, held).value }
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

/** The lines that say another thing than in the table it began with, themselves or through what they read, and those that are gone. */
export function changedLines(before: unknown, now: unknown): ReadonlySet<string> {
  const said = (table: unknown) => {
    const inputs = inputsIn(table)
    return new Map(rowsIn(table).map((row) => [String(row['key']), canonicalJson([row, inputsOf(inputs, row).map((name) => inputs.get(name) ?? null)])]))
  }
  const [was, will] = [said(before), said(now)]
  return new Set([...[...will].filter(([key, text]) => was.get(key) !== text), ...[...was].filter(([key]) => !will.has(key))].map(([key]) => key))
}

/** The digits of a text with no mark between its thousands, "over 1,000" as "over 1000". */
const unmarked = (text: string): string => text.replace(/(\d)[.,' \u00a0\u202f](?=\d{3}(?!\d))/g, '$1')
/** The number that a name still says after it was changed in its line: one that somebody typed is not changed with it. */
export function stillSaid(name: string, spots: readonly Spot[], before: unknown, now: unknown): string | undefined {
  for (const { at, is } of spots) {
    const [was, will] = [literalAt(before, at), literalAt(now, at)]
    if (is !== 'number' || was === undefined || sameTable(was, will)) continue
    const digits = JSON.stringify(was)
    if (new RegExp(`(?<![\\d.,])${digits.replaceAll('.', '[.,]')}(?![\\d]|[.,]\\d)`).test(unmarked(name))) return numberText(digits)
  }
  return undefined
}

export interface Said {
  readonly field: string
  readonly op: string
  readonly values: readonly unknown[]
}
/** A comparison with values that are written out: what it compares, whatever the time it speaks of, and with which. */
export function valuesOf(node: unknown): Said | undefined {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom)) return undefined
  const { slot, name, op, right } = atom
  const values: readonly unknown[] = Array.isArray(right) ? (right as unknown[]) : [right]
  return values.some((one) => isObject(one)) ? undefined : { field: ['', '$old', '$new'].includes(slot) ? name : `${slot}.${name}`, op: op === 'eq' ? 'in' : op === 'ne' ? 'not_in' : op, values }
}

// ---- The conditions of a line

/** What stands together in a condition: all of it, any of it, or none, which the grammar writes as a `not` over an `any`. */
export type Together = 'all' | 'any' | 'none'
export interface Group {
  readonly how: Together
  /** The list of its members, from the group on. */
  readonly list: string
  readonly of: readonly unknown[]
}
const onlyIn = (node: unknown): readonly [string, unknown] | undefined => (isObject(node) && Object.keys(node).length === 1 ? Object.entries(node)[0] : undefined)
/** A condition that is one of the three groups; undefined for a comparison, and for a `not` over anything else. */
export function groupIn(node: unknown): Group | undefined {
  const [word, of] = onlyIn(node) ?? []
  if ((word === 'all' || word === 'any') && Array.isArray(of)) return { how: word, list: `/${word}`, of }
  const inner = word === 'not' ? groupIn(of) : undefined
  return inner?.how === 'any' ? { how: 'none', list: '/not/any', of: inner.of } : undefined
}
const grouped = (how: Together, of: readonly unknown[]): unknown => (how === 'none' ? { not: { any: of } } : { [how]: of })
/** The table with the members of a group under another word. */
export function regroupAt(table: unknown, at: string, how: Together): unknown {
  const group = groupIn(literalAt(table, at))
  return group === undefined || group.how === how ? table : putAt(table, at, grouped(how, group.of))
}
const FIELDS = 'fields'
/** A condition that is not written yet. */
export const BLANK = {}
export const isBlank = (node: unknown): boolean => isObject(node) && Object.keys(node).length === 0
/** What a condition is compared with, while nobody has said it: it is no value of the grammar, so nothing is saved with it. */
export const UNSAID = {}
/** The same of a length of time, whose sign says whether it is ago. */
export const NO_TIME = /^-?$/
/** Whether something of a condition is still to be said. */
export function isUnsaid(node: unknown): boolean {
  const [word, of] = onlyIn(node) ?? []
  if (word === 'not') return isUnsaid(of)
  if ((word === 'all' || word === 'any') && Array.isArray(of)) return of.some(isUnsaid)
  return isBlank(node) || (isObject(node) && Object.entries(node).some(([op, right]) => op !== 'field' && (isBlank(right) || (Array.isArray(right) && right.length === 0) || (isObject(right) && typeof right['now'] === 'string' && NO_TIME.test(right['now'])))))
}
/** The table with a condition and one that is not written yet in a group, of which any is enough. */
export const wrapAt = (table: unknown, at: string): unknown => putAt(table, at, grouped('any', [literalAt(table, at), BLANK]))

/** The places of a condition and of all that it is made of, that itself first. What is under a `not` that is no group is not told apart. */
export function piecesIn(node: unknown, at: string): readonly { readonly at: string; readonly node: unknown }[] {
  const group = groupIn(node)
  return [{ at, node }, ...(group?.of ?? []).flatMap((one, i) => piecesIn(one, `${at}${group?.list ?? ''}/${String(i)}`))]
}

/** What a line is about, as its condition says it, and the rest of its conditions. */
export interface LineParts {
  /** The one place that names the actions, when it says no more than that: a comparison that all else stands beside. */
  readonly acts?: { readonly at: string; readonly names: readonly string[] }
  /** The actions are named somewhere else too, or in a way that no list of them says. */
  readonly elsewhere: boolean
  readonly conditions: readonly string[]
}
export const ACTION = '$request.action'
export function partsOfLine(table: unknown, i: number): LineParts {
  const when = literalAt(table, `${rowAt(i)}/when`)
  const root = groupIn(when)
  const at = `${rowAt(i)}/when`
  const all = when === undefined ? [] : root?.how === 'all' ? root.of.map((_, k) => `${at}/all/${String(k)}`) : [at]
  const acts = all.flatMap((place) => {
    const node = literalAt(table, place)
    if (!isObject(node) || node['field'] !== ACTION || Object.keys(node).length !== 2) return []
    const names = 'eq' in node ? [node['eq']] : Array.isArray(node['in']) ? (node['in'] as unknown[]) : [undefined]
    return names.every((name) => typeof name === 'string') ? [{ at: place, names }] : []
  })
  const [one] = acts.length === 1 ? acts : []
  const conditions = all.filter((place) => place !== one?.at)
  return { ...(one === undefined ? {} : { acts: one }), elsewhere: JSON.stringify(conditions.map((place) => literalAt(table, place))).includes(`"${ACTION}"`), conditions }
}

/** The table with one more condition, which has to hold beside the others of its line. `first`: before them. */
function addTo(table: unknown, i: number, node: unknown, first = false): unknown {
  const at = `${rowAt(i)}/when`
  const when = literalAt(table, at)
  if (when === undefined) return putAt(table, at, node)
  if (groupIn(when)?.how === 'all') return insertAt(table, `${at}/all`, first ? 0 : listAt(table, `${at}/all`).length, node)
  return putAt(table, at, { all: first ? [node, when] : [when, node] })
}
export const addCondition = (table: unknown, i: number, node: unknown = BLANK): unknown => addTo(table, i, node)
/** The table with a condition two times: the second behind the first, or beside it when it stood alone. */
export function copyCondition(table: unknown, i: number, at: string): unknown {
  const [list, step] = splitAt(at)
  const copy = again(literalAt(table, at))
  return Array.isArray(literalAt(table, list)) ? insertAt(table, list, Number(step) + 1, copy) : addTo(table, i, copy)
}
/** The table without the conditions of a line that nobody has begun to write. */
export function withoutBlanks(table: unknown, i: number): unknown {
  const at = `${rowAt(i)}/when`
  const blank = piecesIn(literalAt(table, at), at).find(({ node }) => isBlank(node))
  return blank === undefined ? table : withoutBlanks(takeAt(table, blank.at), i)
}

/** A condition with no group in it that has one member, which says what that one says. */
function flat(node: unknown): unknown {
  const group = groupIn(node)
  if (group === undefined) return node
  const [one, more] = group.of
  return group.how !== 'none' && one !== undefined && more === undefined ? flat(one) : grouped(group.how, group.of.map(flat))
}
/** The table without what was counted since `before` and nothing reads. */
function withoutUnread(table: unknown, before: unknown): unknown {
  const inputs = [...inputsIn(table)]
  const reads = new Set(inputsOf(inputsIn(table), rowsIn(table)))
  const at = inputs.findIndex(([name]) => !reads.has(name) && !inputsIn(before).has(name))
  return at < 0 ? table : withoutUnread(inputs.length === 1 ? putAt(table, '/inputs', undefined) : takeAt(table, `/inputs/${String(at)}`), before)
}
/** The table without what was counted for these conditions alone, which no longer stand in it. */
export function withoutLeft(table: unknown, gone: readonly unknown[], before: unknown): unknown {
  const reads = new Set(inputsOf(inputsIn(table), rowsIn(table)))
  const left = inputsOf(inputsIn(before), gone).filter((name) => !reads.has(name))
  return left.reduce((next, name) => {
    const at = listAt(next, '/inputs').findIndex((one) => isObject(one) && one['name'] === name)
    return at < 0 ? next : listAt(next, '/inputs').length === 1 && literalAt(before, '/inputs') === undefined ? putAt(next, '/inputs', undefined) : takeAt(next, `/inputs/${String(at)}`)
  }, table)
}
/** The table as its box leaves it, `before` being the one it began with: what stood there is there again where nothing came to it but what nobody has written, and a condition that stands alone has no group around it that was not there. */
export function settled(table: unknown, before: unknown, i: number): unknown {
  const at = `${rowAt(i)}/when`
  const left = withoutUnread(withoutBlanks(table, i), before)
  const [now, was] = [literalAt(left, at), literalAt(before, at)]
  if (sameTable(flat(now), flat(was))) return putAt(left, at, was)
  const root = groupIn(now)
  return root?.how === 'all' && root.of.length === 1 && groupIn(was)?.how !== 'all' ? putAt(left, at, root.of[0]) : left
}

/** Whether a condition says something of whoever asks, by itself or by what it counts. */
const isOfCaller = (table: unknown, node: unknown): boolean => /"\$actor\.|"\$request\.(?!(?:action|at)")/.test(JSON.stringify([node, inputsOf(inputsIn(table), node).map((name) => inputsIn(table).get(name))]))
/** What everybody of a kind is, or whoever has signed in: it names nobody. */
const isOfAnybody = (node: unknown): boolean => isObject(node) && (node['field'] === '$request.kind' || node['field'] === '$actor.present')
/** Whether a line says who it is for, by itself or by what it counts. One that does not is for everybody who signs in, or for all of a kind. (Whose yes it waits for says nothing of that.) */
export function saysWho(table: unknown, i: number): boolean {
  // (where any of several is enough, each of them has to)
  const says = (node: unknown): boolean => {
    const [word, of] = onlyIn(node) ?? []
    if (Array.isArray(of) && (word === 'all' || word === 'any')) return word === 'all' ? of.some(says) : of.every(says)
    return word === 'not' && onlyIn(of) !== undefined ? says(oppositeOf(of)) : isOfCaller(table, node) && !isOfAnybody(node)
  }
  return ofLine(table, i).some(says)
}
/** Whether a line refuses until others have said yes. */
export const waitsIn = (table: unknown, i: number): boolean => literalAt(table, `${rowAt(i)}/then/effect`) === 'deny' && isWaiting(inputsIn(table), literalAt(table, `${rowAt(i)}/when`))
const partsIn = (node: unknown): readonly unknown[] => { const group = groupIn(node); return group?.how === 'all' ? group.of.flatMap(partsIn) : [node] }
/** Whether a condition of a line that waits says nothing but whose yes it waits for. */
export const isYes = (table: unknown, node: unknown): boolean => piecesIn(node, '').every((one) => groupIn(one.node) !== undefined || isWaiting(inputsIn(table), one.node))
/** The conditions of a line, and of one that waits for the yes of others what else it says: a piece that says both stays. */
export const ofLine = (table: unknown, i: number): readonly unknown[] => {
  const all = partsOfLine(table, i).conditions.flatMap((at) => partsIn(literalAt(table, at)))
  return waitsIn(table, i) ? all.filter((node) => !isYes(table, node)) : all
}

// ---- The line itself

/** The table with these actions for a line, in the place that names them; undefined is anything that can be done. */
export function withActions(table: unknown, i: number, names: readonly string[] | undefined): unknown {
  const { acts } = partsOfLine(table, i)
  if (names === undefined) return acts === undefined ? table : takeAt(table, acts.at)
  if (acts === undefined) return addTo(table, i, { field: ACTION, ...(names.length === 1 ? { eq: names[0] } : { in: names }) }, true)
  const one = names.length === 1 && isObject(literalAt(table, acts.at)) && 'eq' in (literalAt(table, acts.at) as object)
  return putAt(table, acts.at, { field: ACTION, ...(one ? { eq: names[0] } : { in: names }) })
}

/**
 * The table with a line that allows, or that refuses. A refusal has no list of fields, and lets no visitor in. `earlier` are the tables there were, the last first: a line that
 * refused since one of them, and is otherwise as it was, allows again just what it allowed there; and one that is another by now gives no more fields than it gave, and no visitor anything.
 */
export function withEffect(table: unknown, i: number, effect: 'allow' | 'deny', earlier: readonly unknown[] = []): unknown {
  const turned = putAt(table, `${rowAt(i)}/then/effect`, effect)
  if (effect === 'deny') return putAt(putAt(turned, `${rowAt(i)}/then/${FIELDS}`, undefined), `${rowAt(i)}/anonymous`, undefined)
  const row = literalAt(table, rowAt(i))
  if (!isObject(row) || literalAt(table, `${rowAt(i)}/then/effect`) === 'allow') return turned
  // (its name follows what it says, and is of no matter)
  const bare = (of: unknown, k: number) => literalAt(putAt(withEffect(of, k, 'deny'), `${rowAt(k)}/title`, undefined), rowAt(k))
  const was = earlier.flatMap((before) => { const k = rowsIn(before).findIndex((one) => one['key'] === row['key']); return k >= 0 && literalAt(before, `${rowAt(k)}/then/effect`) === 'allow' ? [{ before, k }] : [] })
  const same = was.find(({ before, k }) => sameTable(bare(before, k), bare(table, i)))
  const [last] = was
  if (same !== undefined) return putAt(table, rowAt(i), { ...(again(literalAt(same.before, rowAt(same.k))) as object), ...(row['title'] === undefined ? {} : { title: row['title'] }) })
  return last === undefined ? turned : putAt(turned, `${rowAt(i)}/then/${FIELDS}`, again(literalAt(last.before, `${rowAt(last.k)}/then/${FIELDS}`) ?? null) ?? undefined)
}

/** The table with the fields that a line gives; undefined is every field. The first list of a table needs the output that says there may be one. */
export function withFields(table: unknown, i: number, names: readonly string[] | undefined): unknown {
  const next = putAt(table, `${rowAt(i)}/then/${FIELDS}`, names)
  const outputs = listAt(table, '/outputs')
  return names === undefined || outputs.some((one) => isObject(one) && one['name'] === FIELDS) ? next : insertAt(next, '/outputs', outputs.length, { name: FIELDS, type: 'list' })
}

/** A key that no line of the table has, and that says nothing. */
function newKey(table: unknown): string {
  const key = `line-${[...crypto.getRandomValues(new Uint8Array(6))].map((n) => NEUTRAL[n % NEUTRAL.length] ?? '').join('')}`
  return rowsIn(table).some((row) => row['key'] === key) ? newKey(table) : key
}
/** The table with a line two times, and the key of the second, which stands behind the first. */
export function copyLine(table: unknown, i: number, title: string): { readonly table: unknown; readonly key: string } {
  const key = newKey(table)
  return { key, table: insertAt(table, '/rows', i + 1, { ...(again(literalAt(table, rowAt(i))) as object), key, title }) }
}

/** The table with one more line, behind the `i`th or the last, and its key. */
export function addLine(table: unknown, line: { readonly title?: string | undefined; readonly when: unknown; readonly then: object }, i = rowsIn(table).length - 1): { readonly table: unknown; readonly key: string } {
  const key = newKey(table)
  return { key, table: insertAt(table, '/rows', i + 1, { key, ...(again(line) as object) }) }
}
/** The name of an input with this value, and the table that has it: the one that is there, or one more, by the first of the names that is free. */
export function withInput(table: unknown, value: unknown, [first = 'value', ...more]: readonly string[]): readonly [table: unknown, name: string] {
  const inputs = inputsIn(table)
  const there = [...inputs].find(([, one]) => sameTable(one, value))
  if (there !== undefined) return [table, there[0]]
  const free = (name: string, n = 2): string => (inputs.has(`${name}_${String(n)}`) ? free(name, n + 1) : `${name}_${String(n)}`)
  const name = [first, ...more].find((one) => !inputs.has(one)) ?? free(first)
  return [insertAt(table, '/inputs', listAt(table, '/inputs').length, { name, value }), name]
}

/** What of a condition is still to be said: who asks, which records, or something else of it; undefined for one that is whole. */
const openIn = (node: unknown): 'who' | 'which' | 'rest' | undefined => (!isUnsaid(node) ? undefined : isBlank(node) ? 'which' : isObject(node) && node['field'] === '$actor.id' ? 'who' : 'rest')
/** A line of which something is still to be said: who it is for, what they do, with which records, in which list whoever says yes is, and of a new one that refuses its name, which whoever is refused reads. */
export interface Unfinished {
  readonly key: string
  readonly needs: readonly ('who' | 'does' | 'which' | 'rest' | 'voters' | 'name')[]
}
const isNameless = ({ key, title = '', then }: Readonly<Record<string, unknown>>): boolean => isNeutral(String(key)) && title === '' && isObject(then) && then['effect'] === 'deny'
export const unfinishedIn = (table: unknown): readonly Unfinished[] => {
  const inputs = inputsIn(table)
  /** (whose yes counts stands in what the line counts) */
  const isOpenIn = (row: unknown) => inputsOf(inputs, row).some((name) => { const is = inputs.get(name); return isObject(is) && isObject(is['count']) && isUnsaid(is['count']['where']) })
  return rowsIn(table).flatMap((row, i) => {
    const { acts, conditions } = partsOfLine(table, i)
    const open = new Set(conditions.map((at) => openIn(literalAt(table, at))))
    const needs = (['who', 'does', 'which', 'rest', 'voters', 'name'] as const).filter((one) => (one === 'does' ? acts?.names.length === 0 : one === 'name' ? isNameless(row) : one === 'voters' ? isOpenIn(row) : open.has(one)))
    return needs.length === 0 ? [] : [{ key: String(row['key']), needs }]
  })
}
export const stillToSay = ({ needs }: Unfinished): string => needs.map((one) => t(`line.needs-${one}`)).join(' ')

/** How deep a condition nests: 0 for a comparison, and for a `not` over one. */
const levels = (node: unknown): number => {
  const [word, of] = onlyIn(node) ?? []
  const inner = word === 'not' ? (groupIn(of) === undefined && onlyIn(of)?.[0] !== 'not' ? [] : [of]) : (word === 'all' || word === 'any') && Array.isArray(of) ? of : []
  return inner.length === 0 ? 0 : 1 + Math.max(...inner.map(levels))
}
/** Whether the condition of a line nests deeper than a save takes it beside other lines: 2 levels, and 1 where the line lists fields (docs/policy-reference.md, "What is refused when the document is read"). */
export const isTooDeep = (table: unknown, i: number): boolean => levels(literalAt(table, `${rowAt(i)}/when`)) > (literalAt(table, `${rowAt(i)}/then/${FIELDS}`) === undefined ? 2 : 1)
/** Whether a change leaves the condition of a line as a save takes it: not deeper than it may nest, or no deeper than it is already. `was`: where it stood before. */
export const mayNest = (before: unknown, after: unknown, i: number, was = i): boolean => {
  const deep = (table: unknown, k: number) => levels(literalAt(table, `${rowAt(k)}/when`))
  return !isTooDeep(after, i) || (isTooDeep(before, was) && deep(after, i) <= deep(before, was))
}

/** The same of every line that was there: one that somebody wrote by hand may nest so deep that nothing can come to it. (2 levels are not stopped where a line lists its fields: a save takes them there as long as few lines do, and says so where it does not.) */
export const mayPut = (before: unknown, after: unknown): boolean =>
  rowsIn(after).every((row, i) => { const k = rowsIn(before).findIndex((one) => one['key'] === row['key']); return k < 0 || levels(row['when']) <= 2 || mayNest(before, after, i, k) })

/** The opposite of a condition, which is unknown where it is. */
export function oppositeOf(node: unknown): unknown {
  const [word, of] = onlyIn(node) ?? []
  if (word === 'not') return of
  if ((word === 'all' || word === 'any') && Array.isArray(of)) return { [word === 'all' ? 'any' : 'all']: of.map(oppositeOf) }
  const atom = shape(node)
  const op = atom !== undefined && 'slot' in atom ? OPPOSITE[atom.op] : undefined
  // (the other way round of a comparison of sets is no word of the grammar)
  return atom === undefined || !('slot' in atom) || op === undefined || OPPOSITE[op] !== atom.op ? { not: node } : { field: (node as { readonly field: string }).field, [op]: atom.right }
}

// ---- What the service found

/** A fault of the table, in the service's words, with the line and the value it is of. */
export interface Found {
  readonly detail: string
  /** The key of the line. */
  readonly line?: string | undefined
  /** The place of the value, when it is of one that can be changed. */
  readonly spot?: string | undefined
  /** Else that of the condition it is in, in the condition of a line. */
  readonly piece?: string | undefined
}
/** The smallest condition of a line that a place is in. */
function pieceAt(table: unknown, at: string): string | undefined {
  const i = /^\/rows\/(\d+)\/when(?=\/|$)/.exec(at)?.[1]
  if (i === undefined) return undefined
  const when = `${rowAt(Number(i))}/when`
  return piecesIn(literalAt(table, when), when).filter((one) => at === one.at || at.startsWith(`${one.at}/`)).at(-1)?.at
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
      return [{ detail, line: linesAt(table, spot ?? at)[0], spot, ...(spot === undefined ? { piece: pieceAt(table, at) } : {}) }]
    }),
    rest: of.filter(({ at }) => at === undefined).map(({ detail }) => detail),
  }
}
