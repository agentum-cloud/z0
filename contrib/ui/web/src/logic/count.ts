// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a rule counts or adds up before it looks at its lines: of which list, how many or the sum of a number of them, whose, and only which of them. Whose it is is chosen
// from what the list has: who wrote it, its edges to people, the edges that it and the record of the rule have both, and the one that points at that record. Nothing is
// chosen beforehand, for a count of somebody else's records looks the same. What was written by hand is opened where all of it can be said so (`openedCount`), and what
// nobody changed is put back as it was.
import { t } from '../i18n'
import { canonicalJson, parseJson } from '../sdk'
import type { Catalogue, Readable } from './catalogue'
import { type Name, NUMBERS, WROTE, countedNames, openedOf } from './condition'
import { ACTION, groupIn, insertAt, isUnsaid, literalAt, mayNest, partsOfLine, piecesIn, putAt, rowAt, sameTable, takeAt, withInput } from './rule-edit'
import { APPROVAL, ASKS, MADE, type Owner, type Phrase, type Place, type Terms, countsYes, edgesOf, inputWords, inputsIn, inputsOf, isObject, label, ownerOf, ownerWords, partsOf, phrase, plain, relative, rowsIn } from './words'

type Lists = Catalogue['resources']

/** One way to say whose records are counted: a field of theirs, and whom or what it names. */
export interface Whose {
  readonly key: string
  readonly field: string
  readonly ref: string
  /** The field may be empty: a record that names nobody is nobody's, and is left out. */
  readonly empty: boolean
  /** What that says of the records. */
  readonly is: Owner
}
/** Anybody's: it is an answer as the others, and is never taken for granted. */
export const ANYBODY = 'anybody'

/** What is chosen and typed in the box of a count. */
export interface Counting {
  /** The input that is changed; the empty text of a new one. */
  readonly input: string
  /** What it is called, where somebody typed it. */
  readonly name: string
  readonly resource: string
  /** The number that is added up; the empty text counts the records. */
  readonly field: string
  /** The key of one of `whosesOf`, `ANYBODY`, or the empty text while it is still to be said. */
  readonly whose: string
  /** A record that names nobody is not left out: so it was written. */
  readonly loose: boolean
  /** The conditions beside it, as those of the one line of a table, and the one that is open. */
  readonly only: unknown
  readonly at: string | undefined
}
export const NO_COUNT: Counting = { input: '', name: '', resource: '', field: '', whose: '', loose: false, only: { rows: [{ key: 'only', then: { effect: 'allow' } }] }, at: undefined }

/** All that the box needs to know of one list, beside the record of the rule. */
export interface Countable {
  readonly resource: string
  /** Where its conditions stand. */
  readonly place: Place
  readonly names: readonly Name[]
  readonly whoses: readonly Whose[]
  /** The numbers that can be added up. */
  readonly numbers: readonly Name[]
}

/** What can be said of a list, by what the service says of it and of the record of the rule. */
export function countableOf(place: Place, resource: string, counted: readonly Readable[], ruled: readonly Readable[], lists: Lists): Countable {
  const there: Place = { ...place, resource, counted: true, places: undefined }
  const names = countedNames(counted, ruled)
  const own = names.filter(({ from, cmps }) => from === 'record' && cmps.includes('eq'))
  return { resource, place: there, names, whoses: whosesOf(there, own, ruled, lists), numbers: own.filter(({ field, kind }) => NUMBERS.has(kind) && field !== 'version') }
}

