// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is still to be said of a flow that is changed, and what of it the save would refuse as far as this page can know: each at its place in the definition, a JSON Pointer, so
// that it leads to its step and its field. The service is asked for the rest (`wouldSave`).
import { t } from '../i18n'
import { type FieldDoc, type FlowDraft, type FlowReference, computeFields, pointer as memberAt } from '../sdk'
import { calledAction } from './approvals'
import { type Operation, type ResourcePage } from './catalogue'
import { durationText } from './duration'
import { fieldLabel, spaced, words } from './fields'
import { DEEPEST, depthOf, stepsIn } from './flow-edit'
import { type FlowApp, type FlowName, fits, idField, mayBeRefused, namesRan } from './flow-names'
import { EVALUATE, startedBy, triggerOf } from './flow-words'
import { slotsOf } from './form'
import { heldOf, isUnsaid } from './rule-edit'
import { duration, isObject } from './words'

type Json = Readonly<Record<string, unknown>>
export interface FlowFault {
  /** The place in the definition. */
  readonly at: string
  readonly detail: string
  /** `open`: something is still to be said. `note`: the save takes it, and it is to be known. */
  readonly is: 'open' | 'wrong' | 'note'
}

/** The longest that the service waits. */
export const LONGEST = 90 * 86_400_000
const MOST_STEPS = 100
/** What is wrong with a length of time, as a text; undefined where nothing is. */
function spanFault(text: unknown, most?: number): string | undefined {
  const ms = typeof text !== 'string' || duration(text) === undefined || text.startsWith('-') ? 0 : Number(heldOf({ at: '', is: 'span' }, text))
  return ms <= 0 ? t('edit.fault-span') : most !== undefined && ms > most ? t('check.too-large', { max: durationText(most) }) : undefined
}

/** Whether a flow may call an operation in a step that this page makes: lists and tables of values are drawn and kept. */
export const isCallable = ({ id, name, flow }: Operation): boolean => flow.includes('step') && name !== 'list' && id !== EVALUATE
const CALL = ['operationId', 'parameters', 'requestBody', 'outputs', 'expect', 'compensate']
export type Kind = 'compute' | 'call' | 'wait' | 'delay' | 'open'
/** What a step is that this page has a form for; undefined for one that it draws as it is, and changes as it is written alone. */
export function kindOf(step: unknown, { catalogue }: Pick<FlowApp, 'catalogue'>): Kind | undefined {
  if (!isObject(step) || typeof step['stepId'] !== 'string') return undefined
  const has = (...names: readonly string[]) => Object.keys(step).every((name) => ['stepId', 'when', 'end', ...names].includes(name))
  const isJson = (name: string) => step[name] === undefined || isObject(step[name])
  const isList = step['expect'] === undefined || Array.isArray(step['expect'])
  if (has()) return 'open'
  if (has('compute') && isObject(step['compute'])) return 'compute'
  if (has('delay')) return typeof step['delay'] === 'string' ? 'delay' : undefined
  if (has('wait', 'expect')) {
    const { wait } = step
    return isList && isObject(wait) && Object.keys(wait).every((name) => ['record', 'until', 'timeout', 'deadline'].includes(name)) && (wait['record'] === undefined || isObject(wait['record'])) ? 'wait' : undefined
  }
  const operation = catalogue.operations.get(String(step['operationId']))
  return has(...CALL) && typeof step['operationId'] === 'string' && isList && ['parameters', 'requestBody', 'outputs'].every(isJson) && (operation === undefined || isCallable(operation)) ? 'call' : undefined
}

