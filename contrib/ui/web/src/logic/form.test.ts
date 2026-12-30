// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { afterEach, describe, expect, it, vi } from 'vitest'
import exchanges from '../../packages/sdk/src/__fixtures__/exchanges.json'
import { type Doc, type FieldDoc, parseJson } from '../sdk'
import { HALF, type Held, type Operation, beginning, bodyOf, changedIn, faultOf, fileFault, hintOf, join, placed, read, resolverOf, slotsOf, valuesOf } from './form'

const LINKS = { _links: { self: { href: '/things/1' } } }
const doc = (members: object): Doc => ({ ...LINKS, ...members })
/** The one slot of a form of this field. */
const slotOf = (field: Partial<FieldDoc> & { type: string }, operation: Operation = 'create', of?: Doc) => {
  const [slot] = slotsOf(operation, [{ name: 'a', ...field }], of)
  if (slot === undefined) throw new Error('the field is in no form')
  return slot
}
const said = (field: Partial<FieldDoc> & { type: string }, typed: Held) => read(slotOf(field), typed)

describe('the fields of a form', () => {
  const fields: FieldDoc[] = [
    { name: 'number', type: 'string', required: true },
    { name: 'status', type: 'string', options: ['new', 'paid'], default: 'new', strict: true },
    { name: 'serial', type: 'string', immutable: true, required: true },
    { name: 'total', type: 'decimal', precision: 10, scale: 2, readOnly: true },
    { name: 'note', type: 'text' },
    { name: 'pin', type: 'string', writeOnly: true },
    { name: 'secret_note', type: 'text' },
  ]
  const names = (operation: Operation, of?: Doc, writable?: readonly string[]) => slotsOf(operation, fields, of, writable).map(({ field, why }) => (why === undefined ? field.name : `${field.name}: ${why}`))

  it('of a new record are those a person gives: not what only an action sets, nor what the app fills in', () => {
    expect(names('create')).toEqual(['number', 'serial', 'note', 'pin', 'secret_note'])
  })

  it('of a new record hold what the application proposes, which is asked for as a value of its own', () => {
    const slots = beginning(slotsOf('create', [{ name: 'mode', type: 'string', options: ['open', 'closed'] }, { name: 'size', type: 'string', default: 's' }, { name: 'n', type: 'int', required: true }]), { mode: 'closed', size: 'm', other: 'x' })
    expect(valuesOf(slots)).toMatchObject({ mode: 'closed', size: 'm', n: '' })
    expect(slots.map(({ empty }) => empty)).toEqual([false, false, false])
    expect(bodyOf('create', slots, valuesOf(slots), { ...valuesOf(slots), n: '1' })).toMatchObject({ mode: 'closed', size: 'm', n: 1 })
  })

  it('of an edit show what is not written, with why, and say nothing of one that has no value', () => {
    const record = doc({ number: 'A', status: 'new', serial: 'S', total: '1.00' })
    expect(names('patch', record)).toEqual(['number', 'status: strict', 'serial: immutable', 'total: made', 'note', 'pin', 'secret_note'])
    // `writable` leaves the others out: `note` has no value and may be one this person cannot see, so it is not drawn as an empty line
    expect(names('patch', record, ['number'])).toEqual(['number', 'status: strict', 'serial: immutable', 'total: made'])
    expect(names('patch', record, ['note'])).toEqual(['number: may-not', 'status: strict', 'serial: immutable', 'total: made', 'note'])
    expect(names('update', record)).toEqual(names('patch', record))
  })

  it('of an edit the service cannot judge yet are asked for all the same, and one with no value says that there may be one', () => {
    const record = doc({ number: 'A', status: 'new' })
    expect(names('patch', record, [])).toEqual(names('patch', record))
    expect(slotsOf('patch', fields, record, []).filter(({ unseen }) => unseen === true).map(({ field }) => field.name)).toEqual(['note', 'secret_note']) // (of a secret nothing is ever said)
    expect(slotsOf('patch', fields, record).some(({ unseen }) => unseen === true)).toBe(false)
  })

  it('stand as the columns of a list do: the name, the records it names, and the others as they were declared', () => {
    const some = [{ name: 'a', type: 'int' }, { name: 'n', type: 'string', title: true }, { name: 'b', type: 'int' }, { name: 'customer_id', type: 'ref' }]
    expect(slotsOf('create', some).map(({ field }) => field.name)).toEqual(['n', 'customer_id', 'a', 'b'])
  })

  it('of an action are what the action takes, also where nothing else writes the field', () => {
    expect(names('action', doc({ status: 'new', serial: 'S' }))).toEqual(['number', 'status', 'serial', 'note', 'pin', 'secret_note'])
  })

  it('are required only where the document of the operation says so: one with a default, or that the app fills in, is not', () => {
    const recorded = exchanges['list-page-1'].response.body._fields as readonly FieldDoc[]
    const slots = slotsOf('create', recorded)
    expect(slots.filter(({ field }) => field.required === true).map(({ field }) => field.name)).toEqual(['number', 'customer_id'])
    expect(slotOf({ type: 'int', default: 3 }).empty).toBe(false) // not called optional either: left empty it takes the default
    expect(said({ type: 'int', default: 3 }, '')).toEqual({})
    expect(slotOf({ type: 'int' }).empty).toBe(true)
    expect(said({ type: 'int', required: true }, '  ').fault).toBe('Fill this in.')
    expect(said({ type: 'bool', required: true }, '').fault).toBe('Choose one.')
  })

  it('draw a type nobody knows as its JSON value, and a text with lines in it in an input that keeps them', () => {
    expect(slotOf({ type: 'colour' }).kind).toBe('json')
    expect(slotOf({ type: 'string' }, 'patch', doc({ a: 'one\ntwo' })).kind).toBe('long')
    expect(slotOf({ type: 'string' }, 'patch', doc({ a: 'one' })).kind).toBe('text')
  })
})