function whosesOf(place: Place, own: readonly Name[], ruled: readonly Readable[], there: Lists): readonly Whose[] {
  const { resource, ruled: judged } = place
  const has = (name: string) => ruled.some((one) => one.name === name && (name.startsWith('$') || one.places.includes('bare')))
  const edges = edgesOf(place, resource).filter(({ field }) => own.some((one) => one.field === field))
  const wrote = own.filter(({ field }) => WROTE.test(field)).map(({ field }) => field)
  const people = [ASKS, MADE].filter((ref) => has(ref.replace('$record.', '')))
  const pairs: readonly (readonly [field: string, ref: string])[] = [
    ...[...edges.filter(({ to }) => there.get(to)?.actor === true).map(({ field }) => field), ...wrote].flatMap((field) => people.map((ref) => [field, ref] as const)),
    ...edges.filter(({ to }) => to === judged && has('id')).map(({ field }) => [field, '$record.id'] as const),
    ...edges.flatMap(({ field, to }) => edgesOf(place, judged).filter((one) => one.to === to && has(one.field)).map((one) => [field, `$record.${one.field}`] as const)),
  ]
  return pairs.flatMap(([field, ref]) => {
    const is = ownerOf(place, { field, eq: { ref } })
    return is === undefined ? [] : [{ key: `${field} ${ref}`, field, ref, empty: own.some((one) => one.field === field && one.empty), is }]
  })
}
/** What one of them is called where one is chosen: "Warnings of the one who asks". */
export function titleOfWhose({ place, whoses, resource }: Countable, whose: Whose | typeof ANYBODY): string {
  const many = place.terms.many(resource)
  if (whose === ANYBODY) return t(whoses.some((one) => isAbout(place, one)) ? 'count.all-about' : 'count.all-wrote', { many })
  const said = [many, plain(ownerWords(place, whose.is))].join('')
  return said.charAt(0).toLocaleUpperCase() + said.slice(1)
}
/** Whether it says whom a record is about, by an edge to people. */
const isAbout = (place: Place, { field }: Whose): boolean => edgesOf(place, place.resource).some((edge) => edge.field === field && place.terms.acts(edge.to))
/** What the lines of these actions may read of the record: a field that the app gives its value after the rule was asked is none of it. */
export const readBy = (ruled: readonly Readable[], actions: readonly string[]): readonly Readable[] => ruled.filter(({ refused }) => !(refused['bare'] ?? []).some((action) => actions.includes(action)))
/** Whether it is worked out anew for each record of the rule: the list then needs an index, which the app may not have. */
export const isOfEach = ({ ref }: Whose): boolean => ref.startsWith('$record.')

// ---- What it is in the rule

const WHEN = `${rowAt(0)}/when`
const isNamed = (field: string) => ({ field, ne: null })
/** The conditions that all have to hold, as they stand at the top. */
const onlyOf = ({ only }: Counting): readonly unknown[] => partsOfLine(only, 0).conditions.map((at) => literalAt(only, at))
const together = (all: readonly unknown[]): object => (all.length === 0 ? {} : { where: all.length === 1 ? all[0] : { all } })
const atomOf = ({ field, ref }: Whose) => ({ field, eq: { ref } })

/** What it is as the grammar has it, of what was said so far. */
function written(of: Counting, { whoses }: Countable): unknown {
  const whose = whoses.find(({ key }) => key === of.whose)
  const only = onlyOf(of).filter((node) => !isUnsaid(node))
  const first = whose === undefined ? [] : [...(whose.empty && !of.loose && !only.some((node) => sameTable(node, isNamed(whose.field))) ? [isNamed(whose.field)] : []), atomOf(whose)]
  const all = { resource: of.resource, ...(of.field === '' ? {} : { field: of.field }), ...together([...first, ...only]) }
  return parseJson(JSON.stringify(of.field === '' ? { count: all } : { sum: all }))
}
/** The same; what the input was before where nothing of it is another. */
export function valueOfCounting(of: Counting, list: Countable, table: unknown): unknown {
  const was = of.input === '' ? undefined : inputsIn(table).get(of.input)
  const now = written(of, list)
  const before = was === undefined ? undefined : openedCount(of.input, was, list)
  return before !== undefined && sameTable(written(before, list), now) ? was : now
}

/** The list that an input is of, and what it does with it; undefined for one that neither counts nor adds up. */
export function readOf(value: unknown): { readonly does: 'count' | 'sum'; readonly resource: string; readonly of: Readonly<Record<string, unknown>> } | undefined {
  const [[does, of] = ['', undefined], more] = isObject(value) ? Object.entries(value) : []
  return more === undefined && (does === 'count' || does === 'sum') && isObject(of) && typeof of['resource'] === 'string' ? { does, resource: of['resource'], of } : undefined
}

