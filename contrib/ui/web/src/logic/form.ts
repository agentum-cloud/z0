// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a form is, read from the documents of the service and from nothing else (docs/hypermedia.md section 5): which fields a person may write and why not
// the others, what an input holds of a value, whether that is one the service takes, and the body that is sent. The service is the authority; what is said
// here is said earlier, and in words.
import type { Resolver } from 'react-hook-form'
import { t } from '../i18n'
import { type Doc, type FieldDoc, type FieldProblem, type Problem, type StoredFile, NullMemberError, keepsNumbers, mergePatch, parseJson, pointer } from '../sdk'
import { dayOf, instant, startOf } from './days'
import { durationText } from './duration'
import { bytes, isEnum, member, numberText } from './fields'

/** What is sent: a new record, the fields that were changed, the whole record (where the service offers no `patch`), or what an action takes. */
export type Operation = 'create' | 'patch' | 'update' | 'action'

type Kind = 'text' | 'long' | 'int' | 'decimal' | 'duration' | 'bool' | 'choice' | 'date' | 'time' | 'ref' | 'json' | 'file'

/** Why a field is shown and not written. */
type Why = 'immutable' | 'strict' | 'made' | 'may-not' | 'browser'

/** A field of a form. */
export interface Slot {
  readonly field: FieldDoc
  readonly kind: Kind
  /** Absent: the person may write it. */
  readonly why?: Why
  /** It may be left without a value. The document says of a field with a default no more than that: then what is left empty takes the default. */
  readonly empty: boolean
  /** What the application proposes for a new record. */
  readonly begins?: string
  /** It has no value that this person can see, and the document does not say whether it has another. */
  readonly unseen?: true
  /** What the record holds, of a `json` field that is changed by a merge patch: there, and undefined, when the record has none. */
  readonly before?: unknown
  /** It is a secret `json` field that is changed by a merge patch: nobody can say what it is merged into, so what is typed is the patch. */
  readonly merged?: true
}

/** A field with nothing known of a form it is in. */
export const slotOf = (field: FieldDoc): Slot => ({ field, kind: kindOf(field, undefined), empty: true })

/** What the input of a field holds: the text as it was typed, or the file the service has taken (or, as a text, why it has not). The empty text is no value. */
export type Held = string | StoredFile
export type Values = Readonly<Record<string, Held>>

/** What a date input holds that has half a day in it: the browser gives no value then, as if it were empty. */
export const HALF = 'half'

const KINDS: Readonly<Record<string, Kind>> = { text: 'long', int: 'int', decimal: 'decimal', duration: 'duration', bool: 'bool', date: 'date', time: 'time', ref: 'ref', file: 'file' }
const TEXTS: ReadonlySet<string> = new Set(['string', 'email', 'phone', 'url', 'domain', 'ip', 'cidr'])

function kindOf(field: FieldDoc, value: unknown): Kind {
  if (isEnum(field)) return 'choice'
  // (an input of one line would take the line breaks out of a text that has them)
  if (TEXTS.has(field.type)) return typeof value === 'string' && value.includes('\n') ? 'long' : 'text'
  return KINDS[field.type] ?? 'json' // a type this page does not know is its JSON value (docs/hypermedia.md section 2, rule 5)
}

function whyNot(operation: Operation, field: FieldDoc, writable: readonly string[] | undefined): Why | undefined {
  if (field.readOnly === true) return 'made'
  if (operation === 'create' || operation === 'action') return undefined // an action writes what it takes, whatever the field is elsewhere
  if (field.immutable === true) return 'immutable'
  if (field.strict === true) return 'strict'
  return writable !== undefined && !writable.includes(field.name) ? 'may-not' : undefined
}

/** The field that names the record is first, then the records it names, as in a list (logic/columns.ts): a schema declares its edges after its fields, and the customer of an order would be the last thing asked. */
const place = (field: FieldDoc): number => (field.title === true ? 0 : field.type === 'ref' ? 1 : 2)

