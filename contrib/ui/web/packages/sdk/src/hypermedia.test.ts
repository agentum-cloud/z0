// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, expectTypeOf, it } from 'vitest'
import { type Control, type WriteMethod, DraftChangedError, createHypermedia, createTransport, fieldProblems, isWrite, link, newDraft, pointer } from './index.ts'
import type { components } from './__fixtures__/api.d.ts'
import { UUID_V4, bodyOf, exchange, replayFetch, urlOf } from './__fixtures__/replay.ts'

type Order = components['schemas']['order']

const BASE = 'http://app.test/app/api'

function client(...names: string[]) {
  const replay = replayFetch(BASE, names)
  return { hm: createHypermedia(createTransport({ baseUrl: BASE, fetch: replay.fetch })), ...replay }
}

/** The recorded record's control of this name: the document the client would be holding. */
function controlOf(exchangeName: string, control: string): Control<WriteMethod> {
  const c = (bodyOf(exchangeName) as { _controls: Record<string, Control> })._controls[control]
  if (c === undefined || c.method === 'GET') throw new Error(`no write control ${control} in ${exchangeName}`)
  return c
}

describe('get and list', () => {
  it('follows next across the pages and sends every call under the base, same-origin', async () => {
    const { hm, seen } = client('list-page-1', 'list-page-2', 'list-page-3')
    const r = await hm.list<Order>('/orders?limit=2&sort=created_at')
    if (!r.ok) throw new Error('list failed')
    expect(r.data.items.map((o) => o.number)).toEqual(['SO-1', 'SO-2', 'SO-3', 'SO-4', 'SO-5'])
    expect(r.data.pages).toBe(3)
    expect(r.data.more).toBeUndefined()
    expect(r.data.controls.create?.method).toBe('POST')
    expect(r.data.fields.map((f) => f.name)).toContain('customer_id')
    expect(seen).toHaveLength(3)
    expect(seen.every((s) => s.headers.get('Accept') === 'application/vnd.z0+json')).toBe(true)
  })

  it('reads the null that an older service writes for a list of no fields as an empty list, and a null of a record as it is', async () => {
    const activate = { method: 'POST', href: '/keys/1/activate', type: 'application/json', fields: null }
    const key = { _links: { self: { href: '/keys/1' } }, _controls: { activate }, fields: null, data: { fields: null } }
    const page = { _links: { self: { href: '/keys' } }, _fields: null, _items: [{ ...key, _embedded: { twin: key } }], _controls: { create: { ...activate, href: '/keys' } } }
    const fetch: typeof globalThis.fetch = (input) => Promise.resolve(new Response(JSON.stringify(urlOf(input).endsWith('/keys') ? page : key), { headers: { 'Content-Type': 'application/vnd.z0+json' } }))
    const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch }))
    const list = await hm.list('/keys')
    if (!list.ok) throw new Error('list failed')
    const [item] = list.data.items
    expect([list.data.fields, list.data.controls.create?.fields, item?._controls?.activate?.fields, item?._embedded?.twin?._controls?.activate?.fields]).toEqual([[], [], [], []])
    expect(item).toMatchObject({ fields: null, data: { fields: null } })
    const record = await hm.get('/keys/1')
    expect(record.ok && record.data._controls?.activate?.fields).toEqual([])
  })

  it('stops at the page cap and says where it would go on', async () => {
    const { hm, seen } = client('list-page-1', 'list-page-2')
    const r = await hm.list<Order>('/orders?limit=2&sort=created_at', { pages: 2 })
    if (!r.ok) throw new Error('list failed')
    expect(r.data.items).toHaveLength(4)
    expect(r.data.more).toMatch(/^\/orders\?cursor=/)
    expect(seen).toHaveLength(2)
  })

  it('reads a record with the etag of its answer and its links', async () => {
    const { hm } = client('record')
    const r = await hm.get<Order>(exchange('record').request.path)
    if (!r.ok) throw new Error('get failed')
    expect(r.etag).toBe('"1.z0"')
    expect(r.data.number).toBe('SO-1')
    expect(link(r.data, 'collection')).toBe('/orders')
  })

  it('refuses an href that is not a path of the service, before any call', async () => {
    const { hm, seen } = client()
    await expect(hm.get('//evil.test/orders')).rejects.toThrow('not a path of this service')
    await expect(hm.get('https://evil.test/orders')).rejects.toThrow('not a path of this service')
    await expect(hm.get('orders')).rejects.toThrow('not a path of this service')
    expect(seen).toHaveLength(0)
  })

  it('draws no field a mask hides: it is absent, and its type says so', async () => {
    const { hm } = client('masked-record', 'masked-list')
    const one = await hm.get<Order>(exchange('masked-record').request.path)
    if (!one.ok) throw new Error('get failed')
    expect(one.data.number).toBe('SO-1')
    expect('total' in one.data).toBe(false)
    expect((one.data._fields ?? []).map((f) => f.name)).toContain('total') // _fields lists a masked field: names are schema text
    const many = await hm.list<Order>(exchange('masked-list').request.path, { pages: 1 })
    if (!many.ok) throw new Error('list failed')
    expect(many.data.items.every((o) => o.total === undefined && o.number !== undefined)).toBe(true)
    expectTypeOf<Order['total']>().toEqualTypeOf<number | undefined>()
    expectTypeOf<Order['status']>().toEqualTypeOf<'new' | 'paid' | 'shipped' | 'cancelled' | 'returned' | undefined>()
  })
})

