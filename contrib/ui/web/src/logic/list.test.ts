// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { type Answer, type Asked, collectionOf, problemOf, serve } from '../__fixtures__/service'
import { createHypermedia } from '../sdk'
import { type Basis, type Listed, placeAfter, placesOf, readList } from './list'

const FIELDS = [{ name: 'name', type: 'string', title: true, required: true }, { name: 'state', type: 'string', options: ['on', 'off'] }]
const SEARCH = {
  search: {
    method: 'GET',
    href: '/things',
    fields: [
      { name: 'name_prefix', type: 'string' },
      { name: 'state_in', type: 'string', options: ['on', 'off'], list: true, maxItems: 200 },
      { name: 'sort', type: 'string', options: ['created_at', '-created_at'], default: 'created_at' },
    ],
  },
}
const things = (rows: readonly Record<string, unknown>[], more?: string) => collectionOf('/things', FIELDS, rows, more, SEARCH)
const row = (n: number, more: Record<string, unknown> = {}) => ({ id: `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`, name: `n${String(n)}`, ...more })

function reading(answer: (asked: Asked) => Answer) {
  const { transport, asked } = serve(answer)
  const [hm, bases] = [createHypermedia(transport), new Map<string, Basis>()]
  return { asked, bases, read: (address: string) => readList(hm, address, bases, new AbortController().signal) }
}

describe('readList', () => {
  it('reads an address with nothing in it once', async () => {
    const { asked, read } = reading(() => things([row(1)], '/things?cursor=abc'))
    const r = await read('/things')
    expect(r.ok && r.data.next).toBe('abc')
    expect(asked.map((a) => a.href)).toEqual(['/things'])
  })

  it('checks what the address asks against the document of the list before it sends it', async () => {
    const { asked, read } = reading(() => things([row(1)]))
    await read('/things?colour=red&state_in=on,%3Cscript%3E&name_prefix=n&sort=-created_at')
    await read('/things?state_in=off')
    expect(asked.map((a) => a.href)).toEqual(['/things', '/things?name_prefix=n&state_in=on&sort=-created_at', '/things?state_in=off']) // the document is read once in a visit
  })

  it('asks for every filter of an address with a second question mark in it', async () => {
    const { asked, read } = reading(() => things([row(1)]))
    await read('/things?name_prefix=n?5&state_in=on')
    expect(asked.map((a) => decodeURIComponent(a.href))).toEqual(['/things', '/things?name_prefix=n?5&state_in=on'])
  })

  it('does not read the list twice when nothing of the address fits it', async () => {
    const { asked, read } = reading(() => things([row(1)]))
    expect((await read('/things?colour=red')).ok).toBe(true)
    expect(asked).toHaveLength(1)
  })

  it('shows the first page when the service does not take the cursor, and says so; another refusal is an answer', async () => {
    const { asked, read } = reading((a) => (a.query.has('cursor') ? problemOf(400, 'Bad Request', 'the cursor is of other filters', 'invalid_query') : things([row(1)])))
    const r = await read('/things?state_in=on&cursor=abc')
    expect(r.ok && r.data.refused).toBe(true)
    expect(asked.map((a) => a.href)).toEqual(['/things', '/things?state_in=on&cursor=abc', '/things?state_in=on'])

    const no = reading((a) => (a.query.has('state_in') ? problemOf(400, 'Bad Request', 'no', 'invalid_query') : things([row(1)])))
    expect((await no.read('/things?state_in=on')).ok).toBe(false)
    expect(no.asked).toHaveLength(2)
  })

  it('settles what is drawn on the first page of the list, whatever the address was, and notes what later pages hold', async () => {
    const { bases, read } = reading((a) => (a.query.has('state_in') ? things([row(2, { state: 'on' })]) : things([row(1)])))
    await read('/things?state_in=on')
    const basis = bases.get('/things')
    expect([basis?.first.has('state'), basis?.seen.has('state')]).toEqual([false, true])
  })

  it('settles it on the first records there are, when the list was empty before', async () => {
    let rows: ReturnType<typeof row>[] = []
    const { bases, read } = reading(() => things(rows))
    await read('/things')
    expect(bases.get('/things')?.first.size).toBe(0)
    rows = [row(1)]
    await read('/things')
    expect(bases.get('/things')?.first.has('name')).toBe(true)
  })
})

describe('the places of a list', () => {
  const page = (rows: number, next?: string): Listed => ({ basis: undefined as unknown as Basis, rows: Array.from({ length: rows }, (_, i) => ({ key: String(i), item: { _links: {} } })), refused: false, ...(next === undefined ? {} : { next }) })

  it('count the rows before a page by the pages that were read, and never by a guess', () => {
    const first = placesOf(undefined, undefined)
    const second = placeAfter(first, page(50, 'a'))
    const third = placeAfter(second ?? [], page(30, 'b')) // the service may cut a page
    expect(third).toEqual([{ cursor: '', start: 0 }, { cursor: 'a', start: 50 }, { cursor: 'b', start: 80 }])
    expect(placesOf({ places: third }, 'b')).toEqual(third)
    expect(placeAfter(placesOf(undefined, 'x'), page(50, 'y'))).toEqual([{ cursor: 'x' }, { cursor: 'y' }]) // a copied address: nobody knows what is before it
  })

  it('end when there is no next page, and when the service gives a cursor that was read already', () => {
    expect(placeAfter(placesOf(undefined, undefined), page(50))).toBeUndefined()
    const places = [{ cursor: '', start: 0 }, { cursor: 'a', start: 50 }, { cursor: 'b', start: 100 }]
    expect(placeAfter(places, page(50, 'a'))).toBeUndefined()
    expect(placeAfter(places, page(50, 'b'))).toBeUndefined()
  })

  it('believe a note of the history only when it is one, and is of this page', () => {
    for (const note of [undefined, null, 7, {}, { places: 'x' }, { places: [{}] }, { places: [{ cursor: 7 }] }, { places: [{ cursor: 'a', start: 'x' }] }, { places: [{ cursor: 'b', start: 50 }] }]) {
      expect(placesOf(note, 'a'), JSON.stringify(note)).toEqual([{ cursor: 'a' }])
    }
  })
})