/**
 * The fields of a form: the name, the records it names, and the others in the order they were declared. A new record has none that the service fills in, nor one that only an action sets. An edit shows
 * what it does not let the person write, where it has a value: a field with none may be one they may not see, and an empty line would say it is empty.
 *
 * `writable` is that of the control. Empty, it says that the service cannot tell yet (a rule that depends on what is typed, a sign-in that is too old), and
 * not that nothing may be changed, for then there is no control: every field is asked for, and the service judges what is sent (docs/policy-reference.md,
 * "The fields a read shows").
 */
export function slotsOf(operation: Operation, fields: readonly FieldDoc[], doc?: Doc, writable?: readonly string[]): readonly Slot[] {
  const told = writable?.length === 0 ? undefined : writable
  const unsure = operation === 'update' || (operation === 'patch' && writable?.length === 0)
  return fields.toSorted((a, b) => place(a) - place(b)).flatMap((field): Slot[] => {
    const value = doc === undefined ? undefined : member(doc, field.name)
    const kind = kindOf(field, value)
    const why = whyNot(operation, field, told) ?? (kind === 'json' && value !== undefined && !keepsNumbers ? 'browser' : undefined)
    if (operation === 'create' ? why !== undefined || field.strict === true : why !== undefined && value === undefined) return []
    const empty = field.required !== true && field.default === undefined
    const merges = (operation === 'patch' || operation === 'action') && kind === 'json'
    return [{ field, kind, empty, ...(why === undefined ? {} : { why }), ...(unsure && value === undefined && field.writeOnly !== true ? { unseen: true } : {}), ...(!merges ? {} : field.writeOnly === true ? { merged: true } : { before: value }) }]
  })
}

const pad = (n: number): string => String(n).padStart(2, '0')

/** An instant as the person's own clock says it, in the form of a `datetime-local` input; the seconds only when there are some. */
function clockOf(text: string): string {
  const date = new Date(text)
  if (Number.isNaN(date.getTime())) return ''
  const seconds = date.getSeconds() + date.getMilliseconds()
  return `${dayOf(date)}T${pad(date.getHours())}:${pad(date.getMinutes())}${seconds === 0 ? '' : `:${pad(date.getSeconds())}`}`
}

const isStored = (value: unknown): value is StoredFile => typeof value === 'object' && value !== null && 'id' in value && typeof value.id === 'string'

/** The keys a phone shows for a number. One that may be negative needs the sign, which the keys of digits have not. */
export const keysOfNumber = (whole: boolean, minimum = -1): 'text' | 'numeric' | 'decimal' => (minimum < 0 ? 'text' : whole ? 'numeric' : 'decimal')

/** What an input holds of a value of the service. */
function holdOf({ kind }: Pick<Slot, 'kind'>, value: unknown): Held {
  if (value === undefined || value === null) return ''
  if (kind === 'json') return JSON.stringify(value, null, 2)
  if (kind === 'file') return isStored(value) ? value : ''
  if (typeof value === 'string') return kind === 'time' ? clockOf(value) : value
  return typeof value === 'number' || typeof value === 'boolean' ? String(value) : ''
}

/** The fields of a new record with what the application proposes for them: one that has a proposal is asked for as one that has a default. */
export function beginning(slots: readonly Slot[], begins: Readonly<Record<string, string>> | undefined): readonly Slot[] {
  if (begins === undefined) return slots
  return slots.map((slot) => {
    const proposed = Object.hasOwn(begins, slot.field.name) ? begins[slot.field.name] : undefined
    return proposed === undefined ? slot : { ...slot, empty: false, begins: proposed }
  })
}

/** What the inputs hold at first: the values of the record, or the proposals and the defaults of a new one. A value that is never shown (a secret) begins empty. */
export function valuesOf(slots: readonly Slot[], doc?: Doc): Values {
  return Object.fromEntries(slots.map((slot) => [slot.field.name, slot.field.writeOnly === true ? '' : holdOf(slot, doc === undefined ? (slot.begins ?? slot.field.default) : member(doc, slot.field.name))]))
}

