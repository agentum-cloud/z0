// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The ready-made rules a person chooses from. Each is a function: from what the catalogue says of a resource, who is meant by "everybody" and by "an owner", and
// the answers about its steps, to an ordinary table, which is then the whole rule and nothing beside it. Every line names what it is about, so an action the resource
// gains later is open to nobody by it; the one line that does not is that of the owners of the app, whose a new action is until a rule gives it to others.
//
// It imports types alone: templates_test.go of contrib/ui runs it as it is, over every resource of every example, and has the tables saved by a real application.
import type { FieldDoc } from '../sdk'

/** A step: an action of the resource beside those that every resource has. */
export interface Step {
  readonly name: string
  /** The field it changes and the state it ends in, where that is always the same one. */
  readonly sets?: string
  readonly to?: string
  /** The field whose state it changes, whether or not that is always the same one; empty for a step that sets none, which is an edit by another name. */
  readonly field: string
  /** The states it begins in; none where that is any. */
  readonly from: readonly string[]
  /** What it is given. */
  readonly takes: readonly FieldDoc[]
  /** It leads back to the state in which a record is made, so nothing is decided by it. */
  readonly back: boolean
  /** A record may have no state at all. */
  readonly optional: boolean
  /** Whoever may write the record may write the state too, but for the edge of the step: the field is no strict one, so a line has to keep it. */
  readonly byHand: boolean
  /** It chooses the state itself, by what it is given. */
  readonly chooses: boolean
  /** What the step does can be written without it, and no line can tell the two apart: it chooses the state itself, or sets none and fills in a field as any. */
  readonly loose: boolean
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
  /** The records that one of this resource is a part of, by the edge: the deed of a line. */
  readonly wholes: readonly Whole[]
}

