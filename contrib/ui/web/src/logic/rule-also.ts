// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a line of a rule needs beside it: whoever may take a step has to see the record; a line that waits for the yes of others lets nobody in by itself; and a yes is asked for
// and given by the rules of two other resources.
//
// What this finds is read from the conditions as they are written, and where one is not read the page says that it does not know. No line is made from what is read here: a line
// comes from the answers to the questions (questions.ts), and those of the two other rules from whom the owner names.
import type { Hypermedia } from '../sdk'
import { canonicalJson, parseJson } from '../sdk'
import { type RuleDraft, keepRuleDrafts, ruleDraftOf } from './drafts'
import { type Facts, titleOfRule } from './facts'
import { member, spaced, textOf } from './fields'
import { writersOf } from './people'
import { ACTION, addLine, changedLines, groupIn, insertAt, isBlank, isUnsaid, literalAt, ofLine, partsOfLine, rowAt, sameTable, saysWho, takeAt, waitsIn, withInput } from './rule-edit'
import { type Answers, type Asked, SIGHT, linesOf } from './questions'
import { editOfRule, mayEdit, pathOfRule, readRule } from './rule-read'
import { inputsIn, isObject, joined, plain, rowsIn, shape } from './words'

const ME = { ref: '$actor.id' }
const MINE = { field: 'created_by', eq: ME }
/** What a line that lets somebody take a step says of their own records, in the words of the questions. */
const OF_OWN = [{ not: { field: '$request.writers', intersects: { set: [ME, { ref: '$actor.via' }] } } }, { field: 'created_by', ne: ME }, MINE]

