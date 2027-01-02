// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import type { paths } from './__fixtures__/api.d.ts'
import { KNOWN_CODES, KNOWN_FIELD_CODES, createApiClient, createHypermedia, createTransport, fieldProblems, newDraft, pointer } from './index.ts'

// What the SDK does with an answer that is not what the server's documents promise (a gateway, a proxy, a bug): a value, never a throw.

const BASE = 'http://app.test/app/api'

function hypermedia(answer: () => Response) {
  return createHypermedia(createTransport({ baseUrl: BASE, fetch: () => Promise.resolve(answer()) }))
}

function problem(body: unknown, init: { status?: number; headers?: Record<string, string> } = {}): Response {
  const { status = 400, headers = {} } = init
  return new Response(JSON.stringify(body), { status, statusText: 'Reason', headers: { 'Content-Type': 'application/problem+json', ...headers } })
}

describe('a problem document that does not keep its promises', () => {
  const bad: [string, unknown][] = [
    ['null in errors', [null]],
    ['a number', 5],
    ['the map form of ASP.NET', { total: ['too small'] }],
    ['a string', 'x'],
    ['an array of arrays', [[1]]],
    ['an entry with no code', [{ field: '/a', detail: 'd' }]],
  ]
  for (const [name, errors] of bad) {
    it(`drops errors that are ${name}`, async () => {
      const hm = hypermedia(() => problem({ code: 'invalid_record', status: 400, title: 'T', errors }))
      const r = await hm.get('/orders')
      if (r.ok) throw new Error('want a refusal')
      expect(r.kind).toBe('problem')
      expect(r.problem.code).toBe('invalid_record')
      expect(r.fields.size).toBe(0)
      expect(r.problem.errors ?? []).toEqual([])
    })
  }

  it('keeps the entries that are faults and drops the others', async () => {
    const errors = [null, { code: 'required', detail: 'd', field: '/a' }, { code: 'too_small', detail: 'd', field: 7 }, { code: 'x', detail: 3, index: 'two', status: 'no' }]
    const r = await hypermedia(() => problem({ code: 'invalid_record', status: 400, title: 'T', errors })).get('/orders')
    if (r.ok) throw new Error('want a refusal')
    expect(r.problem.errors).toEqual([{ code: 'required', detail: 'd', field: '/a' }, { code: 'too_small', detail: 'd' }, { code: 'x', detail: '' }])
    expect([...r.fields.keys()]).toEqual(['/a'])
  })

  it('takes status and title from the response when the body gives other types', async () => {
    const r = await hypermedia(() => problem({ code: 'forbidden', status: 'evil', title: 7, detail: 9, scope: ['a'] })).get('/orders')
    if (r.ok) throw new Error('want a refusal')
    expect(r.problem).toEqual({ code: 'forbidden', status: 400, title: 'Reason' })
  })

  it('reads several faults on one field', async () => {
    const errors = [
      { code: 'too_small', detail: 'a', field: '/total' },
      { code: 'wrong_type', detail: 'b', field: '/total' },
    ]
    const r = await hypermedia(() => problem({ code: 'invalid_record', status: 400, title: 'T', errors })).get('/orders')
    if (r.ok) throw new Error('want a refusal')
    expect(r.fields.get('/total')?.map((e) => e.code)).toEqual(['too_small', 'wrong_type'])
    expect(fieldProblems(r.problem).get('/total')).toHaveLength(2)
  })

  it('is unreadable when it is not JSON, or has no string code', async () => {
    for (const body of ['<html>', '[]', 'null', '{"code":5}']) {
      const r = await hypermedia(() => new Response(body, { status: 502, statusText: 'Bad Gateway', headers: { 'Content-Type': 'application/json' } })).get('/orders')
      if (r.ok) throw new Error('want a refusal')
      expect(r.problem).toEqual({ code: 'unreadable', status: 502, title: 'Bad Gateway' })
    }
  })

  it('keeps a code the SDK has never heard of', async () => {
    const r = await hypermedia(() => problem({ code: 'from_a_module', status: 400, title: 'T' })).get('/orders')
    if (r.ok) throw new Error('want a refusal')
    expect(r.problem.code).toBe('from_a_module')
  })
})

describe('a pointer', () => {
  it('escapes ~ and / (RFC 6901)', () => {
    expect(pointer('a/b', 'c~d')).toBe('/a~1b/c~0d')
    expect(pointer('~1')).toBe('/~01')
    expect(pointer()).toBe('')
  })
})

