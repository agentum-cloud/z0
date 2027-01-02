// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a step of a flow can read where it stands: the record that started the flow, as it was then, and what the steps gave that have surely run before it. Nothing else is
// offered, so no value of another arm and none of a later step. What there is to read of a record is the catalogue's (its page `view=rule`), and a field is offered to a value
// where the save takes it: of the same kind, and the id of a record of the same list.
import { type FieldDoc, type FlowDraft, computeFields, readFlow } from '../sdk'
import type { Catalogue, Operation, Readable, ResourcePage } from './catalogue'
import { type Name, NUMBERS } from './condition'
import { fieldLabel, isStamp, textOf, words } from './fields'
import { stepsIn } from './flow-edit'
import { EVALUATE, type FlowTerms, startedBy, triggerOf } from './flow-words'
import { refOptions } from './refs'
import { putAt } from './rule-edit'
import { isObject } from './words'

/** What the pages of the catalogue say that a flow is read and changed with. */
export interface FlowApp {
  readonly catalogue: Catalogue
  readonly readables: ReadonlyMap<string, readonly Readable[] | 'failed'>
  readonly terms: FlowTerms
}
/** A name of a flow. */
export interface FlowName extends Name {
  /** The step that gives it. */
  readonly step?: string
  /** What the step has to keep of its answer for it, where it does not yet. */
  readonly keeps?: string
}

const listAt = (href: string | undefined): string | undefined => href?.slice(href.lastIndexOf('/'))
/** The fields of a record under these names, those of the application before the stamps that every record has. */
function fieldsOfRecord({ readables, terms }: FlowApp, resource: string, place: 'bare' | 'old', nameOf: (field: string) => string, from: Name['from']): readonly FlowName[] {
  const page = readables.get(resource)
  const some = page === undefined || page === 'failed' ? [] : page.filter(({ name, places }) => !name.startsWith('$') && places.includes(place))
  return some.toSorted((a, b) => Number(isStamp(a.name)) - Number(isStamp(b.name))).map(({ name, kind, among, empty, cmps }) => {
    const doc = terms.fieldsOf(resource).find((one) => one.name === name)
    return { field: nameOf(name), from, kind, among, empty, cmps, refused: [], ...(kind !== 'ref' ? {} : { list: name === 'id' ? terms.listOf(resource) : listAt(doc === undefined ? undefined : refOptions(doc)?.href) }) }
  })
}
/** The fields of the record that a flow waits for. */
export const namesWaited = (app: FlowApp, resource: string): readonly FlowName[] => fieldsOfRecord(app, resource, 'bare', (name) => name, 'record')

const hasRecord = (definition: unknown): boolean => startedBy(triggerOf(definition)) !== ''
/** What started the flow. */
const namesOfStart = (app: FlowApp, definition: unknown): readonly FlowName[] => (hasRecord(definition) ? fieldsOfRecord(app, startedBy(triggerOf(definition)), 'bare', (name) => `$input.${name}`, 'input') : [])
/** What the conditions of the start read: the record as the write left it, and as it was before where there was one. */
export function namesAtStart(app: FlowApp, definition: unknown): readonly FlowName[] {
  const [resource, event = ''] = triggerOf(definition).split('.')
  return [...namesOfStart(app, definition), ...(event === '' || event === 'create' ? [] : fieldsOfRecord(app, resource ?? '', 'old', (name) => `$old.${name}`, 'old'))]
}

