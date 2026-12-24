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
import { type Order, change, connect, explain, line, orderLines, orderNumber } from './client.js'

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