describe('a success that is not a document', () => {
  const answers: [string, string][] = [
    ['an empty body', ''],
    ['null', 'null'],
    ['an array', '[]'],
    ['a string', '"x"'],
    ['no links', '{"_items":[]}'],
    ['links that are not an object', '{"_links":[],"_items":[]}'],
    ['not JSON', '<html>'],
  ]
  const json = { 'Content-Type': 'application/vnd.z0+json' }
  for (const [name, body] of answers) {
    it(`is unreadable for a get: ${name}`, async () => {
      const r = await hypermedia(() => new Response(body, { status: 200, headers: json })).get('/orders')
      if (r.ok) throw new Error('want a failure')
      expect(r.kind).toBe('problem')
      expect(r.problem.code).toBe('unreadable')
    })
  }
  const pages: [string, string][] = [...answers, ['no items', '{"_links":{}}'], ['items that are no array', '{"_links":{},"_items":{}}']]
  for (const [name, body] of pages) {
    it(`is unreadable for a list: ${name}`, async () => {
      const r = await hypermedia(() => new Response(body, { status: 200, headers: json })).list('/orders')
      if (r.ok) throw new Error('want a failure')
      expect(r.kind).toBe('problem')
      expect(r.problem.code).toBe('unreadable')
    })
  }

  it('is unreadable when a later page is the fault, never a throw', async () => {
    const answer = [{ _links: { next: { href: '/orders?cursor=b' } }, _items: [] }, { _links: {} }]
    const hm = hypermedia(() => new Response(JSON.stringify(answer.shift()), { status: 200, headers: json }))
    const r = await hm.list('/orders')
    expect(!r.ok && r.problem.code).toBe('unreadable')
  })

  it('is an empty answer of a write, typed as such', async () => {
    const r = await hypermedia(() => new Response(null, { status: 204 })).run({ method: 'DELETE', href: '/orders/1' }, undefined, newDraft())
    if (!r.ok) throw new Error('want a success')
    expect(r.status).toBe(204)
    expect(r.data).toBeUndefined()
  })
})

describe('a document whose links, fields or controls are not what they promise', () => {
  const json = { 'Content-Type': 'application/vnd.z0+json' }
  const bad: [string, string][] = [
    ['a null link', '{"_links":{"next":null}}'],
    ['a link that is a string', '{"_links":{"next":"/a"}}'],
    ['a link whose href is a number', '{"_links":{"next":{"href":5}}}'],
    ['a list of links with a bad one', '{"_links":{"item":[{"href":"/a"},null]}}'],
    ['a null field', '{"_links":{},"_fields":[null]}'],
    ['a field with no type', '{"_links":{},"_fields":[{"name":"a"}]}'],
    ['a null control', '{"_links":{},"_controls":{"create":null}}'],
    ['a control with no method', '{"_links":{},"_controls":{"create":{"href":"/a"}}}'],
    ['a control with no href', '{"_links":{},"_controls":{"create":{"method":"POST"}}}'],
    ['a control whose fields are not fields', '{"_links":{},"_controls":{"search":{"method":"GET","href":"/a","fields":[5]}}}'],
    ['what waits for others with no operation', '{"_links":{},"_approvable":[{"name":"approve"}]}'],
    ['a refused step with no name', '{"_links":{},"_refused":[{"sets":"status","decision":"orders","row":"not-by-who-wrote-it"}]}'],
    ['a refused step with no row', '{"_links":{},"_refused":[{"name":"approve","sets":"status"}]}'],
    ['a refused step in no list', '{"_links":{},"_refused":{"name":"approve"}}'],
    ['what waits for others in no list', '{"_links":{},"_approvable":{"name":"approve","operation":"approve_order"}}'],
    ['an embedded record that is no document','{"_links":{},"_embedded":{"lines":{}}}'],
  ]
  for (const [name, body] of bad) {
    it(`is unreadable for a get: ${name}`, async () => {
      const r = await hypermedia(() => new Response(body, { status: 200, headers: json })).get('/orders/1')
      expect(!r.ok && r.problem.code).toBe('unreadable')
    })
  }
  const pages: [string, string][] = [
    ...bad.map(([name, body]): [string, string] => [name, JSON.stringify({ ...(JSON.parse(body) as object), _items: [] })]),
    ['an item with no links', '{"_links":{},"_items":[{}]}'],
    ['an item that is a bad document', '{"_links":{},"_items":[{"_links":{"self":null}}]}'],
  ]
  for (const [name, body] of pages) {
    it(`is unreadable for a list: ${name}`, async () => {
      const r = await hypermedia(() => new Response(body, { status: 200, headers: json })).list('/orders')
      expect(!r.ok && r.problem.code).toBe('unreadable')
    })
  }

  it('reads a document whose links, fields and controls are well formed', async () => {
    const body = '{"_links":{"self":{"href":"/a"},"item":[{"href":"/a/1"}]},"_fields":[{"name":"a","type":"string"}],"_controls":{"create":{"method":"POST","href":"/a"}},"_items":[{"_links":{}}]}'
    const r = await hypermedia(() => new Response(body, { status: 200, headers: json })).list('/a')
    expect(r.ok).toBe(true)
  })
})

