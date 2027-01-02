// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is on the screen of a rule, read back: the page that components/drawn.tsx makes is the only thing this looks at, and what comes of it is a tree again. It knows nothing of how
// that page is made. Beside it stands the tree as it is written, walked by this module too (`walked`): with the label of each name in its place, and with what says the same said
// one way: a `not` over a comparison is the comparison the other way round, and a `not` over an "any" is a group of none.
import { render } from '@testing-library/react'
import { Named } from '../components/actor'
import { Draw } from '../components/drawn'
import type { Drawn } from '../logic/words'
import { isObject } from './grammar'

/** The page of something that is drawn, with each id in its own letters. */
export function pageOf(of: Drawn): Element {
  const called = ({ text }: { readonly text: string }) => ({ state: 'known' as const, text: `#${text}`, start: `#${text}` })
  const { container, unmount } = render(<Named by={called}><main><Draw of={of} /></main></Named>)
  const main = container.cloneNode(true).firstChild
  unmount()
  if (!(main instanceof Element)) throw new Error('nothing is drawn')
  return main
}

type Token = { readonly is: 'text' | 'value' | 'input' | 'raw'; readonly text: string }
const MARKS: Readonly<Record<string, Token['is']>> = { STRONG: 'value', I: 'input', CODE: 'raw' }
const tokensIn = (node: Node): readonly Token[] =>
  [...node.childNodes].flatMap((one): readonly Token[] => (one instanceof Element ? (MARKS[one.tagName] === undefined ? tokensIn(one) : [{ is: MARKS[one.tagName] ?? 'text', text: one.textContent }]) : [{ is: 'text', text: one.textContent ?? '' }]))
/** Texts that stand beside each other are one. */
const together = (tokens: readonly Token[]): readonly Token[] => tokens.reduce<Token[]>((all, one) => { const last = all.at(-1); return last?.is === 'text' && one.is === 'text' ? [...all.slice(0, -1), { is: 'text', text: last.text + one.text }] : [...all, one] }, [])

const GROUPS: Readonly<Record<string, string>> = { 'All of these': 'all', 'Any of these': 'any', 'None of these': 'none' }
const SIGNS: Readonly<Record<string, string>> = {
  ':': 'eq', ': not': 'ne', ' >': 'gt', ' ≥': 'gte', ' <': 'lt', ' ≤': 'lte', ': one of': 'in', ': none of': 'not_in', ': includes': 'has', ': does not include': 'lacks', ': includes at least one of': 'intersects', ': includes none of': 'apart',
  ': includes nothing but': 'subset', ': includes something else than': 'not-subset', ': includes all of': 'superset', ': does not include all of': 'not-superset', ': empty': 'eq null', ': not empty': 'ne null',
}
const SIGN = new RegExp(`^(.*?)(${Object.keys(SIGNS).toSorted((a, b) => b.length - a.length).join('|')})(?: |$)`)
const SPANS: Readonly<Record<string, number>> = { day: 86_400, hour: 3600, minute: 60, second: 1 }
const numberIn = (text: string) => text.replaceAll(',', '')

const THROUGH = 'The agents and apps they act through'
/** The comparisons that have a text of their own. */
const FIXED: Readonly<Record<string, unknown>> = { 'Acts through an agent or an app': { field: THROUGH, intersects: { name: THROUGH } }, 'Acts through no agent or app': { field: THROUGH, apart: { name: THROUGH } } }

