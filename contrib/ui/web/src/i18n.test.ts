// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { createTranslator, t } from './i18n'
import en from './locales/en.json'

describe('t', () => {
  it('reads the English catalogue and fills the variables', () => {
    expect(t('list.table', { plural: 'orders' })).toBe('Records of orders')
    expect(t('fault.field', { at: 'menus', expected: 'an array' })).toContain('not readable at menus: expected an array')
  })

  it('picks the plural form of the count', () => {
    expect(t('list.count', { count: 1 })).toBe('1 row')
    expect(t('list.count', { count: 0 })).toBe('0 rows')
    expect(t('list.count', { count: 7 })).toBe('7 rows')
  })

  it('shows the key of a text the catalogue does not have, and never throws', () => {
    expect(t('no.such.key')).toBe('no.such.key')
    expect(t('constructor')).toBe('constructor')
    expect(t('toString', { count: 2 })).toBe('toString')
    expect(t('__proto__')).toBe('__proto__')
  })

  it('leaves a variable the call did not give, and reads only the variables it was given', () => {
    expect(t('list.table')).toBe('Records of {plural}')
    expect(t('list.table', { plural: 'constructor' })).toBe('Records of constructor')
    expect(t('list.table', { plural: '<b>x</b>' })).toBe('Records of <b>x</b>')
  })

  it('keeps the keys of the catalogue in one shape: area.name, with a plural suffix where a count is shown', () => {
    // (the words of a rule and of a flow are looked up by the names of its grammar and by the codes of the engine, which have underscores, and those of a setting by its key)
    for (const key of Object.keys(en)) expect(key).toMatch(/^((words|slot|flow|run)\.[a-z_-]+(_one|_other)?|setting\.(title|about|zero)-z0(\.[a-z_]+){2}|[a-z]+(\.[a-z-]+){1,2}(_one|_other)?)$/)
  })
})

describe('createTranslator', () => {
  it('follows the plural categories of the locale of the catalogue', () => {
    // Russian has four categories: 1 and 21 are one, 2 and 22 few, 5 many, 1.5 other.
    const ru = createTranslator({ file_one: 'one {count}', file_few: 'few {count}', file_many: 'many {count}', file_other: 'other {count}' }, 'ru')
    expect([1, 2, 5, 21, 22, 1.5].map((count) => ru('file', { count }))).toEqual(['one 1', 'few 2', 'many 5', 'one 21', 'few 22', 'other 1.5'])
  })

  it('writes a whole number as the settings do, and no other', () => {
    const say = createTranslator({ many: '{count} days, {n}' }, 'en')
    expect(say('many', { count: 36500, n: '36500' })).toBe(`${new Intl.NumberFormat().format(36500)} days, 36500`)
    expect(say('many', { count: 2026, n: '2026' })).toBe('2026 days, 2026')
  })

  it('falls back to the other form, then to the plain key', () => {
    const only = createTranslator({ file_other: '{count} files', plain: 'a file' }, 'en')
    expect(only('file', { count: 1 })).toBe('1 files')
    expect(only('plain', { count: 3 })).toBe('a file')
  })
})