/** What a call may send, as the form of the operation has it: no secret and no file, which a flow never holds. */
export const bodyOf = ({ name, fields }: Operation): readonly FieldDoc[] => slotsOf(name === 'create' || name === 'update' || name === 'patch' ? name : 'action', fields).flatMap(({ field, why, kind }) => (why !== undefined || field.writeOnly === true || kind === 'file' ? [] : [field]))
/** What an operation asks for that no flow can give. */
export const neverGiven = ({ name, fields }: Operation): readonly FieldDoc[] => (name === 'patch' ? [] : fields.filter(({ required, readOnly, writeOnly, type }) => required === true && readOnly !== true && (writeOnly === true || type === 'file')))
export const isOfOne = ({ path }: Operation): boolean => path.includes('{id}')

/** A value of a step, by what its box can hold of it: a name, something typed, nothing yet, or what only its text has. */
export type Given = { readonly is: 'name'; readonly name: string } | { readonly is: 'typed'; readonly value: string | number | boolean | object } | { readonly is: 'open' } | { readonly is: 'other' }
export function givenOf(value: unknown): Given {
  if (value === undefined || (isObject(value) && Object.keys(value).length === 0)) return { is: 'open' }
  if (typeof value === 'string') return value.startsWith('$') ? { is: 'name', name: value } : { is: 'typed', value }
  if (!isObject(value)) return value === null || Array.isArray(value) ? { is: 'other' } : { is: 'typed', value: value as number }
  const [member, more] = Object.entries(value)
  const [name, of] = member ?? []
  if (more === undefined && name === 'ref' && typeof of === 'string') return { is: 'name', name: of }
  return more === undefined && name === 'literal' && (typeof of === 'string' || typeof of === 'boolean' || (of !== null && !isObject(of) && !Array.isArray(of))) ? { is: 'typed', value: of as string } : { is: 'other' }
}
/** A value of a field that is any JSON: the save takes it as a `literal` alone. */
export const isLiteral = (value: unknown): value is { readonly literal: unknown } => isObject(value) && Object.keys(value).length === 1 && 'literal' in value
/** What was typed as a step writes it: a text that begins as a name does is no name. */
export const typedValue = (value: unknown): unknown => (typeof value === 'string' && value.startsWith('$') ? { literal: value } : value)

/** Why a name cannot be read where it stands. */
function unreadable({ name, pointer }: FlowReference, draft: FlowDraft, definition: unknown): string {
  const [slot, step = '', field = ''] = name.split('.')
  if (slot !== '$steps') return t(triggerOf(definition) === '' ? 'build.no-record' : slot === '$old' ? 'build.no-before' : 'build.no-name', { name })
  if (!draft.steps.includes(step)) return t('build.no-step', { name: words(step) })
  const at = stepsIn(definition).findIndex((one) => isObject(one) && one['stepId'] === step)
  if (at < 0 || at >= Number(/^\/steps\/(\d+)/.exec(pointer)?.[1] ?? 0)) return t('build.later', { name: words(step) })
  const read = stepsIn(definition)[at]
  return field === 'code' && isObject(read) && read['wait'] !== undefined ? t('build.no-code', { name: words(step) }) : t('build.no-output', { name: words(step), field: words(field) })
}

/** The pages of the resources whose operations the steps call. */
export type Pages = ReadonlyMap<string, ResourcePage>