// The documents of the same service behind http.StripPrefix("/app/api", ...): every href in them holds the prefix.
describe('a service under a prefix', () => {
  for (const origin of ['http://app.test', '']) {
    it(`is followed from its entry to a write, at the base "${origin}/app/api"`, async () => {
      const { fetch, seen } = replayFetch(origin, ['prefix-entry', 'prefix-list-page-1', 'prefix-list-page-2', 'prefix-patch-ok'])
      const hm = createHypermedia(createTransport({ baseUrl: `${origin}/app/api`, fetch }))
      const entry = await hm.get('/')
      if (!entry.ok) throw new Error('get failed')
      const items = entry.data._links.item as readonly { name: string; href: string }[]
      const orders = items.find((item) => item.name === 'order')?.href ?? ''
      expect(orders).toBe('/app/api/orders')
      const list = await hm.list<Order>(`${orders}?limit=4&sort=created_at`)
      if (!list.ok) throw new Error('list failed')
      expect(list.data.items.map((o) => o.number)).toEqual(['SO-1', 'SO-2', 'SO-3', 'SO-4', 'SO-5'])
      const patch = list.data.items[1]?._controls?.patch
      if (patch === undefined || !isWrite(patch)) throw new Error('no patch')
      const paid = await hm.run<Order>(patch, { status: 'paid', total: 25 }, newDraft())
      expect(paid.ok && paid.data?.status).toBe('paid')
      expect(seen).toHaveLength(4)
    })
  }
})

