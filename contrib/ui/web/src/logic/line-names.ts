// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a line that the page makes is called where whoever makes it does not say: "Bob: approve up to 100", "Bob sees up to 100", "Above 500 somebody else says yes". It is made of
// the line, once: a name does not follow what is changed in the line afterwards, and the page says where it still says another number (stillSaid, rule-edit.ts).
import { t } from '../i18n'
import { numberText } from './fields'
import { valuesOf } from './rule-also'
import { ACTION, isUnsaid, literalAt, ofLine, partsOfLine, putAt, rowAt, waitsIn } from './rule-edit'
import { type Terms, actionWords, inputsIn, isObject, joined, plain, rowsIn } from './words'

const MOST = 120
/** What somebody is called; undefined while that is not known. */
export type Called = (id: string) => string | undefined
const all = (names: readonly string[], how: 'and' | 'or'): string => plain(joined(names.map((name) => [name]), how))

/** Who a line is for, and whether that is several. */
function whoOf(table: unknown, nodes: readonly unknown[], terms: Terms, called: Called): readonly [who: string, isMany: boolean] | undefined {
  const values = nodes.map(valuesOf)
  const ids = values.find((one) => one?.field === '$actor.id' && one.op === 'in')?.values
  if (ids !== undefined) {
    const names = ids.map((id) => called(String(id)))
    return names.includes(undefined) ? undefined : [all(names as string[], 'and'), names.length > 1]
  }
  if (values.some((one) => one?.field === '$actor.owner' && one.values[0] === true)) return [t('name.owners'), true]
  for (const one of values) {
    const read = one?.field.startsWith('$input.') === true ? inputsIn(table).get(one.field.slice('$input.'.length)) : undefined
    const count = isObject(read) && isObject(read['count']) ? read['count'] : undefined
    if (typeof count?.['resource'] === 'string' && JSON.stringify(count).includes('"$actor.id"')) return [t('name.list', { list: terms.many(count['resource']) }), true]
  }
  return nodes.some((node) => /"created_by","eq":\{"ref":"\$actor\.id"|^\{"field":"\$request\.writers","intersects"/.test(JSON.stringify(node))) ? [t('name.maker'), false] : undefined
}

/** " up to 100", " above 500"; nothing for a line that compares no number. */
function muchOf(nodes: readonly unknown[]): string {
  const flat = nodes.flatMap((node) => (isObject(node) && Array.isArray(node['any']) ? (node['any'] as unknown[]) : [node]))
  const one = flat.map(valuesOf).find((is) => is !== undefined && !is.field.startsWith('$') && ['lt', 'lte', 'gt', 'gte'].includes(is.op) && typeof is.values[0] !== 'string')
  return one === undefined ? '' : t(one.op === 'lt' || one.op === 'lte' ? 'name.up-to' : 'name.above', { n: numberText(JSON.stringify(one.values[0])) })
}

/** What the `i`th line may be called; undefined for one that is not finished, or that names somebody whose name is not known. */
function nameOfLine(table: unknown, i: number, terms: Terms, called: Called): string | undefined {
  if (isUnsaid(literalAt(table, `${rowAt(i)}/when`))) return undefined
  const nodes = ofLine(table, i)
  const who = whoOf(table, nodes, terms, called)
  if (who === undefined && nodes.some((node) => valuesOf(node)?.field === '$actor.id')) return undefined
  const [name, isMany] = who ?? [t('name.everybody'), false]
  const much = muchOf(nodes)
  const { acts } = partsOfLine(table, i)
  const not = nodes.map(valuesOf).find((one) => one?.field === ACTION && one.op === 'not_in')?.values
  const does = acts !== undefined ? plain(joined(actionWords(acts.names), 'or')) : not === undefined ? t('name.anything') : t('name.anything-but', { actions: plain(joined(actionWords(not.map(String)), 'or')) })
  const places = { who: name, action: does, much }
  const isDeny = literalAt(table, `${rowAt(i)}/then/effect`) === 'deny'
  const wanted = /"lt":(\d+)/.exec(JSON.stringify(partsOfLine(table, i).conditions.map((at) => literalAt(table, at)).filter((node) => !nodes.includes(node))))?.[1] ?? '1'
  const said = waitsIn(table, i)
    ? t(`name.yes${who === undefined ? '' : '-who'}${much === '' ? '-to' : ''}`, { ...places, yes: wanted === '1' ? t('name.one-yes') : t('name.several-yes', { n: wanted }) }).trim()
    : t(isDeny ? 'name.deny' : acts?.names.every((one) => one === 'get' || one === 'list') === true ? (isMany ? 'name.see' : 'name.sees') : 'name.allow', places)
  const text = said.charAt(0).toLocaleUpperCase() + said.slice(1)
  return Array.from(text).length > MOST ? `${Array.from(text).slice(0, MOST - 1).join('')}…` : text
}

/** The table whose lines with these keys are called after what they say; `but`: the one that was given a name. One that has none of its own keeps what it is called. */
export const namedLines = (table: unknown, keys: readonly string[], terms: Terms, called: Called, but?: string): unknown =>
  rowsIn(table).reduce<unknown>((next, row, i) => {
    const name = keys.includes(String(row['key'])) && row['key'] !== but ? nameOfLine(table, i, terms, called) : undefined
    return name === undefined ? next : putAt(next, `${rowAt(i)}/title`, name)
  }, table)