export function faultsIn(definition: unknown, draft: FlowDraft, app: FlowApp, pages: Pages): readonly FlowFault[] {
  const out: FlowFault[] = []
  const say = (at: string, detail: string, is: FlowFault['is'] = 'open') => { out.push({ at, detail, is }) }
  const steps = stepsIn(definition)
  const trigger = triggerOf(definition)
  if (steps.length === 0) say('/steps', t('build.no-steps'))
  if (steps.length > MOST_STEPS) say('/steps', t('build.too-many', { max: MOST_STEPS }), 'wrong')
  const deep = (at: string, when: unknown) => { if (depthOf(when) > DEEPEST) say(at, t('build.deep'), 'wrong') }
  const condition = (at: string, when: unknown) => { if (when !== undefined && isUnsaid(when)) say(at, t('box.unsaid')); deep(at, when) }
  if (isObject(definition) && isObject(definition['trigger'])) condition('/trigger/criteria', definition['trigger']['criteria'])
  const page = app.readables.get(startedBy(trigger))
  const started = page === 'failed' ? undefined : page
  const isGone = (name: string) => {
    const field = /^\$(?:input|old|new)\.(.+)$/.exec(name)?.[1]
    if (field === undefined || started === undefined) return false
    const doc = app.terms.fieldsOf(startedBy(trigger)).find(one => one.name === field)
    return doc === undefined ? !started.some(one => one.name === field) : doc.writeOnly === true || doc.type === 'json' || doc.type === 'file'
  }
  for (const read of draft.reads) {
    if (read.code === 'step_may_be_skipped') say(read.pointer, t('build.may-be-skipped', { name: words(read.name.split('.')[1] ?? '') }), 'note')
    else if (read.code === 'step_never_ran') say(read.pointer, t('build.never-ran', { name: words(read.name.split('.')[1] ?? '') }), 'wrong')
    else if (read.code !== undefined) say(read.pointer, unreadable(read, draft, definition), 'wrong')
    else if (isGone(read.name)) say(read.pointer, t('build.no-field', { one: spaced(startedBy(trigger)), field: words(read.name.replace(/^\$\w+\./, '')) }), 'wrong')
  }
  for (const { name, pointer, code } of draft.reads) {
    const [slot, id, field] = name.split('.')
    const step = steps[Number(/^\/steps\/(\d+)/.exec(pointer)?.[1] ?? NaN)]
    const read = slot === '$steps' && field !== 'code' && field !== 'row' ? steps.find((one) => isObject(one) && one['stepId'] === id) : undefined
    // (a later step that undoes it, or asks when the flow ends, asks nothing of its own)
    if (code === undefined && read !== undefined && read !== step && isObject(step) && mayBeRefused(read, step['when'])) say(pointer, t('build.may-be-refused', { name: words(id ?? '') }), 'note')
  }
  steps.forEach((step, i) => {
    const at = `/steps/${String(i)}`
    const kind = kindOf(step, app)
    if (!isObject(step) || kind === undefined) return
    const names = () => namesRan(app, definition, draft, i, step['when'])
    condition(`${at}/when`, step['when'])
    deep(`${at}/end`, step['end'])
    if (kind === 'compute' && isObject(step['compute'])) {
      const cells = step['compute']
      const place = at + '/compute'
      if (Object.keys(cells).length === 0 || Object.keys(cells).length > 32) say(place, t('compute.needed'))
      for (const { name, kind: type, result } of computeFields({ stepId: String(step['stepId']), compute: cells }, names())) {
        const cell = place + memberAt(name)
        if (!/^[a-z][a-z0-9_]{0,39}$/.test(name)) say(cell, t('compute.bad'), 'wrong')
        if (givenOf(cells[name]).is === 'open') say(cell, t('compute.needed'))
        else if (type === '' && (result !== 'hidden' || draft.unread.includes(cell))) say(cell, t('formula.wrong'), 'wrong')
      }
    }
    if (kind === 'open') say(at, t('build.choose-what'))
    if (kind === 'delay') { const fault = spanFault(step['delay']); if (fault !== undefined) say(`${at}/delay`, fault) }
    if (kind === 'wait') waitFaults(`${at}/wait`, step['wait'] as Json, app, say, condition, names)
    if (kind === 'call') callFaults(at, step, trigger, app, pages, say, names, draft.unread)
  })
  return out
}