/** A whole, and what is decided about it: a part is a record of its own, with a rule of its own, and a yes to the whole is worth nothing where its parts may be changed after it. */
export interface Whole {
  readonly edge: string
  readonly resource: string
  /** A record may be a part of none. */
  readonly optional: boolean
  /** The states that the steps of the whole lead to, by the field; none before `joined` has them from its own page. */
  readonly decided: readonly { readonly field: string; readonly values: readonly string[]; readonly optional: boolean }[]
  /** What the whole is a part of itself: no line of a part of a part can ask about that. */
  readonly within: readonly string[]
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
  /** The edges to a whole whose parts may still be changed when it is decided. */
  readonly openParts?: readonly string[]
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
const WRITES = ['create', 'update', 'patch']

/** The page of the catalogue about one resource (`/catalogue.json?resource=`), as far as a rule speaks of it. */
export function ruledOf(page: unknown): Ruled {
  const operations = listIn(page, 'operations')
  const has = new Set(operations.map((one) => textIn(one, 'name')).filter((name) => USUAL.some((usual) => usual === name)))
  const fieldsIn = (one: unknown) => listIn(one, 'fields') as readonly (Json & Partial<FieldDoc>)[]
  /** What a person writes of a record, by the forms of a new one and of an edit. */
  const written = new Map(['patch', 'update', 'create'].flatMap((name) => fieldsIn(operations.find((one) => one['name'] === name)).filter((field) => field.readOnly !== true).map((field) => [field.name, field] as const)))
  const steps = operations
    // (what reads, and what takes the bytes of a file, is judged as a read and as a change of the record)
    .filter((one) => one['op'] === 'patch' && one['effect'] !== 'read' && one['name'] !== 'patch')
    .map((one): Step => {
      const [name, sets, to] = [textIn(one, 'name'), textIn(one, 'sets'), textIn(one, 'to')]
      const state = written.get(sets)
      const byHand = state !== undefined && state.strict !== true
      const loose = sets === '' ? fieldsIn(one).some((field) => field.strict !== true && written.has(field.name)) : to === '' && byHand
      const from = Array.isArray(one['from']) ? one['from'].filter((value) => typeof value === 'string') : []
      return { name, ...(sets === '' || to === '' ? {} : { sets, to }), field: sets, from, takes: fieldsIn(one).filter((field): field is Json & FieldDoc => typeof field.name === 'string' && typeof field.type === 'string'), back: to !== '' && state?.default === to, optional: mayBeEmpty(state), byHand, chooses: sets !== '' && to === '', loose }
    })
  const [resource] = listIn(page, 'resources')
  // (a set, which no field that an application declares is)
  const writers = listIn(resource, 'fields').some((field) => field['name'] === 'writers' && textIn(field, 'kind').startsWith('[]'))
  const wholes = listIn(resource, 'fields').flatMap((field): Whole[] => {
    const [edge, part] = [textIn(field, 'name'), textIn(field, 'part')]
    return part === '' ? [] : [{ edge, resource: part, optional: mayBeEmpty(written.get(edge)), decided: [], within: [] }]
  })
  return { has, steps, writers, wholes }
}

/** The same with what the wholes say of themselves. A step that chooses its state names none that could be asked about, and a step back decides nothing. */
export const joined = (ruled: Ruled, ruledOfWhole: (resource: string) => Ruled | undefined): Ruled => ({
  ...ruled,
  wholes: ruled.wholes.map((one) => {
    const whole = ruledOfWhole(one.resource)
    const steps = whole?.steps.filter(({ to, back }) => to !== undefined && !back) ?? []
    const decided = [...new Set(steps.map(({ sets = '' }) => sets))].map((field) => {
      const its = steps.filter(({ sets }) => sets === field)
      return { field, values: [...new Set(its.map(({ to = '' }) => to))], optional: its.some(({ optional }) => optional) }
    })
    return { ...one, decided, within: whole?.wholes.map(({ resource: outer }) => outer) ?? [] }
  }),
})

/** The rules that are offered for a resource. Where a step is loose, only those by which nobody writes a record but whoever may take its steps too: what the others say of it would not hold. */
export const offeredFor = ({ steps }: Ruled): readonly Template[] => (steps.some(({ loose }) => loose) ? ['owners', 'read'] : TEMPLATES)

/**
 * Whether it is asked if somebody who did not write a record may take a step: where it is known who wrote it, and where every step leads to a state that is known, for
 * the lines that keep an edit out of the steps name it.
 */
export const mayBeOthers = ({ writers, steps }: Ruled): boolean => writers && !steps.some(({ chooses }) => chooses)

/** What "may it still be changed" is about: these of the operations that every resource may have, and each step that sets no state, which is an edit by another name. */
const editing = ({ has, steps }: Ruled, usual: readonly string[]): readonly string[] => [...usual.filter((name) => has.has(name)), ...steps.filter(({ field }) => field === '').map(({ name }) => name)]
/**
 * The steps that stay open to a record that nobody may change any more: those that set a state, which are the stages of its life. After a step they are those that
 * begin where it ends; of a part, whose own state nobody knows here, all of them.
 */
export const staysOpen = ({ steps }: Ruled, after?: Step): readonly Step[] => steps.filter(({ field, from }) => field !== '' && (after?.to === undefined || field !== after.sets || from.length === 0 || from.includes(after.to)))

/** Whether it is asked if a record may still be changed after a step: where the step sets a state that is not the one it began in, and a record can be changed at all. */
export const asksStays = (ruled: Ruled, step: Step): boolean => step.to !== undefined && !step.back && editing(ruled, CHANGES).length > 0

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
const NO_PERSON: Json = { field: '$request.kind', ne: 'person' }
const THEIRS: Json = { field: 'created_by', eq: { ref: '$actor.id' } }

/** What everybody may do by each of them, to every record and to those they made themselves. */
const EVERYBODY_MAY: Readonly<Record<Exclude<Template, 'owners'>, { readonly all?: readonly string[]; readonly theirs?: readonly string[] }>> = {
  own: { theirs: [...READS, 'create', ...CHANGES, 'restore'] },
  'read-own': { all: READS, theirs: ['create', ...CHANGES, 'restore'] },
  read: { all: READS },
  together: { all: [...READS, 'create', 'update', 'patch'] },
}

/** The most characters of the key of a line, which begins with a small letter and has no other than small letters, digits and hyphens. */
const LONGEST = 64
/**
 * The key of a line about something that the application has named, in its own letters and at any length: what a refusal says, as far as it can be written so, and with
 * a number where another line has it already. (An accent goes, and the letter stays; đ is a letter of its own.)
 */
function keyFor(taken: readonly Row[], name: string, about: string): string {
  const letters = name.normalize('NFD').replaceAll(/\p{M}/gu, '').toLowerCase().replaceAll('đ', 'd').replaceAll(/[^a-z0-9]+/g, '-').replaceAll(/^-|-$/g, '')
  const stem = /^[a-z]/.test(letters) ? letters : letters === '' ? 'state' : `state-${letters}`
  for (let n = 1; ; n++) {
    const end = `-${about}${n === 1 ? '' : `-${String(n)}`}`
    const key = `${stem.slice(0, LONGEST - end.length).replace(/-$/, '')}${end}`
    if (taken.every((row) => row.key !== key)) return key
  }
}

/** The count of a whole that is decided, by the edge of its part, and what a line asks of it. */
const nameOfWhole = ({ edge }: Whole): string => `decided_${edge.replace(/_id$/, '')}`
function countOfWhole({ edge, resource, decided }: Whole): Json {
  const states = decided.map(({ field, values, optional }): Json => (optional ? { all: [{ field, ne: null }, { field, in: values }] } : { field, in: values }))
  const [first, ...more] = states
  return { count: { resource, where: { all: [{ field: 'id', eq: { ref: `$record.${edge}` } }, ...(first === undefined ? [] : [more.length === 0 ? first : { any: states }])] } } }
}
const PART_WRITES = ['create', 'update', 'patch', 'delete', 'restore']
/** The line that keeps the parts of a whole once it is decided: it is judged on the record as it is and as it would be, so none is moved in or out either. */
const lineOfWhole = (ruled: Ruled, whole: Whole): Json => ({
  all: [isInAction(editing(ruled, PART_WRITES)), ...(whole.optional ? [{ field: whole.edge, ne: null }] : []), { field: `$input.${nameOfWhole(whole)}`, gte: 1 }],
})
/** Whether it is asked if the parts of a whole may still be changed when it is decided. */
export const asksParts = (ruled: Ruled, { decided }: Whole): boolean => decided.length > 0 && editing(ruled, PART_WRITES).length > 0
/** The input and the line by which a rule of a part keeps it, for whoever asks if a rule has them. */
export const keeperOf = (ruled: Ruled, whole: Whole): { readonly name: string; readonly value: Json; readonly when: Json } => ({ name: nameOfWhole(whole), value: countOfWhole(whole), when: lineOfWhole(ruled, whole) })

/** The table of a choice: the whole rule of the resource. */
export function tableOf(ruled: Ruled, { template, everybody, owners, answers = {}, openParts = [] }: Choice): Table {
  const { has, steps } = ruled
  const answerOf = ({ name }: Step): Answer => (Object.hasOwn(answers, name) ? (answers[name] ?? {}) : {})
  const byOthers = steps.filter((step) => template === 'together' && mayBeOthers(ruled) && answerOf(step).byOthers === true)
  const byOwners = steps.filter((step) => !byOthers.includes(step))
  const rows: Row[] = []
  const add = (effect: 'allow' | 'deny', key: string, when: Json) => rows.push({ key, then: { effect }, when })
  const names = (some: readonly Step[]) => some.map(({ name }) => name)

  const isSaid = (when: Json) => rows.some((row) => JSON.stringify(row.when) === JSON.stringify(when)) // two steps that end in one state
  const refuse = (name: string, about: string, when: Json) => {
    if (!isSaid(when)) add('deny', keyFor(rows, name, about), when)
  }

  const [changes, writes] = [editing(ruled, CHANGES), WRITES.filter((name) => has.has(name))]
  const edits = writes.filter((name) => name !== 'create')
  for (const step of steps) {
    const { sets = '', to = '', byHand, optional } = step
    if (!asksStays(ruled, step)) continue
    const [state, before] = [`$new.${sets}`, `$old.${sets}`]
    const isThere = [...(optional ? [{ field: before, ne: null }] : []), { field: before, eq: to }]
    if (answerOf(step).open !== true) refuse(to, 'stays', { all: [isInAction(changes), ...isThere] })
    // what may still be changed is all but the state: whoever could leave it by hand could go on from there to where only a step leads
    else if (byHand && edits.length > 0) refuse(to, 'is-left-by-a-step', { all: [isInAction(edits), ...isThere, { any: [{ field: state, eq: null }, { field: state, ne: to }] }] })
  }
  // And no edit leads there. By hand it would, from a new record or from where the step does not begin. And an edit that takes the step too is asked about twice, as
  // the step and as the edit: whoever approves what somebody else wrote would else change it in that same request, and is not among its writers yet, or take another
  // step with it, of another field, which nobody has asked about. A step back decides nothing, and a person may go back by hand, but no AI does what is a step.
  for (const { sets = '', to = '', back, byHand, optional } of steps) {
    const by = back ? edits : writes
    if (to === '' || !(byHand || (byOthers.length > 0 && !back)) || by.length === 0) continue
    const [state, before] = [`$new.${sets}`, `$old.${sets}`]
    refuse(to, back ? 'by-a-person' : 'by-the-step-alone', { all: [isInAction(by), ...(back ? [NO_PERSON] : []), ...(optional ? [{ field: state, ne: null }] : []), { field: state, eq: to }, { any: [{ field: before, eq: null }, { field: before, ne: to }] }] })
  }
  const kept = ruled.wholes.filter((whole) => asksParts(ruled, whole) && !openParts.includes(whole.edge))
  for (const whole of kept) refuse(`the ${whole.edge.replace(/_id$/, '')}`, 'is-decided', lineOfWhole(ruled, whole))
  if (byOwners.length > 0) {
    const nobody = [isInAction(names(byOwners)), { field: '$actor.owner', eq: false }, ...(owners === undefined ? [] : [{ field: `$input.${OWNERS}`, lt: 1 }])]
    // (the key is what a refusal says to whoever may not: "Only an owner")
    add('deny', owners === undefined ? 'only-an-owner' : 'only-an-owner-or-somebody-on-the-list', { all: nobody })
  }
  if (byOthers.length > 0) add('deny', 'not-your-own', { all: [isInAction(names(byOthers)), { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }, { ref: '$actor.via' }] } }] })
  if (steps.length > 0) add('deny', 'a-person-decides', { all: [isInAction(names(steps)), NO_PERSON] })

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
  const inputs = [...kept.map((whole) => ({ name: nameOfWhole(whole), value: countOfWhole(whole) })), ...(template === 'owners' || everybody === undefined ? [] : [{ name: EVERYBODY, value: countOf(everybody) }]), ...(owners === undefined ? [] : [{ name: OWNERS, value: countOf(owners) }])]
  return { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, ...(inputs.length === 0 ? {} : { inputs }), rows }
}
