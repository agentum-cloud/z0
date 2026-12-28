// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The people in a list, as a rule counts them. Whoever may write such a list lets people in, and themselves first, so this is what is asked of the rule of a list
// before another rule leans on it: whom it lets make a record, change one, bring one back or take a step with one. It is read from the lines of the rule and
// nothing is guessed: a line that is not plainly about the owners is one that might let somebody else in.
import { t } from '../i18n'
import { canonicalJson } from '../sdk'
import type { Ruled } from './catalogue'
import { TEMPLATES, type Whole } from './templates'
import { inputsIn, inputsOf, isObject, rowsIn } from './words'

/**
 * Who may write a list, by the rule in force of it: `owners` when every line that could let somebody write it asks for an owner of the app; `others` when a line
 * lets people do it who are none; `unsure` when a line depends on something else (a person by name, a flow, a module, another count); `closed` when there is none.
 */
export type Writers = 'owners' | 'others' | 'unsure' | 'closed'

const all = (value: unknown): readonly unknown[] => (Array.isArray(value) ? value : [])

/** The conditions that hold all of them where a line does. */
function parts(when: unknown): readonly unknown[] {
  if (when === undefined) return []
  return isObject(when) && Object.keys(when).length === 1 && Array.isArray(when['all']) ? when['all'].flatMap(parts) : [when]
}

/** `field op value`, and nothing else in it. */
const says = (part: unknown, field: string, op: string, value: unknown): boolean => isObject(part) && canonicalJson(part) === canonicalJson({ field, [op]: value })
const isOwner = (part: unknown): boolean => says(part, '$actor.owner', 'eq', true) || says(part, '$actor.owner', 'ne', false)
const isNoOwner = (part: unknown): boolean => says(part, '$actor.owner', 'eq', false) || says(part, '$actor.owner', 'ne', true)

/** The operations a comparison of the action names; undefined for any other condition. */
function named(part: unknown): readonly unknown[] | undefined {
  if (!isObject(part) || part['field'] !== '$request.action' || Object.keys(part).length !== 2) return undefined
  const asked = 'eq' in part ? [part['eq']] : 'in' in part && Array.isArray(part['in']) ? (part['in'] as unknown[]) : [undefined]
  return asked.every((name) => typeof name === 'string') ? asked : undefined // (what is worked out when somebody asks may be any of them)
}

/** What leaves a line open to anybody who signs in: what kind of caller they are, that they are one, and that the record is theirs, which a new one always is. */
const isAnybody = (part: unknown): boolean =>
  (isObject(part) && part['field'] === '$request.kind' && ('in' in part ? all(part['in']).includes('person') : part['eq'] === 'person')) || says(part, '$actor.present', 'eq', true) || says(part, 'created_by', 'eq', { ref: '$actor.id' })

/** What brings somebody into a list: a new record, a changed one, one that is brought back, a step. (Reading brings in nobody, and a delete only takes out.) */
const letsIn = ({ has, steps }: Pick<Ruled, 'steps' | 'has'>): readonly string[] => [...['create', 'update', 'patch', 'restore'].filter((name) => has.has(name)), ...steps.map(({ name }) => name)]

const FRAME = canonicalJson(['PRIORITY', { name: 'effect', values: ['deny', 'allow'] }, { effect: 'deny' }])

export function writersOf(ruled: Pick<Ruled, 'steps' | 'has'>, table: unknown): Writers {
  // (what a permission has around its lines: a refusal wins, and what no line allows is refused)
  if (!isObject(table) || canonicalJson([table['hit'], all(table['outputs']).find((one) => isObject(one) && one['name'] === 'effect'), table['default']]) !== FRAME) return 'unsure'
  const rows = rowsIn(table).map((row) => {
    const conditions = parts(row['when'])
    const actions = conditions.map(named).filter((some) => some !== undefined)
    const then = row['then']
    return { conditions, allows: !isObject(then) || then['effect'] !== 'deny', mayBe: (name: string) => actions.every((some) => some.includes(name)) }
  })
  let found: Writers = 'owners'
  for (const name of letsIn(ruled)) {
    const about = rows.filter(({ mayBe }) => mayBe(name))
    const refusals = about.filter(({ allows }) => !allows)
    // a line that refuses whoever is no owner, and asks for nothing else
    if (refusals.some(({ conditions }) => conditions.some(isNoOwner) && conditions.every((part) => isNoOwner(part) || named(part) !== undefined))) continue
    for (const { conditions } of about.filter(({ allows }) => allows)) {
      if (conditions.some(isOwner)) continue
      const open = refusals.length === 0 && conditions.every((part) => named(part) !== undefined || isAnybody(part))
      found = open ? 'others' : found === 'others' ? found : 'unsure'
    }
  }
  return found
}