/** A value that stands between its marks: a text in quotation marks, a number by its digits, a yes or no, nothing, a length of time in seconds, an id, and else a word of a list. */
function valueIn(text: string): unknown {
  if (/^“.*”$/s.test(text)) return { text: text.slice(1, -1) }
  if (/^-?[\d,]+(\.\d+)?$/.test(text)) return { number: numberIn(text) }
  if (text === 'yes' || text === 'no') return text === 'yes'
  if (text === 'nothing') return null
  if (text === 'now') return { now: 0 }
  const [, span, side] = /^((?:[\d,]+ (?:day|hour|minute|second)s? ?)+)(ago|from now|)$/.exec(text) ?? []
  const far = [...(span ?? '').matchAll(/([\d,]+) (day|hour|minute|second)/g)].reduce((sum, [, n = '', unit = '']) => sum + Number(numberIn(n)) * (SPANS[unit] ?? Number.NaN), 0)
  if (side !== undefined) return side === '' ? { seconds: far } : { now: (side === 'ago' ? -1 : 1) * far }
  return { word: text }
}
/** What stands on the right, with its brackets, its order and the names of what is worked out. */
function rightIn(tokens: readonly Token[]): unknown {
  const all = tokens.flatMap(({ is, text }): readonly unknown[] => (is === 'text' ? text.split(/(\(|\)|, | or | [+−×÷] )/).filter((one) => one !== '') : is === 'value' ? [[valueIn(text)]] : is === 'input' ? [[{ input: text }]] : [[{ raw: text }]]))
  let at = 0
  const one = (): unknown => {
    const now = all[at++]
    if (Array.isArray(now)) return now[0]
    if (now === '(') return many('')
    if (all[at] === '(') { at++; return many(String(now)) }
    return { name: now }
  }
  const expression = (min = 1, first = one()): unknown => {
    let left = first
    while (typeof all[at] === 'string') {
      const sign = String(all[at]).trim()
      const strength = ['×', '÷'].includes(sign) ? 2 : ['+', '−'].includes(sign) ? 1 : 0
      if (strength < min) break
      at++
      left = { [sign]: [left, expression(strength + 1)] }
    }
    return left
  }
  const many = (called: string): unknown => {
    const first = one()
    const grouped = /^ [+−×÷] $/.test(String(all[at]))
    const of = [expression(1, first)]
    while (all[at] === ', ') { at++; of.push(expression()) }
    if (all[at++] !== ')') throw new Error('missing closing bracket')
    return called === '' && grouped && of.length === 1 ? of[0] : { [called || 'set']: of }
  }
  const found = [expression()]
  while (all[at] === ' or ' || all[at] === ', ') { at++; found.push(expression()) }
  if (at !== all.length) throw new Error(`more is drawn than was read: ${JSON.stringify(all)}`)
  return found.length === 1 ? found[0] : { or: found }
}

/** What one thing that is drawn says, as a tree. */
export function readBack(of: Element): unknown {
  const group = of.querySelector(':scope > fieldset')
  if (group !== null) {
    const label = group.querySelector(`[id="${group.getAttribute('aria-labelledby') ?? ''}"]`)?.textContent ?? ''
    return { [GROUPS[label] ?? label]: [...group.querySelectorAll(':scope > ul > li')].map(readBack) }
  }
  const list = of.querySelector(':scope > dl')
  if (list !== null) return [...list.querySelectorAll(':scope > div')].map((one) => [one.querySelector(':scope > dt')?.textContent, readBack(one.querySelector(':scope > dd') ?? one)])
  const is = of.querySelector(':scope > [data-is]')
  is?.querySelector(':scope > span')?.remove() // (that it says whose a record is)
  const [first, ...rest] = together(tokensIn(is ?? of))
  if (is === null && FIXED[first?.text ?? ''] !== undefined) return FIXED[first?.text ?? '']
  if (is === null) return rightIn(first === undefined ? [] : [first, ...rest])
  const isNamed = first?.is === 'text'
  const [left, after, ...right] = isNamed ? [undefined, first, ...rest] : [first, ...rest]
  const [whole = '', label = '', sign = ''] = SIGN.exec(after?.text ?? '') ?? []
  const op = SIGNS[sign] ?? '?'
  const field = left === undefined ? label : { [left.is]: left.text }
  const value = [...(after !== undefined && after.text.length > whole.length ? [{ is: 'text', text: after.text.slice(whole.length) } as const] : []), ...right]
  const said = op.endsWith(' null') ? null : rightIn(value)
  return { field, [op.replace(' null', '')]: said }
}