describe('what an input holds of a value', () => {
  const held = (field: Partial<FieldDoc> & { type: string }, value: unknown) => {
    const record = doc({ a: value })
    return valuesOf([slotOf(field, 'patch', record)], record)['a']
  }

  it('is the text a person can change, and the same value again when they do not', () => {
    const cases: readonly (readonly [Partial<FieldDoc> & { type: string }, unknown, Held])[] = [
      [{ type: 'int' }, 12, '12'],
      [{ type: 'decimal', precision: 22, scale: 4 }, '12345678901234567.8900', '12345678901234567.8900'], // (no number of JavaScript holds it)
      [{ type: 'bool' }, false, 'false'],
      [{ type: 'date' }, '2026-12-01', '2026-12-01'],
      [{ type: 'json' }, { a: [1] }, '{\n  "a": [\n    1\n  ]\n}'],
    ]
    for (const [field, value, text] of cases) {
      expect(held(field, value), field.type).toBe(text)
      expect(read(slotOf(field), text), field.type).toEqual({ value })
    }
    const time = held({ type: 'time' }, '2026-12-01T09:30:15.250000Z')
    expect(time).toMatch(/^2026-(11|12)-\d\dT\d\d:\d\d:15$/) // by the clock of this person
    expect(typeof time === 'string' ? new Date(time).getTime() : undefined).toBe(Date.parse('2026-12-01T09:30:15Z'))
  })

  it('of a value that is never shown is nothing', () => {
    expect(valuesOf(slotsOf('patch', [{ name: 'pin', type: 'string', writeOnly: true, default: 'x' }], doc({ pin: '1234' })), doc({ pin: '1234' }))).toEqual({ pin: '' })
  })

  it('of a new record is the default', () => {
    expect(valuesOf(slotsOf('create', [{ name: 'n', type: 'int', default: 3 }, { name: 'on', type: 'bool', default: false }, { name: 'x', type: 'string' }]))).toEqual({ n: '3', on: 'false', x: '' })
  })
})