interface Said {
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
const numberOf = (value: unknown): number => (typeof value === 'string' ? Number.NaN : Number(JSON.stringify(value)))
const DOWN: ReadonlySet<string> = new Set(['lt', 'lte'])
const UP: ReadonlySet<string> = new Set(['gt', 'gte'])

/** Whether `holds` can tell it: one of a list, or a number beside another. */
const isKnown = ({ op, values }: Said): boolean => op === 'in' || op === 'not_in' || ((DOWN.has(op) || UP.has(op)) && !Number.isNaN(numberOf(values[0])))
/** Whether a comparison holds of one value. */
function holds({ op, values }: Said, value: unknown): boolean {
  if (op === 'in' || op === 'not_in') return values.includes(value) === (op === 'in')
  const [is, than] = [numberOf(value), numberOf(values[0])]
  return value !== null && ((DOWN.has(op) && is < than) || (UP.has(op) && is > than) || (is === than && op.endsWith('e')))
}
/** (who is no person, and who has not signed in, is none of whom a page speaks) */
const ANYBODY: readonly Said[] = [{ field: '$request.kind', op: 'in', values: ['person'] }, { field: '$actor.present', op: 'in', values: [true] }]
/** Whether a condition of another line holds wherever those of this one do, as far as they say it. `taken`: what is taken for granted of whoever asks. */
function follows(node: unknown, from: readonly unknown[], taken = ANYBODY): boolean {
  if (from.some((one) => sameTable(one, node))) return true
  const group = groupIn(node)
  if (group?.how === 'any') return group.of.some((one) => follows(one, from, taken))
  const is = valuesOf(node)
  return is !== undefined && [...taken, ...from.map(valuesOf)].some((has) => {
    if (has?.field !== is.field) return false
    if (has.op === 'in') return has.values.every((value) => holds(is, value))
    if (is.op === 'not_in') return is.values.every((value) => (value === null && has.op !== 'not_in') || (isKnown(has) && !holds(has, value)))
    const isOneWay = (DOWN.has(has.op) && DOWN.has(is.op)) || (UP.has(has.op) && UP.has(is.op))
    return isOneWay && (holds(is, has.values[0]) || (has.op === is.op && numberOf(has.values[0]) === numberOf(is.values[0])))
  })
}
/** Whether a condition is one that `follows` can judge: who by their id, and a field of the record beside values of its own. Who is an owner or in a list, and whatever is counted, is not known here. */
function isRead(node: unknown): boolean {
  const is = valuesOf(node)
  return is !== undefined && (!is.field.startsWith('$') || is.field === '$actor.id' || ANYBODY.some(({ field }) => field === is.field)) && isKnown(is)
}

/** What a line that allows an action asks beside it; undefined where it does not allow it, and `unsure` where its actions are said in a way that this does not read. */
function asksOf(table: unknown, k: number, action: string): readonly unknown[] | 'unsure' | undefined {
  if (literalAt(table, `${rowAt(k)}/then/effect`) !== 'allow') return undefined
  const { acts } = partsOfLine(table, k)
  if (acts !== undefined && !acts.names.includes(action)) return undefined
  const rest: unknown[] = []
  for (const node of ofLine(table, k)) {
    const is = valuesOf(node)
    if (is?.field === ACTION) {
      if (is.values.includes(action) !== (is.op === 'in')) return undefined
    } else if (JSON.stringify(node).includes(`"${ACTION}"`)) return 'unsure'
    else rest.push(node)
  }
  return rest
}

/** That a line is missing beside another, as far as this page can tell: it finds `none`, or there are lines of which it does not know it. */
export type Finds = 'none' | 'unsure'
/** Whether a line lets whoever these conditions speak of do this, wherever they hold; undefined where one does. */
function findsIn(table: unknown, from: readonly unknown[], action: string, but: readonly unknown[] = []): Finds | undefined {
  const all = rowsIn(table).map((_, k) => {
    const asks = asksOf(table, k, action)
    return asks === 'unsure' ? [{}] : asks?.filter((node) => !follows(node, from) && !but.some((one) => sameTable(one, node)))
  })
  if (all.some((open) => open?.length === 0)) return undefined
  return all.every((open) => open?.every(isRead) !== false) ? 'none' : 'unsure'
}

/** Whether a line lets somebody do something with a record that they have to see first, and no line is found that lets them see it. */
export function unseenIn(table: unknown, i: number, actions: readonly string[]): Finds | undefined {
  const { acts } = partsOfLine(table, i)
  if (!actions.includes('get') || acts === undefined || literalAt(table, `${rowAt(i)}/then/effect`) !== 'allow' || literalAt(table, `${rowAt(i)}/anonymous`) === true) return undefined
  return acts.names.every((name) => [...SIGHT, 'create'].includes(name)) ? undefined : findsIn(table, ofLine(table, i), 'get')
}
/** The same of somebody who is to say yes to what the `i`th line holds back. */
export const blindIn = (table: unknown, i: number, id: string, actions: readonly string[]): Finds | undefined =>
  !actions.includes('get') ? undefined : findsIn(table, [isSomebody(id), ...ofLine(table, i).filter((node) => !/"\$(?:actor|request|input)\./.test(JSON.stringify(node)))], 'get')
/** What a line holds back until others have said yes, where no line is found that lets whoever it is for do it. */
export function undoneIn(table: unknown, i: number): { readonly names: readonly string[]; readonly finds: Finds } | undefined {
  const { acts } = partsOfLine(table, i)
  if (acts === undefined || !waitsIn(table, i) || !saysWho(table, i)) return undefined
  const all = acts.names.flatMap((name) => { const finds = findsIn(table, ofLine(table, i), name, OF_OWN); return finds === undefined ? [] : [{ name, finds }] })
  return all.length === 0 ? undefined : { names: all.map(({ name }) => name), finds: all.every(({ finds }) => finds === 'none') ? 'none' : 'unsure' }
}
/** Whom a line names by their ids, in a condition that says nothing else. */
export const namedIn = (table: unknown, i: number): readonly string[] => ofLine(table, i).map(valuesOf).find((one) => one?.field === '$actor.id' && one.op === 'in')?.values.map(String) ?? []

/** Where the amount begins that a condition is of, and whether what has none is of it too; undefined for any other condition. */
function aboveIn(node: unknown): { readonly field: string; readonly n: unknown; readonly none: boolean } | undefined {
  const group = groupIn(node)
  const [nothing, is] = group?.how === 'any' && group.of.length === 2 ? group.of.map(valuesOf) : [undefined, valuesOf(node)]
  if (is?.op !== 'gt' || is.field.startsWith('$') || !isKnown(is) || (group !== undefined && (nothing?.field !== is.field || nothing.op !== 'in' || nothing.values[0] !== null))) return undefined
  return { field: is.field, n: is.values[0], none: group !== undefined }
}
/** The answer "only where a yes is needed" beside a line that waits: the one amount of it, where nothing else of it says of which records it is. */
export function limitOf(table: unknown, i: number, answers: Answers, asked: Asked): { readonly answer: Partial<Answers>; readonly n: unknown } | undefined {
  const all = ofLine(table, i)
  const [above, ...more] = all.flatMap((node) => aboveIn(node) ?? [])
  if (above === undefined || more.length > 0) return undefined
  const answer = { number: above.field, most: JSON.stringify(above.n), none: above.none, above: true, unlimited: undefined }
  const { table: made, keys } = linesOf({ ...answers, ...answer, which: 'all', states: [] }, asked, table)
  return rowsIn(made).some((row, k) => keys.includes(String(row['key'])) && all.every((node) => follows(node, ofLine(made, k), []))) ? { answer, n: above.n } : undefined
}
/**
 * What the lines of these keys let somebody do of these actions where the `i`th, which waits, holds nothing back: up to an amount, the most of them, or `rest` for whatever it does
 * not hold; undefined where it holds all of it, and while it is still to be said of how much a line is. An AI is somebody too: what a line does not say, it does not hold.
 */
export function freeIn(table: unknown, i: number, keys: readonly string[], actions: readonly string[]): Free | undefined {
  const all = rowsIn(table).flatMap((row, k) => (keys.includes(String(row['key'])) && partsOfLine(table, k).acts?.names.some((name) => actions.includes(name)) !== false ? [freeOf(table, i, k, actions)] : []))
  return all.reduce((most, one) => (most === undefined || one === 'rest' ? one : one === undefined || most === 'rest' || numberOf(one.n) < numberOf(most.n) ? most : one), undefined)
}
export type Free = { readonly n: unknown } | 'rest'
function freeOf(table: unknown, i: number, k: number, actions: readonly string[]): Free | undefined {
  const from = ofLine(table, k)
  if (from.some((node) => isUnsaid(node) && !isBlank(node))) return undefined
  const open = ofLine(table, i).filter((node) => !follows(node, from, []))
  if (open.length === 0) return from.some(isBlank) ? 'rest' : undefined
  const above = aboveIn(open[0])
  const others = rowsIn(table).some((_, n) => n !== i && waitsIn(table, n) && (partsOfLine(table, n).acts?.names.some((name) => actions.includes(name)) ?? true))
  if (above === undefined || open.length > 1 || others || from.some(isBlank)) return 'rest'
  const limits = from.map(valuesOf).filter((one) => one?.field === above.field)
  // (of one that has no number the line that waits cannot be told, and then it refuses)
  if (limits.some((one) => one?.op === 'in' && one.values[0] === null)) return undefined
  const most = limits.find((one) => one?.op === 'lte')?.values[0]
  return { n: most !== undefined && numberOf(most) < numberOf(above.n) ? most : above.n }
}

/**
 * The fields that the other lines of a rule show: of the line that lists its fields and lets the most people see, by its key, and what it does not show. Undefined where no line
 * lists any, and where one that does shows every one.
 */
export function fieldsIn(table: unknown, every: readonly string[]): { readonly key: string; readonly fields: readonly string[]; readonly more: readonly string[] } | undefined {
  const all = rowsIn(table).flatMap((row, i) => {
    const fields = literalAt(table, `${rowAt(i)}/then/fields`)
    const ids = namedIn(table, i).length
    return Array.isArray(fields) && asksOf(table, i, 'get') !== undefined ? [{ key: String(row['key']), fields: fields.map(String), sees: !saysWho(table, i) ? Infinity : ids === 0 ? Number.MAX_VALUE : ids }] : []
  })
  const [first] = all.toSorted((a, b) => b.sees - a.sees)
  const without = (fields: readonly string[]) => every.filter((name) => !fields.includes(name))
  return first === undefined || all.some(({ fields }) => without(fields).length === 0) ? undefined : { key: first.key, fields: first.fields, more: without(first.fields) }
}

/** The lines that refuse some of these actions to whoever is no person, and ask nothing else, each with those it refuses: an AI then does none of them, whatever another line says. */
export function refusesAI(table: unknown, actions: readonly string[]): readonly { readonly key: string; readonly names: readonly string[] }[] {
  const left = new Set(actions)
  return rowsIn(table).flatMap((row, i) => {
    const { acts } = partsOfLine(table, i)
    const all = ofLine(table, i).map(valuesOf)
    if (literalAt(table, `${rowAt(i)}/then/effect`) !== 'deny' || all.length === 0 || !all.every((one) => one?.field === '$request.kind' && one.values.includes('agent') === (one.op === 'in'))) return []
    const names = [...left].filter((name) => acts === undefined || acts.names.includes(name))
    for (const name of names) left.delete(name)
    return names.length === 0 ? [] : [{ key: String(row['key']), names }]
  })
}

// ---- Who may ask for a yes, and who may give one: the rules of two resources of core, which their first tables leave to the owners

export const REQUEST = 'approval_request'
export const VOTE = 'approval'

/** The operations that a condition of one of the two rules is of: of a request by itself, and of a yes by the request that it answers, as this page writes them both. */
function operationsIn(table: unknown, node: unknown): readonly unknown[] | undefined {
  const is = valuesOf(node)
  if (is?.field === 'operation' && is.op === 'in') return is.values
  const read = is?.field.startsWith('$input.') === true && UP.has(is.op) ? inputsIn(table).get(is.field.slice('$input.'.length)) : undefined
  const count = isObject(read) && isObject(read['count']) ? read['count'] : {}
  const where = count['where']
  const parts: readonly unknown[] = isObject(where) && Array.isArray(where['all']) ? (where['all'] as unknown[]) : [where]
  if (count['resource'] !== REQUEST || !parts.some((part) => sameTable(part, { field: 'id', eq: { ref: '$record.approval_request_id' } }))) return undefined
  return parts.map(valuesOf).find((part) => part?.field === 'operation' && part.op === 'in')?.values
}
/** Who may make a record of `approval_request`, or of `approval`, by the rule of it in force, for these operations: the owners alone, or others too. */
export function mayMake(table: unknown, operations: readonly string[]): 'owners' | 'others' {
  if (!isObject(table)) return 'others'
  const isOther = (node: unknown) => { const of = operationsIn(table, node); return of !== undefined && !operations.some((one) => of.includes(one)) }
  return writersOf({ has: new Set(['create']), steps: [] }, { ...table, rows: rowsIn(table).filter((_, i) => !ofLine(table, i).some(isOther)) }) === 'owners' ? 'owners' : 'others'
}

const isSomebody = (id: string) => ({ field: '$actor.id', eq: id })
const among = (field: string, names: readonly string[]) => ({ field, ...(names.length === 1 ? { eq: names[0] } : { in: names }) })

/** What a line of one of the two rules lets somebody do: ask for a yes, see what is asked for, say yes or no, and hear what was said to what they asked for. */
export type Role = 'asks' | 'sees' | 'gives' | 'hears'
/** The condition of such a line for these operations, and the request that a vote is on, which is counted. */
function forRole(role: Role, id: string, operations: readonly string[]): { readonly when: readonly unknown[]; readonly counts?: readonly [name: string, where: readonly unknown[]] } {
  const does = (...names: readonly string[]) => [{ field: ACTION, in: names }, isSomebody(id)]
  const of = among('operation', operations)
  const request = [{ field: 'id', eq: { ref: '$record.approval_request_id' } }, of]
  switch (role) {
    case 'asks':
      return { when: [...does('get', 'list', 'create', 'cancel'), of, MINE] }
    case 'sees':
      return { when: [...does(...SIGHT), of] }
    case 'gives':
      return { when: [...does('get', 'list', 'create', 'delete'), { field: '$input.asked_for', gte: 1 }, MINE], counts: ['asked_for', request] }
    case 'hears':
      return { when: [...does(...SIGHT), { field: '$input.asked_by_them', gte: 1 }], counts: ['asked_by_them', [...request, MINE]] }
  }
}
/** The table of one of the two rules with a line for somebody, and its key. One that is there already is not put there twice. */
export function withRole(table: unknown, role: Role, id: string, operations: readonly string[], title?: string): { readonly table: unknown; readonly key: string } {
  const { when, counts } = forRole(role, id, operations)
  const [next, name] = counts === undefined ? [table, ''] : withInput(table, { count: { resource: REQUEST, where: { all: counts[1] } } }, [counts[0]])
  const all = { all: when.map((node) => (isObject(node) && node['field'] === `$input.${counts?.[0] ?? ''}` ? { ...node, field: `$input.${name}` } : node)) }
  const there = rowsIn(next).find((row) => sameTable(row['when'], all))
  return there === undefined ? addLine(next, { title, when: all, then: { effect: 'allow' } }) : { table: next, key: String(there['key']) }
}
/** What such a line is for: whom, what, and for which operations; undefined for any other line. */
export function roleIn(table: unknown, i: number): { readonly role: Role; readonly id: string; readonly what: string } | undefined {
  const [id = '', ...others] = namedIn(table, i)
  const operations = ofLine(table, i).map((node) => operationsIn(table, node)).find((of) => of !== undefined)?.map(String) ?? []
  if (id === '' || others.length > 0 || operations.length === 0) return undefined
  const role = (['asks', 'sees', 'gives', 'hears'] as const).find((one) => withRole(table, one, id, operations).key === rowsIn(table)[i]?.['key'])
  return role === undefined ? undefined : { role, id, what: whatIs(operations) }
}
/** Operations as the page names them: "approve invoice". */
export const whatIs = (operations: readonly string[]): string => plain(joined(operations.map((one) => [spaced(one)]), 'or'))

/** What is put in the rule of one resource. */
export interface Into {
  readonly resource: string
  readonly lines: readonly { readonly role: Role; readonly id: string; readonly operations: readonly string[]; readonly title: string | undefined }[]
}
/** What a draft keeps of the lines that were made ready in it: each as the text of its row, by what it was made for. */
export function readyIn(draft: RuleDraft | undefined): Readonly<Record<string, string>> {
  const kept = draft?.ready === undefined ? undefined : parseJson(draft.ready)
  return isObject(kept) ? Object.fromEntries(Object.entries(kept).map(([name, row]) => [name, String(row)])) : {}
}
/** How many of those lines stand in a table as they were made. */
export const readyCount = (ready: Readonly<Record<string, string>>, table: unknown): number => rowsIn(table).filter((row) => Object.values(ready).includes(canonicalJson(row))).length
/** The table without a line that is still as it was made. */
const withoutReady = (table: unknown, row: string | undefined): unknown => { const i = rowsIn(table).findIndex((one) => canonicalJson(one) === row); return i < 0 ? table : takeAt(table, rowAt(i)) }
/** A table with the lines of another one that it does not have, and with the inputs they read. */
function withLines(table: unknown, from: unknown, keys: readonly string[]): unknown {
  const has = (key: unknown) => rowsIn(table).some((row) => row['key'] === key)
  const rows = rowsIn(from).filter((row) => keys.includes(String(row['key'])) && !has(row['key']))
  const inputs = [...inputsIn(from)].filter(([name]) => !inputsIn(table).has(name))
  const list = (at: string): number => { const of = literalAt(table, at); return Array.isArray(of) ? of.length : 0 }
  const next = inputs.reduce((one, [name, value], n) => insertAt(one, '/inputs', list('/inputs') + n, { name, value }), table)
  return rows.reduce((one, row, n) => insertAt(one, '/rows', list('/rows') + n, row), next)
}

/**
 * Puts lines in the drafts of other rules, which this person then reads, saves and puts in force on their pages: nothing is sent. Gives for each the address of its first line there; or
 * why there is none, and of which rule: this person may not change it, or the browser keeps nothing, and then none of the drafts is changed. What else was changed in such a draft
 * stays, and an open box of it has the lines too. `of` is the line they are made for: who is named for it anew takes the place of whoever was named before, unless that line was changed.
 */
export async function draftsInto(hm: Hypermedia, person: string, facts: Facts, of: string, all: readonly Into[]): Promise<ReadonlyMap<string, string> | { readonly why: 'yes.may-not' | 'yes.not-kept'; readonly resource: string }> {
  const drafts: { readonly id: string; readonly draft: RuleDraft; readonly resource: string; readonly key: string }[] = []
  for (const { resource, lines } of all) {
    const path = await pathOfRule(hm, { resource }, new AbortController().signal)
    const read = path === undefined ? undefined : await readRule(hm, path, new AbortController().signal)
    if (read?.ok !== true || !mayEdit(read.data) || read.data.active === undefined) return { why: 'yes.may-not', resource }
    const { rule, active } = read.data
    const id = textOf(rule, 'id')
    const inForce = member(active.doc, 'table')
    const kept = ruleDraftOf(person, id)
    const draft: RuleDraft = kept ?? { from: active.id, inForce: active.id, table: canonicalJson(inForce), reason: '' }
    const ready: Record<string, string> = { ...readyIn(kept) }
    let [table, boxed] = [parseJson(draft.table), draft.box === undefined ? undefined : parseJson(draft.box.table)]
    const keys = lines.map(({ role, id: whom, operations, title }) => {
      const name = `${of} ${role}`
      const made = withRole(table, role, whom, operations, title)
      const row = canonicalJson(rowsIn(made.table).find((one) => one['key'] === made.key))
      const isNew = !rowsIn(table).some((one) => one['key'] === made.key)
      table = made.table
      if (ready[name] !== row) {
        // (a box that is open on it may hold a change of it)
        if (draft.box === undefined || !(ready[name] ?? '').includes(`"key":${JSON.stringify(draft.box.line)}`)) [table, boxed] = [withoutReady(table, ready[name]), withoutReady(boxed, ready[name])]
        if (isNew) ready[name] = row
        else Reflect.deleteProperty(ready, name)
      }
      return made.key
    })
    const box = draft.box === undefined ? undefined : { ...draft.box, table: canonicalJson(withLines(boxed, table, keys)) }
    const own = new Set(Object.values(ready))
    const isAlone = draft.from === active.id && draft.box === undefined && draft.typing === undefined && draft.asked === undefined && draft.reason === '' && [...changedLines(inForce, table)].every((key) => rowsIn(table).some((row) => row['key'] === key && own.has(canonicalJson(row))))
    drafts.push({ id, resource, key: keys[0] ?? '', draft: { ...draft, ...(box === undefined ? {} : { box }), name: titleOfRule(rule, facts), table: canonicalJson(table), ready: canonicalJson(ready), made: isAlone ? 'new' : 'beside', line: keys[0] ?? '' } })
  }
  if (!keepRuleDrafts(person, new Map(drafts.map(({ id, draft }) => [id, draft])))) return { why: 'yes.not-kept', resource: drafts[0]?.resource ?? '' }
  return new Map(drafts.map(({ id, resource, key }) => [resource, `${editOfRule(id)}#${encodeURIComponent(`row-${key}`)}`]))
}
