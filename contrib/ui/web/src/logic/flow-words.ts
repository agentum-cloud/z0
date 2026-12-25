// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A flow in sentences: what starts it, and its steps, each with what it does, when, with what, and what undoes it (docs/flow.md, "The definition"). The
// conditions and the values are of the grammar of the rules, so the words are those of words.ts, which is told here what the names of a flow are. It is as total
// as that is: a member it has no words for is given as it is written, and no step and no part of one is ever left out.
import { t } from '../i18n'
import type { FieldDoc } from '../sdk'
import { calledAction } from './approvals'
import type { Operation } from './catalogue'
import { spaced, words } from './fields'
import { look } from './looks'
import { type Atom, type Given, type Note, type Phrase, type Place, type Terms, anyOf, besideOf, bold, duration, isObject, joined, label, operand, phrase, raw, reference, sentence } from './words'

/** What the documents say of what a flow speaks of. */
export interface FlowTerms extends Terms {
  readonly operationOf: (id: string) => Pick<Operation, 'name' | 'resource'> | undefined
}

type Json = Readonly<Record<string, unknown>>

/** A step of a definition as it is written, with the parts of it that a run and a page read. */
export interface Step {
  readonly id: string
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

const EVALUATE = 'evaluate_decision'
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
/** The name that a step was given, as a flow speaks of it: “Hold”; with the id as it is written where another one reads the same. */
const namedIn = (alike: ReadonlySet<string>) => (id: string): Phrase => (alike.has(id) ? [...bold(`“${words(id)}”`), ` (${id})`] : bold(`“${words(id)}”`))

/** What a call does, as the head of a step: "Approve quote", "List sales reps"; as it is written when the app has no such operation. */
export function callWords(operation: string, terms: FlowTerms): Phrase {
  if (operation === EVALUATE) return [t('flow.do-evaluate')]
  const found = terms.operationOf(operation)
  if (found === undefined) return raw(operation)
  const { name, resource } = found
  return [`${name === 'get' || name === 'list' ? t(`flow.do-${name}`) : calledAction(name)} ${name === 'list' ? terms.many(resource) : spaced(resource)}`]
}

/** What the names of a flow are at one of its steps: the record that started it, what the steps gave, and the one of a list that is at hand. */
function namesAt(definition: unknown, terms: FlowTerms, item?: string): NonNullable<Place['flow']> {
  const input = startedBy(triggerOf(definition))
  const steps = new Map(flat(stepsOf(definition)).map((step) => [step.id, step]))
  const named = namedIn(alikeIn(definition))
  const inside = (resource: string): Place => placeOf(definition, terms, resource)
  const field = (resource: string, name: string): string => label(inside(resource), resource, name)
  const ofStep = (id: string, name: string): Given | undefined => {
    const step = steps.get(id)
    if (step === undefined) return undefined
    const step_ = named(id)
    const resource = terms.operationOf(step.operation ?? '')?.resource ?? ''
    const given = (key: string, of = '', more: Readonly<Record<string, Phrase | string>> = {}): Given => ({ said: phrase(`flow.${key}`, { step: step_, ...more }), resource, name: of })
    if (step.body !== undefined && (name === 'count' || name === 'failed')) return given(name, '', { many: terms.many(resource) })
    if (terms.operationOf(step.operation ?? '')?.name === 'list' && (name === 'ids' || name === 'first')) return given(name, name === 'first' ? 'id' : '', { many: terms.many(resource) })
    const from = /^\$response\.body#\/(.+)$/.exec(text(step.outputs[name]) ?? '')?.[1]
    if (from === undefined) return step.is['expect'] !== undefined && (name === 'code' || name === 'row') ? given(name) : undefined
    if (from === 'id' && resource !== '') return given('gave', 'id', { what: spaced(resource) })
    return given('gave', from, { what: resource === '' || from.includes('/') ? words(from.replace(/^outputs\//, '')).toLocaleLowerCase() : field(resource, from) })
  }
  return {
    named(slot, name) {
      if (slot === '$item' && item !== undefined) return { said: name === 'id' ? phrase('flow.this', { one: spaced(item) }) : phrase('flow.of-this', { field: field(item, name), one: spaced(item) }), resource: item, name }
      if (slot === '$input' || slot === '$old' || slot === '$new') {
        const tense = slot === '$old' ? { tense: 'was' } : slot === '$new' ? { tense: 'then' } : {}
        if (input === '') return { said: phrase('flow.given', { field: spaced(name) }), resource: '', name, ...tense }
        return { said: name === 'id' ? phrase('words.the', { one: spaced(input) }) : phrase('words.of-record', { field: field(input, name), one: spaced(input) }), resource: input, name, ...tense }
      }
      return slot.startsWith('$steps.') ? ofStep(slot.slice('$steps.'.length), name) : undefined
    },
    says({ slot, name, op, right }: Atom) {
      const step = steps.get(slot.startsWith('$steps.') ? slot.slice('$steps.'.length) : '')
      if (step === undefined || right !== null || (op !== 'eq' && op !== 'ne')) return undefined
      const none = op === 'eq'
      if (name === 'code' && step.is['expect'] !== undefined) return phrase(none ? 'flow.went' : step.wait === undefined ? 'flow.went-not' : 'flow.too-late', { step: named(step.id) })
      return name === 'first' && step.outputs['first'] === undefined ? phrase(none ? 'flow.found-none' : 'flow.found-one', { step: named(step.id) }) : undefined
    },
  }
}

/** Where a condition or a value of a flow stands: a bare name in it is a field of `resource`. */
function placeOf(definition: unknown, terms: FlowTerms, resource: string, item?: string): Place {
  return { terms: { ...terms, one: resource === '' ? undefined : spaced(resource) }, resource, ruled: resource, counted: false, inputs: new Map(), ...(definition === undefined ? {} : { flow: namesAtOnce(definition, terms, item) }) }
}
/** (the names are looked up when one is asked for: a place is made for a label too) */
function namesAtOnce(definition: unknown, terms: FlowTerms, item?: string): NonNullable<Place['flow']> {
  let names: NonNullable<Place['flow']> | undefined
  const all = () => (names ??= namesAt(definition, terms, item))
  return { named: (slot, name) => all().named(slot, name), says: (atom) => all().says(atom) }
}

/** A value as a step writes one (docs/flow.md, "Values"): a name of the flow, a value itself, a term of the grammar, or a `literal` as it is written. */
function valueWords(place: Place, resource: string, name: string, value: unknown): Phrase {
  if (typeof value === 'string' && value.startsWith('$')) return reference(place, value)
  if (isObject(value) && 'literal' in value && Object.keys(value).length === 1) return typeof value['literal'] === 'object' ? raw(value['literal']) : operand(place, resource, value['literal'])
  return Array.isArray(value) ? raw(value) : operand(place, resource, value, besideOf(place, resource, name))
}

/** One step in words. */
export interface StepWords {
  readonly id: string
  /** The name it was given. */
  readonly name: string
  readonly title: Phrase
  readonly notes: readonly Note[]
  /** The steps that are done for each record of its list. */
  readonly steps: readonly StepWords[]
}
export interface FlowWords {
  readonly starts: Phrase
  /** Under what conditions it starts. */
  readonly notes: readonly Note[]
  readonly steps: readonly StepWords[]
  /** What of the definition has no words. */
  readonly rest: readonly Phrase[]
}

/** The part of a step as a line under it. Two parts of a page have two names, so none is taken for the other. */
const noteOf = (step: string, name: string, said: string, is: unknown, of: Phrase): Note => ({ name: `${step} ${name}`, said, is, words: of })

const REST: ReadonlySet<string> = new Set(['stepId', 'operationId', 'parameters', 'requestBody', 'outputs', 'expect', 'compensate', 'when', 'end', 'delay', 'wait', 'each', 'steps'])
const RANGES: Readonly<Record<string, string>> = { _gte: 'gte', _lte: 'lte', _gt: 'gt', _lt: 'lt' }

/** The filters of a list as the comparisons they are: `due_at_lt` is `due_at` below. */
function filterWords(place: Place, name: string, value: unknown): Phrase {
  const [, field = name, range = ''] = /^(.*?)(_gte|_lte|_gt|_lt)$/.exec(name) ?? []
  const right = typeof value === 'string' && value.startsWith('$') ? { ref: value } : isObject(value) && 'literal' in value ? value['literal'] : value
  return sentence(place, { field, [RANGES[range] ?? 'eq']: right })
}

export function stepWords(definition: unknown, step: Step, terms: FlowTerms, within?: Step): StepWords {
  const { id, is, operation = '', parameters, wait, undo, outputs, body } = step
  const item = within === undefined ? undefined : terms.operationOf(within.operation ?? '')?.resource
  const of = operation === '' ? undefined : terms.operationOf(operation)
  const resource = of?.resource ?? wait?.resource ?? ''
  const place = placeOf(definition, terms, resource, item)
  const note = (name: string, said: string, one: unknown, said_: Phrase) => noteOf(id, name, said, one, said_)
  const isList = body !== undefined || of?.name === 'list'
  const more = Object.fromEntries(Object.entries(is).filter(([name]) => !REST.has(name)))
  const until = object(is['wait'])
  const delay = text(is['delay'])

  const calls = (what: Json, one: string): Note[] =>
    Object.entries(what).map(([name, value]) => {
      if (isList && one === 'with') {
        if (name !== 'sort') return note(`only ${name}`, t('flow.only-those'), value, filterWords(place, name, value))
        const by = text(value) ?? ''
        return note('sort', t('flow.in-order'), value, /^-?\w+$/.test(by) ? phrase(by.startsWith('-') ? 'flow.last-first' : 'flow.first-first', { field: label(place, resource, by.replace('-', '')) }) : raw(value))
      }
      if (name === 'id' && one === 'with') return note('which', t('flow.which'), value, operation === EVALUATE && typeof value === 'string' && !value.startsWith('$') ? [{ kind: 'record', text: value, list: '/decisions' }] : valueWords(place, resource, name, value))
      return note(`${one} ${name}`, operation === EVALUATE ? spaced(name) : label(place, resource, name, true), value, isObject(value) && operation === EVALUATE && name === 'inputs' ? joined(Object.entries(value).map(([input, given]): Phrase => [`${spaced(input)}: `, ...valueWords(place, '', input, given)]), 'and') : valueWords(place, resource, name, value))
    })
  const kept = Object.entries(outputs).map(([name, from]): Phrase => {
    const field = /^\$response\.body#\/(.+)$/.exec(text(from) ?? '')?.[1]
    if (field === undefined) return raw({ [name]: from })
    const said = field.includes('/') ? words(field.replace(/^outputs\//, '')).toLocaleLowerCase() : label(place, resource, field)
    return name === field.replace(/^outputs\//, '') ? [said] : phrase('flow.kept-as', { field: said, name: bold(`“${spaced(name)}”`) })
  })
  const expects = list(is['expect']).map((one): Phrase => (isObject(one) && typeof one['row'] === 'string' && Object.keys(one).length === 1 ? phrase('flow.expect-row', { row: bold(`“${words(one['row'].replaceAll('-', '_'))}”`) }) : typeof one === 'string' && EXPECTED.has(one) ? phrase(`flow.expect-${one}`) : raw(one)))
  const undone = object(is['compensate'])
  const undoPlace = placeOf(definition, terms, terms.operationOf(undo?.operation ?? '')?.resource ?? '', item)
  const undoes: readonly Phrase[] = undo === undefined ? [] : [
    ...Object.entries(undo.parameters).map(([name, value]): Phrase => (name === 'id' ? valueWords(undoPlace, undoPlace.resource, name, value) : [`${label(undoPlace, undoPlace.resource, name, true)}: `, ...valueWords(undoPlace, undoPlace.resource, name, value)])),
    ...Object.entries(object(undone['requestBody'])).map(([name, value]): Phrase => [`${label(undoPlace, undoPlace.resource, name, true)}: `, ...valueWords(undoPlace, undoPlace.resource, name, value)]),
  ]
  const far = delay === undefined ? undefined : duration(delay)
  return {
    id,
    name: alikeIn(definition).has(id) ? `${words(id)} (${id})` : words(id),
    title:
      body !== undefined
        ? of === undefined ? phrase('flow.for-each', { one: raw(operation) }) : phrase('flow.for-each', { one: spaced(resource) })
        : wait !== undefined
          ? phrase('flow.wait-for', { one: spaced(resource) })
          : 'delay' in is
            ? phrase('flow.wait', { far: far === undefined || far === '' ? raw(is['delay']) : bold(far) })
            : callWords(operation, terms),
    notes: [
      ...('when' in is ? [note('when', t('flow.only-when'), is['when'], sentence(place, is['when']))] : []),
      ...(wait === undefined
        ? []
        : [
            note('which', t('flow.which'), wait.id, valueWords(place, resource, 'id', wait.id)),
            note('until', t('flow.until'), until['until'] ?? null, sentence(place, until['until'])),
            until['timeout'] !== undefined
              ? note('at-most', t('flow.at-most'), until['timeout'], durationWords(until['timeout']))
              : until['deadline'] !== undefined
                ? note('at-most', t('flow.at-the-latest'), until['deadline'], instantWords(place, until['deadline']))
                : note('at-most', t('flow.at-most'), null, [t('flow.as-set')]),
            ...unworded(note, 'wait', until, ['record', 'until', 'timeout', 'deadline']),
            ...unworded(note, 'record', object(until['record']), ['resource', 'id']),
          ]),
      ...calls(parameters, 'with'),
      ...calls(object(is['requestBody']), 'body'),
      ...(kept.length > 0 ? [note('keeps', t('flow.keeps'), outputs, joined(kept, 'and'))] : []),
      ...(expects.length > 0 ? [note('expects', t('flow.goes-on'), is['expect'], joined(expects, 'or'))] : []),
      ...('compensate' in is ? [note('undo', t('flow.undone-by'), is['compensate'], undo === undefined ? raw(is['compensate']) : [...callWords(undo.operation, terms), ...(undoes.length === 0 ? [] : [': ', ...joined(undoes, 'and')])])] : []),
      ...unworded(note, 'compensate', undone, ['operationId', 'parameters', 'requestBody']),
      ...('end' in is ? [note('end', t('flow.ends-when'), is['end'], sentence(place, is['end']))] : []),
      ...unworded(note, 'each', object(is['each']), ['operationId', 'parameters']),
      ...(Object.keys(more).length > 0 ? [note('more', t('flow.also'), more, raw(more))] : []),
    ],
    steps: (body ?? []).map((one) => stepWords(definition, one, terms, step)),
  }
}
const EXPECTED: ReadonlySet<string> = new Set(['action_refused', 'unique_conflict', 'precondition_failed', 'wait_timeout'])

/** The members of a part that no line above has words for. */
function unworded(note: (name: string, said: string, is: unknown, of: Phrase) => Note, name: string, part: Json, known: readonly string[]): readonly Note[] {
  const more = Object.fromEntries(Object.entries(part).filter(([one]) => !known.includes(one)))
  return Object.keys(more).length === 0 ? [] : [note(`${name} more`, t('flow.also'), more, raw({ [name]: more }))]
}

function durationWords(value: unknown): Phrase {
  const far = typeof value === 'string' ? duration(value) : undefined
  return far === undefined || far === '' ? raw(value) : bold(far)
}
const INSTANT: FieldDoc = { name: '', type: 'time' }
const instantWords = (place: Place, value: unknown): Phrase => (typeof value === 'string' && value.startsWith('$') ? reference(place, value) : operand(place, '', value, { field: INSTANT }))

const DAY_MS = 86_400_000
const SUNDAY = Date.UTC(2026, 0, 4)
/** A line of a crontab that says one time of a day, of each day, of some days of the week or of one of the month; any other is shown as it is written. */
function cronWords(cron: string): Phrase {
  const [, minute = '', hour = '', of = '', on = ''] = /^(\d{1,2}) (\d{1,2}) (\*|\d{1,2}) \* (\*|\d(?:,\d)*|\d-\d)$/.exec(cron) ?? []
  if (minute === '' || Number(minute) > 59 || Number(hour) > 23 || (of !== '*' && on !== '*')) return raw(cron)
  const at = `${hour.padStart(2, '0')}:${minute.padStart(2, '0')}`
  if (of !== '*') return phrase('flow.every-month', { day: bold(of), at: bold(at) })
  if (on === '*') return phrase('flow.every-day', { at: bold(at) })
  const [from = 0, to = 0] = on.split('-').map(Number)
  const days = on.includes('-') ? Array.from({ length: to - from + 1 }, (_, i) => from + i) : on.split(',').map(Number)
  if (days.length === 0 || days.some((day) => day > 7)) return raw(cron)
  const day = new Intl.DateTimeFormat(undefined, { weekday: 'long', timeZone: 'UTC' })
  return phrase('flow.every-week', { day: joined(days.map((one) => bold(day.format(SUNDAY + (one % 7) * DAY_MS))), 'and'), at: bold(at) })
}

/** What starts a flow, of its `trigger_type` alone: a list has no more. */
export function startsWords(trigger: string): Phrase {
  if (trigger === '') return [t('flow.starts-by-hand')]
  const one = anyOf(spaced(startedBy(trigger)))
  if (trigger.startsWith('at:')) return phrase('flow.starts-at-some', { one })
  const op = trigger.split('.')[1] ?? ''
  return ['create', 'update', 'patch', 'delete', 'restore'].includes(op) ? phrase(`flow.starts-${op}`, { one }) : phrase('flow.starts-action', { one, action: bold(`“${words(op)}”`) })
}

export function startWords(definition: unknown, terms: FlowTerms): Pick<FlowWords, 'starts' | 'notes'> {
  const trigger = object(definition)['trigger']
  if (trigger === undefined) return { starts: startsWords(''), notes: [] }
  const { type, schedule, at, criteria, fields, ...more } = object(trigger)
  const resource = startedBy(triggerOf(definition))
  const place = placeOf(definition, terms, resource)
  const note = (name: string, said: string, is: unknown, of: Phrase) => noteOf('', name, said, is, of)
  const known = (part: Json, names: readonly string[]) => Object.keys(part).every((name) => names.includes(name))
  let starts: Phrase = raw(trigger)
  if (typeof type === 'string' && /^\w+\.\w+$/.test(type)) starts = startsWords(type)
  else if (isObject(schedule) && typeof schedule['every'] === 'string' && known(schedule, ['every'])) starts = phrase('flow.starts-every', { far: durationWords(schedule['every']) })
  else if (isObject(schedule) && typeof schedule['cron'] === 'string' && known(schedule, ['cron', 'tz'])) starts = phrase('flow.starts-cron', { when: cronWords(schedule['cron']), zone: bold((text(schedule['tz']) ?? 'UTC').replaceAll('_', ' ')) })
  else if (isObject(at) && typeof at['field'] === 'string' && typeof at['resource'] === 'string' && known(at, ['resource', 'field', 'offset'])) {
    const far = at['offset'] === undefined ? '' : (typeof at['offset'] === 'string' ? duration(at['offset']) : undefined)
    if (far !== undefined) starts = phrase(far === '' ? 'flow.starts-at' : String(at['offset']).startsWith('-') ? 'flow.starts-before' : 'flow.starts-after', { far: bold(far), field: label(place, resource, at['field']), one: spaced(resource) })
  }
  return {
    starts,
    notes: [
      ...(fields === undefined ? [] : [note('fields', t('flow.only-changed'), fields, joined(list(fields).map((name): Phrase => bold(label(place, resource, String(name), true))), 'or'))]),
      ...(criteria === undefined ? [] : [note('criteria', t('flow.only-when'), criteria, sentence(place, criteria))]),
      ...(Object.keys(more).length === 0 ? [] : [note('more', t('flow.also'), more, raw(more))]),
    ],
  }
}

/** A whole flow in words. */
export function flowWords(definition: unknown, terms: FlowTerms): FlowWords {
  const all = object(definition)['steps']
  const more = Object.fromEntries(Object.entries(object(definition)).filter(([name]) => name !== 'trigger' && name !== 'steps'))
  const odd = !isObject(definition) ? definition : Object.keys(more).length > 0 ? more : list(all).every(isObject) && Array.isArray(all) ? undefined : { steps: all }
  return { ...startWords(definition, terms), steps: stepsOf(definition).map((step) => stepWords(definition, step, terms)), rest: odd === undefined ? [] : [raw(odd ?? null)] }
}

/** The resources that a flow speaks of, whose fields have labels. */
export function resourcesOf(definition: unknown, operationOf: FlowTerms['operationOf']): readonly string[] {
  const steps = flat(stepsOf(definition))
  return [...new Set([startedBy(triggerOf(definition)), ...steps.flatMap(({ operation, wait, undo }) => [operationOf(operation ?? '')?.resource, wait?.resource, operationOf(undo?.operation ?? '')?.resource])])].filter((one): one is string => one !== undefined && one !== '')
}
