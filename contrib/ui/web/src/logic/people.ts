// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The people in a list, as a rule counts them. Whoever may write such a list lets people in, and themselves first, so this is what is asked of the rule of a list
// before another rule leans on it: whom it lets make a record, change one, bring one back or take a step with one. It is read from the lines of the rule and
// nothing is guessed: a line that is not plainly about the owners is one that might let somebody else in.
import { t } from '../i18n'
import { canonicalJson } from '../sdk'
import { type Choice, EVERYBODY, OWNERS, type People, type Ruled, TEMPLATES, type Table, type Template, type Whole, keeperOf, offeredFor, tableOf } from './templates'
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
const letsIn = ({ has, steps }: Ruled): readonly string[] => [...['create', 'update', 'patch', 'restore'].filter((name) => has.has(name)), ...steps.map(({ name }) => name)]

const FRAME = canonicalJson(['PRIORITY', { name: 'effect', values: ['deny', 'allow'] }, { effect: 'deny' }])

export function writersOf(ruled: Ruled, table: unknown): Writers {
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

/** The people that a count of a rule is of, when it is one of those the templates make. */
function peopleOf(value: unknown): People | undefined {
  const count = isObject(value) && isObject(value['count']) ? value['count'] : undefined
  if (count === undefined || typeof count['resource'] !== 'string') return undefined
  const conditions = parts(count['where']).filter(isObject)
  const filled = new Set(conditions.filter((one) => one['ne'] === null).map((one) => one['field']))
  const own = conditions.find((one) => isObject(one['eq']))
  const only = conditions.find((one) => typeof one['eq'] === 'string')
  if (own === undefined || typeof own['field'] !== 'string') return undefined
  return {
    resource: count['resource'],
    edge: own['field'],
    ...(filled.has(own['field']) ? { optional: true } : {}),
    ...(only === undefined ? {} : { only: { field: String(only['field']), value: String(only['eq']), ...(filled.has(only['field']) ? { optional: true } : {}) } }),
  }
}

/** Whether a rule has the line that keeps the parts of a whole once it is decided, with the count that the line reads, to the letter. */
function keeps(ruled: Ruled, whole: Whole, table: unknown): boolean {
  const { name, value, when } = keeperOf(ruled, whole)
  const isRefusal = (then: unknown): boolean => isObject(then) && then['effect'] === 'deny'
  return canonicalJson(inputsIn(table).get(name) ?? null) === canonicalJson(value) && rowsIn(table).some((row) => isRefusal(row['then']) && canonicalJson(row['when'] ?? null) === canonicalJson(when))
}

/**
 * What the rule in force of a part does once its whole is decided: it keeps the part; or it lets it be changed, where it is one of the ready-made rules without that
 * line; or it is written in another way, and nobody can say here.
 */
export function partsOf(ruled: Ruled, whole: Whole, table: unknown): 'kept' | 'open' | 'unsure' {
  return keeps(ruled, whole, table) ? 'kept' : choiceOf(ruled, table) === undefined ? 'unsure' : 'open'
}

/**
 * The choice that makes this very table; undefined when none does. What the table seems to have been chosen by is only where the search begins: the table is made
 * again from it, and it is one of the templates when the two are equal, whatever anybody has written beside it.
 */
export function choiceOf(ruled: Ruled, table: unknown): Choice | undefined {
  const inputs = inputsIn(table)
  const [everybody, owners] = [peopleOf(inputs.get(EVERYBODY)), peopleOf(inputs.get(OWNERS))]
  const rows = rowsIn(table)
  const lines = rows.map((row) => ({ key: row['key'], conditions: parts(row['when']) }))
  const answers = Object.fromEntries(
    ruled.steps.map(({ name, sets, to }) => {
      const byOthers = lines.some(({ key, conditions }) => key === 'not-your-own' && conditions.some((part) => named(part)?.includes(name) === true))
      const open = sets === undefined || to === undefined || !lines.some(({ key, conditions }) => /-stays(-\d+)?$/.test(String(key)) && conditions.some((part) => says(part, `$old.${sets}`, 'eq', to)))
      return [name, { byOthers, open }] as const
    }),
  )
  const text = canonicalJson(table)
  const openParts = ruled.wholes.filter((whole) => !keeps(ruled, whole, table)).map(({ edge }) => edge)
  const made = (template: Template): Choice => ({ openParts, template, ...(everybody === undefined ? {} : { everybody }), ...(owners === undefined ? {} : { owners }), answers })
  return TEMPLATES.map(made).find((choice) => canonicalJson(tableOf(ruled, choice) satisfies Table) === text)
}

/** What a rule is called when it is one of the ready-made ones that are offered for the resource. */
export function nameOfTable(ruled: Ruled | undefined, table: unknown): string | undefined {
  const choice = ruled === undefined ? undefined : choiceOf(ruled, table)
  return ruled === undefined || choice === undefined || !offeredFor(ruled).includes(choice.template) ? undefined : t(`choice.name-${choice.template}`)
}

/** The parts of the program that a rule has lines for: one that writes as itself needs a line, and the app refuses to put a rule in force that has none for it. */
export const handlersOf = (table: unknown): readonly string[] => [
  ...new Set(rowsIn(table).flatMap((row) => atomsOf(row['when'])).flatMap((atom) => ('field' in atom && atom.field === '$request.handler' ? Object.values(atom).flat() : [])).filter((name) => typeof name === 'string' && name !== '' && name !== '$request.handler') as string[]),
]