type Say = (at: string, detail: string, is?: FlowFault['is']) => void
function waitFaults(at: string, wait: Json, app: FlowApp, say: Say, condition: (at: string, when: unknown) => void, names: () => readonly FlowName[]): void {
  const record = isObject(wait['record']) ? wait['record'] : {}
  const [id, list] = [givenOf(record['id']), app.terms.listOf(String(record['resource']))]
  const name = id.is === 'name' ? names().find(({ field }) => field === id.name) : undefined
  if (id.is !== 'name') say(`${at}/record/id`, t('build.choose-record'))
  else if (name !== undefined && list !== undefined && !fits(idField(list, ''), name)) say(`${at}/record/id`, t('build.other-record', { one: spaced(String(record['resource'])) }), 'wrong')
  if (wait['until'] === undefined) say(`${at}/until`, t('build.choose-until'))
  condition(`${at}/until`, wait['until'])
  if (wait['timeout'] === undefined) return
  const fault = spanFault(wait['timeout'], LONGEST)
  if (fault !== undefined) say(`${at}/timeout`, fault)
}

function callFaults(at: string, step: Json, trigger: string, app: FlowApp, pages: Pages, say: Say, names: () => readonly FlowName[], unread: readonly string[]): void {
  const id = String(step['operationId'])
  const known = app.catalogue.operations.get(id)
  if (known === undefined) {
    if (id === '') say(`${at}/operationId`, t('build.choose-action'))
    else say(`${at}/operationId`, t('build.gone', { id }), 'wrong')
    return
  }
  const called = calledAction(known.name)
  if (`${known.resource}.${known.name}` === trigger) say(`${at}/operationId`, t('build.starts-itself', { action: called }), 'wrong')
  const operation = pages.get(known.resource)?.operations.get(id)
  if (operation === undefined) {
    if (app.catalogue.resources.has(known.resource)) say(`${at}/operationId`, t('build.page-unread', { action: called }))
    return
  }
  const never = neverGiven(operation)
  if (never.length > 0) say(`${at}/operationId`, t('build.never-given', { action: called, fields: never.map(fieldLabel).join(', ') }), 'wrong')
  const [parameters, body] = [step['parameters'], step['requestBody']].map((one) => (isObject(one) ? one : {})) as [Json, Json]
  const fields = bodyOf(operation)
  const list = app.terms.listOf(known.resource)
  const value = (place: string, field: FieldDoc, is: unknown) => {
    const given = givenOf(is)
    if (is === null) say(place, t('formula.null-cell'), 'wrong')
    else if (field.type === 'json' && given.is !== 'open') {
      if (!isLiteral(is)) say(place, t('build.only-written', { field: fieldLabel(field) }), 'wrong')
    } else if (given.is === 'open') {
      if (field.required === true || is !== undefined) say(place, t('build.choose-value', { field: fieldLabel(field) }))
    } else if (given.is === 'name') {
      const name = names().find((one) => one.field === given.name)
      if (unread.includes(place)) say(place, t('build.no-name', { name: given.name }), 'wrong')
      else if (name && !fits(field, name)) say(place, t('build.other-kind', { field: fieldLabel(field) }), 'wrong')
      else if (name?.kind === 'string' && Array.isArray(field.options) && !fits(field, { ...name, computed: false })) say(place, t('build.check-choice', { field: fieldLabel(field) }), 'note')
    } else if (given.is === 'other' && !isLiteral(is)) {
      const [cell] = computeFields({ stepId: '', compute: { value: is } }, names())
      if (cell?.result === 'hidden' && !unread.includes(place)) return
      if (!cell?.kind || !fits(field, { ...cell, computed: true })) say(place, t('build.other-kind', { field: fieldLabel(field) }), 'wrong')
    }
  }
  if (isOfOne(operation) && list !== undefined) value(`${at}/parameters/id`, idField(list, words(known.resource)), parameters['id'])
  for (const field of fields) value(`${at}/requestBody/${field.name}`, field, Object.hasOwn(body, field.name) ? body[field.name] : undefined)
  for (const name of Object.keys(body)) if (!fields.some((one) => one.name === name)) say(`${at}/requestBody/${name}`, t('build.not-taken', { action: called, field: words(name) }), 'wrong')
  if (operation.name === 'patch' && Object.keys(body).length === 0) say(at, t('build.choose-field'))
}
