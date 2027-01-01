// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page calls a line that was made from the answers to its questions, where nobody typed a name: "Bob: approve up to 100", "Bob sees up to 100", "Above 500 somebody else
// says yes". Every condition of it has to be one that the answers write, and is then said: of any other line the page makes no name, for it could be false. Of a line that allows, two
// are left out, which make it narrower than its name: that they come in person, and that it is not of their own.
// So a name that the page made follows its line while the line is one of the questions, and goes when it is not (Naming, views/rule-edit.tsx).
import { t } from '../i18n'
import type { ResourcePage } from './catalogue'
import { numberText, spaced, words } from './fields'
import { roleIn, valuesOf } from './rule-also'
import { ACTION, groupIn, isUnsaid, literalAt, partsOfLine, putAt, rowAt, sameTable, waitsIn } from './rule-edit'
import { type Terms, actionWords, inputsIn, isObject, isNeutral, isWaiting, joined, plain, rowsIn } from './words'

const MOST = 120
/** What a name is made with: the words of the page, what somebody is called, undefined while that is not known, and the fields that are a state of a record. */
export interface Naming {
  readonly terms: Terms
  readonly called: (id: string) => string | undefined
  readonly states: ReadonlySet<string>
}
export const statesOf = ({ operations }: ResourcePage): ReadonlySet<string> => new Set([...operations.values()].flatMap(({ sets }) => (sets === undefined ? [] : [sets])))
const all = (names: readonly string[], how: 'and' | 'or'): string => plain(joined(names.map((name) => [name]), how))

const ME = { ref: '$actor.id' }
const WROTE = { field: '$request.writers', intersects: { set: [ME, { ref: '$actor.via' }] } }
/** Conditions that the answers write of a line that allows, and a name leaves out: how they come, and that it is not of their own. */
const LEFT_OUT = [{ field: '$request.kind', eq: 'person' }, { field: '$request.kind', in: ['person', 'agent'] }, { field: '$actor.present', eq: true }, { not: WROTE }, { field: 'created_by', ne: ME }]
const MADE = { field: 'created_by', eq: ME }
const isOneOf = (some: readonly unknown[], node: unknown): boolean => some.some((one) => sameTable(one, node))

/** What a condition says of a line in its name; undefined for one that the questions do not write. */
type Part = { readonly who: string; readonly isMany: boolean; readonly isName?: true } | { readonly much: string } | { readonly not: readonly string[] } | { readonly state: readonly string[] } | 'made' | 'wrote' | 'yes' | 'left'
function partOf(table: unknown, node: unknown, { terms, called, states }: Naming): Part | undefined {
  if (isOneOf(LEFT_OUT, node)) return 'left'
  if (sameTable(node, MADE)) return 'made'
  if (sameTable(node, WROTE)) return 'wrote'
  const group = groupIn(node)
  if (group?.how === 'any' && group.of.every((one) => groupIn(one) === undefined && isWaiting(inputsIn(table), one))) return 'yes'
  const [none, more] = group?.how === 'any' && group.of.length === 2 ? group.of : []
  const [nothing, is] = [valuesOf(none), valuesOf(more ?? node)]
  if (is === undefined || (group !== undefined && !(nothing?.field === is.field && nothing.op === 'in' && nothing.values[0] === null))) return undefined
  const { field, op, values } = is
  if (!field.startsWith('$')) {
    if ((op === 'lte' || op === 'gt') && typeof values[0] !== 'string') return { much: t(op === 'lte' ? 'name.up-to' : 'name.above', { n: numberText(JSON.stringify(values[0])) }) + (group === undefined ? '' : t('name.or-none', { field: spaced(field) })) }
    if (group === undefined && op === 'in' && values.length === 1 && values[0] === null) return { much: t('name.none', { field: spaced(field) }) }
    if (group === undefined && op === 'in' && states.has(field) && !JSON.stringify(node).includes('"$new.')) return { state: values.map((one) => words(String(one))) }
    return undefined
  }
  if (group !== undefined) return undefined
  if (field === ACTION && op === 'not_in') return { not: values.map(String) }
  if (field === '$actor.owner' && op === 'in' && values[0] === true) return { who: t('name.owners'), isMany: true }
  if (field === '$actor.id' && op === 'in') {
    const names = values.map((id) => called(String(id)))
    return names.includes(undefined) ? undefined : { who: all(names as string[], 'and'), isMany: names.length > 1, isName: true }
  }
  const read = field.startsWith('$input.') && op === 'gte' && values[0] === 1 ? inputsIn(table).get(field.slice('$input.'.length)) : undefined
  const count = isObject(read) && isObject(read['count']) ? read['count'] : {}
  const where = groupIn(count['where'])?.of ?? [count['where']]
  const isList = where.filter((one) => isObject(one) && sameTable(one['eq'], ME)).length === 1 && where.every((one) => valuesOf(one) !== undefined || (isObject(one) && sameTable(one['eq'], ME)))
  return typeof count['resource'] === 'string' && isList ? { who: t('name.list', { list: terms.many(count['resource']) }), isMany: true } : undefined
}

