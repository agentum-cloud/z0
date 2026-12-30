// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { type Control, type WriteMethod, NullMemberError, createHypermedia, createTransport, keepsNumbers, mergePatch, newDraft, parseJson } from './index.ts'

describe('a number of a JSON text', () => {
  it('is written back as it was, and is a number of JavaScript wherever that holds it', () => {
    expect(keepsNumbers).toBe(true)
    const text = '{"big":9007199254740993,"long":0.12345678901234567890123,"far":1e400,"list":[-9007199254740993]}'
    expect(JSON.stringify(parseJson(text))).toBe(text)
    expect(parseJson('{"a":1,"b":-0.5,"c":12.50,"d":1e3,"e":9007199254740991,"f":0.1,"g":0,"h":-0.0,"i":1E-7,"j":"9007199254740993"}')).toEqual({ a: 1, b: -0.5, c: 12.5, d: 1000, e: 9007199254740991, f: 0.1, g: 0, h: -0, i: 1e-7, j: '9007199254740993' })
  })

  it('goes from an answer into the next request as it was, and is a part of what a draft is of', async () => {
    const sent: string[] = []
    const fetch: typeof globalThis.fetch = (_input, init) => {
      if (typeof init?.body === 'string') sent.push(init.body)
      return Promise.resolve(new Response('{"_links":{},"data":{"id":9007199254740993}}', { headers: { 'Content-Type': 'application/vnd.z0+json' } }))
    }
    const hm = createHypermedia(createTransport({ baseUrl: 'http://app.test', fetch }))
    const read = await hm.get<{ data: unknown }>('/things/1')
    if (!read.ok) throw new Error('not read')
    const put: Control<WriteMethod> = { method: 'PUT', href: '/things/1', type: 'application/json' }
    const draft = newDraft()
    await hm.run(put, { data: read.data.data }, draft)
    expect(sent).toEqual(['{"data":{"id":9007199254740993}}'])
    await hm.run(put, { data: parseJson('{"id":9007199254740993}') }, draft) // the same request
    await expect(hm.run(put, { data: parseJson('{"id":9007199254740995}') }, draft)).rejects.toThrow('a changed request needs a new draft')
  })
})