export const isSame = (a: Held | undefined, b: Held | undefined): boolean => (isStored(a) && isStored(b) ? a.id === b.id : a === b)

/** The fields whose value is another than at first. */
export function changedIn(slots: readonly Slot[], first: Values, now: Values): readonly Slot[] {
  return slots.filter(({ why, field }) => why === undefined && !isSame(first[field.name], now[field.name]))
}

interface Joined {
  readonly values: Values
  /** What somebody else has made of a field that both have changed, by its name. */
  readonly theirs: Values
  /** What this person has typed in a field that the form does not write any more, by its name. */
  readonly lost: Values
  /** What all of it begins from now: the record, and of what is lost what it was before it was typed. */
  readonly first: Values
}

/**
 * Three ways into one: `first` is what both began from, `mine` what this person has typed, and `now` what the record has become. Whoever changed a field
 * alone has it; where both did, what was typed stays and the other is told. What was typed where nothing can be written any more is told too.
 */
export function join(slots: readonly Slot[], first: Values, mine: Values, now: Values): Joined {
  const values: Record<string, Held> = { ...now }
  const theirs: Record<string, Held> = {}
  const lost: Record<string, Held> = {}
  const from: Record<string, Held> = { ...first, ...now }
  const written = new Set(slots.filter(({ why }) => why === undefined).map(({ field }) => field.name))
  for (const [name, b] of Object.entries(mine)) {
    const [a, c] = [first[name], now[name]]
    if (isSame(a, b) || isSame(b, c)) continue
    if (written.has(name)) {
      values[name] = b
      if (c !== undefined && a !== undefined && !isSame(a, c)) theirs[name] = c
    } else if (b !== HALF) { // (of half a day there is no text)
      lost[name] = b
      from[name] = a ?? ''
    }
  }
  return { values, theirs, lost, first: from }
}

// ---- What is wrong with a value, in words

const PARTS = new Intl.NumberFormat(undefined, { useGrouping: 'always' }).formatToParts(1234567.5)
const point = PARTS.find((part) => part.type === 'decimal')?.value ?? '.'
const mark = PARTS.find((part) => part.type === 'group')?.value ?? ''
/** The digits of this person's numbers, each by the one it stands for: an Arabic page writes ٣ for 3. */
const DIGITS: ReadonlyMap<string, string> = new Map(Array.from({ length: 10 }, (_, digit) => [new Intl.NumberFormat(undefined, { useGrouping: false }).format(digit), String(digit)]))
/** A number as it is typed, or drawn, with no more in it than a person sees: no mark of a direction, one kind of space, of apostrophe and of minus, and our digits. */
const even = (text: string): string => Array.from(text.replace(/[\u200E\u200F\u061C]/g, '').replace(/\s/g, ' ').replace(/’/g, "'").replace(/−/g, '-'), (letter) => DIGITS.get(letter) ?? letter).join('')

/** One mark, three digits behind it and nothing else, where the mark is not this person's own point: thousands to one country, and a part of one to the next. */
const eitherWay = (typed: string): readonly [string, string] | undefined => {
  const [, whole, sep, part] = /^([+-]?[1-9]\d{0,2})([.,])(\d{3})$/.exec(typed) ?? []
  return whole === undefined || part === undefined || sep === point ? undefined : [whole, part]
}

/**
 * A number typed as the page itself writes it to this person, with its thousands marked ("1,250.50" where 1250.50 is shown so), as the service writes it. Undefined
 * for any other text, one that is read in two ways among them; a whole number (`whole`) is read in one.
 */
function asShown(typed: string, whole: boolean): string | undefined {
  if (mark === '' || (!whole && eitherWay(typed) !== undefined)) return undefined
  const plain = typed.replaceAll(even(mark), '').replace(point, '.')
  return plain !== typed && even(numberText(plain, whole ? undefined : true)) === typed ? plain : undefined
}