/** An input in the box; undefined where something of it cannot be said there. */
export function openedCount(input: string, value: unknown, { names, place, whoses, numbers }: Countable): Counting | undefined {
  const read = readOf(value)
  if (read === undefined || Object.keys(read.of).some((name) => !['resource', 'where', ...(read.does === 'sum' ? ['field'] : [])].includes(name))) return undefined
  const field = read.does === 'sum' ? String(read.of['field']) : ''
  if (field !== '' && !numbers.some((one) => one.field === field)) return undefined
  const parts = partsOf(read.of['where'])
  const whose = whoses.find((one) => parts.some((part) => sameTable(part, atomOf(one))))
  const isGuard = (part: unknown) => whose?.empty === true && sameTable(part, isNamed(whose.field))
  const rest = parts.filter((part) => whose === undefined || !(sameTable(part, atomOf(whose)) || isGuard(part)))
  const only = rest.reduce<unknown>((table, node) => insertAt(table, `${WHEN}/all`, Number.MAX_SAFE_INTEGER, node), putAt(NO_COUNT.only, WHEN, { all: [] }))
  const opened: Counting = { ...NO_COUNT, input, name: input, resource: read.resource, field, whose: whose?.key ?? ANYBODY, loose: whose?.empty === true && !parts.some(isGuard), only: rest.length === 0 ? NO_COUNT.only : only }
  const isSaid = rest.every((part) => piecesIn(part, '').every(({ node }) => groupIn(node) !== undefined || openedOf(node, names, place) !== undefined))
  return isSaid && !JSON.stringify(rest).includes(`"${ACTION}"`) && mayNest(NO_COUNT.only, only, 0) ? opened : undefined
}

/** What is still to be said. */
export const openInCount = ({ resource, whose, only }: Counting): 'list' | 'whose' | 'only' | undefined => (resource === '' ? 'list' : whose === '' ? 'whose' : onlyOf({ only } as Counting).some(isUnsaid) ? 'only' : undefined)

/** The fields that it reads and that may be empty, of which nobody asked that they are not: one record with none makes the whole untold. */
export function holesIn(of: Counting, { names, numbers, whoses }: Countable): readonly Name[] {
  const only = onlyOf(of)
  const text = JSON.stringify(only)
  const whose = whoses.find(({ key }) => key === of.whose)
  const reads = ({ field, from }: Name) => (from === 'record' ? (of.field === field && numbers.some((one) => one.field === field)) || (of.loose && whose?.field === field) || piecesIn({ all: only }, '').some(({ node }) => isObject(node) && node['field'] === field && !('eq' in node && node['eq'] === null) && !('ne' in node && node['ne'] === null)) : from === 'judged' && (text.includes(`"${field}"`) || whose?.ref === field))
  return names.filter((name) => name.empty && reads(name) && !only.some((node) => sameTable(node, isNamed(name.field))))
}

// ---- What it is called

/** What it comes to as a sentence: "how many warnings the one who made this invoice has". */
export function wordsOfCounting(of: Counting, { place, whoses, resource }: Countable): Phrase {
  const whose = whoses.find(({ key }) => key === of.whose)
  // (of a sum the one condition that is not of whose they are, but of the number that is added up, is said behind it)
  const isHad = (node: unknown) => of.field !== '' && sameTable(node, isNamed(of.field))
  const only = onlyOf(of).filter((node) => !isUnsaid(node))
  const rest = relative(place, only.filter((node) => !isHad(node)), true, whose !== undefined)
  const all = of.whose === ANYBODY ? phrase(whoses.some((one) => isAbout(place, one)) ? 'count.anybody-about' : 'count.anybody-wrote') : []
  const what: Phrase = [place.terms.many(resource), ...(whose === undefined ? [] : ownerWords(place, whose.is, of.field === '')), ...rest, ...all]
  return of.field === '' ? phrase('count.how-many', { what }) : [...phrase('words.input-sum', { field: label(place, resource, of.field), what }), ...(only.some(isHad) ? phrase('words.of-those-with') : [])]
}
/** An input as a sentence, with its numbers to press where it is changed there (`place` has the places of the table). */
export function wordsOfInput(place: Place, name: string, lists: ReadonlyMap<string, Countable>): { readonly words: Phrase; readonly opened: Counting | undefined } {
  const value = place.inputs.get(name)
  const list = lists.get(readOf(value)?.resource ?? '')
  const opened = list === undefined ? undefined : openedCount(name, value, list)
  return opened === undefined || list === undefined ? { words: inputWords(place, value, name), opened } : { words: wordsOfCounting(opened, list), opened }
}

/** The name that the page gives one: what is counted, and nothing of whose. */
export const neutralName = ({ resource, field }: Counting, terms: Terms): string => {
  const many = terms.many(resource)
  return (inNames(field === '' ? many : `${field} of ${many}`) ?? resource).slice(0, MOST_OF_A_NAME)
}
/** (the grammar has 64, and a number may come behind it) */
const MOST_OF_A_NAME = 60
/** A name as the grammar takes it; undefined for one that no letter of it is left of. */
export function inNames(text: string): string | undefined {
  const name = text.normalize('NFD').replace(/\p{M}/gu, '').replace(/[đĐ]/g, 'd').toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^_+|_+$/g, '')
  return /^[a-z]/.test(name) ? name.slice(0, MOST_OF_A_NAME) : undefined
}

