// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The people in a list, as a rule counts them. Whoever may write such a list lets people in, and themselves first, so this is what is asked of the rule of a list
// before another rule leans on it: whom it lets make a record, change one, bring one back or take a step with one. It is read from the lines of the rule and
// nothing is guessed: a line that is not plainly about the owners is one that might let somebody else in.
import { t } from '../i18n'
import { canonicalJson } from '../sdk'
import { member } from './fields'
import { type Choice, EVERYBODY, OWNERS, type People, type Ruled, TEMPLATES, type Table, type Template, tableOf } from './templates'
import { inputsIn, isObject, rowsIn } from './words'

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
  return 'eq' in part ? [part['eq']] : 'in' in part && Array.isArray(part['in']) ? part['in'] : undefined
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
  return 'field' in where ? !STAMPS.has(where['field']) && JSON.stringify(where).includes('"$actor.') : Object.values(where).some(asksWho)
}

/** The resources in whose records a rule looks for whoever asks: its lists of people, whoever wrote the rule. */
export function listsOf(table: unknown): readonly string[] {
  const found = new Set<string>()
  const visit = (value: unknown): void => {
    if (Array.isArray(value)) value.forEach(visit)
    if (!isObject(value)) return
    if (typeof value['resource'] === 'string' && asksWho(value['where'])) found.add(value['resource'])
    Object.values(value).forEach(visit)
  }
  visit(isObject(table) ? member(table, 'inputs') : undefined)
  return [...found]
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
      const open = sets === undefined || to === undefined || !lines.some(({ conditions }) => conditions.some((part) => says(part, `$old.${sets}`, 'eq', to)))
      return [name, { byOthers, open }] as const
    }),
  )
  const text = canonicalJson(table)
  const made = (template: Template): Choice => ({ template, ...(everybody === undefined ? {} : { everybody }), ...(owners === undefined ? {} : { owners }), answers })
  return TEMPLATES.map(made).find((choice) => canonicalJson(tableOf(ruled, choice) satisfies Table) === text)
}

/** What a rule is called when it is one of the ready-made ones. */
export function nameOfTable(ruled: Ruled | undefined, table: unknown): string | undefined {
  const choice = ruled === undefined ? undefined : choiceOf(ruled, table)
  return choice === undefined ? undefined : t(`choice.name-${choice.template}`)
}
