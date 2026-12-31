// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule that is tried: what was chosen and typed on its page, the body that is asked of it, and what the service says is missing. The page knows by itself nothing of
// what a rule reads: the service lists it (`problem.errors`), and each of it is asked for then.
import { type Control, type FieldDoc, type Hypermedia, type PermissionAnswer, type PermissionTrial, type Problem, type ValueAnswer, type WriteMethod, parseJson } from '../sdk'
import { type Slot, faultOf, read, slotOf, slotsOf } from './form'
import { displayProblem, unreachable } from './load'
import type { Operation, ResourcePage } from './catalogue'
import { inputsIn, isObject, rowsIn } from './words'

/** How somebody comes to the app: themselves, through an AI, or with the key of a program. */
export const HOWS = ['person', 'agent', 'service'] as const
export type How = (typeof HOWS)[number]

type Texts = Readonly<Record<string, string>>

/** All that was chosen and typed, as texts, so that it is kept as one draft. A name that is not there was not said yet. */
export interface Said {
  /** The list that somebody was chosen from, by its path; empty for the one who tries it. */
  readonly list: string
  readonly who: string
  readonly how: How
  readonly action: string
  /** The record is made up. */
  readonly made: boolean
  readonly record: string
  /** The fields of the record that is made up; the empty text is no value. */
  readonly is: Texts
  /** What the request sends. */
  readonly sends: Texts
  /** The answers to what is asked of who it is. */
  readonly facts: Texts
  /** The inputs of a table of values. */
  readonly inputs: Texts
}

export const beginningOf = (who: string): Said => ({ list: '', who, how: 'person', action: '', made: false, record: '', is: {}, sends: {}, facts: {}, inputs: {} })

const SIGN_IN = ['$request.amr', '$request.auth_age', '$request.scopes']

/** What is chosen and typed after a choice. What was supposed of one person, of one way to come or of one record is not said of the next. */
export function turned(said: Said, next: Partial<Said>): Said {
  const one = { ...said, ...next }
  const drop = [
    ...(one.how === said.how ? [] : SIGN_IN),
    ...(one.record === said.record && (one.made || findsNone(one.action)) === (said.made || findsNone(said.action)) ? [] : ['$request.writers']),
  ]
  return { ...one, facts: one.who === said.who ? Object.fromEntries(Object.entries(one.facts).filter(([name]) => !drop.includes(name))) : {} }
}

/** What was kept, on the record that the address names: that one is there, whatever was tried before. */
export const onRecord = (kept: Said, record: string): Said =>
  record === '' ? kept : turned(kept, { made: false, record, ...(kept.action === 'create' || findsNone(kept.action) ? { action: '', sends: {} } : {}) })

/** The table that is tried: the one in force, a saved version, or one that is not saved. */
export type Table = { readonly version_id?: string } | { readonly table: Readonly<Record<string, unknown>> }

/** What a table reads of this request and the page has to be told, by the names that the service gives. */
export interface Asks {
  readonly facts: readonly string[]
  readonly record: readonly string[]
  /** Fields that the request needs and nobody has filled in yet. */
  readonly sends: readonly string[]
}
export const NO_ASKS: Asks = { facts: [], record: [], sends: [] }

export type Outcome =
  | { readonly state: 'said'; readonly answer: PermissionAnswer | ValueAnswer }
  /** Something that the table reads was not said yet. */
  | { readonly state: 'asks' }
  | { readonly state: 'refused'; readonly problem: Problem }
export interface Tried {
  readonly asks: Asks
  readonly outcome: Outcome
  /** The fields of the stored record that were looked at. */
  readonly reads?: readonly string[]
}

// ---- Who it is

/** What nobody has to be asked: it follows from who and how, or it is how a request begins. */
const KNOWN: Readonly<Record<string, (said: Said) => unknown>> = {
  '$actor.id': ({ who }) => who,
  '$actor.via': ({ how }) => (how === 'agent' ? ['an-assistant'] : []),
  '$request.kind': ({ how }) => how,
  '$request.token': ({ how }) => ({ person: 'session', agent: 'oauth', service: 'key' })[how],
  '$request.anonymous': () => false,
  '$request.handler': () => '',
  '$request.approval_request': () => null, // nobody has approved anything yet
}