/**
 * A decimal as the service writes one, or undefined when it is none. A person whose numbers have a comma for the point may type it (the keys of their phone
 * have no other). Marks between thousands are read where they stand as the page writes them, and nowhere else, because one country's is the point of another.
 */
export function decimalOf(typed: string, whole = false): { readonly text: string; readonly whole: string; readonly part: string } | undefined {
  const text = even(typed).trim()
  const plain = asShown(text, whole) ?? text
  const m = /^([+-]?)(\d*)(?:\.(\d*))?$/.exec(plain.includes('.') ? plain : plain.replace(point, '.'))
  const [, sign = '', before = '', part = ''] = m ?? []
  if (m === null || before + part === '') return undefined
  const digits = before.replace(/^0+(?=\d)/, '') || '0'
  return { text: `${sign === '-' && /[1-9]/.test(digits + part) ? '-' : ''}${digits}${part === '' ? '' : `.${part}`}`, whole: digits === '0' ? '' : digits, part }
}

/**
 * What is wrong with a decimal that this person may mean in two ways: 12500 is shown to one as "12,500" and to another as "12.500", and the first is 12.5 to that
 * other, as the second is to the service. `first` is what the input was given, which is the text of the service and has one meaning.
 */
export function twoWays(typed: string, first: string): string | undefined {
  const plain = even(typed).trim()
  const [whole, part = ''] = eitherWay(plain) ?? []
  if (whole === undefined || plain === first) return undefined
  const after = part.replace(/0+$/, '')
  return t('check.two-ways', { typed: typed.trim(), whole: `${whole}${part}`, part: `${whole}${after === '' ? '' : `${point}${after}`}` })
}

/** Which of two exact numbers is the larger: a whole number, and a decimal as `decimalOf` writes it. */
function compare(text: string, bound: number): number {
  const [whole = '', part = ''] = text.split('.')
  const difference = BigInt(whole + part) - BigInt(bound) * 10n ** BigInt(part.length)
  return difference < 0n ? -1 : difference > 0n ? 1 : 0
}

const lengthOf = (text: string): number => Array.from(text).length // characters, as the service counts them

/** The names of the members of a JSON value, how many: a text that has more of them names one twice, and all but one would be lost. */
function membersIn(value: unknown): number {
  if (typeof value !== 'object' || value === null || Object.getPrototypeOf(value) === null) return 0 // (the last is a number kept as its text)
  const inner: readonly unknown[] = Object.values(value)
  return (Array.isArray(value) ? 0 : inner.length) + inner.reduce<number>((sum, one) => sum + membersIn(one), 0)
}

interface Read {
  /** Absent when there is a fault, and when the input is empty. */
  readonly value?: unknown
  readonly fault?: string
}

const fault = (key: string, vars?: Readonly<Record<string, string | number>>): Read => ({ fault: t(`check.${key}`, vars) })
/** What a value of a type has to be, in words, with an example. */
const formOf = (type: string): Read => fault(`type-${type}`)

function readText({ field }: Slot, typed: string): Read {
  const { type, minLength = 0, maxLength = Number.POSITIVE_INFINITY } = field
  const value = type === 'string' || type === 'text' ? typed : type === 'phone' ? typed.replace(/[\s().-]/g, '') : typed.trim()
  // no more than what is surely wrong: the service knows the rest
  const forms: Readonly<Record<string, (text: string) => boolean>> = {
    email: (text) => /^[^\s@]+@[^\s@]+$/.test(text),
    phone: (text) => /^\+[1-9]\d{1,14}$/.test(text),
    url: (text) => {
      const [scheme = '', gap, host] = text.split('/')
      return /^https?:$/i.test(scheme) && gap === '' && host !== undefined && host !== '' && URL.canParse(text)
    },
    domain: (text) => /^[^\s./:@]+(\.[^\s./:@]+)+$/.test(text),
    ip: (text) => /^[\da-f.:]+$/i.test(text) && /[.:]/.test(text),
    cidr: (text) => /^[\da-f.:]+\/\d{1,3}$/i.test(text),
  }
  if (forms[type]?.(value) === false) return formOf(type)
  const count = lengthOf(value)
  if (count > maxLength) return fault('too-long', { max: maxLength, count })
  return count < minLength ? fault('too-short', { min: minLength, count }) : { value }
}