// ---- In the table

/** Every reading of an input by another name. */
function repointed(node: unknown, from: string, to: string): unknown {
  if (Array.isArray(node)) return node.map((one) => repointed(one, from, to))
  if (!isObject(node)) return node
  return Object.fromEntries(Object.entries(node).map(([name, value]) => [name, (name === 'field' || name === 'ref') && value === `$input.${from}` ? `$input.${to}` : repointed(value, from, to)]))
}
const placeOf = (table: unknown, name: string): number => [...inputsIn(table).keys()].indexOf(name)

/** The table with what was said in the box, and the name by which its lines read it. Equal ones are one input, where that stands before whatever reads it. */
export function withCounting(table: unknown, of: Counting, list: Countable): { readonly table: unknown; readonly name: string } {
  const value = valueOfCounting(of, list, table)
  const wanted = inNames(of.name) ?? neutralName(of, list.place.terms)
  if (of.input === '') {
    const [next, name] = withInput(table, value, [wanted])
    return { table: next, name }
  }
  const at = placeOf(table, of.input)
  const same = equalTo(table, of.input, value)
  if (same !== undefined) return { table: repointed(withoutInput(table, of.input), of.input, same), name: same }
  const name = wanted === of.input || inputsIn(table).has(wanted) ? of.input : wanted
  return { table: repointed(putAt(putAt(table, `/inputs/${String(at)}/value`, value), `/inputs/${String(at)}/name`, name), of.input, name), name }
}
/** The input that says the same already, for one that is changed (`input`) of those before it alone: what reads that one may stand behind it. */
export const equalTo = (table: unknown, input: string, value: unknown): string | undefined => [...inputsIn(table)].slice(0, input === '' ? undefined : placeOf(table, input)).find(([, one]) => sameTable(one, value))?.[0]
const withoutInput = (table: unknown, name: string): unknown => {
  const next = takeAt(table, `/inputs/${String(placeOf(table, name))}`)
  const left = literalAt(next, '/inputs')
  return Array.isArray(left) && left.length === 0 ? putAt(next, '/inputs', undefined) : next
}
/** Whether another input has the name that was typed. */
export const isTaken = (table: unknown, { input, name }: Counting): boolean => { const wanted = inNames(name); return wanted !== undefined && wanted !== input && inputsIn(table).has(wanted) }

/** What reads an input: the lines, themselves or through another input, and the inputs that name it. */
export function readersOf(table: unknown, name: string): { readonly lines: readonly string[]; readonly inputs: readonly string[] } {
  const inputs = inputsIn(table)
  return {
    lines: rowsIn(table).filter((row) => inputsOf(inputs, row).includes(name)).map((row) => String(row['key'])),
    inputs: [...inputs].filter(([one, value]) => one !== name && inputsOf(new Map(), value).includes(name)).map(([one]) => one),
  }
}
/** The table without an input that nothing reads; as it is where something does. */
export function takeInput(table: unknown, name: string): unknown {
  const { lines, inputs } = readersOf(table, name)
  return lines.length > 0 || inputs.length > 0 ? table : withoutInput(table, name)
}
/** The inputs that the page lists: all but the yeses that a line waits for, with what only they read. They belong to their line. */
export function listedIn(table: unknown): readonly string[] {
  const inputs = inputsIn(table)
  const isYes = (name: string) => { const value = inputs.get(name); return countsYes(value) && readOf(value)?.resource === APPROVAL }
  const isOfYes = (name: string): boolean => { const { inputs: by } = readersOf(table, name); return by.length > 0 && by.every(isYes) && !inputsOf(new Map(), rowsIn(table)).includes(name) }
  return [...inputs.keys()].filter((name) => !isYes(name) && !isOfYes(name))
}

// ---- The number that it comes to