/** What is asked, each as a question: whether, or how much. */
export const QUESTIONS: Readonly<Record<string, 'yes' | 'minutes' | 'text'>> = {
  '$actor.owner': 'yes',
  '$request.writers': 'yes',
  '$request.amr': 'yes',
  '$request.auth_age': 'minutes',
  '$request.scopes': 'text',
}
/** Somebody who is nobody that the page knows. */
const SOMEBODY = 'somebody-else'

/** A fact as the table has it; undefined while the question is not answered. */
function factOf(name: string, said: Said): unknown {
  const known = Object.hasOwn(KNOWN, name) ? KNOWN[name] : undefined
  if (known !== undefined) return known(said)
  const held = said.facts[name]
  if (held === undefined || held === '') return undefined
  switch (name) {
    case '$actor.owner':
      return held === 'yes'
    case '$request.writers':
      return [held === 'yes' ? said.who : SOMEBODY]
    case '$request.amr':
      return held === 'yes' ? ['pwd', 'otp', 'mfa'] : ['pwd']
    case '$request.auth_age': {
      const minutes = Number(held)
      return Number.isFinite(minutes) && minutes >= 0 ? Math.round(minutes * 60) : undefined
    }
    default:
      return held.split(/[\s,]+/).filter((one) => one !== '')
  }
}
/** The questions among what is asked. */
export const questionsIn = ({ facts }: Asks): readonly string[] => facts.filter((name) => !Object.hasOwn(KNOWN, name))

// ---- The record that is made up, and what is sent

/** What z0 writes on every record. */
const STAMPS: Readonly<Record<string, FieldDoc>> = Object.fromEntries((['created_at', 'updated_at', 'deleted_at'] as const).map((name) => [name, { name, type: 'time' }]))
/** Who made a record that is made up, or changed it last: the one who is tried, or somebody else. */
export const MAKERS: ReadonlySet<string> = new Set(['created_by', 'updated_by'])
/** How its maker came to the app: one question for the two fields that say it. */
export const CAME = 'created_kind'
/** The stamps that nobody has to be asked for. */
const STAMPED: Readonly<Record<string, unknown>> = { version: 1, deleted_at: null, deleted_by: null }

/** The input of a field of the record that is made up; undefined of what is not asked. */
export function slotFor(name: string, fields: readonly FieldDoc[]): Slot | undefined {
  if (name === 'id' || Object.hasOwn(STAMPED, name)) return undefined
  if (name === 'created_via') return slotFor(CAME, fields)
  if (name === CAME) return slotOf({ name, type: 'string', options: HOWS })
  const field = fields.find((one) => one.name === name) ?? STAMPS[name] ?? { name, type: 'string' }
  return slotOf({ ...field, readOnly: false })
}

/** What a text is as a value; undefined while it is none. */
const valueOf = (slot: Slot, held: string): unknown => {
  const { value, fault } = read(slot, held)
  return fault === undefined ? value : undefined
}

const SOME_ID = '00000000-0000-4000-8000-000000000001'

function madeOf(name: string, said: Said, fields: readonly FieldDoc[]): unknown {
  if (name === 'id') return SOME_ID
  if (Object.hasOwn(STAMPED, name)) return STAMPED[name]
  const held = said.is[name === 'created_via' ? CAME : name]
  if (held === undefined) return undefined
  if (name === 'created_via') return held === 'agent' ? 'an-assistant' : null
  if (held === '') return null
  if (MAKERS.has(name)) return held === 'yes' ? said.who : SOMEBODY
  const slot = slotFor(name, fields)
  return slot === undefined ? undefined : valueOf(slot, held)
}

const operationOf = (page: ResourcePage, action: string): Operation | undefined => [...page.operations.values()].find(({ name }) => name === action)
const isKeptOut = ({ writeOnly, type }: FieldDoc): boolean => writeOnly === true || type === 'file'

/** What the request needs and a trial does without: a secret and a file, which no rule reads. */
export const goesWithout = (page: ResourcePage, action: string): readonly FieldDoc[] =>
  action === 'update' || action === 'patch' ? [] : (operationOf(page, action)?.fields ?? []).filter((field) => field.required === true && isKeptOut(field))

/** The fields that an action sends, but a secret and a file. An `update` sends also those that it may not change. */
export function sendsOf(page: ResourcePage, action: string): readonly Slot[] {
  const one = operationOf(page, action)
  const how = action === 'create' || action === 'patch' || action === 'update' ? action : 'action'
  if (one === undefined || ['get', 'list', 'delete', 'restore', 'erase'].includes(action)) return []
  const fields = action === 'update' ? one.fields.map((field) => ({ ...field, immutable: false, strict: false })) : one.fields
  return slotsOf(how, fields).filter(({ field, why }) => why === undefined && !isKeptOut(field))
}