function readNumber({ field, kind }: Slot, typed: string): Read {
  const { minimum, maximum, precision = Number.POSITIVE_INFINITY, scale = Number.POSITIVE_INFINITY } = field
  const whole = kind === 'int'
  const found = decimalOf(typed, whole)
  if (found === undefined || (whole && (found.part !== '' || /\D$/.test(even(typed).trim())))) return formOf(field.type)
  if (found.part.length > scale) return scale === 0 ? formOf('int') : fault('digits-after', { count: scale })
  if (found.whole.length > precision - scale) return fault('digits-before', { count: precision - scale })
  if (minimum !== undefined && compare(found.text, minimum) < 0) return fault('too-small', { min: minimum })
  if (maximum !== undefined && compare(found.text, maximum) > 0) return fault('too-large', { max: maximum })
  return { value: whole ? Number(found.text) : found.text }
}

/** A duration in milliseconds, which its input holds as a number and says in days, hours and minutes. */
function readDuration({ field: { minimum, maximum } }: Slot, typed: string): Read {
  if (!/^\d+$/.test(typed) || !Number.isSafeInteger(Number(typed))) return formOf('duration')
  const value = Number(typed)
  if (minimum !== undefined && value < minimum) return fault('too-small', { min: durationText(minimum) })
  return maximum !== undefined && value > maximum ? fault('too-large', { max: durationText(maximum) }) : { value }
}

/** Where a JSON text breaks off, when the browser says it. */
const lineOf = (error: unknown): string | undefined => (error instanceof Error ? /line (\d+)/.exec(error.message)?.[1] : undefined)

