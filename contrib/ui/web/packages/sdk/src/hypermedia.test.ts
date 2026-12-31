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

describe('batch', () => {
  const control = { method: 'POST', href: '/batch', type: 'application/json' } as const
  const two = [{ resource: 'orders', op: 'create', body: { number: 'A' } }, { resource: 'orders', op: 'delete', id: '1', if_match: 2 }]
  const RESULTS = [{ op: 'create', status: 201, record: { number: 'A' } }, { op: 'delete', status: 200 }]

  function answering(status: number, body: object) {
    const sent: { body: unknown; headers: Headers }[] = []
    const fetch: typeof globalThis.fetch = (input, init) => {
      expect(urlOf(input)).toBe(`${BASE}/batch`)
      sent.push({ body: JSON.parse(typeof init?.body === 'string' ? init.body : 'null'), headers: new Headers(init?.headers) })
      return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': status < 400 ? 'application/json' : 'application/problem+json' } }))
    }
    return { hm: createHypermedia(createTransport({ baseUrl: BASE, fetch })), sent }
  }

  it('asks for a dry run with no key, and gives what each operation would answer', async () => {
    const { hm, sent } = answering(200, { dry_run: true, results: RESULTS })
    const asked = await hm.batch(control, two, { dry_run: true })
    expect(asked.ok && asked.data).toEqual(RESULTS)
    expect(sent[0]?.body).toEqual({ dry_run: true, operations: two })
    expect(sent[0]?.headers.has('Idempotency-Key')).toBe(false)
  })

  it('is done under the key of its draft, the same one for the same batch', async () => {
    const { hm, sent } = answering(200, { results: RESULTS })
    const draft = newDraft()
    expect((await hm.batch(control, two, { draft })).ok).toBe(true)
    expect((await hm.batch(control, two, { draft })).ok).toBe(true)
    expect(sent.map(({ body, headers }) => [body, headers.get('Idempotency-Key')])).toEqual([1, 2].map(() => [{ operations: two }, draft.key]))
    await expect(hm.batch(control, two.slice(1), { draft })).rejects.toThrow(DraftChangedError)
  })

  it('sends nothing without a dry run or a draft, whatever a program with no types gives', async () => {
    const { hm, sent } = answering(200, { results: RESULTS })
    const draft = newDraft()
    for (const options of [{}, { dry_run: false }, { dry_run: 'true' }, { dry_run: false, draft }, { dry_run: true, draft }]) {
      await expect(hm.batch(control, two, options as unknown as { dry_run: true }), JSON.stringify(options)).rejects.toThrow(TypeError)
    }
    expect(sent).toEqual([])
  })

  it('takes an answer for the batch that was done only when it says no other thing', async () => {
    for (const [dry_run, ok] of [[undefined, true], [false, true], [true, false], ['true', false], [1, false], [null, false]] as const) {
      const done = await answering(200, { ...(dry_run === undefined ? {} : { dry_run }), results: RESULTS }).hm.batch(control, two, { draft: newDraft() })
      expect(done.ok, String(dry_run)).toBe(ok)
    }
  })

  it('takes no answer for a dry run that does not say it was one, nor one that is not of these operations', async () => {
    const [created, removed] = RESULTS
    for (const body of [{ results: RESULTS }, { dry_run: true, results: [removed, created] }, { dry_run: true, results: [{ ...created, op: 'x' }, removed] }, { dry_run: true, results: [{ ...created, status: 422 }, removed] }, { dry_run: true, results: [created, { ...removed, status: 500 }] }, { dry_run: true, results: RESULTS.slice(1) }, { dry_run: true, results: [{ op: 'create' }, RESULTS[1]] }, { dry_run: true, results: [{ ...RESULTS[0], record: 'x' }, RESULTS[1]] }]) {
      const asked = await answering(200, body).hm.batch(control, two, { dry_run: true })
      expect(asked.ok ? 'taken' : asked.problem.code, JSON.stringify(body)).toBe('unreadable')
    }
  })

  it('keeps of a refusal which operation it is of and where in its body', async () => {
    const errors = [{ index: 0, status: 422, field: '/table/rows/0/when', code: 'unknown_path', detail: 'no such field' }]
    const asked = await answering(422, { status: 422, title: 'Unprocessable', code: 'hook_refused', errors }).hm.batch(control, two, { dry_run: true })
    expect(!asked.ok && asked.problem.errors).toEqual(errors)
    expect(!asked.ok && [...asked.fields.keys()]).toEqual(['/table/rows/0/when'])
  })
})

describe('the title of a row', () => {
  const step = { name: 'approve', sets: 'status', decision: 'who', row: 'over-500' }
  const reading = (status: number, body: object) => createHypermedia(createTransport({ baseUrl: BASE, fetch: () => Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': status < 400 ? 'application/vnd.z0+json' : 'application/problem+json' } })) })).get('/orders/1')

  it('stands beside its key in a problem, and is left out where it is no text', async () => {
    const problem = { status: 403, title: 'Forbidden', code: 'forbidden', decision: 'who', row: 'over-500' }
    const said = async (row_title?: unknown) => {
      const read = await reading(403, { ...problem, ...(row_title === undefined ? {} : { row_title }) })
      return read.ok ? undefined : [read.problem.row, read.problem.title, read.problem.row_title, 'row_title' in read.problem]
    }
    expect(await said('Hóa đơn trên 500 cần hai người')).toEqual(['over-500', 'Forbidden', 'Hóa đơn trên 500 cần hai người', true])
    expect(await said()).toEqual(['over-500', 'Forbidden', undefined, false])
    expect(await said({ a: 1 })).toEqual(['over-500', 'Forbidden', undefined, false])
  })

  it('stands beside it in a step of _refused, and a document with one that is no text is none', async () => {
    const read = await reading(200, { _links: {}, _refused: [{ ...step, row_title: 'Hai người' }, step] })
    expect(read.ok && read.data._refused?.map(({ row_title }) => row_title)).toEqual(['Hai người', undefined])
    const wrong = await reading(200, { _links: {}, _refused: [{ ...step, row_title: 7 }] })
    expect(!wrong.ok && wrong.problem.code).toBe('unreadable')
  })
})
