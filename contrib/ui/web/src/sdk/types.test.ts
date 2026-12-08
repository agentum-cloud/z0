import { readFileSync } from 'node:fs'
import openapiTS, { COMMENT_HEADER, astToString } from 'openapi-typescript'
import { describe, expect, expectTypeOf, it } from 'vitest'
import { type Schemas, createApiClient, createTransport, parseChallenge, resolveHref, searchHref } from './index'
import { exchange } from './__fixtures__/replay'

describe('the generated types', () => {
  it('are those of the committed OpenAPI document (run `pnpm run types` after a new document is recorded)', async () => {
    const document = new URL('__fixtures__/openapi.json', import.meta.url)
    // The same options as the `types` script in package.json.
    const ast = await openapiTS(document, { defaultNonNullable: false })
    expect(COMMENT_HEADER + astToString(ast)).toBe(readFileSync(new URL('api.d.ts', import.meta.url), 'utf8'))
  })

  it('make a field a mask can hide optional in an answer, and keep the stamps required', () => {
    type Order = Schemas['order']
    expectTypeOf<Order['number']>().toEqualTypeOf<string | undefined>()
    expectTypeOf<Order['status']>().toEqualTypeOf<'new' | 'paid' | 'shipped' | undefined>() // has a default, still optional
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
    const id = (recorded.response.body as { id: string }).id
    let seen: Request | undefined
    const fetch: typeof globalThis.fetch = (input) => {
      seen = input as Request
      return Promise.resolve(new Response(JSON.stringify(recorded.response.body), { status: 200, headers: recorded.response.headers }))
    }
    const api = createApiClient(createTransport({ baseUrl: 'http://app.test/app/api', fetch }))
    const { data, response } = await api.GET('/orders/{id}', { params: { path: { id } } })
    expect(response.status).toBe(200)
    expect(seen?.url).toBe(`http://app.test/app/api/orders/${id}`)
    expect(seen?.credentials).toBe('same-origin')
    expect(data?.number).toBe('SO-1')
    expectTypeOf(data?.number).toEqualTypeOf<string | undefined>()
  })
})

describe('hrefs', () => {
  it('are put behind the base and nowhere else', () => {
    expect(resolveHref('/app/api', '/orders?cursor=a')).toBe('/app/api/orders?cursor=a')
    expect(resolveHref('http://h:1/app/api/', '/orders')).toBe('http://h:1/app/api/orders')
    for (const bad of ['orders', '//h/orders', 'http://h/orders', '/a\\b', '']) expect(() => resolveHref('/app/api', bad)).toThrow()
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
  })
})
