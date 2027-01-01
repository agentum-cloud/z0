// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a line of a rule needs beside it, and the lines that give it: whoever may take a step has to see the record; a line that waits for the yes of others lets nobody in by
// itself; and a yes is asked for and given by the rules of two other resources. A line is read here by its conditions as they are written, so where this finds none that
// does it, the page says that it finds none, and no more.
import type { Hypermedia } from '../sdk'
import { canonicalJson, parseJson } from '../sdk'
import { type RuleDraft, keepRuleDraft, ruleDraftOf } from './drafts'
import { member, textOf } from './fields'
import { writersOf } from './people'
import { ACTION, addLine, isOfCaller, literalAt, ofLine, partsOfLine, rowAt, sameTable, saysWho, withInput } from './rule-edit'
import { editOfRule, mayEdit, pathOfRule, readRule } from './rule-read'
import { t } from '../i18n'
import { isObject, rowsIn, shape } from './words'

const SIGHT = ['get', 'list']
const WRITERS = '"$request.writers"'

/** A comparison with values that are written out: what it compares, whatever the time it speaks of, and with which. */
function valuesOf(node: unknown): { readonly field: string; readonly op: string; readonly values: readonly unknown[] } | undefined {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom)) return undefined
  const { slot, name, op, right } = atom
  const values: readonly unknown[] = Array.isArray(right) ? (right as unknown[]) : [right]
  return values.some((one) => isObject(one)) ? undefined : { field: ['', '$old', '$new'].includes(slot) ? name : `${slot}.${name}`, op: op === 'eq' ? 'in' : op, values }
}
const numberOf = (value: unknown): number => (typeof value === 'string' ? Number.NaN : Number(JSON.stringify(value)))
const DOWN: ReadonlySet<string> = new Set(['lt', 'lte'])
const UP: ReadonlySet<string> = new Set(['gt', 'gte'])

/** Whether a condition of another line holds wherever those of this one do, as far as they say it. */
function follows(node: unknown, from: readonly unknown[]): boolean {
  if (from.some((one) => sameTable(one, node))) return true
  const is = valuesOf(node)
  if (is === undefined) return false
  // (who is no person, and who has not signed in, is none of whom a page speaks)
  if (is.field === '$request.kind' && is.op === 'in' && is.values.includes('person')) return true
  if (is.field === '$actor.present' && is.op === 'in' && is.values[0] === true) return true
  return from.some((one) => {
    const has = valuesOf(one)
    if (has === undefined || has.field !== is.field) return false
    if (has.op === 'in' && is.op === 'in') return has.values.every((value) => is.values.includes(value))
    const [mine, wide] = [numberOf(has.values[0]), numberOf(is.values[0])]
    return (DOWN.has(has.op) && DOWN.has(is.op) && (mine < wide || (mine === wide && (has.op === is.op || is.op === 'lte')))) || (UP.has(has.op) && UP.has(is.op) && (mine > wide || (mine === wide && (has.op === is.op || is.op === 'gte'))))
  })
}

/** Whether a line that allows lets whoever the `i`th line speaks of do each of these, wherever that one holds. */
const isLet = (table: unknown, i: number, actions: readonly string[], but: (node: unknown) => boolean = () => false): boolean => {
  const from = ofLine(table, i)
  return actions.every((action) => rowsIn(table).some((_, k) => {
    if (literalAt(table, `${rowAt(k)}/then/effect`) !== 'allow') return false
    const { acts, elsewhere } = partsOfLine(table, k)
    return !elsewhere && (acts === undefined || acts.names.includes(action)) && ofLine(table, k).every((node) => but(node) || follows(node, from))
  }))
}

/** What a line lets somebody do with a record that they have to see first, where no line is found that lets them see it; none where there is one. `reads`: a record of the resource can be opened at all. */
export function unseenIn(table: unknown, i: number, reads: boolean): readonly string[] {
  const { acts } = partsOfLine(table, i)
  if (!reads || acts === undefined || literalAt(table, `${rowAt(i)}/then/effect`) !== 'allow' || literalAt(table, `${rowAt(i)}/anonymous`) === true) return []
  const does = acts.names.filter((name) => ![...SIGHT, 'create'].includes(name))
  return does.length === 0 || isLet(table, i, ['get']) ? [] : does
}

/** A condition of a change as one of a record that is opened: there is no record before, and none after. */
const atRest = (node: unknown): unknown => parseJson(JSON.stringify(node).replaceAll(/"\$(?:old|new)\.(\w+)"/g, '"$1"'))

/** The table with a line behind the `i`th that lets the same people open the same records, and list them. Who wrote a record is not told of one that is opened, so nothing is asked of that. */
export function alsoSee(table: unknown, i: number, actions: readonly string[]) {
  const rest = ofLine(table, i).filter((node) => !JSON.stringify(node).includes(WRITERS)).map(atRest)
  return addLine(table, { title: t('line.see-title'), when: { all: [{ field: ACTION, in: SIGHT.filter((name) => actions.includes(name)) }, ...rest] }, then: (literalAt(table, `${rowAt(i)}/then`) ?? {}) }, i)
}

/** The table with a line that lets somebody see what the `i`th is about, whoever that one is for; undefined where a line is found that does. */
export function toSee(table: unknown, i: number, id: string, actions: readonly string[]) {
  const rest = [isSomebody(id), ...ofLine(table, i).filter((node) => !isOfCaller(table, node)).map(atRest)]
  const line = { title: t('line.see-title'), when: { all: [{ field: ACTION, in: SIGHT.filter((name) => actions.includes(name)) }, ...rest] }, then: { effect: 'allow' } }
  const tried = addLine(table, { ...line, when: { all: rest }, then: { effect: 'deny' } })
  return !actions.includes('get') || isLet(tried.table, rowsIn(tried.table).length - 1, ['get']) ? undefined : addLine(table, line, i)
}