/** What is wrong with a text that is typed; undefined when nothing is. */
export const wrongIn = (slot: Slot, held: string | undefined): string | undefined => (held === undefined || held === '' ? undefined : faultOf(slot, held, undefined))

/** The actions that can be tried, in the order in which a person thinks of them: the steps of the application first. */
export const actionsIn = ({ ruled }: ResourcePage): readonly string[] => [...ruled.steps.map(({ name }) => name), ...['get', 'create', 'patch', 'update', 'delete', 'restore', 'erase'].filter((name) => ruled.has.has(name))]

/** What finds a record that is deleted, which no list has here. */
export const findsNone = (action: string): boolean => action === 'restore' || action === 'erase'

/** What is chosen and typed so far is a whole request, but for what the table asks. */
export const isWhole = (said: Said, slots: readonly Slot[]): boolean =>
  said.who.trim() !== '' && said.action !== '' && (said.action === 'create' || said.made || said.record !== '') && slots.every((slot) => wrongIn(slot, said.sends[slot.field.name]) === undefined)

function bodyOf(table: Table, said: Said, me: string, asks: Asks, slots: readonly Slot[], fields: readonly FieldDoc[]): PermissionTrial | undefined {
  // (whoever tries it as themselves is asked nothing that the service knows of them; what it cannot say of them it asks for, and then all of it is said)
  const own = said.who === me && said.how === 'person' && asks.facts.length === 0
  const facts = Object.fromEntries(['$actor.id', ...asks.facts].map((name) => [name, factOf(name, said)]))
  const record = Object.fromEntries(asks.record.map((name) => [name, madeOf(name, said, fields)]))
  if ([...(own ? [] : Object.values(facts)), ...Object.values(record)].includes(undefined)) return undefined
  const sends = Object.fromEntries(slots.flatMap((slot) => {
    const held = said.sends[slot.field.name] ?? ''
    return held === '' ? [] : [[slot.field.name, valueOf(slot, held)] as const]
  }))
  const takes = slots.length > 0 || said.action === 'create' || said.action === 'patch' || said.action === 'update'
  const on = said.action === 'create' ? {} : said.made || findsNone(said.action) ? { record } : { record_id: said.record }
  return { ...table, action: said.action, ...on, ...(takes ? { new: sends } : {}), ...(own ? {} : { facts }) } as PermissionTrial
}

/** An input as `evaluate` takes it: a decimal is a number there, with every digit that was typed. */
const inputOf = (field: FieldDoc, held: string): unknown => {
  const value = valueOf(slotOf(field), held)
  return field.type === 'decimal' && typeof value === 'string' ? parseJson(value) : value
}

/** The body of a table of values: each input that it has with a type, and that was typed. */
function valuesOf(table: Table, holds: unknown, said: Said, me: string, asks: Asks) {
  const own = said.who === me && said.how === 'person' && asks.facts.length === 0
  const facts = Object.fromEntries(['$actor.id', ...asks.facts].map((name) => [name, factOf(name, said)]))
  const inputs = Object.fromEntries(givenIn(holds).map(({ field }) => [field.name, said.inputs[field.name] === undefined ? undefined : inputOf(field, said.inputs[field.name] ?? '')] as const))
  if ([...(own ? [] : Object.values(facts)), ...Object.values(inputs)].includes(undefined)) return undefined
  return { ...table, inputs, ...(own ? {} : { facts }) }
}

/** The inputs of a table that whoever asks gives. */
export const givenIn = (table: unknown): readonly Slot[] =>
  [...inputsIn(table)].flatMap(([name, one]) => (isObject(one) && typeof one['type'] === 'string' ? [slotOf({ name, type: one['type'] === 'id' ? 'string' : one['type'], required: true })] : []))

/** What the service says is missing, beside what it has said before; undefined when it says nothing new. */
function missingIn({ code, errors = [] }: Problem, before: Asks): Asks | undefined {
  if (code !== 'invalid_body') return undefined
  const at = (root: string) => errors.flatMap(({ code: fault, field = '' }) => (fault === 'required' && field.startsWith(root) ? [field.slice(root.length)] : []))
  const next = { ...before, facts: [...new Set([...before.facts, ...at('/facts/')])], record: [...new Set([...before.record, ...at('/record/')])] }
  return next.facts.length + next.record.length > before.facts.length + before.record.length ? next : undefined
}

