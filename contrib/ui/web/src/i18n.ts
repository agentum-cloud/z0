// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The text a person reads: `t('key', { name: 'x' })` looks the key up in a catalogue. A key with a `count` has one entry per plural category
// of the locale (`key_one`, `key_other`, ...: `Intl.PluralRules`); `{name}` in a text is the variable of that name. A key the catalogue does
// not have shows as the key itself, so a missing text is visible and never an exception. English is the default catalogue and the one place
// that names a language: another catalogue is another `createTranslator(messages, locale)`.
import en from './locales/en.json'

type Vars = Readonly<Record<string, string | number>>
export type Translate = (key: string, vars?: Vars) => string

// A catalogue and a set of variables are looked up by own property only: a key `constructor` or `toString` is a missing key, not a function.
const own = <T>(table: Readonly<Record<string, T>>, key: string): T | undefined => (Object.hasOwn(table, key) ? table[key] : undefined)

/** A whole number is written in one way wherever it stands, as the person writes one: 12,345, and 2026 with no mark, for it may be a year. */
const WHOLE = new Intl.NumberFormat(undefined, { useGrouping: 'min2' })
const textOf = (value: string | number): string => (typeof value === 'number' && Number.isSafeInteger(value) ? WHOLE.format(value) : String(value))

export function createTranslator(messages: Readonly<Record<string, string>>, locale: string): Translate {
  const plurals = new Intl.PluralRules(locale)
  return (key, vars = {}) => {
    const count = own(vars, 'count')
    const counted = typeof count === 'number' ? (own(messages, `${key}_${plurals.select(count)}`) ?? own(messages, `${key}_other`)) : undefined
    const text = counted ?? own(messages, key)
    if (text === undefined) return key
    return text.replace(/\{(\w+)\}/g, (whole, name: string) => textOf(own(vars, name) ?? whole))
  }
}

export const t: Translate = createTranslator(en, 'en')

/** (the catalogue writes no comma before the "and" of a list) */
const LISTS = { and: new Intl.ListFormat('en-GB', { type: 'conjunction' }), or: new Intl.ListFormat('en-GB', { type: 'disjunction' }) }
/** Names as a list of them is written. */
export const listText = (names: readonly string[], how: keyof typeof LISTS = 'and'): string => LISTS[how].format(names)
/** What a list of so many things is made of: each of them by its number, and the texts between them. */
export const listParts = (count: number, how: keyof typeof LISTS): readonly (number | string)[] => LISTS[how].formatToParts(Array.from({ length: count }, (_, i) => String(i))).map(({ type, value }) => (type === 'element' ? Number(value) : value))
