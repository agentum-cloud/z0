// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A flow as it is drawn: what starts it, and its steps, each with what it does and a list of what it has: when, with what, what it keeps and what undoes it (docs/flow.md, "The
// definition"). The conditions and the values are of the grammar of the rules, so they are drawn as those of words.ts, which is told here what the names of a flow are. It is as
// total as that is: a member it has no label for is given as it is written, and no step and no part of one is ever left out.
import { listText, t } from '../i18n'
import type { FieldDoc } from '../sdk'
import { calledAction } from './approvals'
import type { Operation } from './catalogue'
import { spaced, words } from './fields'
import { look, quote } from './looks'
import { type Atom, type Drawn, type Given, type Note, type Place, type Terms, type Words, besideOf, duration, isObject, label, operand, raw, reference, says, treeOf } from './words'

/** What the documents say of what a flow speaks of. */
export interface FlowTerms extends Terms {
  readonly operationOf: (id: string) => Pick<Operation, 'name' | 'resource'> | undefined
}

type Json = Readonly<Record<string, unknown>>

/** A step of a definition as it is written, with the parts of it that a run and a page read. */
export interface Step {
  readonly id: string
  readonly failure?: { cell: string; alias: string }
  readonly is: Json
  /** What it calls: an operation, or the list of an each. */
  readonly operation: string | undefined
  readonly parameters: Json
  readonly wait: { readonly resource: string; readonly id: string } | undefined
  readonly undo: { readonly operation: string; readonly parameters: Json } | undefined
  readonly outputs: Json
  /** The steps that are done for each record of the list; undefined for a step that is no each. */
  readonly body: readonly Step[] | undefined
}

export const EVALUATE = 'evaluate_decision'
const object = (value: unknown): Json => (isObject(value) ? value : {})
const text = (value: unknown): string | undefined => (typeof value === 'string' ? value : undefined)
const list = (value: unknown): readonly unknown[] => (Array.isArray(value) ? value : [])

function stepOf(is: Json): Step {
  const [each, wait, undo] = [is['each'], object(is['wait']), object(is['compensate'])]
  const record = object(wait['record'])
  return {
    id: text(is['stepId']) ?? '',
    is,
    operation: text(isObject(each) ? each['operationId'] : is['operationId']),
    parameters: object(isObject(each) ? each['parameters'] : is['parameters']),
    wait: is['wait'] === undefined ? undefined : { resource: text(record['resource']) ?? '', id: text(record['id']) ?? '' },
    undo: text(undo['operationId']) === undefined ? undefined : { operation: text(undo['operationId']) ?? '', parameters: object(undo['parameters']) },
    outputs: object(is['outputs']),
    body: isObject(each) ? stepsIn(is['steps']) : undefined,
  }
}
const stepsIn = (value: unknown): readonly Step[] => list(value).filter(isObject).map(stepOf)
export const stepsOf = (definition: unknown): readonly Step[] => stepsIn(object(definition)['steps'])

/** Every step, those that are done for each record of a list behind the step that has the list. */
export const flat = (steps: readonly Step[]): readonly (Step & { readonly within?: Step })[] => steps.flatMap((step) => [step, ...(step.body ?? []).map((one) => ({ ...one, within: step }))])

/** The resource whose records start a flow, of its definition or of its `trigger_type` alone: "quote.submit", "at:quote". */
export const startedBy = (trigger: string): string => (trigger.startsWith('at:') ? trigger.slice(3) : (trigger.split('.')[0] ?? ''))
export function triggerOf(definition: unknown): string {
  const trigger = object(object(definition)['trigger'])
  return text(trigger['type']) ?? (isObject(trigger['at']) ? `at:${text(trigger['at']['resource']) ?? ''}` : '')
}

/** The ids of a flow that read as another one does: `send-mail` and `send_mail`. */
const alikeIn = (definition: unknown): ReadonlySet<string> => {
  const ids = [...new Set(flat(stepsOf(definition)).map(({ id }) => id))]
  const read = (id: string): string => look(words(id.replace(/[-_\s]+/g, '_')).toLocaleLowerCase())
  return new Set(ids.filter((id) => ids.some((other) => other !== id && read(other) === read(id))))
}
/** The name that a step was given: “Hold”; with the id as it is written where another one reads the same. */
const namedIn = (alike: ReadonlySet<string>) => (id: string): string => (alike.has(id) ? `“${words(id)}” (${id})` : `“${words(id)}”`)