describe('in a browser that gives a reviver no source of a number (Safari before 18.4, Firefox before 135)', () => {
  const { parse } = JSON
  beforeEach(() => {
    vi.resetModules()
    vi.stubGlobal('JSON', {
      parse: (text: string, reviver?: (key: string, value: unknown) => unknown): unknown => parse(text, reviver === undefined ? undefined : (key, value: unknown) => reviver(key, value)),
      stringify: JSON.stringify.bind(JSON),
    })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('reads ordinary numbers and refuses to return a rounded number', async () => {
    const sdk = await import('./index.ts')
    expect(sdk.keepsNumbers).toBe(false)
    expect(() => sdk.parseJson('{"a":[1,"x",null],"big":9007199254740993}')).toThrow(RangeError)
    expect(sdk.parseJson('{"n":10.500,"text":"9007199254740993"}')).toEqual({ n: 10.5, text: '9007199254740993' })
    const fetch: typeof globalThis.fetch = () => Promise.resolve(new Response('{"_links":{},"_items":[{"_links":{},"total":10}]}', { headers: { 'Content-Type': 'application/vnd.z0+json' } }))
    const list = await sdk.createHypermedia(sdk.createTransport({ baseUrl: 'http://app.test', fetch })).list('/orders')
    expect(list.ok && list.data.items).toEqual([{ _links: {}, total: 10 }])
    expect(sdk.mergePatch({ a: 1 }, { a: 2 })).toEqual({ a: 2 })
  })
})

/** The server's side of it (RFC 7396). */
function merge(target: unknown, patch: unknown): unknown {
  if (typeof patch !== 'object' || patch === null || Array.isArray(patch)) return patch
  const out = new Map(Object.entries(typeof target === 'object' && target !== null && !Array.isArray(target) ? target : {}))
  for (const [name, value] of Object.entries(patch)) {
    if (value === null) out.delete(name)
    else out.set(name, merge(out.get(name), value))
  }
  return Object.fromEntries(out)
}

describe('a merge patch', () => {
  it('makes the second value of the first, whatever they are, and holds no more than what is different', () => {
    const values = [undefined, 1, 'a', [1, { b: null }], {}, { a: 1 }, { a: 1, b: { c: 1, d: [1] } }, { a: 2, b: { c: 1 } }, { b: { c: { e: 1 } } }, { 'x/y': { '~': 1 } }, { a: { b: {} } }]
    for (const before of values) {
      for (const after of values.slice(1)) expect(merge(before, mergePatch(before, after)), `${JSON.stringify(before)} to ${JSON.stringify(after)}`).toEqual(after)
    }
    expect(mergePatch({ a: 1, b: { c: 1, d: 2 }, e: 1 }, { a: 1, b: { c: 3 } })).toEqual({ b: { c: 3, d: null }, e: null })
  })

  it('cannot give a member the value null, and says which; one that was null already is not touched', () => {
    expect(() => mergePatch({}, { a: { 'x/y': null } })).toThrow(NullMemberError)
    expect(() => mergePatch({}, { a: { 'x/y': null } })).toThrow('/a/x~1y')
    expect(mergePatch({ a: null, b: 1 }, { a: null, b: 2 })).toEqual({ b: 2 })
    expect(mergePatch({}, { a: [null] })).toEqual({ a: [null] })
  })
})

describe('a draft from before the page was loaded again', () => {
  it('has the key it had', () => {
    expect(newDraft('11111111-1111-4111-8111-111111111111').key).toBe('11111111-1111-4111-8111-111111111111')
  })
})

describe('the upload of a file', () => {
  const control: Control<WriteMethod> = { method: 'POST', href: '/things/photo/upload' }
  const answered = async (answer: Response, name = 'ảnh (1).png') => {
    const seen: { url: string; init: RequestInit }[] = []
    const fetch: typeof globalThis.fetch = (input, init = {}) => {
      seen.push({ url: input instanceof Request ? input.url : String(input), init })
      return Promise.resolve(answer)
    }
    let out = 0
    const hm = createHypermedia(createTransport({ baseUrl: 'http://app.test/api', fetch }), { onUnauthorized: () => out++ })
    return { result: await hm.upload(control, new Blob(['x'], { type: 'image/png' }), name), seen, out: () => out }
  }

  it('sends the bytes under their own type, with the name, and gives what the service has stored', async () => {
    const file = { id: 'f1', name: 'ảnh (1).png', size: 1, content_type: 'image/png', sha256: 'x' }
    const { result, seen } = await answered(new Response(JSON.stringify(file), { status: 201, headers: { 'Content-Type': 'application/json' } }))
    expect(result.ok && result.data).toEqual(file)
    const [call] = seen
    const headers = new Headers(call?.init.headers)
    expect([call?.url, call?.init.method, headers.get('Content-Type')]).toEqual(['http://app.test/api/things/photo/upload', 'POST', 'image/png'])
    expect(headers.get('Content-Disposition')).toBe("attachment; filename*=UTF-8''%E1%BA%A3nh%20%281%29.png")
    expect(call?.init.body).toBeInstanceOf(Blob)
  })

  it('gives a refusal, an answer that is no file, and a session that has ended, as any other call does', async () => {
    const refused = await answered(new Response('{"code":"body_too_large","status":413,"title":"x"}', { status: 413, headers: { 'Content-Type': 'application/problem+json' } }))
    expect(!refused.result.ok && refused.result.problem.code).toBe('body_too_large')
    expect((await answered(new Response('{"id":1}', { status: 201, headers: { 'Content-Type': 'application/json' } }))).result.ok).toBe(false)
    expect((await answered(new Response('{"code":"unauthorized","status":401,"title":"x"}', { status: 401, headers: { 'Content-Type': 'application/problem+json' } }))).out()).toBe(1)
  })
})
