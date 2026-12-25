// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The settings of an app (docs/settings.md): what each is, which is declared by the release and read from its OpenAPI document (`x-z0-settings`); and what
// somebody has changed, which are the records of the list. A value is said in words, a duration by its days, hours and minutes. What is sealed (`redacted`) is
// never said: neither its value nor its default.
import { t } from '../i18n'
import { type Doc, type FieldDoc, type Hypermedia, type Listing, type Result, parseJson } from '../sdk'
import { durationText } from './duration'
import { hasMember, member, textOf, words } from './fields'
import { perClient } from './store'
import { isObject } from './words'

export interface Declared {
  readonly key: string
  readonly type: 'duration' | 'int' | 'bool' | 'string'
  readonly minimum?: number
  readonly maximum?: number
  readonly options?: readonly string[]
  /** Undefined for a sealed one. */
  readonly default: unknown
  readonly live: boolean
  readonly sealed: boolean
  readonly pinned: boolean
  readonly about: string
  /** It holds for each resource by itself, and is kept under `<key>@<resource>`. */
  readonly each: boolean
}

function declaredOf(key: string, of: Readonly<Record<string, unknown>>): Declared {
  const schema = isObject(of['schema']) ? of['schema'] : {}
  const { type, minimum, maximum } = schema
  const options = Array.isArray(schema['enum']) ? (schema['enum'] as unknown[]).filter((one) => typeof one === 'string') : undefined
  const about = textOf(of, 'description')
  return {
    key,
    type: schema['x-z0-unit'] === 'ms' ? 'duration' : type === 'integer' ? 'int' : type === 'boolean' ? 'bool' : 'string',
    ...(typeof minimum === 'number' ? { minimum } : {}),
    ...(typeof maximum === 'number' ? { maximum } : {}),
    ...(options === undefined ? {} : { options }),
    default: of['default'],
    live: of['live'] === true,
    sealed: of['redacted'] !== false,
    pinned: of['pinned'] === true,
    about,
    each: about.includes(`${key}@<`),
  }
}

/** What the release declares, read once in a visit: it is a part of a large document. */
export const declaredIn = perClient((hm: Hypermedia) => {
  let asked: Promise<readonly Declared[]> | undefined
  const read = async (): Promise<readonly Declared[]> => {
    const page = await hm.json('/openapi.json')
    const all = page.ok && isObject(page.data) ? page.data['x-z0-settings'] : undefined
    if (!isObject(all)) {
      asked = undefined // (it is asked for again by the next that needs it)
      throw new Error('the document has no settings')
    }
    return Object.entries(all).flatMap(([key, of]) => (isObject(of) ? [declaredOf(key, of)] : []))
  }
  return { get: () => (asked ??= read()) }
})

const known = (key: string): string | undefined => (t(key) === key ? undefined : t(key))
/** A name in words, a short form that only a programmer reads by a word of this page: `idle_ttl` is "Idle lifetime". */
const wordsOf = (name: string): string => words(name.split('_').map((word) => known(`setting.word-${word}`) ?? word).join('_'))
/** The declaration that a key is of, with what it is for or without. */
export const declarationOf = (all: readonly Declared[], key: string): Declared | undefined => all.find((one) => one.key === key.split('@')[0])

/** What a setting is called: z0's own by a word of this page, one of the app by the last part of its key. */
export const titleOf = (key: string): string => {
  const [name = '', of] = key.split('@')
  const title = known(`setting.title-${name}`) ?? wordsOf(name.split('.').at(-1) ?? name)
  return of === undefined ? title : t('setting.of', { title, of: words(of) })
}
export const aboutOf = ({ key, about }: Declared): string => known(`setting.about-${key}`) ?? about
/** The part of the app that a setting is of: "Flow", and "Shop: api" for one of a module. */
export function groupOf(key: string): string {
  const [module = '', area = ''] = key.split('.')
  return module === 'z0' ? (known(`setting.group-${area}`) ?? words(area)) : `${words(module)}: ${wordsOf(area).toLocaleLowerCase()}`
}

const NUMBER = new Intl.NumberFormat()
/**
 * A setting where it does not stand on its own page: by its name and the part of the app it is of, for two modules may call theirs the same; with its whole key where
 * another that the release declares still reads the same.
 */
