// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The ready-made rules a person chooses from. Each is a function: from what the catalogue says of a resource, who is meant by "everybody" and by "an owner", and
// the answers about its steps, to an ordinary table, which is then the whole rule and nothing beside it. Every line names what it is about, so an action the resource
// gains later is open to nobody by it; the one line that names nothing is that of the owners of the app, whose a new action is until a rule gives it to others.
//
// It imports types alone: templates_test.go of contrib/ui runs it as it is, over every resource of every example, and has the tables saved by a real application.
import type { FieldDoc } from '../sdk'

/** A step: an action of the resource beside those that every resource has. */
export interface Step {
  readonly name: string
  /** The field it changes and the state it ends in, where that is always the same one. */
  readonly sets?: string
  readonly to?: string
  /** It leads back to the state in which a record is made, so nothing is decided by it. */
  readonly back: boolean
  /** A record may have no state at all. */
  readonly optional: boolean
}

/**
 * Whether a record may have nothing in a field, as far as the documents say: a value that is there from the first is no proof, for it may be taken away, but where
 * only a step changes the field it is there to stay. A line that compares such a field says that it asks for the filled ones, or one empty record is enough to have
 * it refuse everybody.
 */
export const mayBeEmpty = (field: Pick<FieldDoc, 'required' | 'strict' | 'default'> | undefined): boolean => field?.required !== true && (field?.strict !== true || field.default === undefined)

/** What a rule of a resource can speak of. */
export interface Ruled {
  /** The operations that every resource may have, those this one has. */
  readonly has: ReadonlySet<string>
  readonly steps: readonly Step[]
  /** It keeps who wrote each record. */
  readonly writers: boolean
}

/** The people in a list: those whose id a live record of `resource` holds in `edge`. */
export interface People {
  readonly resource: string
  readonly edge: string
  /** A record may name nobody: it is left out, or the count of one that does could be told to nobody. */
  readonly optional?: boolean
  /** Only the records that have this in a field of a fixed set of words. */
  readonly only?: { readonly field: string; readonly value: string; readonly optional?: boolean }
}

export const TEMPLATES = ['owners', 'own', 'read-own', 'read', 'together'] as const
export type Template = (typeof TEMPLATES)[number]

/** What was answered about a step. */
export interface Answer {
  /** Somebody who did not write the record may take it, and nobody else may; else an owner. */
  readonly byOthers?: boolean
  /** The record may still be changed after it. */
  readonly open?: boolean
}

export interface Choice {
  readonly template: Template
  /** Those who are meant by "everybody"; without it, whoever signs in. */
  readonly everybody?: People
  /** Those who may do as an owner does, beside the owners. */
  readonly owners?: People
  readonly answers?: Readonly<Record<string, Answer>>
}

type Json = Readonly<Record<string, unknown>>
interface Row {
  readonly key: string
  readonly then: { readonly effect: 'allow' | 'deny' }
  readonly when: Json
}
export interface Table {
  readonly hit: 'PRIORITY'
  readonly outputs: readonly Json[]
  readonly default: { readonly effect: 'deny' }
  readonly inputs?: readonly Json[]
  readonly rows: readonly Row[]
}

const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value)
const listIn = (value: unknown, name: string): readonly Json[] => (isObject(value) && Array.isArray(value[name]) ? value[name].filter(isObject) : [])
const textIn = (value: Json, name: string): string => (typeof value[name] === 'string' ? value[name] : '')

/** The operations that a line of a rule may name for any resource, in the order in which a person thinks of them. */
const USUAL = ['get', 'list', 'create', 'update', 'patch', 'delete', 'restore', 'erase'] as const
const READS = ['get', 'list']
const CHANGES = ['update', 'patch', 'delete']

/** The page of the catalogue about one resource (`/catalogue.json?resource=`), as far as a rule speaks of it. */
export function ruledOf(page: unknown): Ruled {
  const operations = listIn(page, 'operations')
  const has = new Set(operations.map((one) => textIn(one, 'name')).filter((name) => USUAL.some((usual) => usual === name)))
  const made = listIn(operations.find((one) => one['name'] === 'create'), 'fields') as readonly (Json & Partial<FieldDoc>)[]
  const steps = operations
    // (what reads, and what takes the bytes of a file, is judged as a read and as a change of the record)
    .filter((one) => one['op'] === 'patch' && one['effect'] !== 'read' && one['name'] !== 'patch')
    .map((one): Step => {
      const [name, sets, to] = [textIn(one, 'name'), textIn(one, 'sets'), textIn(one, 'to')]
      const state = made.find((field) => field.name === sets)
      return { name, ...(sets === '' || to === '' ? {} : { sets, to }), back: state?.default === to, optional: mayBeEmpty(state) }
    })
  const [resource] = listIn(page, 'resources')
  // (a set, which no field that an application declares is)
  const writers = listIn(resource, 'fields').some((field) => field['name'] === 'writers' && textIn(field, 'kind').startsWith('[]'))
  return { has, steps, writers }
}

/** Whether it is asked if a record may still be changed after a step: where the step sets a state that is not the one it began in, and a record can be changed at all. */
export const asksStays = ({ has }: Ruled, step: Step): boolean => step.to !== undefined && !step.back && CHANGES.some((name) => has.has(name))