function readJson(slot: Slot, typed: string): Read {
  let value: unknown
  try {
    value = parseJson(typed)
  } catch (error) {
    if (error instanceof RangeError) return fault('json-number')
    const line = lineOf(error)
    return line === undefined ? formOf('json') : fault('json-line', { line })
  }
  if (membersIn(value) < [...typed.matchAll(/"(?:[^"\\]|\\.)*"(\s*:)?/g)].filter((found) => found[1] !== undefined).length) return fault('json-twice')
  if (value === null) return {}
  if (!('before' in slot)) return { value }
  try {
    mergePatch(slot.before, value)
  } catch (error) {
    if (error instanceof NullMemberError) return fault('json-null', { at: error.at.slice(1).replaceAll('/', ' › ') })
    throw error
  }
  return { value }
}

/** What an input holds, as a value of the service, or what is wrong with it. An empty one has neither, unless the field needs a value. */
export function read(slot: Slot, held: Held | undefined): Read {
  const { field, kind } = slot
  const nothing = (): Read => (field.required === true ? fault(kind === 'choice' || kind === 'bool' || kind === 'ref' ? 'required-choice' : 'required') : {})
  if (held === undefined) return nothing()
  if (typeof held !== 'string') return { value: held.id }
  if (held.trim() === '') return nothing()
  if (kind === 'file') return { fault: held } // (why it was not taken)
  switch (kind) {
    case 'text':
    case 'long':
      return readText(slot, held)
    case 'int':
    case 'decimal':
      return readNumber(slot, held)
    case 'duration':
      return readDuration(slot, held)
    case 'json': {
      const found = readJson(slot, held)
      return found.fault === undefined && found.value === undefined ? nothing() : found
    }
    case 'bool':
      return { value: held === 'true' }
    case 'date':
      return startOf(held) === undefined ? formOf('date') : { value: held }
    case 'time': {
      const date = new Date(held)
      // (an instant is of the years 1 to 9999, by the clock of the service)
      return Number.isNaN(date.getTime()) || !/^(?!0000)\d{4}-/.test(date.toISOString()) ? formOf('time') : { value: instant(date) }
    }
    default:
      return { value: held }
  }
}

/** What is wrong with what a person has typed in a field, whose input held `first`; undefined when nothing is. */
export function faultOf(slot: Slot, held: Held | undefined, first: Held | undefined): string | undefined {
  const typed = slot.kind === 'decimal' && typeof held === 'string' ? twoWays(held, typeof first === 'string' ? first : '') : undefined
  return typed ?? read(slot, held).fault
}

/** The check of a form, one for each operation: the rule of every field it writes. */
export function resolverOf(slots: readonly Slot[], first: Values = {}): Resolver<Record<string, Held>> {
  return (values) => {
    const errors = slots.flatMap((slot) => {
      const message = slot.why === undefined ? faultOf(slot, values[slot.field.name], first[slot.field.name]) : undefined
      return message === undefined ? [] : [[slot.field.name, { type: 'custom', message }] as const]
    })
    return errors.length === 0 ? { values, errors: {} } : { values: {}, errors: Object.fromEntries(errors) }
  }
}

/** The body that is sent. Of a change it holds what was changed and nothing else; null takes a value away. */
export function bodyOf(operation: Operation, slots: readonly Slot[], first: Values, now: Values, doc?: Doc): Readonly<Record<string, unknown>> {
  const changed = new Set(changedIn(slots, first, now))
  const valueOf = (slot: Slot) => read(slot, now[slot.field.name]).value
  switch (operation) {
    case 'create':
      return Object.fromEntries(slots.map((slot) => [slot.field.name, valueOf(slot)] as const).filter(([, value]) => value !== undefined))
    case 'update': // the whole record: what is left out is taken away, so what was not changed is sent as it was read, but for what the service fills in
      return Object.fromEntries(
        slots.flatMap((slot) => {
          const value = changed.has(slot) ? valueOf(slot) : doc === undefined ? undefined : member(doc, slot.field.name)
          return value === undefined || slot.why === 'made' ? [] : [[slot.field.name, isStored(value) ? value.id : value]]
        }),
      )
    case 'patch':
    case 'action':
      return Object.fromEntries(
        slots
          .filter((slot) => changed.has(slot) || (operation === 'action' && slot.field.required === true))
          .map((slot) => {
            const value = valueOf(slot)
            return [slot.field.name, value === undefined ? null : 'before' in slot ? mergePatch(slot.before, value) : value]
          }),
      )
  }
}

/** What the service says is wrong with a field, in the words this page has for it, else in the service's own (the text of a Hook is one). */
function said({ field, kind }: Slot, { code, detail }: FieldProblem): string {
  const { minimum, maximum, minLength, maxLength } = field
  switch (code) {
    case 'required':
      return read({ field: { ...field, required: true }, kind, empty: false }, '').fault ?? detail
    case 'wrong_type':
      return kind === 'json' || KINDS[field.type] === undefined && !TEXTS.has(field.type) ? detail : (formOf(field.type).fault ?? detail)
    case 'too_short':
      return minLength === undefined ? detail : t('check.at-least', { min: minLength })
    case 'too_long':
      return maxLength === undefined ? detail : t('check.at-most', { max: maxLength })
    case 'too_small':
      return minimum === undefined ? detail : t('check.too-small', { min: minimum })
    case 'too_large':
      return maximum === undefined ? detail : t('check.too-large', { max: maximum })
    case 'not_in_enum':
    case 'unique_conflict':
    case 'unknown_reference':
    case 'file_unavailable':
    case 'forbidden_character':
    case 'immutable':
      return t(`check.${code.replaceAll('_', '-')}`)
    default:
      return detail
  }
}

interface Placed {
  /** What is wrong with each field that is drawn. */
  readonly at: ReadonlyMap<string, string>
  /** What belongs to none of them, with the name of the field when it has one. */
  readonly rest: readonly string[]
}

/** The faults of a refusal, each at its field; one inside a value (`/data/a`) is at the field that holds it, and says where. */
export function placed(slots: readonly Slot[], problem: Problem, within = ''): Placed {
  const at = new Map<string, string>()
  const rest: string[] = []
  for (const sent of problem.errors ?? []) {
    // (`within` is where in the body the fields are, when they are not the body itself)
    const one = within !== '' && sent.field?.startsWith(`${within}/`) === true ? { ...sent, field: sent.field.slice(within.length) } : sent
    const slot = slots.find(({ why, field }) => why === undefined && (one.field === pointer(field.name) || one.field?.startsWith(`${pointer(field.name)}/`) === true))
    if (slot === undefined) rest.push(one.detail)
    else {
      const inside = one.field?.slice(pointer(slot.field.name).length + 1) ?? ''
      const text = inside === '' ? said(slot, one) : `${inside.replaceAll('/', ' › ')}: ${one.detail}`
      at.set(slot.field.name, at.has(slot.field.name) ? `${at.get(slot.field.name) ?? ''} ${text}` : text)
    }
  }
  return { at, rest }
}

// ---- What a field takes, said before anything is typed

/** `image/jpeg` as "JPEG"; a type with a longer name as it is. */
const mediaOf = (type: string): string => /\/([a-z\d]{2,5})$/.exec(type)?.[1]?.toUpperCase() ?? type

/** The clock of this person at a time, as the name of a time says it (`GMT+7`): in summer it may be another than now. */
function zoneAt(held: Held): string {
  const date = new Date(typeof held === 'string' ? held : '')
  return new Intl.DateTimeFormat(undefined, { timeZoneName: 'short' }).formatToParts(Number.isNaN(date.getTime()) ? new Date() : date).find((part) => part.type === 'timeZoneName')?.value ?? ''
}

const SAFE = Number.MAX_SAFE_INTEGER

/** What a field takes, for a person who does not know it; undefined where its input says it. `isNew`: the record is not made yet; `held` is what the input holds. */
export function hintOf({ field, kind, merged }: Slot, isNew: boolean, held: Held = ''): string | undefined {
  const { minimum: min = -SAFE, maximum: max = SAFE, scale = 0, accept = [], maxSize = 0 } = field
  if (field.writeOnly === true) return t(isNew ? 'form.hint-secret-new' : merged === true ? 'form.hint-secret-json' : 'form.hint-secret')
  switch (kind) {
    case 'int':
    case 'decimal': {
      const range = min > -SAFE && max < SAFE ? t('form.hint-range', { min, max }) : min > -SAFE && min !== 0 ? t('form.hint-min', { min }) : max < SAFE ? t('form.hint-max', { max }) : undefined
      return [range, kind === 'decimal' && scale > 0 ? t('form.hint-decimal', { count: scale }) : undefined].filter((part) => part !== undefined).join(' ') || undefined
    }
    case 'duration':
      return t('form.hint-range', { min: durationText(field.minimum ?? 0), max: durationText(max) })
    case 'time':
      return t('form.hint-time', { zone: zoneAt(held) })
    case 'file':
      return t('form.hint-file', { types: accept.map(mediaOf).join(', '), size: bytes(maxSize) })
    default:
      return ['phone', 'url', 'domain', 'ip', 'cidr'].includes(field.type) ? t(`form.hint-${field.type}`) : undefined
  }
}

/** What is wrong with a file before it is sent: its type, its size. */
export function fileFault({ field }: Slot, file: { readonly type: string; readonly size: number }): string | undefined {
  const { accept = [], maxSize = Number.POSITIVE_INFINITY } = field
  if (!accept.includes(file.type)) return t(file.type === '' ? 'check.file-unknown' : 'check.file-type', { types: accept.map(mediaOf).join(', ') })
  const [size, max] = [bytes(file.size), bytes(maxSize)]
  return file.size > maxSize ? t(size === max ? 'check.file-size-near' : 'check.file-size', { size, max }) : undefined
}
