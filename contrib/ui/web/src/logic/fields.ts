// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a screen needs to know about the fields of a document: the member of a record by name, the field that names a record, and the
// system fields every record has.
import { t } from '../i18n'
import shortForms from '../locales/short-forms.json'
import type { Doc, FieldDoc } from '../sdk'
import { startOf } from './days'

/** The member of a record of that name, or undefined: a field with no value has no member, and a masked one has none either. */
export function member(doc: object, name: string): unknown {
  return Object.hasOwn(doc, name) ? Reflect.get(doc, name) : undefined
}

/** A member of a record that is a text; the empty one when it is none, or is not there. */
export function textOf(doc: object, name: string): string {
  const value = member(doc, name)
  return typeof value === 'string' ? value : ''
}

/** The `id` of a record, when its document has one. */
export function idOf(doc: object): string | undefined {
  const id = member(doc, 'id')
  return typeof id === 'string' ? id : undefined
}

export function hasMember(doc: object, name: string): boolean {
  return member(doc, name) !== undefined
}

/**
 * Whether a document tells what one of its members is. It has none for what is empty, and none for what this person may not see: that nothing is there is said by
 * its `patch` control alone, whose `writable` names what of the record they see and may change, and is absent when nothing is hidden from them. What is not told
 * is never taken for nothing.
 */
export function isTold(doc: Doc, name: string): boolean {
  const patch = doc._controls?.['patch']
  return hasMember(doc, name) || (patch !== undefined && (patch.writable?.includes(name) ?? true))
}

const SHORT_FORMS: ReadonlyMap<string, string> = new Map(Object.entries(shortForms))

/** A name as words inside a sentence: `purchase_order` is "purchase order", `api_key` "API key". The menu has the same (menu.go). */
export const spaced = (name: string): string => name.split('_').map((word) => SHORT_FORMS.get(word) ?? word).join(' ')

export const capital = (text: string): string => text.charAt(0).toLocaleUpperCase() + text.slice(1)

/** `purchase_order_id` as "Purchase order id": the words of a name that has no label, a short form as people write it ("API keys"). */
export function words(name: string): string {
  const text = spaced(name)
  return text.charAt(0).toUpperCase() + text.slice(1)
}

/** The words of a field for a person: its label when the schema gave one, its name otherwise (`customer_id`, which is drawn as the customer's name, is "Customer"). */
export function fieldLabel(field: FieldDoc): string {
  if (field.label !== undefined && field.label !== '') return field.label
  return words(field.type === 'ref' ? field.name.replace(/_id$/, '') : field.name)
}

/** The field of this name, or a text of the name alone when the documents do not have it any more. */
export const fieldOf = (fields: readonly FieldDoc[], name: string): FieldDoc => fields.find((field) => field.name === name) ?? { name, type: 'string' }

/** Whether a field is one of a fixed set of words, which a screen draws as a badge. */
export function isEnum(field: FieldDoc): boolean {
  return field.type === 'string' && Array.isArray(field.options)
}

/** Whether a field is a number, which a table lines up on the right. */
export function isNumber(field: FieldDoc): boolean {
  return field.type === 'int' || field.type === 'decimal'
}

/** Whether a value is drawn as lines of JSON: an object no field type has words for. */
export function isJSON(field: FieldDoc, value: unknown): value is object {
  return typeof value === 'object' && value !== null && !(field.type === 'file' && 'name' in value)
}

/** The most digits after the point that a browser formats. */
const MOST_DIGITS = 100
const NUMBERS = new Map<string, Intl.NumberFormat>()

function formatOf(useGrouping: 'always' | 'min2', digits: number): Intl.NumberFormat {
  const key = `${useGrouping} ${String(digits)}`
  const known = NUMBERS.get(key) ?? new Intl.NumberFormat(undefined, { useGrouping, minimumFractionDigits: digits, maximumFractionDigits: digits })
  NUMBERS.set(key, known)
  return known
}

/** Whether this browser formats a number from its text, digit by digit. An older one makes a float of it first, and then no number is formatted at all. */
const EXACT = new Intl.NumberFormat('en', { useGrouping: 'always', minimumFractionDigits: 3 }).format('12345678901234567890.125' as Intl.StringNumericLiteral) === '12,345,678,901,234,567,890.125'

/**
 * A number of the service as the person writes one, with every digit it has: 1250000.00 is "1,250,000.00", or "1.250.000,00". A decimal is always in groups of
 * thousands, a whole number from five digits on, so that a year stays 2026. It is for reading alone: an input, the address and what is sent hold the text of
 * the service.
 */
export function numberText(text: string, always = text.includes('.')): string {
  const digits = /^-?\d+(?:\.(\d+))?$/.exec(text)
  const after = digits?.[1]?.length ?? 0
  return EXACT && digits !== null && after <= MOST_DIGITS ? formatOf(always ? 'always' : 'min2', after).format(text as Intl.StringNumericLiteral) : text
}

