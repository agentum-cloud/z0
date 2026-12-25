// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs'
import openapiTS, { COMMENT_HEADER, astToString } from 'openapi-typescript'
import { describe, expect, expectTypeOf, it, vi } from 'vitest'
import { ForeignHrefError, createApiClient, createTransport, parseChallenge, searchHref } from './index.ts'
import type { components, paths } from './__fixtures__/api.d.ts'
import { bodyOf, exchange } from './__fixtures__/replay.ts'

type Schemas = components['schemas']

describe('the generated types', () => {
  it('are those of the committed OpenAPI document (run `pnpm run types` after a new document is recorded)', async () => {
    const document = new URL('__fixtures__/openapi.json', import.meta.url)
    // The same options as the `types` script in the package.json of the workspace.
    const ast = await openapiTS(document, { defaultNonNullable: false })
    expect(COMMENT_HEADER + astToString(ast)).toBe(readFileSync(new URL('__fixtures__/api.d.ts', import.meta.url), 'utf8'))
  })

  it('make a field a mask can hide optional in an answer, and keep the stamps required', () => {
    type Order = Schemas['order']
    expectTypeOf<Order['number']>().toEqualTypeOf<string | undefined>()
    expectTypeOf<Order['status']>().toEqualTypeOf<'new' | 'paid' | 'shipped' | 'cancelled' | 'returned' | undefined>() // has a default, still optional
    expectTypeOf<Order['id']>().toEqualTypeOf<string>()
    expectTypeOf<Order['version']>().toEqualTypeOf<number>()
    // @ts-expect-error a masked field may be absent: it is not a string before it is checked
    const unchecked = (order: Order): number => order.number.length
    const checked = (order: Order): number | undefined => order.number?.length
    expect(unchecked).toBeTypeOf('function')
    expect(checked({} as Order)).toBeUndefined()
    // a create needs what the server needs the body to say
    expectTypeOf<Schemas['order_create']['number']>().toEqualTypeOf<string>()
    expectTypeOf<Schemas['order_create']['customer_id']>().toEqualTypeOf<string>()
  })
})

describe('the typed client', () => {
  it('reads a record by its path parameters through the injected fetch, same-origin', async () => {
    const recorded = exchange('record')
    const id = (bodyOf('record') as { id: string }).id
    let seen: Request | undefined
    const fetch: typeof globalThis.fetch = (input) => {
      seen = input as Request
      return Promise.resolve(new Response(JSON.stringify(recorded.response.body), { status: 200, headers: recorded.response.headers }))
    }
    const api = createApiClient<paths>(createTransport({ baseUrl: 'http://app.test/app/api', fetch }))
    const { data, response } = await api.GET('/orders/{id}', { params: { path: { id } } })
    expect(response.status).toBe(200)
    expect(seen?.url).toBe(`http://app.test/app/api/orders/${id}`)
    expect(data?.number).toBe('SO-1')
    expectTypeOf(data?.number).toEqualTypeOf<string | undefined>()
  })

  const answering = (answer: () => Response) => createApiClient<paths>(createTransport({ baseUrl: 'http://app.test/app/api', fetch: () => Promise.resolve(answer()) }))
  const read = (api: ReturnType<typeof answering>, id = 'x') => api.GET('/orders/{id}', { params: { path: { id } } })

  it('gives the problem of a refusal as `error`, as the types say', async () => {
    const problem = { code: 'forbidden', status: 403, title: 'Forbidden' }
    const { data, error } = await read(answering(() => new Response(JSON.stringify(problem), { status: 403, headers: { 'Content-Type': 'application/problem+json' } })))
    expect(data).toBeUndefined()
    expect(error).toEqual(problem)
    expect(error?.code).toBe('forbidden')
    expectTypeOf(error).toEqualTypeOf<Schemas['problem'] | undefined>()
  })

  it('gives a refusal that is no problem document as one, with its status: the page of a gateway, an empty body', async () => {
    const page = new Response('<h1>Bad gateway</h1>', { status: 502, headers: { 'Content-Type': 'text/html' } })
    for (const [answer, status] of [[page, 502], [new Response(null, { status: 403 }), 403]] as const) {
      const { error, response } = await read(answering(() => answer))
      expect(response.status).toBe(status)
      expect(error).toMatchObject({ code: 'unreadable', status })
    }
  })

  it('refuses a dot segment as a path parameter before any call: it would leave the base', async () => {
    const fetch = vi.fn<typeof globalThis.fetch>()
    const api = createApiClient<paths>(createTransport({ baseUrl: 'http://app.test/app/api', fetch }))
    for (const id of ['.', '..']) await expect(read(api, id)).rejects.toThrow(ForeignHrefError)
    expect(fetch).not.toHaveBeenCalled()
  })
})

describe('a search control', () => {
  const search = { method: 'GET', href: '/orders', fields: [{ name: 'status', type: 'string' }, { name: 'status_in', type: 'string', list: true }, { name: 'total_gte', type: 'int' }, { name: 'paid', type: 'bool' }] } as const
  it('builds the query from the values held: a list as a comma list, an empty field left out, no name twice', () => {
    expect(searchHref(search, { status: 'new', status_in: ['new', 'paid'], total_gte: 0, paid: false })).toBe('/orders?status=new&status_in=new%2Cpaid&total_gte=0&paid=false')
    expect(searchHref(search, { status_in: [], status: undefined })).toBe('/orders')
    expect(searchHref(search, { unknown: 'x' })).toBe('/orders')
  })
})

describe('a challenge', () => {
  it('is read with its quoted strings unescaped', () => {
    const c = parseChallenge('Bearer error="insufficient_user_authentication", acr_values="a\\"b\\\\c", max_age="600", resource_metadata="https://x/.well-known/y"')
    expect(c?.scheme).toBe('Bearer')
    expect(c?.params).toEqual({ error: 'insufficient_user_authentication', acr_values: 'a"b\\c', max_age: '600', resource_metadata: 'https://x/.well-known/y' })
    expect(parseChallenge(null)).toBeUndefined()
    expect(parseChallenge('')).toBeUndefined()
    expect(parseChallenge('Bearer a=1 b=2 ,c=3,  d=4')?.params).toEqual({ a: '1', b: '2', c: '3', d: '4' })
  })

  it('is read in one pass, however many spaces are in it', () => {
    const since = performance.now()
    expect(parseChallenge(`Bearer${' '.repeat(64_000)}`)?.params).toEqual({})
    expect(performance.now() - since).toBeLessThan(300) // (with a pass for each space it is seconds)
  })
})