describe('what is wrong with a value', () => {
  it('is said in words, by the type of the field', () => {
    const wrong: readonly (readonly [Partial<FieldDoc> & { type: string }, string, RegExp])[] = [
      [{ type: 'int' }, '12.5', /whole number/],
      [{ type: 'int' }, '1,200', /whole number/],
      [{ type: 'int', minimum: 1, maximum: 5 }, '0', /^Not less than 1/],
      [{ type: 'int', minimum: 1, maximum: 5 }, '6', /^Not more than 5/],
      [{ type: 'int', minimum: -9007199254740991, maximum: 9007199254740991 }, '9007199254740992', /^Not more than/],
      [{ type: 'decimal', precision: 6, scale: 2 }, '1.234', /^At most 2 digits after/],
      [{ type: 'decimal', precision: 6, scale: 2 }, '12345', /^At most 4 digits before/],
      [{ type: 'decimal', precision: 6, scale: 2 }, '1,250', /^Write a number, such as/],
      [{ type: 'decimal', precision: 6, scale: 2 }, '12,50.50', /^Write a number, such as/],
      [{ type: 'decimal', precision: 6, scale: 2 }, '1.250,50', /^Write a number, such as/],
      [{ type: 'decimal', precision: 9, scale: 2 }, '1,250,50', /^Write a number, such as/],
      [{ type: 'decimal', precision: 6, scale: 2 }, '1e3', /^Write a number, such as/],
      [{ type: 'int' }, '12,345.0', /whole number/],
      [{ type: 'decimal', precision: 6, scale: 2, minimum: 0 }, '-0.01', /^Not less than 0/],
      [{ type: 'email' }, 'ada', /ada@example.com/],
      [{ type: 'phone' }, '0912 345 678', /country code/],
      [{ type: 'url' }, 'example.com', /https/],
      [{ type: 'url' }, 'javascript:alert(1)', /https/],
      [{ type: 'url' }, 'https:example.com', /https/],
      [{ type: 'url' }, 'https:///x', /https/],
      [{ type: 'domain' }, 'https://example.com', /no path/],
      [{ type: 'ip' }, 'host', /IP address/],
      [{ type: 'cidr' }, '10.0.0.1', /network/],
      [{ type: 'date' }, HALF, /whole day/],
      [{ type: 'date' }, '2026-02-31', /whole day/],
      [{ type: 'time' }, HALF, /whole day and a time/],
      [{ type: 'string', maxLength: 3 }, 'abcd', /^At most 3 characters; there are 4/],
      [{ type: 'string', minLength: 3 }, 'ab', /^At least 3 characters; there are 2/],
    ]
    for (const [field, typed, words] of wrong) expect(said(field, typed).fault, `${field.type} ${typed}`).toMatch(words)
  })

  it('of a decimal that two countries read in two ways is which two they are', () => {
    const slot = slotOf({ type: 'decimal', precision: 12, scale: 3 })
    expect(['1,250', '-12,500', '1,250.5', '1.250', '1,250,000'].map((typed) => faultOf(slot, typed, ''))).toEqual(['“1,250” can be read in two ways. Write 1250 or 1.25.', '“-12,500” can be read in two ways. Write -12500 or -12.5.', undefined, undefined, undefined])
  })

  it.each<[string, readonly (readonly [string, string | undefined, string | undefined])[]]>([
    // what is typed, what is sent, and the two that are asked about
    ['vi', [['1.250,50', '1250.50', undefined], ['12,500', '12.500', undefined], ['12.500', undefined, '12500 or 12,5'], ['1.250.000', '1250000', undefined]]],
    ['en', [['1,250.50', '1250.50', undefined], ['12.500', '12.500', undefined], ['12,500', undefined, '12500 or 12.5'], ['1,250,000', '1250000', undefined]]],
    ['fr', [['1 250,50', '1250.50', undefined], ['1\u202f250,50', '1250.50', undefined], ['12,500', '12.500', undefined], ['12.500', undefined, '12500 or 12,5'], ['12 500', '12500', undefined]]],
    ['pl', [['12 500,5', '12500.5', undefined], ['12.500', undefined, '12500 or 12,5']]],
    ['sv', [['\u22121 250,50', '-1250.50', undefined], ['12.500', undefined, '12500 or 12,5']]],
    ['de-CH', [['1’250.50', '1250.50', undefined], ["1'250.50", '1250.50', undefined], ['12,500', undefined, '12500 or 12.5']]],
    ['ar-EG', [['١٬٢٥٠٫٥٠', '1250.50', undefined], ['١٢٫٥', '12.5', undefined], ['\u061c-١٬٢٥٠٫٥٠', '-1250.50', undefined], ['1250.50', '1250.50', undefined]]],
    ['ar-AE', [['\u200e-1,250.50', '-1250.50', undefined], ['12,500', undefined, '12500 or 12.5']]],
  ])('of a number of somebody who writes as in %s is read as the page writes it, or asked about', async (locale, cases) => {
    vi.resetModules()
    const { NumberFormat } = Intl
    vi.spyOn(Intl, 'NumberFormat').mockImplementation(function (given?: Intl.LocalesArgument, options?: Intl.NumberFormatOptions) { return new NumberFormat(given ?? locale, options) })
    try {
      const { faultOf: fault, read: reads } = await import('./form')
      const slot = slotOf({ type: 'decimal', precision: 12, scale: 3 })
      for (const [typed, sent, ways] of cases) {
        expect([typed, fault(slot, typed, '')]).toEqual([typed, ways === undefined ? undefined : `“${typed}” can be read in two ways. Write ${ways}.`])
        if (sent !== undefined) expect([typed, reads(slot, typed).value]).toEqual([typed, sent])
      }
    } finally {
      vi.restoreAllMocks()
      vi.resetModules()
    }
  })

  it('is nothing for what the service takes, which is sent as the service writes it', () => {
    const right: readonly (readonly [Partial<FieldDoc> & { type: string }, string, unknown])[] = [
      [{ type: 'int' }, ' 007 ', 7],
      [{ type: 'int' }, '-3', -3],
      [{ type: 'decimal', precision: 30, scale: 2 }, '0012345678901234567890.10', '12345678901234567890.10'],
      [{ type: 'decimal', precision: 4, scale: 2 }, '.5', '0.5'],
      [{ type: 'decimal', precision: 6, scale: 2 }, ' 1,250.50 ', '1250.50'], // as the page writes it
      [{ type: 'decimal', precision: 9, scale: 2 }, '-1,250,000', '-1250000'],
      [{ type: 'int' }, '12,345', 12345],
      [{ type: 'decimal', precision: 4, scale: 2 }, '-0', '0'],
      [{ type: 'phone' }, '+84 (912) 345-678', '+84912345678'],
      [{ type: 'email' }, ' ngô@example.com ', 'ngô@example.com'],
      [{ type: 'url' }, 'HTTPS://example.com/a//b?c#d', 'HTTPS://example.com/a//b?c#d'],
      [{ type: 'string', maxLength: 3 }, '👩‍🚀','👩‍🚀'], // three characters, as the service counts them, and not the seven of JavaScript
      [{ type: 'string' }, ' as typed ', ' as typed '],
      [{ type: 'bool' }, 'false', false],
      [{ type: 'time' }, '2026-12-01T09:30', new Date(2026, 11, 1, 9, 30).toISOString().replace('.000', '')],
    ]
    for (const [field, typed, value] of right) expect(said(field, typed), `${field.type} ${typed}`).toEqual({ value })
  })

  it('of JSON is where it breaks off, a name that is there twice, and a null a change cannot make; a long number stays as it is', () => {
    expect(said({ type: 'json' }, '{"a": 1,\n}').fault).toMatch(/^This is not JSON yet: look at line \d/)
    expect(said({ type: 'json' }, '{"a": {"b": 1, "b": 2}}').fault).toMatch(/twice/)
    expect(said({ type: 'json' }, '{"a": "\\"b\\": 1", "c": [{"a": 1}, {"a": 2}]}').fault).toBeUndefined()
    expect(JSON.stringify(said({ type: 'json' }, '{"n": 9007199254740993, "x": 0.10000000000000000001}').value)).toBe('{"n":9007199254740993,"x":0.10000000000000000001}')
    expect(said({ type: 'json', required: true }, 'null').fault).toBe('Fill this in.') // null is no value, to the service too
    const before = doc({ a: { keep: null, b: { c: 1 } } })
    const slot = slotOf({ type: 'json' }, 'patch', before)
    expect(read(slot, '{"keep": null, "b": {"c": 2}}').fault).toBeUndefined()
    expect(read(slot, '{"keep": null, "b": {"c": null}}').fault).toBe('“b › c” cannot be changed to null. Leave it out to take it away.')
    expect(read(slotOf({ type: 'json' }), '{"b": null}').fault).toBeUndefined() // a new record takes one
    expect(read(slotOf({ type: 'json' }, 'patch', doc({})), '{"b": null}').fault).toMatch(/null/) // where there was none it would vanish without a word
  })

  it('of a file is its type and its size, before it is sent', () => {
    const slot = slotOf({ type: 'file', accept: ['image/png', 'image/jpeg'], maxSize: 1024 * 1024 })
    expect(hintOf(slot, true)).toBe('PNG, JPEG, up to 1 MB.')
    expect(fileFault(slot, { type: 'text/html', size: 1 })).toBe('This takes PNG, JPEG, and no other kind of file.')
    expect(fileFault(slot, { type: 'image/png', size: 1024 * 1536 })).toBe('The file has 1.5 MB, and this takes 1 MB at most.')
    expect(fileFault(slot, { type: 'image/png', size: 1024 * 1024 + 1 })).toBe('The file has a little more than 1 MB, and this takes 1 MB at most.')
    expect(fileFault(slot, { type: 'image/png', size: 1024 * 1024 })).toBeUndefined()
    expect(fileFault(slot, { type: '', size: 1 })).toBe('This browser cannot say what kind of file this is, so it is not sent. This takes PNG, JPEG.') // it may be the right one
  })

  it('is found by the check of the form, for the fields it writes and for no other', async () => {
    const slots = slotsOf('patch', [{ name: 'n', type: 'int' }, { name: 'made', type: 'int', readOnly: true }], doc({ n: 1, made: 2 }))
    const options = { fields: {}, shouldUseNativeValidation: false }
    const { errors } = await resolverOf(slots)({ n: 'x', made: 'x' }, undefined, options)
    expect(Object.entries(errors).map(([name, error]) => [name, error?.message])).toEqual([['n', 'Write a whole number, such as 1200.']])
    expect((await resolverOf(slots)({ n: '2', made: 'x' }, undefined, options)).errors).toEqual({})
  })
})