/** Where the number is, in units of its last digit: no less than `low`, and below `high`; undefined where that is not known. */
export interface Between {
  readonly low?: bigint | undefined
  readonly high?: bigint | undefined
}
/** The number itself, once it is between two that follow each other. */
export const foundIn = ({ low, high }: Between): bigint | undefined => (low !== undefined && high !== undefined && high - low === 1n ? low : undefined)
const FIRST = [1n, 2n, 3n, 4n, 5n, 6n, 8n, 10n, 20n, 50n, 100n, 1000n]
const MOST_STEPS = 12
/** A condition is written out at each place that reads it, and a table takes so many parts of one (docs/policy-reference.md, "The ceiling of the core"). */
const MOST_PARTS = 250
const partsIn = (value: unknown): number => JSON.stringify(value).split('{').length + 5

/** The numbers to ask about next, the smallest first: the service compares, and nothing is worked out here. */
export function stepsOf({ low, high }: Between, unit: bigint, value: unknown): readonly bigint[] {
  const many = Math.max(3, Math.min(MOST_STEPS, Math.floor(MOST_PARTS / partsIn(value))))
  const grow = (from: bigint) => Array.from({ length: many }, (_, i) => from * 10n ** BigInt(i + 1))
  if (low !== undefined && high !== undefined) {
    const gap = high - low
    const n = gap - 1n < BigInt(many) ? gap - 1n : BigInt(many)
    return [...new Set(Array.from({ length: Number(n) }, (_, i) => low + (gap * BigInt(i + 1)) / (n + 1n)))]
  }
  if (low !== undefined && low > 0n) return grow(low)
  if (high !== undefined && high <= 0n) return grow(high === 0n ? -1n : high).toReversed()
  const first = low === 0n ? FIRST.map((n) => n * unit) : [-unit, 0n, 1n, ...FIRST.filter((_, i) => i % 3 === 0).map((n) => n * unit)]
  return [...new Set(first)].slice(0, many)
}
/** A number in units of its last digit, as the grammar writes it. */
export function inDigits(units: bigint, scale: number): string {
  const text = (units < 0n ? -units : units).toString().padStart(scale + 1, '0')
  return `${units < 0n ? '-' : ''}${scale === 0 ? text : `${text.slice(0, -scale)}.${text.slice(-scale)}`}`
}

const NUMBER = 'number'
/** A table whose first line that fits says where the number is. Each is of one action, for some fields are read by some actions alone. */
export function questionOfNumber(table: unknown, value: unknown, steps: readonly bigint[] | bigint, scale: number, action = 'get'): Readonly<Record<string, unknown>> {
  const than = (op: string, units: bigint) => ({ all: [{ field: ACTION, eq: action }, { field: `$input.${NUMBER}`, [op]: parseJson(inDigits(units, scale)) }] })
  const reads = new Set(inputsOf(inputsIn(table), value))
  return {
    hit: 'PRIORITY',
    inputs: [...[...inputsIn(table)].filter(([name]) => reads.has(name)).map(([name, one]) => ({ name, value: one })), { name: NUMBER, value }],
    outputs: [{ name: 'effect', values: ['deny', 'allow'] }],
    default: { effect: 'deny' },
    rows: typeof steps === 'bigint' ? [{ key: 'exact', when: than('eq', steps), then: { effect: 'allow' } }] : [...steps.map((units, i) => ({ key: `from-${String(i)}`, when: than('gte', units), then: { effect: 'allow' } })).toReversed(), ...steps.slice(0, 1).map((units) => ({ key: 'below', when: than('lt', units), then: { effect: 'allow' } }))],
  }
}
/** Where the number is after an answer, by the line that let it through; undefined where none did, for it cannot be told. */
export function betweenAfter(row: string, steps: readonly bigint[], { low, high }: Between): Between | undefined {
  if (row === 'below') return { low, high: steps[0] }
  const i = Number(/^from-(\d+)$/.exec(row)?.[1] ?? -1)
  return steps[i] === undefined ? undefined : { low: steps[i], high: steps[i + 1] ?? high }
}

// ---- What is kept of an open box, through a reload

export const textOfCounting = (of: Counting): string => canonicalJson({ ...of, at: of.at ?? '' })
export function countingIn(text: string | undefined): Counting | undefined {
  const held: unknown = text === undefined ? undefined : parseJson(text)
  if (!isObject(held) || !isObject(held['only'])) return undefined
  const word = (name: string) => (typeof held[name] === 'string' ? held[name] : '')
  return { input: word('input'), name: word('name'), resource: word('resource'), field: word('field'), whose: word('whose'), loose: held['loose'] === true, only: held['only'], at: word('at') === '' ? undefined : word('at') }
}
