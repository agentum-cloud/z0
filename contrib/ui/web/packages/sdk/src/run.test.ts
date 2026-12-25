// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, expectTypeOf, it } from 'vitest'
import {
  type Control,
  type WriteMethod,
  DraftChangedError,
  ForeignHrefError,
  HighImpactNotConfirmedError,
  MAX_PAGES,
  SentOnceError,
  UnsupportedMethodError,
  createHypermedia,
  createTransport,
  isWrite,
  newDraft,
  searchHref,
  wasNotDone,
} from './index.ts'
import { UUID_V4, replayFetch, urlOf } from './__fixtures__/replay.ts'

// What `run` and `list` hold the screens to: the SDK is the one chokepoint of every screen, an AI-written one included.

const BASE = 'http://app.test/app/api'
const VND = { 'Content-Type': 'application/vnd.z0+json' }

/** A service that answers every call with `answer(n)`, n counting from 1; `seen` holds what was sent. */
function service(answer: (n: number) => Response) {
  const seen: { url: string; init: RequestInit; headers: Headers }[] = []
  const fetch: typeof globalThis.fetch = (input, init = {}) => {
    seen.push({ url: urlOf(input), init, headers: new Headers(init.headers) })
    return Promise.resolve(answer(seen.length))
  }
  return { hm: createHypermedia(createTransport({ baseUrl: BASE, fetch })), seen }
}

const ok = () => new Response('{"_links":{"self":{"href":"/x"}}}', { status: 200, headers: VND })

describe('a high-impact control', () => {
  const pay: Control<WriteMethod> = { method: 'POST', href: '/orders/1/pay', type: 'application/json', high_impact: true }

  it('is refused until the person has confirmed it, before any call', async () => {
    const { hm, seen } = service(ok)
    await expect(hm.run(pay, {}, newDraft())).rejects.toBeInstanceOf(HighImpactNotConfirmedError)
    await expect(hm.run(pay, {}, newDraft(), { confirmed: false })).rejects.toBeInstanceOf(HighImpactNotConfirmedError)
    expect(seen).toHaveLength(0)
  })

  it('runs with confirmed: true, and a control that is not high impact needs no flag', async () => {
    const { hm, seen } = service(ok)
    expect((await hm.run(pay, {}, newDraft(), { confirmed: true })).ok).toBe(true)
    expect((await hm.run({ method: 'POST', href: '/orders/1/ship' }, undefined, newDraft())).ok).toBe(true)
    expect(seen).toHaveLength(2)
  })
})

describe('a control whose route takes no key', () => {
  it('is sent with none, not even one that the control lists', async () => {
    const { hm, seen } = service(() => new Response(null, { status: 204 }))
    const control: Control<WriteMethod> = { method: 'POST', href: '/users/1/reset_factors', idempotent: false, headers: { 'If-Match': '"1.z0"', 'Idempotency-Key': 'fixed' } }
    expect(await hm.run(control, undefined, newDraft())).toMatchObject({ ok: true, data: undefined })
    expect(seen[0]?.headers.has('Idempotency-Key')).toBe(false)
    expect(seen[0]?.headers.get('If-Match')).toBe('"1.z0"')
  })

  it('is sent once with a draft: no second try is safe, so another one is a draft of its own', async () => {
    const { hm, seen } = service(() => { throw new TypeError('Failed to fetch') })
    const control: Control<WriteMethod> = { method: 'POST', href: '/users/1/reset_factors', idempotent: false }
    const draft = newDraft()
    await expect(hm.run(control, undefined, draft)).rejects.toBeInstanceOf(TypeError)
    await expect(hm.run(control, undefined, draft)).rejects.toBeInstanceOf(SentOnceError)
    expect(seen).toHaveLength(1)
  })

  it('may be sent again with the same draft after a refusal, which did nothing, and not after an answer that says nothing of it, nor once it is done', async () => {
    const control: Control<WriteMethod> = { method: 'POST', href: '/users/1/reset_factors', idempotent: false }
    const answers = [401, 403, 409, 412, 503]
    const { hm, seen } = service((n) => new Response('{"code":"x"}', { status: answers[n - 1] ?? 500, headers: { 'Content-Type': 'application/problem+json' } }))
    const draft = newDraft()
    for (const status of answers) expect((await hm.run(control, undefined, draft)).status).toBe(status)
    await expect(hm.run(control, undefined, draft)).rejects.toBeInstanceOf(SentOnceError)
    expect(seen).toHaveLength(answers.length)
    // a 408, and a 4xx with no code of the service, are of something in front of it, which may have passed the request on
    const inFront: readonly (() => Response)[] = [
      () => new Response('{"code":"x"}', { status: 408, headers: { 'Content-Type': 'application/problem+json' } }),
      () => new Response('<h1>Bad Request</h1>', { status: 400, headers: { 'Content-Type': 'text/html' } }),
      () => new Response('{"error":"slow down"}', { status: 429, headers: { 'Content-Type': 'application/json' } }),
    ]
    for (const answer of inFront) {
      const proxy = service(answer)
      const lost = newDraft()
      const said = await proxy.hm.run(control, undefined, lost)
      expect(!said.ok && wasNotDone(said)).toBe(false)
      await expect(proxy.hm.run(control, undefined, lost)).rejects.toBeInstanceOf(SentOnceError)
    }
    const done = service(() => new Response(null, { status: 204 }))
    const once = newDraft()
    expect((await done.hm.run(control, undefined, once)).ok).toBe(true)
    await expect(done.hm.run(control, undefined, once)).rejects.toBeInstanceOf(SentOnceError)
  })
})