describe('the body that is sent', () => {
  const fields: FieldDoc[] = [
    { name: 'number', type: 'string', required: true },
    { name: 'total', type: 'int' },
    { name: 'status', type: 'string', options: ['new', 'paid'], default: 'new', strict: true },
    { name: 'made', type: 'int', readOnly: true },
    { name: 'data', type: 'json' },
    { name: 'photo', type: 'file' },
    { name: 'pin', type: 'string', writeOnly: true },
  ]
  const photo = { id: 'f1', name: 'a.png', size: 3, content_type: 'image/png' }
  const record = doc({ number: 'A', total: 10, status: 'new', made: 1, data: { a: 1, b: { c: 1, d: 2 }, list: [1] }, photo })
  const body = (operation: Operation, changes: Readonly<Record<string, Held>>, of: Doc | undefined = record) => {
    const slots = slotsOf(operation, fields, of)
    const first = valuesOf(slots, of)
    return bodyOf(operation, slots, first, { ...first, ...changes }, of)
  }

  it('of a change holds what was changed and nothing else, and null for what is empty now', () => {
    expect(body('patch', {})).toEqual({})
    expect(body('patch', { total: '12' })).toEqual({ total: 12 })
    expect(body('patch', { total: '', photo: '' })).toEqual({ total: null, photo: null })
    expect(body('patch', { photo: { ...photo, id: 'f2' }, pin: '1234' })).toEqual({ photo: 'f2', pin: '1234' })
  })

  it('of a change inside a JSON value takes away what was taken away: the service merges it', () => {
    expect(body('patch', { data: '{"a": 1, "b": {"c": 2}, "list": [1, 2]}' })).toEqual({ data: { b: { c: 2, d: null }, list: [1, 2] } })
    expect(body('patch', { data: '[1]' })).toEqual({ data: [1] })
  })

  it('of a whole record holds what was not changed as it was read, but for what the app fills in and what is never shown', () => {
    expect(body('update', { total: '' })).toEqual({ number: 'A', status: 'new', data: { a: 1, b: { c: 1, d: 2 }, list: [1] }, photo: 'f1' })
  })

  it('of a new record holds what was given', () => {
    const slots = slotsOf('create', fields)
    const first = valuesOf(slots)
    expect(bodyOf('create', slots, first, { ...first, number: 'B', data: '{"n": null}' })).toEqual({ number: 'B', data: { n: null } })
  })

  it('of an action holds what was given, and what it must have though it is as it was', () => {
    const [status] = fields.filter(({ name }) => name === 'status')
    const slots = slotsOf('action', [{ ...status, name: 'status', type: 'string', required: true }, { name: 'total', type: 'int' }], record)
    const first = valuesOf(slots, record)
    expect(bodyOf('action', slots, first, first, record)).toEqual({ status: 'new' })
    expect(bodyOf('action', slots, first, { ...first, total: '3' }, record)).toEqual({ status: 'new', total: 3 })
  })
})