describe('a login page and a redirect', () => {
  it('are a 401 for the person, not a problem or a document', async () => {
    const page = await hypermedia(() => new Response('<html>log in</html>', { status: 200, headers: { 'Content-Type': 'text/html; charset=utf-8' } })).get('/orders')
    expect(!page.ok && page.kind).toBe('unauthorized')
    const moved = await hypermedia(() => new Response(null, { status: 302, headers: { Location: 'https://idp.test/login' } })).get('/orders')
    expect(!moved.ok && moved.kind).toBe('unauthorized')
    const opaque = new Response(null, { status: 200 })
    Object.defineProperty(opaque, 'type', { value: 'opaqueredirect' }) // what a browser gives for redirect: 'manual'
    const hidden = await hypermedia(() => opaque).get('/orders')
    expect(!hidden.ok && hidden.kind).toBe('unauthorized')
  })

  it('are the same 401 for the typed client: a problem the caller reads, never a throw or an empty error', async () => {
    const opaque = new Response(null, { status: 200 })
    Object.defineProperty(opaque, 'type', { value: 'opaqueredirect' })
    const answers = [
      new Response('<html>log in</html>', { status: 200, headers: { 'Content-Type': 'text/html; charset=utf-8' } }),
      new Response(null, { status: 307, headers: { Location: 'https://idp.test/login' } }),
      opaque,
    ]
    for (const answer of answers) {
      const api = createApiClient<paths>(createTransport({ baseUrl: BASE, fetch: () => Promise.resolve(answer) }))
      const r = await api.GET('/orders/{id}', { params: { path: { id: 'x' } } })
      expect(r.response.status).toBe(401)
      expect(r.data).toBeUndefined()
      expect(r.error).toMatchObject({ code: 'unreadable', status: 401 })
    }
  })

  it('leave an answer of the service alone for the typed client', async () => {
    const answer = () => Promise.resolve(new Response('{"code":"not_found","status":404,"title":"Not Found"}', { status: 404, headers: { 'Content-Type': 'application/problem+json' } }))
    const r = await createApiClient<paths>(createTransport({ baseUrl: BASE, fetch: answer })).GET('/orders/{id}', { params: { path: { id: 'x' } } })
    expect(r.response.status).toBe(404)
    expect(r.error).toMatchObject({ code: 'not_found' })
  })

  it('are never followed: every call asks for redirect manual and the session cookie of its own origin', async () => {
    const seen: RequestInit[] = []
    const fetch: typeof globalThis.fetch = (_input, init) => {
      seen.push(init ?? {})
      return Promise.resolve(new Response('{"_links":{}}', { status: 200 }))
    }
    const transport = createTransport({ baseUrl: BASE, fetch })
    await createHypermedia(transport).get('/orders')
    await createHypermedia(transport).run({ method: 'POST', href: '/orders' }, {}, newDraft())
    await createApiClient<paths>(transport).GET('/orders/{id}', { params: { path: { id: 'x' } } })
    expect(seen).toHaveLength(3)
    for (const init of seen) {
      expect(init.redirect).toBe('manual')
      expect(init.credentials).toBe('same-origin')
    }
  })
})

describe('what a person must do about a 401', () => {
  function unauthorized(challenge: string | undefined, body?: unknown) {
    const headers: Record<string, string> = challenge === undefined ? {} : { 'WWW-Authenticate': challenge }
    return hypermedia(() => (body === undefined ? new Response('', { status: 401, headers }) : problem(body, { status: 401, headers }))).get('/keys')
  }
  const stepUp = 'error="insufficient_user_authentication"'

  it('reads a step-up from the problem code alone', async () => {
    const r = await unauthorized(undefined, { code: 'insufficient_user_authentication', status: 401, title: 'T', acr_values: 'mfa', max_age: 300 })
    if (r.ok || r.kind !== 'step-up') throw new Error('want a step-up')
    expect(r.acrValues).toBe('mfa')
    expect(r.maxAge).toBe(300)
    expect(r.challenge).toEqual({ scheme: 'Bearer', params: {} })
  })

  it('accepts a max_age that is a non-negative integer, and nothing else', async () => {
    for (const [given, want] of [['0', 0], ['600', 600], ['-5', undefined], ['1e400', undefined], ['', undefined], ['1.5', undefined], ['99999999999999999999', undefined], ['abc', undefined]] as const) {
      const r = await unauthorized(`Bearer ${stepUp}, max_age="${given}"`)
      if (r.ok || r.kind !== 'step-up') throw new Error('want a step-up')
      expect(r.maxAge, given).toBe(want)
    }
    for (const [given, want] of [[600, 600], ['600', 600], [-1, undefined], [1.5, undefined], [Number.POSITIVE_INFINITY, undefined], [null, undefined], ['x', undefined]] as const) {
      const r = await unauthorized(undefined, { code: 'insufficient_user_authentication', status: 401, title: 'T', max_age: given })
      if (r.ok || r.kind !== 'step-up') throw new Error('want a step-up')
      expect(r.maxAge, String(given)).toBe(want)
    }
  })

  it('takes a step-up from a Bearer challenge only', async () => {
    const basic = await unauthorized(`Basic ${stepUp}`)
    expect(!basic.ok && basic.kind).toBe('unauthorized')
    const lower = await unauthorized(`bearer ${stepUp}`)
    expect(!lower.ok && lower.kind).toBe('step-up')
  })
})