describe('what others have to approve', () => {
  it('is in the document and in the refusal, and a read that cites the request gives a control that is run as any other', async () => {
    const doc = { _links: { self: { href: '/orders/1' } }, _approvable: [{ name: 'approve', operation: 'approve_order' }, { name: 'settle', operation: 'settle_order', fields: [{ name: 'amount', type: 'int' }] }] }
    const control: Control<WriteMethod> = { method: 'POST', href: '/orders/1/approve', headers: { 'If-Match': '"1.z0"', 'Approval-Request': 'r1' } }
    const answers = [
      () => new Response(JSON.stringify(doc), { status: 200, headers: VND }),
      () => new Response(JSON.stringify({ _links: {}, _controls: { approve: control } }), { status: 200, headers: VND }),
      () => new Response('{"status":403,"code":"forbidden","row":"needs-a-vote","approvable":true}', { status: 403, headers: { 'Content-Type': 'application/problem+json' } }),
    ]
    const { hm, seen } = service((n) => answers[n - 1]?.() ?? new Response(null, { status: 500 }))
    const read = await hm.get('/orders/1')
    expect(read.ok && read.data._approvable?.map(({ name, operation, fields }) => [name, operation, fields?.length])).toEqual([['approve', 'approve_order', undefined], ['settle', 'settle_order', 1]])
    const cited = await hm.get('/orders/1', { approval: 'r1' })
    expect(seen.map((one) => one.headers.get('Approval-Request'))).toEqual([null, 'r1'])
    const approve = cited.ok ? cited.data._controls?.['approve'] : undefined
    if (approve === undefined || !isWrite(approve)) throw new Error('want the control')
    const refused = await hm.run(approve, undefined, newDraft())
    expect(seen[2]?.headers.get('Approval-Request')).toBe('r1')
    expect(!refused.ok && refused.problem.approvable).toBe(true)
  })
})

describe('a run that is refused before it is sent', () => {
  it('binds no draft: the right request afterwards is not a changed request', async () => {
    const { hm, seen } = service(ok)
    const draft = newDraft()
    await expect(hm.run({ method: 'POST', href: '//evil.test/x' }, { a: 1 }, draft)).rejects.toBeInstanceOf(ForeignHrefError)
    expect((await hm.run({ method: 'POST', href: '/orders' }, { a: 2 }, draft)).ok).toBe(true)
    expect(seen).toHaveLength(1)
  })

  it('binds no draft for a high-impact control that was not confirmed', async () => {
    const { hm, seen } = service(ok)
    const draft = newDraft()
    await expect(hm.run({ method: 'POST', href: '/orders/1/pay', high_impact: true }, { a: 1 }, draft)).rejects.toBeInstanceOf(HighImpactNotConfirmedError)
    expect((await hm.run({ method: 'POST', href: '/orders/1/pay', high_impact: true }, { a: 2 }, draft, { confirmed: true })).ok).toBe(true)
    expect(seen).toHaveLength(1)
  })
})

describe('the method of a control', () => {
  it('must be a write, checked at run time', async () => {
    const { hm, seen } = service(ok)
    for (const method of ['GET', 'TRACE', 'CONNECT', 'post', '']) {
      const loose = JSON.parse(JSON.stringify({ method, href: '/orders/1' })) as Control<WriteMethod> // a document the types did not see
      await expect(hm.run(loose, undefined, newDraft()), method).rejects.toBeInstanceOf(UnsupportedMethodError)
    }
    expect(seen).toHaveLength(0)
  })
})

