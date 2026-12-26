// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import exchanges from '../../packages/sdk/src/__fixtures__/exchanges.json'
import type { Control, FieldDoc } from '../sdk'
import { addDays, dayOf, instant, startOf } from './days'
import {
  type Facet,
  type Query,
  NOTHING,
  accepts,
  chosen,
  dayTests,
  daysOf,
  describe as say,
  nextSort,
  offered,
  paramLabel,
  queryOf,
  readAddress,
  requestHref,
  searchFacets,
  searchable,
  setCursor,
  setSort,
  setTests,
  sortText,
  sorting,
  writeAddress,
} from './search'

// The document the example app answered: its fields and its `search` control.
const orders = exchanges['list-page-1'].response.body
const fields = orders._fields as readonly FieldDoc[]
const control = orders._controls.search as Control<'GET'>
const can = searchable(fields, control)
const facet = (name: string, of = can): Facet => {
  const found = of.facets.find((one) => one.name === name)
  if (found === undefined) throw new Error(`no facet ${name}`)
  return found
}
const read = (address: string, of = can) => readAddress(of, new URLSearchParams(address))
const filters = (address: string) => Object.fromEntries(read(address).query.filters)
const id = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`

/** A resource made up of the kinds the example does not have. */
const madeFields: FieldDoc[] = [
  { name: 'due_on', type: 'date' },
  { name: 'rate', type: 'decimal' },
  { name: 'paid', type: 'bool' },
  { name: 'code', type: 'string', required: true },
  { name: 'name', type: 'string', title: true },
  { name: 'site_id', type: 'ref' },
]
const ranges = (name: string, type: string): FieldDoc[] => ['', '_ne', '_null', '_gt', '_gte', '_lt', '_lte'].map((end) => ({ name: name + end, type: end === '_null' ? 'bool' : type }))
const made = searchable(madeFields, {
  method: 'GET',
  href: '/things',
  fields: [
    ...ranges('due_on', 'date'),
    ...ranges('rate', 'decimal'),
    { name: 'paid', type: 'bool' },
    { name: 'paid_null', type: 'bool' },
    { name: 'code', type: 'string', maxLength: 10 },
    { name: 'code_contains', type: 'string' },
    { name: 'name_contains', type: 'string' },
    { name: 'site_id_in', type: 'ref', list: true, maxItems: 2 },
    { name: 'limit', type: 'int' },
    { name: 'sort', type: 'string', options: ['created_at', '-created_at', 'rate', '-rate'], default: '-created_at' },
  ],
})

/** One that cannot be sorted by the time a record was made. */
const old = searchable(madeFields, { method: 'GET', href: '/things', fields: [{ name: 'sort', type: 'string', options: ['rate', '-rate'], default: 'rate' }] })

describe('searchable', () => {
  it('reads the filters of each field from the control alone, and how each is set from what the control says of it', () => {
    expect(Object.fromEntries(can.facets.map((one) => [one.name, one.kind]))).toEqual({
      number: 'text', status: 'enum', total: 'number', placed_at: 'day', customer_id: 'ref', created_at: 'day', updated_at: 'day', id: 'none',
    })
    expect(Object.fromEntries(made.facets.map((one) => [one.name, one.kind]))).toEqual({ due_on: 'day', rate: 'number', paid: 'bool', code: 'text', name: 'none', site_id: 'none' })
  })

  it('offers nothing but the pages when the document has no search control', () => {
    expect(searchable(fields, undefined)).toEqual({ control: undefined, facets: [], sort: undefined })
    expect(read('status_in=new&sort=created_at&cursor=abc', searchable(fields, undefined))).toEqual({ query: { filters: new Map(), cursor: 'abc' }, dropped: ['status_in', 'sort'] })
  })
})

describe('readAddress', () => {
  it('reads what the control offers, in one order whatever the order of the address', () => {
    const { query, dropped } = read(`customer_id_in=${id(2)},${id(1)}&sort=-updated_at&status_in=paid,new&number_contains=SO-1&total_gte=10&placed_at_null=true&cursor=abc_-9`)
    expect([...query.filters]).toEqual([['number_contains', 'SO-1'], ['status_in', 'paid,new'], ['total_gte', '10'], ['placed_at_null', 'true'], ['customer_id_in', `${id(2)},${id(1)}`]])
    expect(query.sort).toBe('-updated_at')
    expect(query.cursor).toBe('abc_-9')
    expect(dropped).toEqual([])
  })

  it('leaves out and names a filter the control does not have, and a parameter that is no part of this screen', () => {
    expect(read('colour=red&status_like=n&number_prefix=SO&phone=1&limit=5&expand=customer&include_deleted=true')).toEqual({ query: NOTHING, dropped: ['colour', 'status_like', 'number_prefix', 'phone', 'limit', 'expand', 'include_deleted'] })
  })

  it('leaves out and names a value that is none of the type of its filter', () => {
    for (const bad of [
      'status=lost', 'status_in=', 'status_in=%3Cscript%3E', 'total=1.5', 'total=1e3', 'total=99999999999999999999', 'total_null=maybe', 'placed_at_gte=yesterday', 'placed_at_gte=2026-02-31T00:00:00Z', 'placed_at_gte=2026-01-01',
      'customer_id=../../admin', 'customer_id_in=javascript:alert(1)', 'id_in=1', 'number=', 'number=a%00b', 'number=a%E2%80%AEb', `number=${'x'.repeat(4001)}`, `number_contains=${'ế'.repeat(86)}`, 'sort=total', 'sort=--created_at', 'cursor=%2F..%2F', 'cursor=',
    ]) {
      const { query, dropped } = read(bad)
      expect(query, bad).toEqual(NOTHING)
      expect(dropped, bad).toEqual([bad.split('=')[0]])
    }
    for (const bad of ['rate_gte=1,5', 'rate_gte=NaN', 'rate_gte=.', 'due_on_gte=2026-02-30', 'due_on_gte=2026-02-01T00:00:00Z', 'code=12345678901']) expect(read(bad, made).dropped, bad).toHaveLength(1)
    expect(read('rate_gte=-12.50&due_on_gte=2026-02-28&code=1234567890', made).dropped).toEqual([])
  })

  it('keeps the good values of a list and says that a part was left out; a value given twice counts once; no more than the control takes', () => {
    expect(read('status_in=new,lost,new')).toEqual({ query: { filters: new Map([['status_in', 'new']]) }, dropped: ['status_in'] })
    expect(filters(`customer_id_in=${id(1).toUpperCase()}`)).toEqual({ customer_id_in: id(1) })
    expect(read(`site_id_in=${id(1)},${id(2)},${id(3)}`, made)).toEqual({ query: { filters: new Map([['site_id_in', `${id(1)},${id(2)}`]]) }, dropped: ['site_id_in'] })
  })

  it('takes a name once: the second is left out and named', () => {
    expect(read('status=new&status=paid&sort=updated_at&sort=created_at&cursor=a&cursor=b')).toEqual({ query: { filters: new Map([['status', 'new']]), sort: 'updated_at', cursor: 'a' }, dropped: ['status', 'sort', 'cursor'] })
  })

  it('leaves out one value beside a list of the same field: the API wants both and a chip would say either', () => {
    expect(read('status=new&status_in=new,paid')).toEqual({ query: { filters: new Map([['status_in', 'new,paid']]) }, dropped: ['status'] })
    expect(read(`customer_id_in=${id(1)}&customer_id=${id(2)}`)).toEqual({ query: { filters: new Map([['customer_id_in', id(1)]]) }, dropped: ['customer_id'] })
    expect(read('status=new&status_in=lost')).toEqual({ query: { filters: new Map([['status', 'new']]) }, dropped: ['status_in'] }) // no list is left beside it
    expect(read('status=new&total=5').dropped).toEqual([])
  })

  it('has every filter after a second question mark, which is a letter of the value it stands in', () => {
    expect(queryOf('/app/orders?number_contains=SO?5&status_in=paid')).toBe('number_contains=SO?5&status_in=paid')
    expect([queryOf('/app/orders'), queryOf('/app/orders?')]).toEqual(['', ''])
  })

  it('has a word of a person for what was left out, and the name itself when the list has none', () => {
    expect(['status_in', 'total_gte', 'customer_id_in', 'created_at_lt', 'sort', 'cursor', 'colour'].map((name) => paramLabel(can, name))).toEqual(['Status', 'Total', 'Customer', 'Created', 'the order', 'the page', 'colour'])
  })

  it('reads the usual order as none asked: one list has one address', () => {
    expect(read('sort=-created_at').query).toEqual(NOTHING)
    expect(read('sort=created_at').query).toEqual({ filters: new Map(), sort: 'created_at' }) // the API's own when none is asked, and not this list's
    expect(read('sort=rate', old).query).toEqual(NOTHING)
  })
})

describe('writeAddress and requestHref', () => {
  it('write the names of the API, and an address reads back as what wrote it', () => {
    const query: Query = { filters: new Map([['number_contains', 'SO & 1'], ['status_in', 'new,paid']]), sort: '-updated_at', cursor: 'abc' }
    expect(writeAddress('/orders', query)).toBe('/orders?number_contains=SO+%26+1&status_in=new%2Cpaid&sort=-updated_at&cursor=abc')
    expect(read(writeAddress('/orders', query).split('?')[1] ?? '').query).toEqual(query)
    expect(requestHref(control, can, query)).toBe('/orders?number_contains=SO+%26+1&status_in=new%2Cpaid&sort=-updated_at&cursor=abc')
  })

  it('leave the usual order out of the address, and say it in the call', () => {
    expect(writeAddress('/orders', NOTHING)).toBe('/orders')
    expect(requestHref(control, can, { filters: new Map(), cursor: 'abc' })).toBe('/orders?sort=-created_at&cursor=abc')
  })
})

describe('a change of the filters or of the order', () => {
  const at: Query = { filters: new Map([['status', 'new'], ['total_gte', '5']]), sort: '-updated_at', cursor: 'abc' }

  it('begins at the first page: a cursor of other filters is never sent', () => {
    expect(setTests(at, facet('status'), { in: 'paid' })).toEqual({ filters: new Map([['total_gte', '5'], ['status_in', 'paid']]), sort: '-updated_at' })
    expect(setTests(at, facet('total'), {})).toEqual({ filters: new Map([['status', 'new']]), sort: '-updated_at' })
    expect(setSort(at, undefined)).toEqual({ filters: at.filters })
    expect(setCursor(at, undefined)).toEqual({ filters: at.filters, sort: '-updated_at' })
  })

  it('reads status=new and status_in=new as the same choice', () => {
    expect(chosen(facet('status'), read('status=new').query)).toEqual(['new'])
    expect(chosen(facet('status'), read('status_in=new').query)).toEqual(['new'])
  })
})

describe('nextSort', () => {
  const press = (of: typeof can, key: string, times: number) => {
    const seen: (string | undefined)[] = []
    let query: Query = NOTHING
    for (let i = 0; i < times; i++) {
      query = setSort(query, nextSort(of, query, { name: key, type: 'time' }))
      seen.push(query.sort)
    }
    return seen
  }

  it('goes down, up and off', () => {
    expect(press(can, 'updated_at', 4)).toEqual(['-updated_at', 'updated_at', undefined, '-updated_at'])
    expect(press(made, 'rate', 2)).toEqual(['-rate', 'rate'])
  })

  it('has no press that changes nothing: the usual order is passed over', () => {
    expect(press(can, 'created_at', 3)).toEqual(['created_at', undefined, 'created_at']) // -created_at is how it is sorted when nothing is asked
    expect(press(old, 'rate', 3)).toEqual(['-rate', undefined, '-rate'])
  })

  it('says which way the list lies now, the usual one too, and in words', () => {
    expect(sorting(can, NOTHING)).toEqual({ key: 'created_at', down: true })
    expect(sorting(old, NOTHING)).toEqual({ key: 'rate', down: false })
    expect(sorting(can, read('sort=-updated_at').query)).toEqual({ key: 'updated_at', down: true })
    expect([NOTHING, read('sort=created_at').query, read('sort=-updated_at').query].map((query) => sortText(can, fields, query))).toEqual(['Newest first', 'Created, oldest first', 'Updated, newest first'])
    expect(sortText(old, madeFields, NOTHING)).toBe('Rate, lowest first')
    expect(sortText(old, [], NOTHING)).toBeUndefined() // the document does not say what `rate` is
    expect(sortText(searchable(fields, undefined), fields, NOTHING)).toBeUndefined()
  })
})

describe('offered', () => {
  const names = (facets: readonly Facet[]) => facets.map((one) => one.name)
  const all = new Set(fields.map((field) => field.name))

  it('puts the words, the names and the days first, and the rest under one button; the times the service stamps are last', () => {
    const { first, more } = offered(can, fields, all)
    expect(names(first)).toEqual(['status', 'customer_id', 'placed_at'])
    expect(names(more)).toEqual(['total', 'created_at', 'updated_at']) // the number is searched in the box
  })

  it('has no filter for a required field that no row holds: this person may not see it, and a filter of it finds nothing', () => {
    const held = new Set(['number', 'status', 'created_at', 'updated_at'])
    const { first, more } = offered(can, fields, held)
    expect(names(first)).toEqual(['status'])
    expect(names(more)).not.toContain('customer_id')
    expect(names(more)).toEqual(['placed_at', 'total', 'created_at', 'updated_at']) // these may be empty: a row of a later page may hold them
  })

  it('searches first by the field that names a record', () => {
    expect(names(searchFacets(made, madeFields))).toEqual(['name', 'code'])
    expect(names(searchFacets(can, fields))).toEqual(['number'])
  })
})

describe('the days of a filter', () => {
  it('of a Time are the instants the days begin at on the clock of the person, both days within them', () => {
    const tests = dayTests(facet('placed_at'), '2026-08-01', '2026-08-20')
    expect(tests).toEqual({ gte: instant(new Date(2026, 7, 1)), lt: instant(new Date(2026, 7, 21)) })
    const query = setTests(NOTHING, facet('placed_at'), tests)
    expect(read(writeAddress('', query).slice(1)).query).toEqual(query)
    expect(daysOf(facet('placed_at'), query)).toEqual({ from: '2026-08-01', to: '2026-08-20' })
    expect(dayTests(facet('placed_at'), '', '2026-08-20')).toEqual({ gte: '', lt: instant(new Date(2026, 7, 21)) })
  })

  it('of a Date are the days, and an instant that is no edge of a day is none', () => {
    const due = facet('due_on', made)
    const query = setTests(NOTHING, due, dayTests(due, '2026-12-31', '2026-12-31'))
    expect(Object.fromEntries(query.filters)).toEqual({ due_on_gte: '2026-12-31', due_on_lt: '2027-01-01' })
    expect(daysOf(due, query)).toEqual({ from: '2026-12-31', to: '2026-12-31' })
    expect(daysOf(due, read('due_on_gt=2026-12-30&due_on_lte=2027-01-01', made).query)).toEqual({ from: '2026-12-31', to: '2027-01-01' })
    expect(daysOf(facet('placed_at'), read(`placed_at_gte=${instant(new Date(2026, 7, 1, 10, 30))}`).query)).toEqual({})
  })

  it('counts by the calendar and refuses a day there is not', () => {
    expect(dayOf(addDays(new Date(2026, 1, 28), 1))).toBe('2026-03-01')
    expect(startOf('2026-02-29')).toBeUndefined()
    expect(startOf('0050-01-01')?.getFullYear()).toBe(50)
  })
})

describe('describe', () => {
  const nameOf = (_: Facet, one: string) => (one === id(1) ? 'Ada' : 'Grace')
  const said = (name: string, address: string, of = can) => say(facet(name, of), read(address, of).query, nameOf)
  it.each([
    ['status', 'status_in=new,paid', 'New, Paid'],
    ['status', 'status_in=new,paid,shipped', '3 chosen'],
    ['status', 'status_ne=new', 'not New'],
    ['customer_id', `customer_id_in=${id(1)}`, 'Ada'],
    ['customer_id', `customer_id_in=${id(1)},${id(2)}`, '2 chosen'],
    ['customer_id', `customer_id_ne=${id(1)}`, 'not Ada'],
    ['id', `id_in=${id(1)}`, '1 chosen'],
    ['total', 'total_gte=5&total_lte=9', '5 to 9'],
    ['total', 'total_gte=5&total_lte=5', '5'],
    ['total', 'total_gte=5', 'from 5'],
    ['total', 'total_lte=9', 'up to 9'],
    ['total', 'total_gt=5&total_lt=9', 'over 5, under 9'],
    ['total', 'total_gte=12000&total_lte=1200000', '12,000 to 1,200,000'],
    ['total', 'total_gt=12000', 'over 12,000'],
    ['total', 'total_null=true', 'Empty'],
    ['total', 'total_null=false', 'Not empty'],
    ['number', 'number=SO-1', 'SO-1'],
    ['number', 'number_contains=SO', 'contains SO'],
  ])('%s of ?%s is "%s"', (name, address, want) => {
    expect(said(name, address)).toBe(want)
  })

  it('says the number a record is called by as its digits', () => {
    const called = searchable(fields.map((one) => (one.name === 'total' ? { ...one, title: true } : one)), control)
    expect(said('total', 'total_gte=100234', called)).toBe('from 100234')
  })

  it('says days as days, an instant that is no edge of a day with its time, and every test the address holds', () => {
    const day = (y: number, m: number, d: number) => new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' }).format(new Date(y, m, d))
    expect(said('due_on', 'due_on_gte=2026-12-01&due_on_lt=2026-12-06', made)).toBe(`${day(2026, 11, 1)} to ${day(2026, 11, 5)}`)
    expect(said('due_on', 'due_on_gte=2026-12-01&due_on_lt=2026-12-02', made)).toBe(day(2026, 11, 1))
    expect(said('due_on', 'due_on_gt=2026-12-01', made)).toBe(`from ${day(2026, 11, 2)}`)
    expect(said('placed_at', `placed_at_gte=${instant(new Date(2026, 7, 1, 10, 30))}`)).toMatch(/^from .*10:30/)
    expect(said('placed_at', `placed_at_gt=${instant(new Date(2026, 7, 1))}&placed_at_lte=${instant(new Date(2026, 7, 2))}`)).toMatch(/^up to .+, after .+$/)
    expect(said('paid', 'paid=true', made)).toBe('Yes')
  })
})

describe('accepts', () => {
  it('says whether a text can be a value of the filter', () => {
    expect([accepts(facet('total'), 'gte', '12'), accepts(facet('total'), 'gte', '1.2'), accepts(facet('rate', made), 'gte', '1.2'), accepts(facet('status'), 'gte', '1')]).toEqual([true, false, true, false])
  })
})
