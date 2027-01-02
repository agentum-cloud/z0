// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The program of the README (client.ts and main.ts) against the installed package, in Node alone. scripts/headless.sh puts the files together,
// compiles them and runs this one. The answers are those recorded from the running orders example (src/__fixtures__/exchanges.json).
import assert from 'node:assert/strict'
import { execFile } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { type RequestListener, createServer } from 'node:http'
import type { AddressInfo } from 'node:net'
import { type TestContext, test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { promisify } from 'node:util'
import { type Doc, type Failure, type Result, ForeignHrefError } from '@agentum-cloud/z0-sdk'
import { type Order, change, connect, connectBrowser, explain, line, orderLines, orderNumber, putFirst, wouldApprove, wouldDo } from './client.js'

interface Exchange {
  readonly request: { readonly method: string; readonly path: string; readonly headers: Record<string, string>; readonly body?: unknown }
  readonly response: { readonly status: number; readonly headers: Record<string, string>; readonly body?: unknown }
}
const recorded = JSON.parse(readFileSync(new URL('../exchanges.json', import.meta.url), 'utf8')) as Record<string, Exchange>
function exchange(name: string): Exchange {
  const found = recorded[name]
  assert.ok(found, `no recorded exchange ${name}`)
  return found
}
const RECORD = exchange('record').request.path
const order = exchange('record').response.body as Doc<Order>
const TOKEN = 'secret-token'

function refused(result: Result<unknown>): Failure {
  assert.ok(!result.ok, 'the call was not refused')
  return result
}

test('an import of a file the package does not declare fails', async () => {
  const inner: string = '@agentum-cloud/z0-sdk/lib/transport.js'
  await assert.rejects(import(inner), { code: 'ERR_PACKAGE_PATH_NOT_EXPORTED' })
})

/** The client over a `fetch` that answers with these exchanges in order, each call checked against the request recorded with the answer. */
function replay(...names: string[]) {
  const base = 'http://orders.test/api'
  const sent: Request[] = []
  const send: typeof fetch = async (input) => {
    assert.ok(input instanceof Request)
    const name = names[sent.length]
    sent.push(input)
    assert.ok(name !== undefined, `an unexpected call: ${input.url}`)
    const { request, response } = exchange(name)
    assert.equal(`${input.method} ${input.url}`, `${request.method} ${base}${request.path}`)
    for (const [header, value] of Object.entries(request.headers)) {
      if (header !== 'Idempotency-Key') assert.equal(input.headers.get(header), value, header)
    }
    const text = await input.text()
    assert.deepEqual(text === '' ? undefined : JSON.parse(text), request.body)
    return new Response(JSON.stringify(response.body), { status: response.status, headers: response.headers })
  }
  return { ...connect(base, TOKEN, send), send, sent, base }
}

test('a read follows every page', async () => {
  const { z0, sent } = replay('list-page-1', 'list-page-2', 'list-page-3')
  assert.deepEqual(await orderLines(z0, exchange('list-page-1').request.path), ['SO-1: 10', 'SO-2: 20', 'SO-3: 30', 'SO-4: 40', 'SO-5: 50'])
  assert.equal(sent.length, 3)
})

test('a field this caller may not read is absent', async () => {
  const { z0 } = replay('masked-record')
  const masked = await z0.get<Order>(exchange('masked-record').request.path)
  assert.ok(masked.ok)
  assert.equal('total' in masked.data, false)
  assert.equal(line(masked.data), 'SO-1: (hidden)')
})

test('a control is run as the record gives it', async () => {
  const { z0, sent } = replay('patch-ok')
  const paid = await change(z0, order, { status: 'paid', total: 15 })
  assert.ok(paid.ok)
  assert.equal(paid.data?.status, 'paid')
  assert.equal(paid.replayed, false)
  assert.equal(sent.length, 1)
})

test('a change whose answer was lost is sent again with the same key', async () => {
  const { base, send, sent } = replay('patch-ok', 'patch-replay')
  const lossy: typeof fetch = async (input, init) => {
    const answer = await send(input, init)
    if (sent.length === 1) throw new TypeError('fetch failed')
    return answer
  }
  const paid = await change(connect(base, TOKEN, lossy).z0, order, { status: 'paid', total: 15 })
  assert.ok(paid.ok)
  assert.equal(paid.replayed, true)
  const keys = sent.map((request) => request.headers.get('Idempotency-Key'))
  assert.match(keys[0] ?? '', /^[0-9a-f-]{36}$/)
  assert.deepEqual(keys, [keys[0], keys[0]])
})

test('a batch is asked for with nothing kept, and a refusal names the operation and the place in it', async () => {
  const entry = { _links: {}, _controls: { batch: { method: 'POST', href: '/batch', type: 'application/json' } } }
  const operations = [{ resource: 'orders', op: 'create', body: { number: 'SO-9' } }]
  const asking = (status: number, answer: object) => {
    const sent: { body: unknown; key: string | null }[] = []
    const { z0 } = connect('https://orders.test/api', TOKEN, async (input) => {
      assert.ok(input instanceof Request)
      if (input.method === 'GET') return new Response(JSON.stringify(entry), { headers: { 'Content-Type': 'application/vnd.z0+json' } })
      sent.push({ body: await input.json(), key: input.headers.get('Idempotency-Key') })
      return new Response(JSON.stringify(answer), { status, headers: { 'Content-Type': status === 200 ? 'application/json' : 'application/problem+json' } })
    })
    return { z0, sent }
  }
  const done = asking(200, { dry_run: true, results: [{ op: 'create', status: 201, record: { number: 'SO-9' } }] })
  assert.deepEqual(await wouldDo(done.z0, operations), ['create: 201'])
  assert.deepEqual(done.sent, [{ body: { dry_run: true, operations }, key: null }])
  const no = asking(400, { status: 400, title: 'Bad Request', code: 'invalid_record', errors: [{ index: 0, field: '/total', code: 'required', detail: 'total is required' }] })
  assert.deepEqual(await wouldDo(no.z0, operations), ['operation 0, /total, required'])
  const denied = asking(403, { status: 403, title: 'Forbidden', code: 'forbidden', errors: [{ index: 0, status: 403, code: 'forbidden', detail: 'a policy refused the request' }] })
  assert.deepEqual(await wouldDo(denied.z0, operations), ['operation 0, forbidden'])
  // the batch may have been done: this is no answer to a dry run, and is never told as one with nothing wrong
  await assert.rejects(wouldDo(asking(200, { results: [{ op: 'create', status: 201 }] }).z0, operations), /unreadable/)
})

test('a rule is tried as somebody else, and what is missing is named', async () => {
  const rule = '/decisions/00000000-0000-4000-8000-000000000001'
  const sent: unknown[] = []
  const asking = (status: number, answer: object) => connect('https://orders.test/api', TOKEN, async (input) => {
    assert.ok(input instanceof Request)
    if (input.method === 'GET') return new Response(JSON.stringify({ _links: {}, _controls: { evaluate: { method: 'POST', href: `${rule}/evaluate`, type: 'application/json' } } }), { headers: { 'Content-Type': 'application/vnd.z0+json' } })
    sent.push(await input.json())
    return new Response(JSON.stringify(answer), { status, headers: { 'Content-Type': status === 200 ? 'application/json' : 'application/problem+json' } })
  }).z0
  const table = { rows: [] }
  assert.equal(await wouldApprove(asking(200, { effect: 'deny', row: 'default', fields: [] }), rule, table, 'i1', 'bob'), 'deny: default')
  assert.deepEqual(sent, [{ table, action: 'approve', record_id: 'i1', facts: { '$actor.id': 'bob', '$actor.owner': false, '$request.kind': 'person' } }])
  assert.equal(await wouldApprove(asking(422, { status: 422, title: 'Refused', code: 'not_shown', detail: 'd', field: '/rows/0/when' }), rule, table, 'i1', 'bob'), 'not_shown /rows/0/when')
  const missing = { status: 400, title: 'Bad Request', code: 'invalid_body', detail: 'd', errors: [{ field: '/facts/$request.token', code: 'required', detail: 'd' }] }
  assert.equal(await wouldApprove(asking(400, missing), rule, table, 'i1', 'bob'), 'invalid_body /facts/$request.token')
})

test('a case is put before the others of a branch, and each condition is written anew', () => {
  const [big, web, old] = [{ field: '$input.amount', gt: 1000 }, { field: '$input.channel', eq: 'web' }, { field: '$input.age', gt: 30 }]
  const steps = [{ stepId: 'look', when: big, delay: '1h' }, { stepId: 'hold', when: { all: [{ not: big }, web] }, delay: '2h' }, { stepId: 'pay', when: { all: [{ not: big }, { not: web }] }, delay: '3h' }]
  assert.deepEqual(putFirst(steps, old, { stepId: 'drop', delay: '4h' })?.map((step) => step.when),
    [old, { all: [{ not: old }, big] }, { all: [{ not: old }, { not: big }, web] }, { all: [{ not: old }, { not: big }, { not: web }] }])
})

test('a stale version is a conflict', async () => {
  const { z0 } = replay('patch-412')
  const stale = refused(await change(z0, order, { total: 16 }))
  assert.equal(stale.kind, 'conflict')
  assert.match(explain(stale), /read it again/)
})

test('a 401 is a result, and no second call is made without the token', async () => {
  const { z0, sent } = replay('no-token')
  assert.equal(refused(await z0.get('/orders')).kind, 'unauthorized')
  assert.equal(sent.length, 1)
})

test('a link to another place is refused before any call', async () => {
  const { z0, sent } = replay()
  for (const href of ['https://evil.test/orders', '//evil.test/orders']) await assert.rejects(z0.get(href), ForeignHrefError)
  assert.equal(sent.length, 0)
})

/** A server on this machine; `seen` has a line for each request that reached it. */
async function serve(t: TestContext, answer: RequestListener) {
  const seen: string[] = []
  const server = createServer((request, response) => {
    seen.push(`${request.method} ${request.url} ${request.headers.authorization ?? 'no credential'}`)
    answer(request, response)
  })
  await new Promise<void>((listening) => server.listen(0, '127.0.0.1', listening))
  t.after(() => server.close())
  return { seen, url: `http://127.0.0.1:${(server.address() as AddressInfo).port}` }
}

test('a browser session uses its prefix exactly once and both clients preserve the sign-in outcome', async () => {
  const prefix = '/workspace/app/api'
  const base = 'https://orders.test' + prefix
  const challenge = 'Bearer error="insufficient_user_authentication", acr_values="mfa", max_age="0"'
  let calls = 0
  let signIns = 0
  const { z0, api } = connectBrowser(base, () => { signIns++ }, async (input, init) => {
    const request = new Request(input, init)
    assert.equal(request.url, base + RECORD)
    assert.equal(request.credentials, 'same-origin')
    assert.equal(request.redirect, 'manual')
    assert.equal(request.headers.has('Authorization'), false)
    calls++
    if (calls <= 2) return new Response(null, { status: 401, headers: { 'WWW-Authenticate': challenge } })
    const { body, status, headers } = exchange('no-token').response
    return new Response(JSON.stringify(body), { status, headers })
  })
  const read = () => api.GET('/orders/{id}', { params: { path: { id: order.id } } })
  const step = refused(await z0.get(prefix + RECORD))
  assert.equal(step.kind, 'step-up')
  assert.equal(explain(step), 'sign in again · mfa · maximum age 0 seconds')
  const typed = await read()
  assert.equal(typed.response.headers.get('WWW-Authenticate'), challenge)
  assert.equal(typed.error?.code, 'unreadable')
  assert.equal(signIns, 0)
  assert.equal(refused(await z0.get(RECORD)).kind, 'unauthorized')
  assert.equal(signIns, 1)
  assert.equal((await read()).response.status, 401)
  assert.equal(signIns, 2)
  assert.equal(calls, 4)
})

test('two simultaneous sessions keep their API tokens separate under a prefix', async (t) => {
  const prefix = '/workspace/api'
  const server = await serve(t, (request, response) => {
    assert.equal(request.url, prefix + RECORD)
    assert.equal(request.headers.cookie, undefined)
    const { status, headers, body } = exchange('record').response
    response.writeHead(status, headers).end(JSON.stringify({ ...body as object, number: request.headers.authorization === 'Bearer first' ? 'A' : 'B' }))
  })
  const session = (token: string) => connect(server.url + prefix, token, (input, init) => {
    assert.ok(input instanceof Request)
    assert.equal(input.credentials, 'omit')
    assert.equal(input.headers.get('Authorization'), 'Bearer ' + token)
    return fetch(input, init)
  })
  const first = session('first')
  const second = session('second')
  const number = async (client: typeof first) => {
    const result = await client.z0.get<Order>(RECORD)
    assert.ok(result.ok)
    return result.data.number
  }
  assert.deepEqual(await Promise.all([number(first), orderNumber(second.api, order.id), number(second), orderNumber(first.api, order.id)]), ['A', 'B', 'B', 'A'])
  assert.equal(server.seen.length, 4)
})

test('a lost response to an unkeyed control never causes a second submission', async () => {
  let sent = 0
  const client = connect('https://orders.test/api', TOKEN, async () => {
    sent++
    throw new TypeError('lost response')
  })
  const patch = { method: 'PATCH', href: RECORD, type: 'application/merge-patch+json', idempotent: false } as const
  await assert.rejects(change(client.z0, { ...order, _controls: { patch } }, { total: 2 }), /lost response/)
  assert.equal(sent, 1)
})

test('a client that holds a token, against a server', async (t) => {
  const elsewhere = await serve(t, (_request, response) => response.end('{"_links":{}}'))
  const forbidden = { status: 403, headers: { 'Content-Type': 'application/problem+json' }, body: { code: 'forbidden', status: 403, title: 'Forbidden' } }
  const moved = { status: 307, headers: { Location: `${elsewhere.url}/orders` } }
  const answers: Record<string, Exchange['response']> = {
    'GET /api/orders': exchange('list-page-3').response,
    [`GET /api${RECORD}`]: exchange('record').response,
    [`PATCH /api${RECORD}`]: exchange('patch-412').response,
    'GET /api/forbidden': forbidden,
    'GET /api/moved': moved,
    'PATCH /api/moved': moved,
  }
  const service = await serve(t, (request, response) => {
    const known = request.headers.authorization === `Bearer ${TOKEN}`
    const { status, headers, body } = known ? (answers[`${request.method} ${request.url}`] ?? forbidden) : exchange('no-token').response
    response.writeHead(status, headers).end(JSON.stringify(body))
  })
  const base = `${service.url}/api`
  const { z0, api } = connect(base, TOKEN)
  const since = async (call: () => Promise<unknown>) => {
    const before = service.seen.length
    await call()
    return service.seen.slice(before)
  }

  await t.test('the token reaches the server, from both clients', async () => {
    assert.deepEqual(await since(async () => assert.equal((await z0.get(RECORD)).ok, true)), [`GET /api${RECORD} Bearer ${TOKEN}`])
    assert.deepEqual(await since(async () => assert.equal(await orderNumber(api, order.id), 'SO-1')), [`GET /api${RECORD} Bearer ${TOKEN}`])
  })

  await t.test('a link to another origin is refused before any request', async () => {
    const calls = await since(async () => {
      for (const href of [`${elsewhere.url}/orders`, `${elsewhere.url.slice('http:'.length)}/orders`]) await assert.rejects(z0.get(href), ForeignHrefError)
    })
    assert.deepEqual(calls, [])
    assert.deepEqual(elsewhere.seen, [])
  })

  await t.test('a 307 is not followed, by a read or a write', async () => {
    const calls = await since(async () => {
      assert.equal(refused(await z0.get('/moved')).kind, 'unauthorized')
      const patch = { method: 'PATCH', href: '/moved', type: 'application/merge-patch+json' } as const
      assert.equal(refused(await change(z0, { ...order, _controls: { patch } }, { total: 1 })).kind, 'unauthorized')
    })
    assert.equal(calls.length, 2)
    assert.deepEqual(elsewhere.seen, [])
  })

  await t.test('a refused token is a 401, with no second request', async () => {
    const calls = await since(async () => {
      assert.equal(refused(await connect(base, 'expired').z0.get(RECORD)).kind, 'unauthorized')
    })
    assert.deepEqual(calls, [`GET /api${RECORD} Bearer expired`])
  })

  await t.test('a 403 and a 412 are results of their kind', async () => {
    const denied = refused(await z0.get('/forbidden'))
    assert.equal(denied.kind, 'problem')
    assert.equal(explain(denied), 'forbidden Forbidden')
    assert.equal(refused(await change(z0, order, { total: 16 })).kind, 'conflict')
  })

  await t.test('the program runs', async () => {
    const env = { ...process.env, Z0_URL: base, Z0_TOKEN: TOKEN }
    const { stdout } = await promisify(execFile)(process.execPath, [fileURLToPath(new URL('main.js', import.meta.url))], { env })
    assert.equal(stdout, 'SO-5: 50\n')
  })
})