describe('run', () => {
  it('sends the control as given: its method, href and headers, the media type, the body and a key', async () => {
    const { hm, seen } = client('patch-ok')
    const r = await hm.run<Order>(controlOf('record', 'patch'), { status: 'paid', total: 15 }, newDraft())
    if (!r.ok) throw new Error('patch failed')
    expect(r.data?.status).toBe('paid')
    expect(r.etag).toBe('"2.z0"')
    expect(r.replayed).toBe(false)
    const h = seen[0]?.headers
    expect(h?.get('If-Match')).toBe('"1.z0"')
    expect(h?.get('Content-Type')).toBe('application/merge-patch+json')
    expect(h?.get('Idempotency-Key')).toMatch(UUID_V4)
  })

  it('sends a delete with no body and no content type', async () => {
    const fetch: typeof globalThis.fetch = (input, init) => {
      expect(urlOf(input)).toBe(BASE + '/orders/1')
      expect(init?.method).toBe('DELETE')
      expect(init?.body).toBeUndefined()
      const h = new Headers(init?.headers)
      expect(h.get('Content-Type')).toBeNull()
      expect(h.get('If-Match')).toBe('"3.z0"')
      return Promise.resolve(new Response('{"_links":{"self":{"href":"/orders/1"}}}', { status: 200, headers: { 'Content-Type': 'application/vnd.z0+json' } }))
    }
    const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch }))
    const r = await hm.run({ method: 'DELETE', href: '/orders/1', headers: { 'If-Match': '"3.z0"' } }, undefined, newDraft())
    expect(r.ok).toBe(true)
  })

  it('answers a stale version with a conflict, and the record is read again from its self', async () => {
    const { hm } = client('patch-412', 'record')
    const r = await hm.run(controlOf('record', 'patch'), { total: 16 }, newDraft())
    if (r.ok || r.kind !== 'conflict') throw new Error('want a conflict')
    expect(r.status).toBe(412)
    expect(r.problem.code).toBe('precondition_failed')
    const again = await hm.get<Order>(exchange('record').request.path)
    expect(again.ok).toBe(true)
  })

  it('gives the faults of a refused body by the pointer of their field', async () => {
    const { hm } = client('create-invalid')
    const create: Control<WriteMethod> = { method: 'POST', href: '/orders', type: 'application/json' }
    const r = await hm.run(create, exchange('create-invalid').request.body, newDraft())
    if (r.ok || r.kind !== 'problem') throw new Error('want a refusal')
    expect(r.problem.code).toBe('invalid_record')
    expect([...r.fields.keys()].sort()).toEqual([pointer('contact'), pointer('number'), pointer('status'), pointer('total')])
    expect(r.fields.get(pointer('total'))?.[0]?.code).toBe('too_small')
    expect(r.fields.get(pointer('number'))?.[0]?.code).toBe('required')
    expect(fieldProblems(r.problem).get('/contact')?.[0]?.code).toBe('wrong_type')
  })

  it('sends the same key on a resend of the draft and reads the replayed answer', async () => {
    const { hm, seen } = client('patch-ok', 'patch-replay')
    const patch = controlOf('record', 'patch')
    const draft = newDraft()
    const first = await hm.run<Order>(patch, { status: 'paid', total: 15 }, draft)
    const again = await hm.run<Order>(patch, { status: 'paid', total: 15 }, draft)
    if (!first.ok || !again.ok) throw new Error('patch failed')
    expect(first.replayed).toBe(false)
    expect(again.replayed).toBe(true)
    expect(seen[0]?.headers.get('Idempotency-Key')).toBe(draft.key)
    expect(seen[1]?.headers.get('Idempotency-Key')).toBe(draft.key)
    expect(newDraft().key).not.toBe(draft.key)
  })

  it('refuses a draft that is run with another request, before any call', async () => {
    const { hm, seen } = client('patch-ok')
    const patch = controlOf('record', 'patch')
    const draft = newDraft()
    await hm.run(patch, { status: 'paid', total: 15 }, draft)
    await expect(hm.run(patch, { status: 'shipped' }, draft)).rejects.toBeInstanceOf(DraftChangedError)
    expect(seen).toHaveLength(1)
  })

  it('reads a create: 201 with its Location, a path of the service', async () => {
    const { hm } = client('order-created')
    const body = exchange('order-created').request.body
    const r = await hm.run<Order>({ method: 'POST', href: '/orders', type: 'application/json' }, body, newDraft())
    if (!r.ok) throw new Error('create failed')
    expect(r.status).toBe(201)
    expect(r.location).toBe(`/orders/${r.data?.id ?? ''}`)
  })
})

describe('what a person must do about a 401', () => {
  it('tells no session from a step-up', async () => {
    const { hm } = client('no-token')
    const none = await hm.get('/orders')
    if (none.ok || none.kind !== 'unauthorized') throw new Error('want unauthorized')
    expect(none.challenge?.scheme).toBe('Bearer')
    expect(none.challenge?.params.resource_metadata).toMatch(/oauth-protected-resource$/)
  })

  it('reads a step-up from its challenge and its problem (RFC 9470)', async () => {
    // Not recorded: the example app has no route that asks for one; the answer is the one WriteStepUp of z0 gives.
    const mfa = 'http://schemas.openid.net/pape/policies/2007/06/multi-factor'
    const fetch: typeof globalThis.fetch = () =>
      Promise.resolve(
        new Response(JSON.stringify({ status: 401, title: 'Unauthorized', code: 'insufficient_user_authentication', acr_values: mfa, max_age: 600 }), {
          status: 401,
          headers: {
            'Content-Type': 'application/problem+json',
            'WWW-Authenticate': `Bearer error="insufficient_user_authentication", acr_values="${mfa}", max_age="600"`,
          },
        }),
      )
    const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch }))
    const r = await hm.run({ method: 'POST', href: '/keys' }, undefined, newDraft())
    if (r.ok || r.kind !== 'step-up') throw new Error('want a step-up')
    expect(r.maxAge).toBe(600)
    expect(r.acrValues).toBe(mfa)
    expect(r.challenge.params.error).toBe('insufficient_user_authentication')
  })

  it('reads a step-up from the challenge alone', async () => {
    const fetch: typeof globalThis.fetch = () =>
      Promise.resolve(new Response('', { status: 401, headers: { 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", max_age="0"' } }))
    const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch }))
    const r = await hm.get('/keys')
    if (r.ok || r.kind !== 'step-up') throw new Error('want a step-up')
    expect(r.maxAge).toBe(0)
    expect(r.problem.code).toBe('unreadable')
  })
})