// ---- The tree as it is written

/** The other way round of each comparison; of one that has none in the grammar the `not` stays over it. */
const TURNED: Readonly<Record<string, string>> = { eq: 'ne', ne: 'eq', gt: 'lte', lte: 'gt', lt: 'gte', gte: 'lt', in: 'not_in', not_in: 'in', has: 'lacks', lacks: 'has', intersects: 'apart', subset: 'not-subset', superset: 'not-superset' }
const SUMS: Readonly<Record<string, string>> = { '+': '+', '-': '−', '*': '×', '/': '÷' }
const isNumber = (value: unknown): boolean => typeof value === 'number' || (typeof value === 'object' && value !== null && /^-?\d/.test(JSON.stringify(value)))
const secondsIn = (text: string): number => (text.startsWith('-') ? -1 : 1) * [...text.matchAll(/(\d+)([hms])/g)].reduce((sum, [, n, unit]) => sum + Number(n) * ({ h: 3600, m: 60, s: 1 }[unit ?? ''] ?? Number.NaN), 0)

/** What the labels are: of a name on either side, and of a value of a closed list beside a name; undefined for a text that stands in quotation marks. */
export interface Labels {
  readonly name: (path: string) => unknown
  readonly word: (path: string, value: string) => string | undefined
  /** What a comparison is called that has a text of its own. */
  readonly fixed?: (node: unknown) => unknown
}
function valueOf(value: unknown, path: string, labels: Labels): unknown {
  if (isNumber(value)) return path === '$request.auth_age' ? { seconds: Number(value) } : { number: JSON.stringify(value) }
  if (typeof value === 'string') { const word = labels.word(path, value); return /^[0-9a-f-]{36}$/.test(value) ? { name: `#${value}` } : word === undefined ? { text: value } : { word } }
  if (!isObject(value)) return value
  const [[name, of] = ['', undefined]] = Object.entries(value)
  if (name === 'ref') { const said = labels.name(String(of)); return typeof said === 'string' ? { name: said } : said }
  if (name === 'now') return { now: secondsIn(String(of)) + 0 }
  const args = (Array.isArray(of) ? (of as unknown[]) : [of]).map((one) => valueOf(one, name === 'set' || ['union', 'intersection', 'difference'].includes(name) ? path : '', labels))
  if (name === 'set') return args.length === 0 ? { word: 'an empty list' } : { set: args }
  return { [SUMS[name] ?? name.replaceAll('_', ' ')]: args }
}
const hasSeveral = (value: unknown): boolean => isObject(value) && 'or' in value
export function walked(node: unknown, labels: Labels): unknown {
  if (!isObject(node)) throw new Error(`no condition: ${JSON.stringify(node)}`)
  const own = labels.fixed?.(node)
  if (own !== undefined) return own
  const { field, ...rest } = node
  const [[name, of] = ['', undefined]] = Object.entries(rest)
  if (typeof field === 'string') {
    const all = Array.isArray(of) ? (of as unknown[]).map((one) => valueOf(one, field, labels)) : undefined
    // (of several values the "or" between them says that they are a list)
    return { field: labels.name(field), [name === 'in' && all !== undefined && all.length > 1 ? 'eq' : name]: all === undefined ? valueOf(of, field, labels) : all.length === 1 ? all[0] : { or: all } }
  }
  if (name !== 'not') return { [name]: (of as unknown[]).map((one) => walked(one, labels)) }
  const inner = walked(of, labels) as Readonly<Record<string, unknown>>
  const [op = ''] = Object.keys(inner).filter((one) => one !== 'field')
  if ('field' in inner && TURNED[op] !== undefined) return { field: inner['field'], [hasSeveral(inner[op]) ? (op === 'eq' ? 'not_in' : 'eq') : TURNED[op]]: inner[op] }
  return { none: isObject(of) && 'any' in of ? inner['any'] : [inner] }
}
