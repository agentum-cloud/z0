// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { type FieldDoc, createHypermedia } from '../sdk'
import { collectionOf, problemOf, serve } from '../__fixtures__/service'
import { HypermediaContext } from './client'
import { MAX_IDS, MAX_PAGES_PER_READ, labelOf, readLabels, refOf, useRefLabels, wanted } from './refs'

afterEach(cleanup)

const id = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`
const ref = (name: string, href: string): FieldDoc => ({ name, type: 'ref', options: { href, value: 'id' } })
// The href of a Ref field is the one the service gives: with its root, `/app/api` (see the service of the tests, `src/__fixtures__/service.ts`).
const CUSTOMERS = '/app/api/customers'
const USERS = '/app/api/users'
const CUSTOMER = ref('customer_id', CUSTOMERS)
const OWNER = ref('owner_id', USERS)
const api = (path: string) => `http://app.test/app/api${path}`

/** A service that answers each list read with the records of `known` that the read asks for (`id_in`), and notes the address of the read. */
function service(known: Readonly<Record<string, Readonly<Record<string, string>>>>, refuse: readonly string[] = []) {
  const urls: string[] = []
  const { transport, asked } = serve(({ path, query, href }) => {
    urls.push(href)
    if (refuse.includes(path)) return problemOf(403, 'Forbidden', 'no')
    const names = known[path] ?? {}
    const items = (query.get('id_in') ?? '').split(',').filter((a) => a in names).map((a) => ({ id: a, name: names[a] }))
    return collectionOf(path, [{ name: 'name', type: 'string', title: true }], items)
  })
  return { hm: createHypermedia(transport), urls, asked }
}

const never = new AbortController().signal
const record = (members: Record<string, unknown>) => ({ ...members, _links: {} })

describe('wanted', () => {
  it('collects the distinct ids of every Ref field for each target', () => {
    const docs = [record({ customer_id: id(1), owner_id: id(9) }), record({ customer_id: id(2), owner_id: id(9) }), record({ customer_id: id(1) })]
    const want = wanted([CUSTOMER, OWNER, { name: 'status', type: 'string' }], docs)
    expect([...want.keys()]).toEqual([CUSTOMERS, USERS])
    expect([...(want.get(CUSTOMERS) ?? [])]).toEqual([id(1), id(2)])
    expect([...(want.get(USERS) ?? [])]).toEqual([id(9)])
  })

  it('never asks for a value that is not a UUID, so a hostile id is no part of an address', () => {
    for (const hostile of ['../x', '..%2f..%2fadmin', 'a,b', '1&limit=1', '', ' ', 'javascript:alert(1)', 7, null, { a: 1 }]) {
      expect(wanted([CUSTOMER], [record({ customer_id: hostile })]).size, JSON.stringify(hostile)).toBe(0)
      expect(refOf(CUSTOMER, record({ customer_id: hostile })), JSON.stringify(hostile)).toBeUndefined()
    }
    expect(refOf(CUSTOMER, record({ customer_id: id(1) }))).toEqual({ href: CUSTOMERS, id: id(1) })
  })

  it('reads only a Ref whose choices are the ids of the target', () => {
    expect(wanted([{ name: 'c', type: 'ref', options: { href: CUSTOMERS, value: 'code' } }], [record({ c: id(1) })]).size).toBe(0)
    expect(wanted([{ name: 'c', type: 'string', options: ['a', 'b'] }], [record({ c: id(1) })]).size).toBe(0)
  })
})