/** What a line holds back until others have said yes, where no line is found that lets whoever it names do it. (That one is not for what they wrote themselves is no lack.) */
export function undoneIn(table: unknown, i: number): readonly string[] {
  const { acts } = partsOfLine(table, i)
  return acts === undefined || !saysWho(table, i) || isLet(table, i, acts.names, (node) => JSON.stringify(node).includes(WRITERS)) ? [] : acts.names
}
/** The table with a line behind the `i`th that lets the same people do the same, in person where the sign-in says so, and not on what they wrote themselves where that is known. */
export function alsoDo(table: unknown, i: number, { writers, unknown }: { readonly writers: boolean; readonly unknown: boolean }) {
  const { acts } = partsOfLine(table, i)
  const apart = writers ? [{ not: { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }, { ref: '$actor.via' }] } } }] : []
  return addLine(table, { title: t('ask.title-allow'), when: { all: [{ field: ACTION, in: acts?.names ?? [] }, ...(unknown ? [] : [{ field: '$request.kind', eq: 'person' }]), ...ofLine(table, i), ...apart] }, then: { effect: 'allow' } }, i)
}

// ---- Who may ask for a yes, and who may give one: the rules of two resources of core, which their first tables leave to the owners

export const REQUEST = 'approval_request'
export const VOTE = 'approval'

/** A table without the lines that are of other operations alone. */
function about(table: unknown, operations: readonly string[]): unknown {
  if (!isObject(table)) return table
  const isOther = (node: unknown) => {
    const is = valuesOf(node)
    return is?.field === 'operation' && is.op === 'in' && !operations.some((one) => is.values.includes(one))
  }
  return { ...table, rows: rowsIn(table).filter((_, i) => !ofLine(table, i).some(isOther)) }
}
/** Who may make a record of `approval_request`, or of `approval`, by the rule of it in force, for these operations: the owners alone, or others too. */
export const mayMake = (table: unknown, operations: readonly string[]) => writersOf({ has: new Set(['create']), steps: [] }, about(table, operations))

const isSomebody = (id: string) => ({ field: '$actor.id', eq: id })
const MINE = { field: 'created_by', eq: { ref: '$actor.id' } }
const among = (field: string, names: readonly string[]) => ({ field, ...(names.length === 1 ? { eq: names[0] } : { in: names }) })

/** A line that is put in another rule: what changes its table, and the key of the line. One that is there already is not put there twice. */
export type Puts = (table: unknown) => { readonly table: unknown; readonly key: string }
const put = (table: unknown, title: string, when: unknown) => {
  const there = rowsIn(table).find((row) => sameTable(row['when'], when))
  return there === undefined ? addLine(table, { title, when, then: { effect: 'allow' } }) : { table, key: String(there['key']) }
}
/** In the rule of `approval_request`: somebody asks for a yes to these operations, sees what they asked for and takes it back. */
export const putAsks = (id: string, operations: readonly string[], title: string): Puts => (table) => put(table, title, { all: [{ field: ACTION, in: ['get', 'list', 'create', 'cancel'] }, isSomebody(id), among('operation', operations), MINE] })
/** In the same: somebody sees what was asked for, to say yes or no to it. */
export const putSees = (id: string, operations: readonly string[], title: string): Puts => (table) => put(table, title, { all: [{ field: ACTION, in: SIGHT }, isSomebody(id), among('operation', operations)] })
/** In the rule of `approval`: somebody says yes or no to a request for these operations, sees what they said and takes it back. */
export const putGives = (id: string, operations: readonly string[], title: string): Puts => (table) => {
  const [next, name] = withInput(table, { count: { resource: REQUEST, where: { all: [{ field: 'id', eq: { ref: '$record.approval_request_id' } }, among('operation', operations)] } } }, ['asked_for'])
  return put(next, title, { all: [{ field: ACTION, in: ['get', 'list', 'create', 'delete'] }, isSomebody(id), { field: `$input.${name}`, gte: 1 }, MINE] })
}

/**
 * Puts lines in the draft of another rule, which this person then reads, saves and puts in force on the page of that rule: nothing is sent. Gives the address of the first line on
 * that page, or why there is none: this person may not change that rule, or the browser keeps nothing.
 */
export async function draftInto(hm: Hypermedia, person: string, resource: string, lines: readonly Puts[]): Promise<{ readonly page: string } | { readonly why: 'yes.may-not' | 'yes.not-kept' }> {
  const path = await pathOfRule(hm, { resource }, new AbortController().signal)
  const read = path === undefined ? undefined : await readRule(hm, path, new AbortController().signal)
  if (read?.ok !== true || !mayEdit(read.data) || read.data.active === undefined) return { why: 'yes.may-not' }
  const { rule, active } = read.data
  const id = textOf(rule, 'id')
  const kept = ruleDraftOf(person, id)
  const draft: RuleDraft = kept ?? { from: active.id, inForce: active.id, table: canonicalJson(member(active.doc, 'table')), reason: '' }
  let table = parseJson(draft.table)
  const keys = lines.map((line) => {
    const made = line(table)
    table = made.table
    return made.key
  })
  if (!keepRuleDraft(person, id, { ...draft, table: canonicalJson(table), made: '1' })) return { why: 'yes.not-kept' }
  return { page: `${editOfRule(id)}#${encodeURIComponent(`row-${keys[0] ?? ''}`)}` }
}