describe('the headers of a control', () => {
  it('never replace the SDK\'s own Accept, Content-Type and Idempotency-Key, whatever their case', async () => {
    const { hm, seen } = service(ok)
    const control: Control<WriteMethod> = {
      method: 'PATCH',
      href: '/orders/1',
      type: 'application/merge-patch+json',
      headers: { 'If-Match': '"1.z0"', 'idempotency-key': 'fixed', Accept: 'text/plain', 'content-type': 'text/plain', 'X-Other': 'y' },
    }
    const draft = newDraft()
    await hm.run(control, { a: 1 }, draft)
    const h = seen[0]?.headers
    expect(h?.get('Idempotency-Key')).toBe(draft.key)
    expect(h?.get('Idempotency-Key')).toMatch(UUID_V4)
    expect(h?.get('Accept')).toBe('application/vnd.z0+json')
    expect(h?.get('Content-Type')).toBe('application/merge-patch+json')
    expect(h?.get('If-Match')).toBe('"1.z0"')
    expect(h?.get('X-Other')).toBe('y')
  })

  it('send no Content-Type with no body', async () => {
    const { hm, seen } = service(ok)
    await hm.run({ method: 'DELETE', href: '/orders/1', type: 'application/json', headers: { 'Content-Type': 'application/json' } }, undefined, newDraft())
    expect(seen[0]?.headers.get('Content-Type')).toBeNull()
  })
})

describe('a draft', () => {
  it('is the same request whatever the order its body was built in, and another one when the value differs', async () => {
    const { hm, seen } = service(ok)
    const post: Control<WriteMethod> = { method: 'POST', href: '/orders', type: 'application/json' }
    const draft = newDraft()
    await hm.run(post, { a: 1, b: { c: 1, d: [{ y: 1, x: 2 }] } }, draft)
    await hm.run(post, { b: { d: [{ x: 2, y: 1 }], c: 1 }, a: 1 }, draft)
    expect(seen).toHaveLength(2)
    expect(seen[1]?.headers.get('Idempotency-Key')).toBe(draft.key)
    await expect(hm.run(post, { a: 1, b: { c: 1, d: [{ y: 1, x: 3 }] } }, draft)).rejects.toBeInstanceOf(DraftChangedError)
    await expect(hm.run(post, { a: 1, b: { c: 1, d: [{ x: 2, y: 1 }, 5] } }, draft)).rejects.toBeInstanceOf(DraftChangedError)
    expect(seen).toHaveLength(2)
  })
})

describe('list', () => {
  const page = (next?: string) => new Response(JSON.stringify({ _links: next === undefined ? {} : { next: { href: next } }, _items: [{ _links: {} }] }), { status: 200, headers: VND })

  it('wants a whole number of pages from 1 to MAX_PAGES, before any call', async () => {
    const { hm, seen } = service(() => page())
    for (const pages of [0, -1, 1.5, Number.NaN, Number.POSITIVE_INFINITY, MAX_PAGES + 1]) {
      await expect(hm.list('/orders', { pages }), String(pages)).rejects.toBeInstanceOf(RangeError)
    }
    expect(seen).toHaveLength(0)
    expect((await hm.list('/orders', { pages: 1 })).ok).toBe(true)
    expect((await hm.list('/orders', { pages: MAX_PAGES })).ok).toBe(true)
  })

  it('stops when a next is one it has read, and says nothing is more', async () => {
    const { hm, seen } = service(() => page('/orders?cursor=a')) // every page points to the same next
    const r = await hm.list('/orders', { pages: MAX_PAGES })
    if (!r.ok) throw new Error('list failed')
    expect(seen).toHaveLength(2)
    expect(r.data.pages).toBe(2)
    expect(r.data.more).toBeUndefined()
    const self = service(() => page('/orders')) // a next that is the start
    const again = await self.hm.list('/orders', { pages: MAX_PAGES })
    expect(self.seen).toHaveLength(1)
    expect(again.ok && again.data.more).toBeUndefined()
  })
})

describe('a search control read from a document', () => {
  it('builds its address with no cast, and a write control is refused by the type', async () => {
    const replay = replayFetch(BASE, ['list-page-1'])
    const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch: replay.fetch }))
    const r = await hm.list('/orders?limit=2&sort=created_at', { pages: 1 })
    if (!r.ok) throw new Error('list failed')
    const search = r.data.controls.search
    if (search === undefined || isWrite(search)) throw new Error('want a search control')
    expectTypeOf(search).toEqualTypeOf<Control<'GET'>>()
    expect(searchHref(search, { status: 'new' })).toMatch(/^\/orders\?(.*&)?status=new(&.*)?$/)
    const same = r.data.controls.search
    if (same?.method === 'GET') expect(searchHref(same, {})).toBe('/orders') // a test of the method alone narrows too
    const create = r.data.controls.create
    if (create === undefined || !isWrite(create)) throw new Error('want a create control')
    expectTypeOf(create).toEqualTypeOf<Control<WriteMethod>>()
    // @ts-expect-error a write control is no search
    searchHref(create, {})
  })
})