/** The digits of a number as the service sent it; one that no float holds comes from the SDK as an object that is its text. */
const digitsOf = (value: unknown): string => (typeof value === 'string' ? value : JSON.stringify(value))

/** Whether a whole number is the name of its record, as the number of an invoice is: then it is no amount, and is its digits wherever it is shown. */
export const isNumberOfRecord = (field: Pick<FieldDoc, 'type' | 'title'>): boolean => field.type === 'int' && field.title === true

/** Whether one of these whole numbers has its thousands marked: under each other all have then, 5,159 beside 95,240. */
export const areMarked = (field: FieldDoc, docs: readonly object[]): boolean => field.type === 'int' && docs.some((doc) => /\d{5}/.test(digitsOf(member(doc, field.name))))

/** A size in the unit a person reads: `1.5 MB`. */
export function bytes(size: number): string {
  const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte']
  const step = Math.min(units.length - 1, size < 1 ? 0 : Math.floor(Math.log2(size) / 10))
  return new Intl.NumberFormat(undefined, { style: 'unit', unit: units[step] ?? 'byte', unitDisplay: step === 0 ? 'long' : 'short', maximumFractionDigits: 1 }).format(size / 1024 ** step)
}

/** A part of a record or of its form, under a heading; the only one, of a resource whose application names none, has no label. */
export interface Section<T> {
  readonly label?: string
  /** A form shows it closed. */
  readonly folded?: boolean | undefined
  readonly items: readonly T[]
}

/**
 * What is drawn of a record, or asked in its form, in the groups the application has made of its members. A group is there when something of it is: what this
 * person may not see is not among the items, and a heading over nothing would say that it is hidden. What is in no group comes last, under a word of ours.
 */
export function sectionsOf<T>(groups: readonly { readonly label: string; readonly members: readonly string[]; readonly folded?: boolean }[], items: readonly T[], nameOf: (item: T) => string): readonly Section<T>[] {
  const named = groups
    .map(({ label, members, folded }) => ({ label, folded, items: members.flatMap((name) => items.filter((item) => nameOf(item) === name)) }))
    .filter((section) => section.items.length > 0)
  const grouped = new Set(named.flatMap((section) => section.items))
  const others = items.filter((item) => !grouped.has(item))
  if (others.length === 0) return named
  return [...named, named.length === 0 ? { items: others } : { label: t('record.other'), items: others }]
}

export interface Entry {
  readonly field: FieldDoc
  readonly value: unknown
}

/** A record split into what it holds of its own (the title field first) and what the service stamps. A field with no member is in neither. */
export function recordSections(fields: readonly FieldDoc[], doc: object): { readonly key: readonly Entry[]; readonly system: readonly Entry[] } {
  const entry = (field: FieldDoc): Entry[] => {
    const value = member(doc, field.name)
    return value === undefined ? [] : [{ field, value }]
  }
  return { key: titleFirst(fields.filter((field) => field.writeOnly !== true)).flatMap(entry), system: STAMPS.map(systemField).flatMap(entry) }
}

// The fields the service stamps: every record has them, but for the time of its delete.
const STAMPS = ['id', 'created_at', 'updated_at', 'deleted_at', 'version'] as const
/** Whether the service stamps a member on every record (docs/hypermedia.md section 4), those no screen draws among them. */
export const isStamp = (name: string): boolean => STAMPS.some((stamp) => stamp === name) || ['created_by', 'updated_by', 'deleted_by', 'created_kind', 'created_via'].includes(name)

// The kinds whose value reads as the name of a record: a text and an address, and, only when the schema marked it as the title, a number or a word of a
// closed list: a record is not called "15" after its discount, or "Draft". Not a Ref (an id is never a name), a time, a file, a JSON value or a Bool.
const NAMING: ReadonlySet<string> = new Set(['string', 'text', 'email'])
const NAMING_AS_TITLE: ReadonlySet<string> = new Set(['int', 'decimal'])

/** Whether a field reads as a value that a row can begin with: of a kind that can name a record, marked or not, no stamp and not write-only. */
export const canLead = (field: FieldDoc): boolean => field.writeOnly !== true && (NAMING.has(field.type) || NAMING_AS_TITLE.has(field.type)) && !STAMPS.some((name) => name === field.name)
/** Whether a field can name a record on a screen. (Whether the viewer is masked from it is in the rows.) */
export const canName = (field: FieldDoc): boolean => canLead(field) && (field.title === true || (NAMING.has(field.type) && !isEnum(field)))

/** A text with nothing to read: empty, or only white space and format characters (zero-width and direction marks), which draw as nothing. */
export function isBlank(text: string): boolean {
  return /^[\p{White_Space}\p{Cf}]*$/u.test(text)
}

/** An id. It is never a name, wherever it is written: a field may hold the id of a record that no edge names. */
export const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/

/** The most characters of a name or a value a row of a list draws; a button beside it shows the whole (components/cut.tsx). */
const MAX_LABEL = 200