/** An operation that answers with the record it is about. */
const givesRecord = ({ name }: Operation): boolean => !['delete', 'erase', 'list', 'evaluate'].includes(name)
const OF_A_STEP = { refused: [], empty: true, from: 'step' } as const
const ASKED = ['eq', 'ne']
/** What a step gives to those behind it. */
function namesOfStep(app: FlowApp, step: Readonly<Record<string, unknown>>): readonly FlowName[] {
  const id = String(step['stepId'])
  const of = (name: string): string => `$steps.${id}.${name}`
  const each = isObject(step['each']) ? step['each'] : undefined
  const operation = app.catalogue.operations.get(textOf(each ?? step, 'operationId'))
  const expects = step['expect'] === undefined ? [] : (['code', 'row'] as const)
  const ended: readonly FlowName[] = expects.length === 0 ? [] : [{ ...OF_A_STEP, step: id, field: of('code'), kind: 'string', cmps: ASKED }]
  if (each !== undefined) return ['count', 'failed'].map((name) => ({ ...OF_A_STEP, step: id, empty: false, field: of(name), kind: 'int', cmps: ['eq', 'ne', 'gt', 'gte', 'lt', 'lte'] }))
  if (operation === undefined) return ended
  if (operation.name === 'list') return [{ ...OF_A_STEP, step: id, field: of('first'), kind: 'ref', list: app.terms.listOf(operation.resource), cmps: ASKED }]
  const outputs = Object.entries(isObject(step['outputs']) ? step['outputs'] : {})
  // (of a table of values nobody can say here what an output is: the save reads each as a text)
  if (operation.id === EVALUATE) return [...ended, ...outputs.map(([name]) => ({ ...OF_A_STEP, step: id, field: of(name), kind: 'string', cmps: ASKED }))]
  if (!givesRecord(operation)) return ended
  const kept = new Map(outputs.map(([name, from]) => [String(from).replace('$response.body#/', ''), name]))
  const taken = new Set<string>([...outputs.map(([name]) => name), ...expects])
  const fields = fieldsOfRecord(app, operation.resource, 'bare', (name) => name, 'step').flatMap((one): readonly FlowName[] => {
    const name = kept.get(one.field) ?? [one.field, `its_${one.field}`].find((free) => !taken.has(free))
    return name === undefined ? [] : [{ ...one, step: id, empty: true, field: of(name), ...(kept.has(one.field) ? {} : { keeps: one.field }) }]
  })
  return [...ended, ...fields]
}
/** Whether a condition asks that a step went through, alone or beside all else that it asks: a refusal that is expected leaves nothing else to read. */
function asksWent(when: unknown, id: string): boolean {
  if (!isObject(when)) return false
  if (Array.isArray(when['all'])) return when['all'].some((one) => asksWent(one, id))
  const [atom, op] = isObject(when['not']) ? [when['not'], 'ne'] : [when, 'eq']
  return atom['field'] === `$steps.${id}.code` && atom[op] === null
}
/** Whether a step may have been refused, as it expects, where `when` holds: of it then there is no record to read. */
export const mayBeRefused = (step: unknown, when: unknown): boolean => isObject(step) && typeof step['operationId'] === 'string' && Array.isArray(step['expect']) && step['expect'].length > 0 && !asksWent(when, String(step['stepId']))
/** What is there to read at the step `i`, where `when` is known of what ran before, and `asked` of how it ended. */
export function namesBefore(app: FlowApp, definition: unknown, draft: FlowDraft, i: number, when: unknown, asked: unknown = when): readonly FlowName[] {
  const refused = new Set(stepsIn(definition).filter((step) => mayBeRefused(step, when) && mayBeRefused(step, asked)).map((step) => (isObject(step) ? step['stepId'] : undefined)))
  return namesRan(app, definition, draft, i, when).filter(({ step, field }) => !refused.has(step) || field === `$steps.${step ?? ''}.code`)
}
/** The same with what an expected refusal would leave empty. */
export function namesRan(app: FlowApp, definition: unknown, draft: FlowDraft, i: number, when: unknown): readonly FlowName[] {
  const ran = draft.ranBefore(i, when)
  const names = [...namesOfStart(app, definition)]
  for (const step of stepsIn(definition).slice(0, i).filter(isObject)) {
    const id = String(step['stepId'])
    if (!ran.includes(id)) continue
    if (!isObject(step['compute'])) names.push(...namesOfStep(app, step))
    else for (const { kind, list, among, field } of computeFields({ stepId: id, compute: step['compute'] }, names)) {
      if (!kind) continue
      const cmps = kind === 'null' ? [] : ['int', 'decimal', 'time', 'date'].includes(kind) ? [...ASKED, 'lt', 'lte', 'gt', 'gte'] : ASKED
      names.push({ ...OF_A_STEP, kind, list, among, field, step: id, cmps, computed: true })
    }
  }
  return names
}

