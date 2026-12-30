// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest'
import type { paths } from './__fixtures__/api.d.ts'
import { type Control, type WriteMethod, createApiClient, createHypermedia, createTransport, newDraft } from './index.ts'

const BASE = 'http://app.test/app/api'
const PROBLEM = { 'Content-Type': 'application/problem+json' }
const STEP_UP = { ...PROBLEM, 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", max_age=300' }
const CREATE: Control<WriteMethod> = { method: 'POST', href: '/orders', type: 'application/json' }

const answers: Record<string, () => Response> = {
  'a 401 with no session': () => new Response(JSON.stringify({ code: 'unauthorized', status: 401, title: 'Unauthorized' }), { status: 401, headers: PROBLEM }),
  'a redirect to the login': () => new Response(null, { status: 303, headers: { Location: '/login' } }),
  'an empty HTML response where JSON was owed': () => new Response('', { status: 200, headers: { 'Content-Type': 'text/html' } }),
  'a page of HTML where JSON was owed': () => new Response('<html></html>', { status: 200, headers: { 'Content-Type': 'text/html' } }),
}

const kept: Record<string, () => Response> = {
  'a step-up 401': () => new Response(JSON.stringify({ code: 'insufficient_user_authentication', status: 401, title: 'Step up' }), { status: 401, headers: STEP_UP }),
  'a 403': () => new Response(JSON.stringify({ code: 'forbidden', status: 403, title: 'Forbidden' }), { status: 403, headers: PROBLEM }),
  'a 412': () => new Response(JSON.stringify({ code: 'precondition_failed', status: 412, title: 'Stale' }), { status: 412, headers: PROBLEM }),
  'a document': () => new Response(JSON.stringify({ _links: { self: { href: '/orders' } } }), { status: 200, headers: { 'Content-Type': 'application/vnd.z0+json' } }),
}

function calls(answer: () => Response) {
  const onUnauthorized = vi.fn()
  const transport = createTransport({ baseUrl: BASE, fetch: () => Promise.resolve(answer()) })
  return {
    onUnauthorized,
    hm: createHypermedia(transport, { onUnauthorized }),
    api: createApiClient<paths>(transport, { onUnauthorized }),
  }
}

describe('a call that finds the person signed out', () => {
  for (const [name, answer] of Object.entries(answers)) {
    it(`says so once, from get, list, run and the typed client: ${name}`, async () => {
      const { onUnauthorized, hm, api } = calls(answer)
      expect((await hm.get('/orders')).ok).toBe(false)
      expect(onUnauthorized).toHaveBeenCalledTimes(1)
      expect((await hm.list('/orders')).ok).toBe(false)
      expect(onUnauthorized).toHaveBeenCalledTimes(2)
      expect((await hm.run(CREATE, {}, newDraft())).ok).toBe(false)
      expect(onUnauthorized).toHaveBeenCalledTimes(3)
      const { response } = await api.GET('/orders/{id}', { params: { path: { id: 'x' } } })
      expect(response.status).toBe(401)
      expect(onUnauthorized).toHaveBeenCalledTimes(4)
    })
  }

  for (const [name, answer] of Object.entries(kept)) {
    it(`says nothing for ${name}`, async () => {
      const { onUnauthorized, hm, api } = calls(answer)
      await hm.get('/orders')
      await hm.list('/orders')
      await hm.run(CREATE, {}, newDraft())
      await api.GET('/orders/{id}', { params: { path: { id: 'x' } } })
      expect(onUnauthorized).not.toHaveBeenCalled()
    })
  }

  it('keeps a Bearer challenge even when the 401 has no problem document', async () => {
    const challenge = 'Bearer error="insufficient_user_authentication", acr_values="mfa", max_age="0"'
    const { hm, api, onUnauthorized } = calls(() => new Response(null, { status: 401, headers: { 'WWW-Authenticate': challenge } }))
    expect(await hm.get('/orders')).toMatchObject({ kind: 'step-up', acrValues: 'mfa', maxAge: 0 })
    const { response, error } = await api.GET('/orders/{id}', { params: { path: { id: 'x' } } })
    expect(response.headers.get('WWW-Authenticate')).toBe(challenge)
    expect(error).toMatchObject({ code: 'unreadable', status: 401 })
    expect(onUnauthorized).not.toHaveBeenCalled()
  })

  it('needs no callback: the result is the same', async () => {
    const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch: () => Promise.resolve((answers['a 401 with no session'] ?? (() => new Response()))()) }))
    const r = await hm.get('/orders')
    if (r.ok) throw new Error('the call succeeded')
    expect(r.kind).toBe('unauthorized')
  })
})

describe('numbers in a plain JSON answer', () => {
  const params = { path: { id: 'x' } }
  it.each(['9007199254740993', '0.12345678901234567', '1e400', '1e-500'])('keeps the original response for %s', async (digits) => {
    const text = `{"data":[{"n":${digits}}]}`
    const fetch = vi.fn(() => Promise.resolve(new Response(text)))
    const api = createApiClient<paths>(createTransport({ baseUrl: BASE, fetch }))
    const error: unknown = await api.GET('/orders/{id}', { params }).catch((e: unknown) => e)
    if (!(error instanceof RangeError && 'response' in error && error.response instanceof Response)) throw new Error('lost original response')
    expect(await error.response.text()).toBe(text)
    expect(fetch).toHaveBeenCalledTimes(1)
    expect((await api.GET('/orders/{id}', { params, parseAs: 'text' })).data).toBe(text)
  })

  it('reads a decimal and leaves a number in a string alone', async () => {
    const text = '{"total":10.50,"note":"9007199254740993"}'
    const api = createApiClient<paths>(createTransport({ baseUrl: BASE, fetch: () => Promise.resolve(new Response(text)) }))
    expect((await api.GET('/orders/{id}', { params })).data).toEqual({ total: 10.5, note: '9007199254740993' })
  })
})