/** What the `i`th line is called by what it says; undefined for one that the answers could not have made, that is not finished, or that names somebody whose name is not known. */
export function nameOfLine(table: unknown, i: number, naming: Naming): string | undefined {
  if (isUnsaid(literalAt(table, `${rowAt(i)}/when`))) return undefined
  const role = roleIn(table, i)
  const cut = (text: string): string => (Array.from(text).length > MOST ? `${Array.from(text).slice(0, MOST - 1).join('')}…` : text)
  if (role !== undefined) {
    const who = naming.called(role.id)
    return who === undefined ? undefined : cut(t(`yes.title-${role.role}`, { who, what: role.what }))
  }
  const { acts, conditions } = partsOfLine(table, i)
  const nodes = conditions.map((at) => literalAt(table, at))
  const isDeny = literalAt(table, `${rowAt(i)}/then/effect`) === 'deny'
  // (that there is a number is said by the limit beside it)
  const isSaid = (node: unknown) => nodes.some((one) => one !== node && ['gt', 'lte'].includes(valuesOf(one)?.op ?? '') && sameTable(node, { field: isObject(one) ? one['field'] : '', ne: null }))
  const parts = nodes.filter((node) => !isSaid(node)).map((node) => partOf(table, node, naming))
  const [whos, muches, nots] = [parts.flatMap((one) => (typeof one === 'object' && 'who' in one ? [one] : [])), parts.flatMap((one) => (typeof one === 'object' && 'much' in one ? [one.much] : [])), parts.flatMap((one) => (typeof one === 'object' && 'not' in one ? [one.not] : []))]
  const states = parts.flatMap((one) => (typeof one === 'object' && 'state' in one ? [one.state] : []))
  const own = parts.filter((one) => one === 'made' || one === 'wrote')
  const waits = waitsIn(table, i)
  if (parts.includes(undefined) || (isDeny && parts.includes('left')) || [whos, muches, nots, states, own].some((some) => some.length > 1) || (nots.length > 0 && acts !== undefined) || parts.includes('yes') !== waits || acts?.names.length === 0) return undefined
  const { who, isMany, isName } = whos[0] ?? { who: t(own[0] === undefined ? 'name.everybody' : `name.who-${own[0]}`), isMany: false, isName: undefined }
  const isOfSomebody = whos.length > 0 || own.length > 0
  const which = (whos.length > 0 && own[0] !== undefined ? t(`name.own-${own[0]}`) : '') + (states[0] === undefined ? '' : t('name.state', { states: all(states[0], 'or') }))
  const [much = ''] = muches
  const does = acts !== undefined ? plain(joined(actionWords(acts.names), 'or')) : nots[0] === undefined ? t('name.anything') : t('name.anything-but', { actions: plain(joined(actionWords(nots[0]), 'or')) })
  const places = { who, action: does, much }
  const wanted = waits ? (/"lt":(\d+)/.exec(JSON.stringify(nodes.filter((node) => isWaiting(inputsIn(table), node))))?.[1] ?? '1') : ''
  const said = waits
    ? t(`name.yes${isOfSomebody ? '-who' : ''}${much === '' ? '-to' : ''}`, { ...places, yes: wanted === '1' ? t('name.one-yes') : t('name.several-yes', { n: wanted }) }).trim()
    : t(isDeny ? 'name.deny' : acts?.names.every((one) => one === 'get' || one === 'list') === true ? (isMany ? 'name.see' : 'name.sees') : 'name.allow', places)
  return cut((isName === true ? said : said.charAt(0).toLocaleUpperCase() + said.slice(1)) + which) // (a name or an address keeps its letters)
}

/** The table whose lines with these keys are called after what they say; one that is given a name keeps it. */
export const namedLines = (table: unknown, keys: readonly string[], naming: Naming): unknown =>
  rowsIn(table).reduce<unknown>((next, row, i) => (keys.includes(String(row['key'])) && row['title'] === undefined ? putAt(next, `${rowAt(i)}/title`, nameOfLine(table, i, naming)) : next), table)

/** Each line with the name that the page gave it, which may be none; false for one that somebody else named. */
export type Owned = ReadonlyMap<string, string | undefined | false>
/**
 * The table whose lines have their names after a change, and whose they are. A line that says what it said in the table it began with is left as it is, and so is a name that
 * somebody typed. `before`: whose they were.
 */
export function renamed(table: unknown, base: unknown, before: Owned, naming: Naming): { readonly table: unknown; readonly owned: Owned } {
  const was = new Map(rowsIn(base).map((row) => [String(row['key']), row]))
  const owned = new Map<string, string | undefined | false>()
  const next = rowsIn(table).reduce<unknown>((now, row, i) => {
    const key = String(row['key'])
    const title = typeof row['title'] === 'string' ? row['title'] : undefined
    const name = nameOfLine(table, i, naming)
    const isOwn = before.has(key) ? before.get(key) === title : title === undefined && !was.has(key) && isNeutral(key)
    if (!isOwn && (name === undefined || title !== name)) {
      owned.set(key, false)
      return now
    }
    const isLeft = sameTable(was.get(key), row)
    owned.set(key, isLeft ? title : name)
    return isLeft || name === title ? now : putAt(now, `${rowAt(i)}/title`, name)
  }, table)
  return { table: next, owned }
}
