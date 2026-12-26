// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest'
import { type FieldDoc, parseJson } from '../sdk'
import { areMarked, canLead, canName, exactValue, formatValue, isBlank, nameText, numberText, recordName, textOfName, words } from './fields'

const ID = 'c51e9a7a-98ee-4cc8-b8d4-db0839f0ef9b'
const field = (name: string, type: string, more: Partial<FieldDoc> = {}): FieldDoc => ({ name, type, ...more })
const customer = field('customer_id', 'ref', { options: { href: '/customers', value: 'id' } })

describe('recordName', () => {
  const table: readonly { readonly why: string; readonly fields: readonly FieldDoc[]; readonly doc: Record<string, unknown>; readonly want: { text: string; short?: string } }[] = [
    { why: 'the title field', fields: [field('code', 'string'), field('name', 'string', { title: true })], doc: { code: 'A1', name: 'Ada' }, want: { text: 'Ada' } },
    { why: 'a title field that is a Ref is no name: the first text field', fields: [{ ...customer, title: true }, field('note', 'text')], doc: { customer_id: ID, note: 'Hello' }, want: { text: 'Hello' } },
    { why: 'a masked title: the first field that is there', fields: [field('name', 'string', { title: true }), field('code', 'string')], doc: { code: 'A1' }, want: { text: 'A1' } },
    { why: 'a Ref first is skipped', fields: [customer, field('number', 'string')], doc: { customer_id: ID, number: 'SO-1' }, want: { text: 'SO-1' } },
    { why: 'a time first is skipped', fields: [field('placed_at', 'time'), field('code', 'string')], doc: { placed_at: '2026-01-02T03:04:05Z', code: 'A1' }, want: { text: 'A1' } },
    { why: 'a write-only field is skipped', fields: [field('secret', 'string', { writeOnly: true }), field('code', 'string')], doc: { secret: 'x', code: 'A1' }, want: { text: 'A1' } },
    { why: 'a blank value is skipped', fields: [field('a', 'string'), field('b', 'string')], doc: { a: ' ​', b: 'B' }, want: { text: 'B' } },
    { why: 'the id of another record is skipped, though no edge names it', fields: [field('last_move', 'string'), field('code', 'string')], doc: { last_move: ID, code: 'A1' }, want: { text: 'A1' } },
    { why: 'a number names no record', fields: [customer, field('total', 'int')], doc: { id: ID, customer_id: ID, total: 12 }, want: { text: 'Record', short: 'c51e9a7a' } },
    { why: 'nor does a word of a closed list', fields: [field('status', 'string', { options: ['draft', 'sent'] })], doc: { id: ID, status: 'draft' }, want: { text: 'Record', short: 'c51e9a7a' } },
    { why: 'a number that the schema marked as the title does', fields: [field('total', 'int', { title: true })], doc: { total: 12 }, want: { text: '12' } },
    { why: 'a field called id is no name', fields: [field('id', 'string'), customer], doc: { id: ID, customer_id: ID }, want: { text: 'Record', short: 'c51e9a7a' } },
    { why: 'nothing can name it: the word for a record and the short id, never the id', fields: [customer, field('paid', 'bool')], doc: { id: ID, customer_id: ID, paid: true }, want: { text: 'Record', short: 'c51e9a7a' } },
    { why: 'nothing can name it and it has no id', fields: [customer], doc: { customer_id: ID }, want: { text: 'Record' } },
  ]
  it.each(table)('$why', ({ fields, doc, want }) => {
    expect(recordName(fields, doc)).toEqual(want)
  })

  it('is one of its list where that has a word for one', () => {
    expect(textOfName(recordName([customer], { id: ID }, 'purchase order'))).toBe('Purchase order c51e9a7a')
  })
})

describe('words', () => {
  it('are those of the name, with a short form as people write it, and a word that only begins like one as it is', () => {
    expect(['purchase_order_id', 'api_keys', 'oauth_grants', 'redirect_uris', 'last_ip', 'apiary', 'constructor', ''].map(words)).toEqual(
      ['Purchase order id', 'API keys', 'OAuth grants', 'Redirect URIs', 'Last IP', 'Apiary', 'Constructor', ''])
  })
})