describe('readLabels', () => {
  it('names the parents of many approvals in one read, without interpreting a custom title', async () => {
    const path = '/app/api/decisions'
    const { transport, asked } = serve(() => collectionOf('/decisions', [], [
      { id: id(1), name: 'who-may-use-orders', resource: 'order' },
      { id: id(2), title: 'custom-name', resource: 'order' },
    ]))
    const labels = await readLabels(createHypermedia(transport), new Map([[path, new Set([id(1), id(2), id(3)])]]), new Map(), never)
    expect(asked.map((a) => a.query.get('id_in'))).toEqual([[id(1), id(2), id(3)].join(',')])
    expect(labelOf(labels, path, id(1))).toEqual({ state: 'known', text: 'Order' })
    expect(labelOf(labels, path, id(2))).toEqual({ state: 'known', text: 'custom-name' })
    expect(labelOf(labels, path, id(3))).toEqual({ state: 'unavailable' })
  })

  it('does not use the stored activation state as the name of a deleted key', async () => {
    const path = '/app/api/api_keys'
    const { transport } = serve(() => collectionOf('/api_keys', [{ name: 'status', type: 'string', title: true }], [
      { id: id(1), deleted_at: '2026-12-20T00:00:00Z', status: 'active' },
    ]))
    const labels = await readLabels(createHypermedia(transport), new Map([[path, new Set([id(1)])]]), new Map(), never)
    expect(labelOf(labels, path, id(1))).toEqual({ state: 'known', text: 'Record 00000000' })
  })

  it('reads the names with ONE id_in read for each target, not one for each id or row', async () => {
    const { hm, urls, asked } = service({ '/customers': { [id(1)]: 'Ada', [id(2)]: 'Grace', [id(3)]: 'Edsger' }, '/users': { [id(9)]: 'Ann' } })
    const docs = Array.from({ length: 30 }, (_, i) => record({ customer_id: id((i % 3) + 1), owner_id: id(9) }))
    const labels = await readLabels(hm, wanted([CUSTOMER, OWNER], docs), new Map(), never)
    expect(urls).toHaveLength(2)
    const customers = new URL(`http://x${urls.find((u) => u.startsWith('/customers')) ?? ''}`)
    expect(customers.searchParams.get('id_in')?.split(',').sort()).toEqual([id(1), id(2), id(3)])
    expect(customers.searchParams.get('limit')).toBe(String(MAX_IDS))
    // the read is `/app/api/customers?id_in=a,b` and no other: the root of the API is in the address once, though the href of the field has it
    expect(asked.map((a) => a.url).sort()).toEqual([api(`/customers?id_in=${[id(1), id(2), id(3)].join('%2C')}&limit=${String(MAX_IDS)}`), api(`/users?id_in=${id(9)}&limit=${String(MAX_IDS)}`)])
    expect(labelOf(labels, CUSTOMERS, id(2))).toEqual({ state: 'known', text: 'Grace' })
    expect(labelOf(labels, USERS, id(9))).toEqual({ state: 'known', text: 'Ann' })
  })

  it('says "unavailable" for an id the read does not return, and never gives the id as a name', async () => {
    const { hm } = service({ '/customers': { [id(1)]: 'Ada' } }) // id(2) is outside the rows the viewer may read
    const labels = await readLabels(hm, wanted([CUSTOMER], [record({ customer_id: id(1) }), record({ customer_id: id(2) })]), new Map(), never)
    expect(labelOf(labels, CUSTOMERS, id(1))).toEqual({ state: 'known', text: 'Ada' })
    expect(labelOf(labels, CUSTOMERS, id(2))).toEqual({ state: 'unavailable' })
  })

  it('names a record of a target that marks no title by its first text field, and one that was given and says no name as its own page does, never by a masked field or a write-only one', async () => {
    const fields = [{ name: 'id', type: 'string' }, { name: 'secret', type: 'string', writeOnly: true }, { name: 'code', type: 'string' }]
    const { transport } = serve(({ path }) =>
      path === '/customers'
        ? collectionOf(path, fields, [{ id: id(1), secret: 'hush', code: 'X1' }, { id: id(2), secret: 'hush' }]) // the second row is masked from `code`
        : collectionOf(path, [{ name: 'at', type: 'time' }], [{ id: id(3), at: '2026-01-02T03:04:05Z' }]), // no field of it can name a record
    )
    const docs = [record({ customer_id: id(1) }), record({ customer_id: id(2), owner_id: id(3) })]
    const labels = await readLabels(createHypermedia(transport), wanted([CUSTOMER, OWNER], docs), new Map(), never)
    expect(labelOf(labels, CUSTOMERS, id(1))).toEqual({ state: 'known', text: 'X1' })
    expect(labelOf(labels, CUSTOMERS, id(2))).toEqual({ state: 'known', text: `Record ${id(2).slice(0, 8)}` })
    expect(labelOf(labels, USERS, id(3))).toEqual({ state: 'known', text: `Record ${id(3).slice(0, 8)}` })
  })

  it('says "unavailable" for every id of a target whose list the viewer may not read', async () => {
    const { hm } = service({}, ['/customers'])
    const labels = await readLabels(hm, wanted([CUSTOMER], [record({ customer_id: id(1) })]), new Map(), never)
    expect(labelOf(labels, CUSTOMERS, id(1))).toEqual({ state: 'unavailable' })
  })

  it('does not read a target that is not a path of the service, and still answers', async () => {
    const { hm, urls } = service({})
    for (const href of ['//evil.test/customers', 'https://evil.test/customers', '/a/../b', '/a/%2e%2e/b', '/app/api/a/../b']) {
      const labels = await readLabels(hm, wanted([ref('c', href)], [record({ c: id(1) })]), new Map(), never)
      expect(labelOf(labels, href, id(1)), href).toEqual({ state: 'unavailable' })
    }
    expect(urls).toEqual([])
  })

  it('splits a target into reads of MAX_IDS ids', async () => {
    const names = Object.fromEntries(Array.from({ length: MAX_IDS + 1 }, (_, i) => [id(i + 1), `N${String(i + 1)}`]))
    const { hm, urls } = service({ '/customers': names })
    const docs = Array.from({ length: MAX_IDS + 1 }, (_, i) => record({ customer_id: id(i + 1) }))
    const labels = await readLabels(hm, wanted([CUSTOMER], docs), new Map(), never)
    expect(urls).toHaveLength(2)
    expect(labelOf(labels, CUSTOMERS, id(MAX_IDS + 1))).toEqual({ state: 'known', text: `N${String(MAX_IDS + 1)}` })
  })

  it('follows next: a record the viewer may read on the second page of the read keeps its name', async () => {
    const fields = [{ name: 'name', type: 'string', title: true }]
    const { transport, asked } = serve(({ path, query }) =>
      query.get('cursor') === '2'
        ? collectionOf(path, fields, [{ id: id(2), name: 'Grace' }]) // the service cut the first page by the size of the answer
        : collectionOf(path, fields, [{ id: id(1), name: 'Ada' }], `${path}?id_in=${id(1)},${id(2)}&limit=${String(MAX_IDS)}&cursor=2`),
    )
    const docs = [record({ customer_id: id(1) }), record({ customer_id: id(2) }), record({ customer_id: id(3) })]
    const labels = await readLabels(createHypermedia(transport), wanted([CUSTOMER], docs), new Map(), never)
    expect(labelOf(labels, CUSTOMERS, id(1))).toEqual({ state: 'known', text: 'Ada' })
    expect(labelOf(labels, CUSTOMERS, id(2))).toEqual({ state: 'known', text: 'Grace' })
    expect(labelOf(labels, CUSTOMERS, id(3))).toEqual({ state: 'unavailable' }) // after the last page, an id still missing is not readable
    expect(asked).toHaveLength(2)
  })

  it('follows next only up to MAX_PAGES_PER_READ pages for each read, then says "unavailable"', async () => {
    const fields = [{ name: 'name', type: 'string', title: true }]
    let n = 0
    const { transport, asked } = serve(({ path }) => {
      n += 1
      return collectionOf(path, fields, [{ id: id(100 + n), name: `N${String(n)}` }], `${path}?cursor=${String(n + 1)}`) // a service that never stops
    })
    const labels = await readLabels(createHypermedia(transport), wanted([CUSTOMER], [record({ customer_id: id(1) })]), new Map(), never)
    expect(asked).toHaveLength(MAX_PAGES_PER_READ)
    expect(labelOf(labels, CUSTOMERS, id(1))).toEqual({ state: 'unavailable' })
  })

  it('asks only for the ids it does not know', async () => {
    const { hm, urls } = service({ '/customers': { [id(1)]: 'Ada', [id(2)]: 'Grace' } })
    const first = await readLabels(hm, wanted([CUSTOMER], [record({ customer_id: id(1) })]), new Map(), never)
    const both = wanted([CUSTOMER], [record({ customer_id: id(1) }), record({ customer_id: id(2) })])
    await readLabels(hm, both, first, never)
    expect(urls).toHaveLength(2)
    expect(new URL(`http://x${urls[1] ?? ''}`).searchParams.get('id_in')).toBe(id(2))
    expect(await readLabels(hm, both, new Map([[CUSTOMERS, new Map([[id(1), 'Ada'], [id(2), undefined]])]]), never)).toEqual(new Map())
    expect(urls).toHaveLength(2)
  })
})