/** The fields that the body leaves out and the request needs, when that is all that is wrong with it. */
const openIn = ({ errors = [] }: Problem): readonly string[] => (errors.every(({ code, field = '' }) => code === 'required' && field.startsWith('/new/')) ? errors.map(({ field = '' }) => field.slice('/new/'.length)) : [])

/** The fields of the stored record that the table reads or the request sets: the service lists them of a record that is made up and has none. */
async function readsOf(hm: Hypermedia, control: Control<WriteMethod>, body: PermissionTrial, signal: AbortSignal): Promise<readonly string[]> {
  // (the answer that came already does not go with this question)
  const answer = await hm.evaluate?.(control, { ...Object.fromEntries(Object.entries(body).filter(([name]) => name !== 'record_id')), record: {} } as PermissionTrial, { signal }).catch(() => undefined)
  return answer === undefined || answer.ok ? [] : (missingIn(answer.problem, NO_ASKS)?.record ?? [])
}

/** Whether a line of the table names a field: of those that the request sets the service lists the ones too that no line reads. */
export function isNamedIn(table: unknown, name: string): boolean {
  const text = JSON.stringify([isObject(table) ? table['inputs'] : undefined, rowsIn(table).map((row) => row['when'])])
  return ['', '$record.', '$old.', '$new.'].some((slot) => text.includes(`"${slot}${name}"`))
}

/** More would be a service that asks for what it was told. */
const ROUNDS = 6

interface Trial {
  readonly table: Table
  /** The table itself, where it is one of values. */
  readonly values?: unknown
  readonly said: Said
  readonly me: string
  readonly slots: readonly Slot[]
  readonly fields: readonly FieldDoc[]
}

/** Asks one table, and goes on with what it says is missing until it answers or something has to be asked of the person. */
export async function tryOut(hm: Hypermedia, control: Control<WriteMethod>, { table, values, said, me, slots, fields }: Trial, signal: AbortSignal): Promise<Tried> {
  let asks = NO_ASKS
  try {
    for (let round = 0; round < ROUNDS; round++) {
      const ofValues = values === undefined ? undefined : valuesOf(table, values, said, me, asks)
      const ofRequest = values === undefined ? bodyOf(table, said, me, asks, slots, fields) : undefined
      if (hm.evaluate === undefined || (ofValues === undefined && ofRequest === undefined)) return { asks, outcome: { state: 'asks' } }
      const answer = ofRequest !== undefined ? await hm.evaluate(control, ofRequest, { signal }) : await hm.evaluate(control, ofValues ?? {}, { signal })
      if (answer.ok) return { asks, outcome: { state: 'said', answer: answer.data }, ...(ofRequest?.record_id === undefined ? {} : { reads: await readsOf(hm, control, ofRequest, signal) }) }
      const next = missingIn(answer.problem, asks)
      const open = openIn(answer.problem)
      if (open.length > 0) return { asks: { ...asks, sends: open }, outcome: { state: 'asks' } }
      if (next === undefined) return { asks, outcome: { state: 'refused', problem: displayProblem(answer) } }
      asks = next
    }
  } catch {
    // (it could not be reached)
  }
  return { asks, outcome: { state: 'refused', problem: unreachable() } }
}

// ---- What is kept

const texts = (value: unknown): Texts => (isObject(value) ? Object.fromEntries(Object.entries(value).filter((one): one is [string, string] => typeof one[1] === 'string')) : {})
const textIn = (value: Readonly<Record<string, unknown>>, name: string): string => (typeof value[name] === 'string' ? value[name] : '')

/** What was kept of a trial, read from its text; undefined for what is none. */
export function saidIn(text: string): Said | undefined {
  let value: unknown
  try {
    value = parseJson(text)
  } catch {
    return undefined
  }
  if (!isObject(value)) return undefined
  return { list: textIn(value, 'list'), who: textIn(value, 'who'), how: HOWS.find((one) => one === value['how']) ?? 'person', action: textIn(value, 'action'), made: value['made'] === true, record: textIn(value, 'record'), is: texts(value['is']), sends: texts(value['sends']), facts: texts(value['facts']), inputs: texts(value['inputs']) }
}