/** `text` cut to `most` characters (whole characters, never half of one) and an ellipsis; as it is when it is shorter. */
export function clip(text: string, most = MAX_LABEL): string {
  const chars = Array.from(text)
  return chars.length > most ? `${chars.slice(0, most).join('')}…` : text
}

/** The name a record holds in its own fields: its title field when that can name it, else the first field that can, whose value is there and says something; else undefined. */
export function nameText(fields: readonly FieldDoc[], doc: object): string | undefined {
  const title = titleField(fields)
  for (const field of title === undefined ? fields : [title, ...fields]) {
    if (!canName(field)) continue
    const text = formatValue(field, member(doc, field.name))
    if (!isBlank(text) && !UUID.test(text)) return text
  }
  return undefined
}

/** How many characters of its id tell a record with no name from another. */
export const SHORT = 8

/** What a screen calls a record: its name, or the word for one with the first characters of its id (`short`, to be drawn as an id), never the whole id. */
export interface Name {
  readonly text: string
  readonly short?: string
}

/** `one` is the word for a record of its list: "quote"; "record" where nobody has said it. */
export function recordName(fields: readonly FieldDoc[], doc: object, one?: string): Name {
  const text = nameText(fields, doc)
  if (text !== undefined) return { text }
  const id = idOf(doc)
  const what = one === undefined ? t('record.untitled') : one.charAt(0).toLocaleUpperCase() + one.slice(1)
  return id === undefined ? { text: what } : { text: what, short: id.slice(0, SHORT) }
}
/** The same as one text: "Quote 1a2b3c4d". */
export const textOfName = ({ text, short }: Name): string => (short === undefined ? text : `${text} ${short}`)

const TIME = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const DAY = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })

const TIME_EXACT = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'medium' })

/** A value as text, where another that is not the same must not read the same: an instant with its seconds when it has any, and as it is written when it has a part of one. */
export function exactValue(field: FieldDoc, value: unknown): string {
  const date = field.type === 'time' && typeof value === 'string' ? new Date(value) : undefined
  if (date === undefined || Number.isNaN(date.getTime()) || date.getTime() % 60_000 === 0) return formatValue(field, value)
  return date.getTime() % 1000 === 0 && !/\.\d*[1-9]/.test(String(value)) ? TIME_EXACT.format(date) : String(value)
}

/** The ways somebody proved who they are, by the words of RFC 8176, which every sign-in writes alike: "pwd otp". */
const METHODS = /(?:^|_)amr$/
const methodsText = (value: string): string => value.split(' ').map((word) => (AMR.has(word) ? t(`amr.${word}`) : word)).join(', ')
const AMR: ReadonlySet<string> = new Set(['pwd', 'email', 'otp', 'hwk', 'swk', 'mfa', 'fed'])

/** A value as text: a number with its thousands marked (`always`: a short whole number too), Yes or No for a Bool, a time and a day in the language of the browser, a file as its name and size, another object as its JSON. */
export function formatValue(field: FieldDoc, value: unknown, always = false): string {
  if (isNumber(field) && value !== undefined && value !== null && typeof value !== 'boolean') return isNumberOfRecord(field) ? digitsOf(value) : numberText(digitsOf(value), always || field.type === 'decimal')
  switch (typeof value) {
    case 'string': {
      if (field.type === 'string' && METHODS.test(field.name)) return methodsText(value)
      const day = field.type === 'date' ? startOf(value) : undefined
      if (day !== undefined) return DAY.format(day)
      const date = field.type === 'time' ? new Date(value) : undefined
      return date === undefined || Number.isNaN(date.getTime()) ? value : TIME.format(date)
    }
    case 'number':
      return String(value)
    case 'boolean':
      return t(value ? 'value.yes' : 'value.no')
    case 'object':
      if (value === null) return ''
      if (field.type === 'file' && 'name' in value) return 'size' in value ? `${String(value.name)} (${bytes(Number(value.size))})` : String(value.name)
      return JSON.stringify(value)
    default:
      return ''
  }
}

/** The field the schema marked as the one that names a record, when there is one. */
export function titleField(fields: readonly FieldDoc[]): FieldDoc | undefined {
  return fields.find((field) => field.title === true)
}

/** The fields of a document with the title field first, the others in the order they were declared. */
function titleFirst(fields: readonly FieldDoc[]): readonly FieldDoc[] {
  const title = titleField(fields)
  return title === undefined ? fields : [title, ...fields.filter((field) => field !== title)]
}

/** A system field of every record (docs/hypermedia.md section 4), with its words for a person. */
export function systemField(name: (typeof STAMPS)[number]): FieldDoc {
  switch (name) {
    case 'id':
      return { name, type: 'string', label: t('system.id') }
    case 'version':
      return { name, type: 'int', label: t('system.version') }
    case 'created_at':
      return { name, type: 'time', label: t('system.created') }
    case 'updated_at':
      return { name, type: 'time', label: t('system.updated') }
    case 'deleted_at':
      return { name, type: 'time', label: t('system.deleted') }
  }
}