/** Whoever made a record is no field that somebody else writes. */
const STAMPS: ReadonlySet<unknown> = new Set(['created_by', 'updated_by', 'created_via'])
/** Whether a condition compares a field that people write with who asks. */
function asksWho(where: unknown): boolean {
  if (Array.isArray(where)) return where.some(asksWho)
  if (!isObject(where)) return false
  return 'field' in where && !('resource' in where) ? !STAMPS.has(where['field']) && JSON.stringify(where).includes('"$actor.') : Object.values(where).some(asksWho)
}

/** The resources that a value reads, however deep. */
function readIn(value: unknown): readonly string[] {
  if (Array.isArray(value)) return value.flatMap(readIn)
  if (!isObject(value)) return []
  return [...(typeof value['resource'] === 'string' ? [value['resource']] : []), ...Object.values(value).flatMap(readIn)]
}
/** The comparisons of a condition, however deep. */
function atomsOf(value: unknown): readonly object[] {
  if (Array.isArray(value)) return value.flatMap(atomsOf)
  if (!isObject(value)) return []
  return 'field' in value && typeof value['field'] === 'string' && value['resource'] === undefined ? [value] : Object.values(value).flatMap(atomsOf)
}

/**
 * The resources in whose records a rule looks for whoever asks: its lists of people, whoever wrote the rule. Such a list may be counted, or read as the ids it holds
 * and compared with who asks in a line, or in a read after it: what is read by way of who asks decides too, and so does all that a value is made of which who asks is
 * compared with. It names one too many rather than one too few: of each the page says who may write it.
 */
export function listsOf(table: unknown): readonly string[] {
  const inputs = inputsIn(table)
  const reads = (name: string): readonly string[] => inputsOf(inputs, inputs.get(name))
  /** Those that are read by who asks, themselves or through another. */
  const byWho = new Set<string>()
  for (const [name, value] of inputs) {
    if (asksWho(value) || JSON.stringify(value ?? null).includes('"from":{"ref":"$actor.') || inputsOf(new Map(), value).some((other) => byWho.has(other))) byWho.add(name) // (an input reads only those before it)
  }
  const compared = [...inputs.values(), ...rowsIn(table).map((row) => row['when'])].flatMap(atomsOf).map((atom) => JSON.stringify(atom)).filter((atom) => atom.includes('$actor.'))
  const asked = compared.flatMap((atom) => inputsOf(new Map(), atom === '' ? null : (JSON.parse(atom) as unknown))).flatMap((name) => [name, ...reads(name)])
  return [...new Set([...byWho, ...asked].flatMap((name) => readIn(inputs.get(name))))]
}

/** A matching refusal keeps the parts even in a table written by hand. Otherwise only a saved choice says they were left open. */
export function partsOf(whole: Whole, table: unknown, choice: unknown): 'kept' | 'open' | 'unsure' {
  const k = whole.keeper
  if (k !== undefined && canonicalJson(inputsIn(table).get(k.input) ?? null) === canonicalJson(k.value) && rowsIn(table).some((row) => isObject(row['then']) && row['then']['effect'] === 'deny' && canonicalJson(row['when'] ?? null) === canonicalJson(k.when))) return 'kept'
  const byEdge = isObject(choice) ? choice['parts'] : undefined
  const answer = isObject(byEdge) ? byEdge[whole.edge] : undefined
  return isObject(answer) && answer['changes_after'] === true ? 'open' : 'unsure'
}

/** The service keeps the name with a choice. A hand-written table has none, whatever its reason says. */
export function nameOfTable(choice: unknown): string | undefined {
  const name = TEMPLATES.find((one) => isObject(choice) && choice['name'] === one)
  return name === undefined ? undefined : t(`choice.name-${name}`)
}

/** The parts of the program that a rule has lines for: one that writes as itself needs a line, and the app refuses to put a rule in force that has none for it. */
export const handlersOf = (table: unknown): readonly string[] => [
  ...new Set(rowsIn(table).flatMap((row) => atomsOf(row['when'])).flatMap((atom) => ('field' in atom && atom.field === '$request.handler' ? Object.values(atom).flat() : [])).filter((name) => typeof name === 'string' && name !== '' && name !== '$request.handler') as string[]),
]