/** What a call does: "Approve quote", "List sales reps"; as it is written when the app has no such operation. */
export function calledStep(operation: string, terms: FlowTerms): string {
  if (operation === EVALUATE) return t('flow.do-evaluate')
  const found = terms.operationOf(operation)
  if (found === undefined) return operation
  const { name, resource } = found
  return `${name === 'get' || name === 'list' ? t(`flow.do-${name}`) : calledAction(name)} ${name === 'list' ? terms.many(resource) : spaced(resource)}`
}

/** What the names of a flow are at one of its steps: the record that started it, what the steps gave, and the one of a list that is at hand. */
function namesAt(definition: unknown, terms: FlowTerms, item?: string): NonNullable<Place['flow']> {
  const input = startedBy(triggerOf(definition))
  const steps = new Map(flat(stepsOf(definition)).map((step) => [step.id, step]))
  const named = namedIn(alikeIn(definition))
  const field = (resource: string, name: string): string => label(flowPlace(definition, terms, resource), resource, name)
  const ofStep = (id: string, name: string): Given | undefined => {
    const step = steps.get(id)
    if (step === undefined) return undefined
    const resource = terms.operationOf(step.operation ?? '')?.resource ?? ''
    const given = (key: string, of = '', more: Readonly<Record<string, string>> = {}): Given => ({ said: t(`flow.${key}`, { step: named(id), ...more }), resource, name: of, step: named(id) })
    if ('compute' in step.is) return given('gave', name, { what: words(name) })
    if (step.body !== undefined && (name === 'count' || name === 'failed')) return given(name, '', { many: terms.many(resource) })
    if (terms.operationOf(step.operation ?? '')?.name === 'list' && (name === 'ids' || name === 'first')) return given(name, name === 'first' ? 'id' : '', { many: terms.many(resource) })
    const from = /^\$response\.body#\/(.+)$/.exec(text(step.outputs[name]) ?? '')?.[1]
    // (one that the step does not keep, or not any more, has words too: the page says beside it what is wrong)
    if (from === undefined) return name === 'code' || name === 'row' ? given(name) : given('gave', name, { what: resource === '' ? words(name) : field(resource, name) })
    if (from === 'id' && resource !== '') return given('gave', 'id', { what: words(resource) })
    return given('gave', from, { what: resource === '' || from.includes('/') ? words(from.replace(/^outputs\//, '')) : field(resource, from) })
  }
  return {
    named(slot, name) {
      if (slot === '$item' && item !== undefined) return { said: name === 'id' ? t('words.this-record', { one: spaced(item) }) : t('words.of-this', { field: field(item, name), one: spaced(item) }), resource: item, name }
      if (slot === '$input' || slot === '$old' || slot === '$new') {
        const time = slot === '$input' ? {} : { when: slot === '$old' ? ('old' as const) : ('new' as const) }
        if (input === '') return { said: t('flow.given', { field: words(name) }), resource: '', name, ...time }
        return { said: name === 'id' ? words(input) : t('words.of-record', { field: field(input, name), one: words(input) }), resource: input, name, ...time }
      }
      return slot.startsWith('$steps.') ? ofStep(slot.slice('$steps.'.length), name) : undefined
    },
    says({ slot, name, op, right }: Atom) {
      const step = steps.get(slot.startsWith('$steps.') ? slot.slice('$steps.'.length) : '')
      if (step === undefined || 'compute' in step.is || right !== null || (op !== 'eq' && op !== 'ne')) return undefined
      const none = op === 'eq'
      if (name === 'code' && step.outputs['code'] === undefined) return t(none ? 'flow.went' : step.wait === undefined ? 'flow.went-not' : 'flow.too-late', { step: named(step.id) })
      return name === 'first' && step.outputs['first'] === undefined ? t(none ? 'flow.found-none' : 'flow.found-one', { step: named(step.id) }) : undefined
    },
  }
}

/** Where a condition or a value of a flow stands: a bare name in it is a field of `resource`. */
export function flowPlace(definition: unknown, terms: FlowTerms, resource: string, item?: string): Place {
  return { terms: { ...terms, one: resource === '' ? undefined : spaced(resource) }, resource, ruled: resource, counted: false, inputs: new Map(), ...(definition === undefined ? {} : { flow: namesAtOnce(definition, terms, item) }) }
}
/** (the names are looked up when one is asked for: a place is made for a label too) */
function namesAtOnce(definition: unknown, terms: FlowTerms, item?: string): NonNullable<Place['flow']> {
  let names: NonNullable<Place['flow']> | undefined
  const all = () => (names ??= namesAt(definition, terms, item))
  return { named: (slot, name) => all().named(slot, name), says: (atom) => all().says(atom) }
}

/** A value as a step writes one (docs/flow.md, "Values"): a name of the flow, a value itself, a term of the grammar, or a `literal` as it is written. */
export function valueWords(place: Place, resource: string, name: string, value: unknown): Words {
  if (typeof value === 'string' && value.startsWith('$')) return reference(place, value)
  if (isObject(value) && 'literal' in value && Object.keys(value).length === 1) return typeof value['literal'] === 'object' ? raw(value) : [...(typeof value['literal'] === 'string' && value['literal'].startsWith('$') ? raw(value) : operand(place, value['literal']))]
  return Array.isArray(value) ? raw(value) : operand(place, value, besideOf(place, resource, name))
}

/** One step as it is drawn. */
export interface StepWords {
  readonly id: string
  /** The name it was given. */
  readonly name: string
  /** What it does. */
  readonly title: string
  readonly computes: boolean
  readonly notes: readonly Note[]
  /** The steps that are done for each record of its list. */
  readonly steps: readonly StepWords[]
}
export const stepHeading = (step: StepWords) => step.computes ? step.name : step.title

export interface FlowWords {
  readonly starts: string
  /** Under what conditions it starts. */
  readonly notes: readonly Note[]
  readonly steps: readonly StepWords[]
  /** What of the definition has no form here. */
  readonly rest: readonly Words[]
}

/** The part of a step as a line under it. Two parts of a page have two names, so none is taken for the other. */
const noteOf = (step: string, name: string, said: string, is: unknown, of: Words | Drawn): Note => ({ name: `${step} ${name}`, said, is, drawn: 'kind' in of ? of : says(...of) })

export const cellNotes = (id: string, cells: Json, draw: (value: unknown, name: string) => Words = raw) =>
  Object.entries(cells).map(([name, value]) => noteOf(id, `cell ${name}`, name, value, draw(value, name)))

export const failedCell = (name: string, alias = '') => t(alias ? 'compute.alias' : 'compute.failed', { name, alias })

const REST: ReadonlySet<string> = new Set(['stepId', 'operationId', 'parameters', 'requestBody', 'outputs', 'expect', 'compensate', 'when', 'end', 'delay', 'wait', 'each', 'steps'])
const RANGES: Readonly<Record<string, string>> = { _gte: 'gte', _lte: 'lte', _gt: 'gt', _lt: 'lt' }

/** The filters of a list as the comparisons they are: `due_at_lt` is `due_at` below. */
function filterOf(place: Place, name: string, value: unknown): Drawn {
  const [, field = name, range = ''] = /^(.*?)(_gte|_lte|_gt|_lt)$/.exec(name) ?? []
  const right = typeof value === 'string' && value.startsWith('$') ? { ref: value } : isObject(value) && 'literal' in value ? value['literal'] : value
  return treeOf(place, { field, [RANGES[range] ?? 'eq']: right })
}

export function stepWords(definition: unknown, step: Step, terms: FlowTerms, within?: Step): StepWords {
  const { id, is, operation = '', parameters, wait, undo, outputs, body } = step
  const item = within === undefined ? undefined : terms.operationOf(within.operation ?? '')?.resource
  const of = operation === '' ? undefined : terms.operationOf(operation)
  const resource = of?.resource ?? wait?.resource ?? ''
  const place = flowPlace(definition, terms, resource, item)
  const note = (name: string, said: string, one: unknown, drawn: Words | Drawn) => noteOf(id, name, said, one, drawn)
  const isList = body !== undefined || of?.name === 'list'
  const cells = object(is['compute'])
  const more = Object.fromEntries(Object.entries(is).filter(([name]) => !REST.has(name) && !(name === 'compute' && isObject(is['compute']))))
  const until = object(is['wait'])
  const delay = text(is['delay'])

  /** What is sent, each by the name of its field. */
  const given = (at: Place, what: Json, by: string): Note[] =>
    Object.entries(what).flatMap(([name, value]): readonly Note[] => {
      // (each input of a table stands by itself)
      if (operation === EVALUATE && name === 'inputs' && isObject(value) && !('literal' in value)) return Object.entries(value).map(([input, one]) => note(`${by} ${name} ${input}`, words(input), one, valueWords(at, '', input, one)))
      return [note(`${by} ${name}`, operation === EVALUATE ? words(name) : label(at, at.resource, name), value, operation === EVALUATE && by === 'with' && name === 'id' && typeof value === 'string' && !value.startsWith('$') ? [{ kind: 'record', text: value, list: '/decisions' }] : valueWords(at, at.resource, name, value))]
    })
  const calls: readonly Note[] = !isList ? given(place, parameters, 'with') : Object.entries(parameters).map(([name, value]) => {
    if (name !== 'sort') return note(`only ${name}`, t('flow.only-those'), value, filterOf(place, name, value))
    const by = text(value) ?? ''
    return note('sort', t('flow.in-order'), value, /^-?\w+$/.test(by) ? [by.startsWith('-') ? t('flow.last-first', { field: label(place, resource, by.slice(1)) }) : label(place, resource, by)] : raw(value))
  })
  const kept = Object.entries(outputs).map(([name, from]): Note => {
    const field = /^\$response\.body#\/(.+)$/.exec(text(from) ?? '')?.[1]
    return note(`keeps ${name}`, t('flow.keeps', { name: quote(name) }), from, field === undefined ? raw(from) : [field.includes('/') ? words(field.replace(/^outputs\//, '')) : label(place, resource, field)])
  })
  const expects = list(is['expect']).map((one, i) => note(`expects ${String(i)}`, t('flow.goes-on'), one, isObject(one) && typeof one['row'] === 'string' && Object.keys(one).length === 1 ? [t('flow.expect-row', { row: quote(one['row']) })] : typeof one === 'string' && EXPECTED.has(one) ? [t(`flow.expect-${one}`)] : raw(one)))
  const undone = object(is['compensate'])
  const undoPlace = flowPlace(definition, terms, terms.operationOf(undo?.operation ?? '')?.resource ?? '', item)
  const undoes: Drawn = undo === undefined ? says(...raw(is['compensate'])) : { kind: 'list', of: [note('undo does', t('flow.step-does'), undo.operation, [calledStep(undo.operation, terms)]), ...given(undoPlace, undo.parameters, 'undo with'), ...given(undoPlace, object(undone['requestBody']), 'undo body')] }
  const far = delay === undefined ? undefined : duration(delay)
  return {
    id,
    computes: 'compute' in is,
    name: alikeIn(definition).has(id) ? `${words(id)} (${id})` : words(id),
    title:
      body !== undefined
        ? t('flow.for-each', { one: of === undefined ? operation : spaced(resource) })
        : wait !== undefined
          ? t('flow.wait-for', { one: spaced(resource) })
          : 'delay' in is
            ? t('flow.wait', { far: far === undefined || far === '' ? JSON.stringify(is['delay']) : far })
            : 'compute' in is ? t('flow.compute') : calledStep(operation, terms),
    notes: [
      ...('when' in is ? [note('when', t('flow.only-when'), is['when'], treeOf(place, is['when']))] : []),
      ...(wait === undefined
        ? []
        : [
            note('which', t('flow.which'), wait.id, valueWords(place, resource, 'id', wait.id)),
            note('until', t('flow.until'), until['until'] ?? null, treeOf(place, until['until'])),
            until['timeout'] !== undefined
              ? note('at-most', t('flow.at-most'), until['timeout'], durationWords(until['timeout']))
              : until['deadline'] !== undefined
                ? note('at-most', t('flow.at-the-latest'), until['deadline'], instantWords(place, until['deadline']))
                : note('at-most', t('flow.at-most'), null, [t('flow.as-set')]),
            ...unworded(note, 'wait', until, ['record', 'until', 'timeout', 'deadline']),
            ...unworded(note, 'record', object(until['record']), ['resource', 'id']),
          ]),
      ...(step.failure ? [note('failed', t('flow.compute'), step.failure.cell, [failedCell(step.failure.cell, step.failure.alias)])] : []),
      ...cellNotes(id, cells, (value, name) => valueWords(place, '', name, value)),
      ...calls,
      ...given(place, object(is['requestBody']), 'body'),
      ...kept,
      ...expects,
      ...('compensate' in is ? [note('undo', t('flow.undone-by'), is['compensate'], undoes)] : []),
      ...unworded(note, 'compensate', undone, ['operationId', 'parameters', 'requestBody']),
      ...('end' in is ? [note('end', t('flow.ends-when'), is['end'], treeOf(place, is['end']))] : []),
      ...unworded(note, 'each', object(is['each']), ['operationId', 'parameters']),
      ...(Object.keys(more).length > 0 ? [note('more', t('flow.also'), more, raw(more))] : []),
    ],
    steps: (body ?? []).map((one) => stepWords(definition, one, terms, step)),
  }
}
const EXPECTED: ReadonlySet<string> = new Set(['action_refused', 'unique_conflict', 'precondition_failed', 'wait_timeout'])

/** The members of a part that no line above has a label for. */
function unworded(note: (name: string, said: string, is: unknown, of: Words) => Note, name: string, part: Json, known: readonly string[]): readonly Note[] {
  const more = Object.fromEntries(Object.entries(part).filter(([one]) => !known.includes(one)))
  return Object.keys(more).length === 0 ? [] : [note(`${name} more`, t('flow.also'), more, raw({ [name]: more }))]
}

function durationWords(value: unknown): Words {
  const far = typeof value === 'string' ? duration(value) : undefined
  return far === undefined || far === '' ? raw(value) : [far]
}
const INSTANT: FieldDoc = { name: '', type: 'time' }
const instantWords = (place: Place, value: unknown): Words => (typeof value === 'string' && value.startsWith('$') ? reference(place, value) : operand(place, value, { field: INSTANT }))

const DAY_MS = 86_400_000
const SUNDAY = Date.UTC(2026, 0, 4)
/** A line of a crontab that says one time of a day, of each day, of some days of the week or of one of the month; any other is shown as it is written. */
function cronWords(cron: string): Words {
  const [, minute = '', hour = '', of = '', on = ''] = /^(\d{1,2}) (\d{1,2}) (\*|\d{1,2}) \* (\*|\d(?:,\d)*|\d-\d)$/.exec(cron) ?? []
  if (minute === '' || Number(minute) > 59 || Number(hour) > 23 || (of !== '*' && on !== '*')) return raw(cron)
  const at = `${hour.padStart(2, '0')}:${minute.padStart(2, '0')}`
  if (of !== '*') return [`${t('flow.every-month', { day: of })} · ${at}`]
  if (on === '*') return [`${t('flow.every-day')} · ${at}`]
  const [from = 0, to = 0] = on.split('-').map(Number)
  const days = on.includes('-') ? Array.from({ length: to - from + 1 }, (_, i) => from + i) : on.split(',').map(Number)
  if (days.length === 0 || days.some((day) => day > 7)) return raw(cron)
  const day = new Intl.DateTimeFormat(undefined, { weekday: 'long', timeZone: 'UTC' })
  return [`${listText(days.map((one) => day.format(SUNDAY + (one % 7) * DAY_MS)))} · ${at}`]
}

/** What starts a flow, of its `trigger_type` alone: a list has no more. */
export function calledStart(trigger: string): string {
  if (trigger === '') return t('flow.starts-by-hand')
  const one = spaced(startedBy(trigger))
  if (trigger.startsWith('at:')) return t('flow.starts-at', { one })
  const op = trigger.split('.')[1] ?? ''
  return ['create', 'update', 'patch', 'delete', 'restore'].includes(op) ? t(`flow.starts-${op}`, { one }) : t('flow.starts-action', { one, action: words(op) })
}

export function startOf(definition: unknown, terms: FlowTerms): Pick<FlowWords, 'starts' | 'notes'> {
  const trigger = object(definition)['trigger']
  if (trigger === undefined) return { starts: calledStart(''), notes: [] }
  const { type, schedule, at, criteria, fields, ...more } = object(trigger)
  const resource = startedBy(triggerOf(definition))
  const place = flowPlace(definition, terms, resource)
  const note = (name: string, said: string, is: unknown, of: Words | Drawn) => noteOf('', name, said, is, of)
  const known = (part: Json, names: readonly string[]) => Object.keys(part).every((name) => names.includes(name))
  const found = ((): readonly [starts: string, notes: readonly Note[]] => {
    if (typeof type === 'string' && /^\w+\.\w+$/.test(type)) return [calledStart(type), []]
    if (isObject(schedule) && typeof schedule['every'] === 'string' && known(schedule, ['every'])) return [t('flow.starts-by-clock'), [note('every', t('flow.every'), schedule['every'], durationWords(schedule['every']))]]
    if (isObject(schedule) && typeof schedule['cron'] === 'string' && known(schedule, ['cron', 'tz'])) return [t('flow.starts-by-clock'), [note('cron', t('flow.on'), schedule['cron'], cronWords(schedule['cron'])), note('tz', t('flow.zone'), schedule['tz'] ?? null, [(text(schedule['tz']) ?? 'UTC').replaceAll('_', ' ')])]]
    if (isObject(at) && typeof at['field'] === 'string' && typeof at['resource'] === 'string' && known(at, ['resource', 'field', 'offset'])) {
      const { offset } = at
      const far = offset === undefined ? '' : (typeof offset === 'string' ? duration(offset) : undefined)
      if (far !== undefined) return [t('flow.starts-at', { one: spaced(resource) }), [note('field', t('flow.date'), at['field'], [label(place, resource, at['field'])]), ...(far === '' ? [] : [note('offset', t(String(offset).startsWith('-') ? 'flow.before' : 'flow.after'), offset, [far])])]]
    }
    return [t('flow.starts'), [note('trigger', t('flow.also'), trigger, raw(trigger))]]
  })()
  return {
    starts: found[0],
    notes: [
      ...found[1],
      ...(fields === undefined ? [] : [note('fields', t('flow.only-changed'), fields, [listText(list(fields).map((name) => label(place, resource, String(name))), 'or')])]),
      ...(criteria === undefined ? [] : [note('criteria', t('flow.only-when'), criteria, treeOf(place, criteria))]),
      ...(Object.keys(more).length === 0 ? [] : [note('more', t('flow.also'), more, raw(more))]),
    ],
  }
}

/** A whole flow as it is drawn. */
export function flowWords(definition: unknown, terms: FlowTerms): FlowWords {
  const all = object(definition)['steps']
  const more = Object.fromEntries(Object.entries(object(definition)).filter(([name]) => name !== 'trigger' && name !== 'steps'))
  const odd = !isObject(definition) ? definition : Object.keys(more).length > 0 ? more : list(all).every(isObject) && Array.isArray(all) ? undefined : { steps: all }
  return { ...startOf(definition, terms), steps: stepsOf(definition).map((step) => stepWords(definition, step, terms)), rest: odd === undefined ? [] : [raw(odd ?? null)] }
}

/** The resources that a flow speaks of, whose fields have labels. */
export function resourcesOf(definition: unknown, operationOf: FlowTerms['operationOf']): readonly string[] {
  const steps = flat(stepsOf(definition))
  return [...new Set([startedBy(triggerOf(definition)), ...steps.flatMap(({ operation, wait, undo }) => [operationOf(operation ?? '')?.resource, wait?.resource, operationOf(undo?.operation ?? '')?.resource])])].filter((one): one is string => one !== undefined && one !== '')
}