describe('the zone beside a time', () => {
  afterEach(() => {
    vi.unstubAllEnvs()
  })

  it('is that of the time in the field, and of now where there is none', () => {
    vi.stubEnv('TZ', 'Europe/London')
    const slot = slotOf({ type: 'time' })
    const zoneOf = (date: Date) => new Intl.DateTimeFormat(undefined, { timeZoneName: 'short' }).formatToParts(date).find(({ type }) => type === 'timeZoneName')?.value ?? ''
    expect(zoneOf(new Date('2026-07-01T12:00:00Z'))).not.toBe(zoneOf(new Date('2026-12-01T12:00:00Z')))
    expect(hintOf(slot, true, '2026-07-01T12:00')).toBe(`By your own clock (${zoneOf(new Date('2026-07-01T12:00:00Z'))}).`)
    expect(hintOf(slot, true, '2026-12-01T12:00')).toBe(`By your own clock (${zoneOf(new Date('2026-12-01T12:00:00Z'))}).`)
    for (const none of ['', HALF]) expect(hintOf(slot, true, none)).toBe(`By your own clock (${zoneOf(new Date())}).`)
  })
})

describe('two people at one record', () => {
  const slots = slotsOf('patch', ['a', 'b', 'c', 'd'].map((name) => ({ name, type: 'string' })))
  const first = { a: '1', b: '1', c: '1', d: '1' }

  it('each have the field they changed alone; where both did, what was typed stays and the other is told', () => {
    expect(join(slots, first, { a: 'mine', b: '1', c: 'mine', d: 'same' }, { a: '1', b: 'theirs', c: 'theirs', d: 'same' })).toEqual({
      values: { a: 'mine', b: 'theirs', c: 'mine', d: 'same' },
      theirs: { c: 'theirs' },
      lost: {},
      first: { a: '1', b: 'theirs', c: 'theirs', d: 'same' },
    })
  })

  it('lose nothing that was typed in a field that is not written any more, shown or not; what was not touched there is no loss', () => {
    const now = slotsOf('patch', ['a', 'b', 'c'].map((name) => ({ name, type: 'string' })), doc({ b: 'theirs', c: '1' }), ['a'])
    expect(now.map(({ field, why }) => [field.name, why])).toEqual([['a', undefined], ['b', 'may-not'], ['c', 'may-not']])
    const joined = join(now, first, { a: 'mine', b: 'mine', c: '1', d: 'mine' }, { a: '', b: 'theirs', c: '1' })
    expect(joined).toEqual({ values: { a: 'mine', b: 'theirs', c: '1' }, theirs: { a: '' }, lost: { b: 'mine', d: 'mine' }, first: { a: '', b: '1', c: '1', d: '1' } })
    // and when it may be written again, what is lost comes back to the form
    expect(join(slots, joined.first, { ...joined.values, ...joined.lost }, { a: '', b: 'theirs', c: '1', d: '1' }).values).toEqual({ a: 'mine', b: 'mine', c: '1', d: 'mine' })
  })

  it('leave nothing to send when both have made it the same', () => {
    const now = { a: 'x', b: '1', c: '1', d: '1' }
    expect(changedIn(slots, now, join(slots, first, { ...first, a: 'x' }, now).values)).toEqual([])
  })
})