describe('a number', () => {
  it.each([
    ['decimal', '1250000.00', '1,250,000.00'],
    ['decimal', '1250.5', '1,250.5'],
    ['decimal', '999.90', '999.90'],
    ['decimal', '-0.05', '-0.05'],
    ['decimal', '12345678901234567890.123456789012345678901234', '12,345,678,901,234,567,890.123456789012345678901234'], // (as no float holds it)
    ['decimal', '10000', '10,000'],
    ['int', 2026, '2026'],
    ['int', 9999, '9999'],
    ['int', 10000, '10,000'],
    ['int', -1250000, '-1,250,000'],
    ['int', '20000', '20,000'], // (of the address)
    ['string', '1250000', '1250000'],
    ['duration', 1209600000, '1209600000'],
  ] as const)('of the type %s, %s, is "%s"', (type, value, want) => {
    expect(formatValue(field('x', type), value)).toBe(want)
    expect(exactValue(field('x', type), value)).toBe(want)
  })

  it('of a record that is called by it has its digits alone, in its name and in its field; a decimal is no such name', () => {
    const invoice = field('number', 'int', { title: true })
    expect([formatValue(invoice, 100234), formatValue(invoice, 100234, true), nameText([invoice], { number: 100234 })]).toEqual(['100234', '100234', '100234'])
    expect(formatValue(field('rate', 'decimal', { title: true }), '100234.5')).toBe('100,234.5')
  })

  it('that no float holds is marked as the others are, digit by digit', () => {
    expect(formatValue(field('serial', 'int'), parseJson('9007199254740993'))).toBe('9,007,199,254,740,993')
  })

  it('stands under others as they are: all have their thousands marked when one has', () => {
    const total = field('total', 'int')
    const docs = (...all: readonly unknown[]) => all.map((value) => ({ total: value }))
    expect([areMarked(total, docs(5159, 95240)), areMarked(total, docs(2025, 2026)), areMarked(total, [{}]), areMarked(total, docs(-12000)), areMarked(field('total', 'decimal'), docs('95240'))]).toEqual([true, false, false, true, false])
    expect([formatValue(total, 5159, true), formatValue(total, 12, true)]).toEqual(['5,159', '12'])
  })

  it('that is none, or has more digits than a browser formats, is as it is written', () => {
    for (const text of ['1e21', '', 'none', `0.${'1'.repeat(101)}`]) expect(numberText(text)).toBe(text)
  })

  it('is as it is written in a browser that would make a float of it first', async () => {
    const own = Object.getOwnPropertyDescriptor(Intl.NumberFormat.prototype, 'format') ?? {}
    Object.defineProperty(Intl.NumberFormat.prototype, 'format', {
      configurable: true,
      get(this: Intl.NumberFormat) {
        const exact = own.get?.call(this) as (value: number) => string
        return (value: string) => exact(Number(value))
      },
    })
    vi.resetModules()
    const late = await import('./fields')
    expect([late.numberText('12345678901234567.25'), late.numberText('2026')]).toEqual(['12345678901234567.25', '2026'])
    Object.defineProperty(Intl.NumberFormat.prototype, 'format', own)
  })
})

describe('nameText', () => {
  it('is undefined when no field can name the record', () => {
    expect(nameText([customer], { customer_id: ID })).toBeUndefined()
  })
})

describe('canName', () => {
  it('is true of a text and an address, of a number that is marked as the title, and false of a Ref, a time, a stamp and a write-only field', () => {
    const kinds = ['string', 'text', 'email', 'int', 'decimal']
    expect(kinds.map((type) => canName(field('x', type)))).toEqual([true, true, true, false, false])
    expect(kinds.map((type) => canName(field('x', type, { title: true })))).toEqual([true, true, true, true, true])
    expect(kinds.map((type) => canLead(field('x', type)))).toEqual([true, true, true, true, true])
    expect([customer, field('x', 'time'), field('x', 'bool'), field('x', 'file'), field('x', 'json'), field('id', 'string'), field('version', 'int'), field('x', 'string', { writeOnly: true })].map(canName)).toEqual(
      [false, false, false, false, false, false, false, false],
    )
  })
})

describe('isBlank', () => {
  it('is true of nothing, of white space and of format characters alone, and false of any other text', () => {
    expect(['', ' ', '\t\n', '​', '‍﻿', '‮', ' ​‮ '].map(isBlank)).toEqual([true, true, true, true, true, true, true])
    expect(['a', ' a ', '0', '​a'].map(isBlank)).toEqual([false, false, false, false])
  })
})