export function calledSetting(key: string, all: readonly Declared[] = []): string {
  const [own = key] = key.split('@')
  const read = (one: string): string => t('setting.named', { title: titleOf(one), group: groupOf(own) })
  const same = all.some((one) => one.key !== own && groupOf(one.key) === groupOf(own) && titleOf(one.key) === titleOf(own))
  return same ? `${read(key)} (${key})` : read(key)
}

/** A value of a setting in words. */
export function valueText({ key, type }: Declared, value: unknown): string {
  if (value === 0) {
    const zero = known(`setting.zero-${key}`)
    if (zero !== undefined) return zero
  }
  if (type === 'duration' && typeof value === 'number') return durationText(value)
  if (typeof value === 'number') return NUMBER.format(value)
  if (typeof value === 'boolean') return t(value ? 'value.yes' : 'value.no')
  return typeof value === 'string' ? words(value) : JSON.stringify(value ?? null)
}
/** What it may be, in a sentence; undefined where its input says it. */
export function boundsText(declared: Declared): string | undefined {
  const { minimum, maximum } = declared
  const zero = minimum === 0 ? known(`setting.zero-${declared.key}`) : undefined
  if (zero !== undefined && maximum !== undefined) return t('setting.bounds-zero', { max: valueText(declared, maximum), zero })
  return minimum === undefined || maximum === undefined ? undefined : t('setting.bounds', { min: valueText(declared, minimum), max: valueText(declared, maximum) })
}

/** One setting as it stands. */
export interface Setting {
  readonly declared: Declared
  /** Its key, with what it is for when it holds for each resource by itself. */
  readonly key: string
  /** What somebody has set, when this person may see it. */
  readonly record: Doc | undefined
  readonly state: 'default' | 'changed' | 'refused' | 'sealed' | 'pinned' | 'untold'
  /** What is in force; undefined where that is not said. */
  readonly value: unknown
}

function readValue(text: string): unknown {
  try {
    return parseJson(text)
  } catch {
    return undefined
  }
}

export function settingOf(declared: Declared, record: Doc | undefined, key = declared.key): Setting {
  if (declared.sealed || (record !== undefined && member(record, 'redacted') !== false)) return { declared, key, record, state: 'sealed', value: undefined }
  if (declared.pinned) return { declared, key, record, state: 'pinned', value: undefined }
  if (record === undefined) return { declared, key, record, state: 'default', value: declared.default }
  if (!hasMember(record, 'value') || !hasMember(record, 'status')) return { declared, key, record, state: 'untold', value: undefined }
  const value = readValue(textOf(record, 'value'))
  return textOf(record, 'status') !== 'active' || value === undefined ? { declared, key, record, state: 'refused', value: declared.default } : { declared, key, record, state: 'changed', value }
}

export interface SettingsRead {
  readonly settings: readonly Setting[]
  /** What was set under a key that this release does not have any more. */
  readonly gone: readonly Doc[]
  readonly listing: Listing
}

export async function readSettings(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<SettingsRead>> {
  const [read, declared] = await Promise.all([hm.list(`${path}?limit=200`, { pages: 10, signal }), declaredIn(hm).get()])
  if (!read.ok) return read
  const byKey = new Map(read.data.items.map((doc) => [textOf(doc, 'key'), doc]))
  const settings = declared.flatMap((one): Setting[] => [
    settingOf(one, one.each ? undefined : byKey.get(one.key)),
    ...[...byKey].filter(([key]) => key.startsWith(`${one.key}@`)).map(([key, doc]) => settingOf(one, doc, key)),
  ])
  const all = new Set(declared.map(({ key }) => key))
  // (what is not declared is sealed: its value is not drawn, and it can be taken away)
  return { ...read, data: { settings, gone: read.data.items.filter((doc) => !all.has(textOf(doc, 'key').split('@')[0] ?? '')), listing: read.data } }
}

/** The field of the form that asks for a new value; `now` is what it begins with. */
export const fieldFor = (declared: Declared, now: unknown): FieldDoc => {
  const { type, minimum, maximum, options } = declared
  return {
    name: 'value',
    label: t('setting.new-value'),
    type: type === 'duration' || type === 'int' || type === 'bool' ? type : 'string',
    required: true,
    ...(now === undefined ? {} : { default: now }),
    ...(minimum === undefined ? {} : { minimum }),
    ...(maximum === undefined ? {} : { maximum }),
    ...(options === undefined ? {} : { options }),
  }
}