describe('useRefLabels', () => {
  function Probe({ docs }: { docs: readonly object[] }) {
    const labels = useRefLabels([CUSTOMER], docs)
    return (
      <ul>
        {docs.map((doc) => {
          const r = refOf(CUSTOMER, doc)
          const label = r === undefined ? undefined : labelOf(labels, r.href, r.id)
          return <li key={r?.id}>{label?.state === 'known' ? label.text : (label?.state ?? '')}</li>
        })}
      </ul>
    )
  }

  it('keeps the names of a page, so the next page asks only for the new ids', async () => {
    const { hm, urls } = service({ '/customers': { [id(1)]: 'Ada', [id(2)]: 'Grace' } })
    const page1 = [record({ customer_id: id(1) })]
    const view = render(
      <HypermediaContext value={hm}>
        <Probe docs={page1} />
      </HypermediaContext>,
    )
    expect(screen.getByRole('listitem').textContent).toBe('pending')
    await waitFor(() => {
      expect(screen.getByRole('listitem').textContent).toBe('Ada')
    })
    view.rerender(
      <HypermediaContext value={hm}>
        <Probe docs={[...page1, record({ customer_id: id(2) })]} />
      </HypermediaContext>,
    )
    await waitFor(() => {
      expect(screen.getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Ada', 'Grace'])
    })
    expect(urls).toHaveLength(2)
    expect(new URL(`http://x${urls[1] ?? ''}`).searchParams.get('id_in')).toBe(id(2))
  })
})