describe('what the service finds wrong', () => {
  const problem = (errors: readonly object[]) => ({ code: 'invalid_record', status: 400, title: 'Bad Request', errors: errors as never })
  const slots = slotsOf('patch', [{ name: 'total', type: 'int', minimum: 0 }, { name: 'number', type: 'string' }, { name: 'data', type: 'json' }, { name: 'made', type: 'int', readOnly: true }], doc({ made: 1 }))

  it('lands on its field, in the words of this page, or in the service’s own where there are none', () => {
    const { at, rest } = placed(slots, problem([
      { code: 'too_small', detail: 'field "total" must be at least 0', field: '/total' },
      { code: 'unique_conflict', detail: 'a record with this number already exists', field: '/number' },
      { code: 'credit_limit', detail: 'The customer is over their limit.', field: '/number' },
      { code: 'too_deep', detail: 'nested deeper than 64', field: '/data/a/0' },
    ]))
    expect(Object.fromEntries(at)).toEqual({
      total: 'Not less than 0.',
      number: 'Another record has this already. It has to be the only one. The customer is over their limit.',
      data: 'a › 0: nested deeper than 64',
    })
    expect(rest).toEqual([])
  })

  it('is told apart from the fields when it is of none that is written here', () => {
    expect(placed(slots, problem([{ code: 'generated', detail: 'made by the app', field: '/made' }, { code: 'x', detail: 'of the whole' }, { code: 'x', detail: 'another name', field: '/totals' }])).rest).toEqual(['made by the app', 'of the whole', 'another name'])
  })
})

describe('a long number in a record', () => {
  it('is not changed by reading and typing beside it', () => {
    const record = doc({ a: parseJson('{"id": 9007199254740993, "x": 1}') })
    const slot = slotOf({ type: 'json' }, 'patch', record)
    const first = valuesOf([slot], record)
    const now = { a: '{"id": 9007199254740993, "x": 2}' }
    expect(first['a']).toBe('{\n  "id": 9007199254740993,\n  "x": 1\n}')
    expect(JSON.stringify(bodyOf('patch', [slot], first, now, record))).toBe('{"a":{"x":2}}')
  })
})

it('refuses lossy JSON even when creating a new record on an older browser', async () => {
  vi.resetModules()
  vi.stubGlobal('JSON', { parse: JSON.parse, stringify: JSON.stringify })
  try {
    const form = await import('./form')
    const slot = slotOf({ type: 'json' })
    expect(form.read(slot, '{"price":9007199254740993}').fault).toMatch(/digits/)
    expect(form.read(slot, '{"price":10.5}').value).toEqual({ price: 10.5 })
  } finally {
    vi.unstubAllGlobals()
    vi.resetModules()
  }
})