describe('the known codes', () => {
  const openapi = JSON.parse(readFileSync(new URL('__fixtures__/openapi.json', import.meta.url), 'utf8')) as {
    components: { schemas: { problem: { properties: { code: { enum: string[] }; errors: { items: { properties: { code: { enum: string[] } } } } } } } }
  }
  const schema = openapi.components.schemas.problem.properties
  it('are those of the OpenAPI document, as a hint only', () => {
    expect([...KNOWN_CODES].sort()).toEqual([...schema.code.enum].sort())
    expect([...KNOWN_FIELD_CODES].sort()).toEqual([...schema.errors.items.properties.code.enum].sort())
  })
})

it('reads the offered requirements at the deployment prefix without a write or a key', async () => {
  const href = '/app/api/flow_versions/one/requirements'
  const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch: (input, init) => {
    expect(input instanceof Request ? input.url : input.toString()).toBe('http://app.test' + href)
    expect(init?.method).toBe('POST')
    expect(new Headers(init?.headers).has('Idempotency-Key')).toBe(false)
    expect(init?.body).toBe('{}')
    return Promise.resolve(Response.json({ requirements: [] }))
  } }))
  expect((await hm.requirements({ href, method: 'POST' })).ok).toBe(true)
})

it('PreviewLateReply checks the version, endpoint, signal and absence of effects', async () => {
  const href = '/app/api/flow_versions/one/preview'
  const control = { href, method: 'POST' } as const
  const input = { record: { amount: 12 } }
  const { signal } = new AbortController()
  const reply = { version_id: 'one', at: '2026-01-01T00:00:00Z', effects_sent: 0, trigger: 'assumed', complete: false, steps: [{ step_id: 'fee', status: 'computed', outputs: { total: 20 } }] }
  const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch: (target, init) => {
    expect(target instanceof Request ? target.url : target.toString()).toBe('http://app.test' + href)
    expect(init?.method).toBe('POST')
    expect(init?.body).toBe(JSON.stringify(input))
    expect(init?.signal).toBe(signal)
    expect(new Headers(init?.headers).has('Idempotency-Key')).toBe(false)
    return Promise.resolve(Response.json(reply))
  } }))
  expect((await hm.previewFlow(control, input, { signal })).ok).toBe(true)
  for (const bad of [{ version_id: 'two' }, { effects_sent: 1 }, { steps: [null] }, { steps: [{ step_id: 'x', status: 'would_call' }] }]) {
    expect((await hypermedia(() => Response.json({ ...reply, ...bad })).previewFlow(control, input)).ok).toBe(false)
  }
  await expect(hm.previewFlow({ ...control, href: '/app/api/flow_runs' }, input)).rejects.toThrow()
  await expect(hm.previewFlow({ ...control, high_impact: true }, input)).rejects.toThrow()
})

it('reads skipped starts through the offered control without a write key', async () => {
  const href = '/app/api/flow_versions/one/skips'
  const input = { record_id: 'id' }
  const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch: (url, init) => {
    expect(url instanceof Request ? url.url : url.toString()).toBe('http://app.test' + href)
    expect(init?.method).toBe('POST')
    expect(new Headers(init?.headers).has('Idempotency-Key')).toBe(false)
    expect(init?.body).toBe(JSON.stringify(input))
    return Promise.resolve(Response.json({ items: [{ at: '2026-12-01T10:00:00Z', reason: 'unread' }, { at: '2026-12-01T09:00:00Z', reason: 'not_matched' }] }))
  } }))
  expect((await hm.flowSkips({ href, method: 'POST' }, input)).ok).toBe(true)
  await expect(hm.flowSkips({ href: '/flows', method: 'POST' }, input)).rejects.toThrow()
})