/** The definition in which each step keeps of its answer what is read of it. `names`: those that may be read by now. */
export function keeping(definition: unknown, names: readonly FlowName[], isRead?: (name: FlowName) => boolean): unknown {
  const reads = isRead === undefined ? new Set(readFlow(JSON.stringify(definition))?.reads.map(one => one.name)) : undefined
  return names.reduce<unknown>((next, name) => {
    const i = name.keeps === undefined || !(isRead?.(name) ?? reads?.has(name.field)) ? -1 : stepsIn(next).findIndex((step) => isObject(step) && step['stepId'] === name.step)
    const step = stepsIn(next)[i]
    if (!isObject(step)) return next
    return putAt(next, `/steps/${String(i)}/outputs`, { ...(isObject(step['outputs']) ? step['outputs'] : {}), [name.field.split('.')[2] ?? '']: `$response.body#/${name.keeps ?? ''}` })
  }, definition)
}

/** Whether the save takes a name for a field that a step sends. */
export function fits(field: FieldDoc, name: Pick<Name, 'kind' | 'computed' | 'list' | 'among'>): boolean {
  if (name.computed) {
    if (name.kind === 'null') return !field.required
    if (NUMBERS.has(name.kind) && NUMBERS.has(field.type)) return true
    if (field.type === 'string' && name.kind === 'string' && !name.among) return true
  }
  if (field.type === 'json' || field.type === 'file' || name.kind !== field.type) return false
  if (field.type === 'ref') return name.list !== undefined && name.list === listAt(refOptions(field)?.href)
  const options = Array.isArray(field.options) ? (field.options as readonly unknown[]) : undefined
  return options === undefined || name.among?.every((one) => options.includes(one)) === true
}
/** The id of a record of this list, for a call that is about one. */
export const idField = (list: string, resource: string): FieldDoc => ({ name: 'id', type: 'ref', required: true, label: resource, options: { href: list, value: 'id' } })

/** A field that the actions of a resource change, with its states. */
export interface StateField {
  readonly name: string
  readonly label: string
  readonly states: readonly string[]
  /** Those that a new record does not have: a wait for the one that it has would be over as it begins. */
  readonly ends: readonly string[]
}
export function statesIn({ fields, operations }: ResourcePage): readonly StateField[] {
  const moves = [...operations.values()].flatMap((one) => (one.sets === undefined || one.to === undefined ? [] : [{ sets: one.sets, states: [...(one.from ?? []), one.to] }]))
  return [...new Set(moves.map(({ sets }) => sets))].map((name) => {
    const field = fields.find((one) => one.name === name)
    const states = Array.isArray(field?.options) ? (field.options as readonly unknown[]).map(String) : [...new Set(moves.filter(({ sets }) => sets === name).flatMap((one) => one.states))]
    return { name, label: field === undefined ? words(name) : fieldLabel(field), states, ends: states.filter((state) => state !== field?.default) }
  })
}
/** The states that a wait is for, where that is all it asks; undefined for any other condition, and no field where it asks nothing yet. */
export function statesOf(until: unknown): { readonly field: string; readonly states: readonly string[] } | undefined {
  if (until === undefined) return { field: '', states: [] }
  const { field, eq, in: some, ...more } = isObject(until) ? until : {}
  const states: readonly unknown[] = Array.isArray(some) ? (some as unknown[]) : [eq]
  return typeof field === 'string' && Object.keys(more).length === 0 && (eq === undefined) !== (some === undefined) && states.every((state) => typeof state === 'string') ? { field, states } : undefined
}
export const untilOf = (field: string, states: readonly string[]): unknown => (states.length === 0 ? undefined : { field, ...(states.length === 1 ? { eq: states[0] } : { in: states }) })