/** The names of the two counts, of which a line reads one. */
export const EVERYBODY = 'people'
export const OWNERS = 'deciders'

function countOf({ resource, edge, optional, only }: People): Json {
  const own = { field: edge, eq: { ref: '$actor.id' } }
  const where = [...(optional === true ? [{ field: edge, ne: null }] : []), own, ...(only?.optional === true ? [{ field: only.field, ne: null }] : []), ...(only === undefined ? [] : [{ field: only.field, eq: only.value }])]
  return { count: { resource, where: where.length === 1 ? own : { all: where } } }
}

const isInAction = (names: readonly string[]): Json => ({ field: '$request.action', in: names })
const inList = (name: string): Json => ({ field: `$input.${name}`, gte: 1 })
const PEOPLE: Json = { field: '$request.kind', in: ['person', 'agent'] }
const THEIRS: Json = { field: 'created_by', eq: { ref: '$actor.id' } }

/** What everybody may do by each of them, to every record and to those they made themselves. */
const EVERYBODY_MAY: Readonly<Record<Exclude<Template, 'owners'>, { readonly all?: readonly string[]; readonly theirs?: readonly string[] }>> = {
  own: { theirs: [...READS, 'create', ...CHANGES, 'restore'] },
  'read-own': { all: READS, theirs: ['create', ...CHANGES, 'restore'] },
  read: { all: READS },
  together: { all: [...READS, 'create', 'update', 'patch'] },
}

/** The table of a choice: the whole rule of the resource. */
export function tableOf(ruled: Ruled, { template, everybody, owners, answers = {} }: Choice): Table {
  const { has, steps, writers } = ruled
  const answerOf = ({ name }: Step): Answer => (Object.hasOwn(answers, name) ? (answers[name] ?? {}) : {})
  const byOthers = steps.filter((step) => template === 'together' && writers && answerOf(step).byOthers === true)
  const byOwners = steps.filter((step) => !byOthers.includes(step))
  const rows: Row[] = []
  const add = (effect: 'allow' | 'deny', key: string, when: Json) => rows.push({ key, then: { effect }, when })
  const names = (some: readonly Step[]) => some.map(({ name }) => name)

  const changes = CHANGES.filter((name) => has.has(name))
  for (const step of steps) {
    const { sets = '', to = '', optional } = step
    if (!asksStays(ruled, step) || answerOf(step).open === true) continue
    const key = `${to.replaceAll(/[^A-Za-z0-9]+/g, '-')}-stays`
    const when = { all: [isInAction(changes), ...(optional ? [{ field: `$old.${sets}`, ne: null }] : []), { field: `$old.${sets}`, eq: to }] }
    if (rows.some((row) => JSON.stringify(row.when) === JSON.stringify(when))) continue // two steps that end in one state
    add('deny', rows.some((row) => row.key === key) ? `${sets.replaceAll('_', '-')}-${key}` : key, when)
  }
  if (byOwners.length > 0) {
    const nobody = [isInAction(names(byOwners)), { field: '$actor.owner', eq: false }, ...(owners === undefined ? [] : [{ field: `$input.${OWNERS}`, lt: 1 }])]
    // (the key is what a refusal says to whoever may not: "Only an owner")
    add('deny', owners === undefined ? 'only-an-owner' : 'only-an-owner-or-somebody-on-the-list', { all: nobody })
  }
  if (byOthers.length > 0) add('deny', 'not-your-own', { all: [isInAction(names(byOthers)), { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }, { ref: '$actor.via' }] } }] })
  if (steps.length > 0) add('deny', 'a-person-decides', { all: [isInAction(names(steps)), { field: '$request.kind', ne: 'person' }] })

  add('allow', 'owners', { field: '$actor.owner', eq: true })
  if (owners !== undefined) add('allow', 'as-an-owner', { all: [inList(OWNERS), isInAction([...USUAL.filter((name) => has.has(name)), ...names(steps)])] })
  if (template !== 'owners') {
    const who = [PEOPLE, ...(everybody === undefined ? [] : [inList(EVERYBODY)])]
    const { all = [], theirs = [] } = EVERYBODY_MAY[template]
    const [toAll, toTheirs] = [all.filter((name) => has.has(name)), theirs.filter((name) => has.has(name))]
    if (toAll.length > 0) add('allow', template === 'together' ? 'everybody' : 'everybody-reads', { all: [...who, isInAction(toAll)] })
    // (that it is a person who takes a step is said above, of everybody)
    if (byOthers.length > 0) add('allow', 'somebody-else-decides', { all: [everybody === undefined ? { field: '$actor.present', eq: true } : inList(EVERYBODY), isInAction(names(byOthers))] })
    if (toTheirs.length > 0) add('allow', 'your-own', { all: [...who, isInAction(toTheirs), THEIRS] })
  }
  const inputs = [...(template === 'owners' || everybody === undefined ? [] : [{ name: EVERYBODY, value: countOf(everybody) }]), ...(owners === undefined ? [] : [{ name: OWNERS, value: countOf(owners) }])]
  return { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, ...(inputs.length === 0 ? {} : { inputs }), rows }
}
