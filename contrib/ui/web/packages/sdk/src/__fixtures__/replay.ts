// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Test support: the answers recorded from the running orders example (exchanges.json) played back through a fake `fetch`.
// Each call is checked against the request that was recorded with the answer, so the SDK is shown to send what the server answered.
import { readFileSync } from 'node:fs'
import { expect } from 'vitest'

export interface Exchange {
  readonly request: {
    readonly method: string
    readonly path: string
    readonly headers?: Readonly<Record<string, string>>
    readonly body?: unknown
  }
  readonly response: {
    readonly status: number
    readonly headers: Readonly<Record<string, string>>
    readonly body?: unknown
  }
}

// The file is written by examples/orders (TestTheUIFixturesAreTheAnswersOfThisApp); its shape is that test's.
const recorded = JSON.parse(readFileSync(new URL('exchanges.json', import.meta.url), 'utf8')) as Record<string, Exchange>

export function exchange(name: string): Exchange {
  const e = recorded[name]
  if (e === undefined) throw new Error(`no recorded exchange ${name}`)
  return e
}

/** The body of the recorded answer; the tests that read a body name an exchange that has one. */
export function bodyOf(name: string): unknown {
  const { body } = exchange(name).response
  if (body === undefined) throw new Error(`the recorded exchange ${name} has no body`)
  return body
}

/** The URL a fake `fetch` was asked for: a string, a URL or a Request. */
export function urlOf(input: string | URL | Request): string {
  return input instanceof Request ? input.url : String(input)
}

export const UUID_V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/

export interface Seen {
  readonly url: string
  readonly init: RequestInit
  readonly headers: Headers
}

/** A `fetch` that answers the calls in order with the recorded exchanges, checking each call against its recorded request. */
export function replayFetch(baseUrl: string, names: readonly string[]): { fetch: typeof globalThis.fetch; seen: Seen[] } {
  const queue = names.map(exchange)
  const seen: Seen[] = []
  const fetch: typeof globalThis.fetch = (input, init = {}) => {
    const next = queue.shift()
    if (next === undefined) throw new Error(`an unexpected call: ${String(input)}`)
    const url = urlOf(input)
    const headers = new Headers(init.headers)
    seen.push({ url, init, headers })
    expect(url).toBe(baseUrl + next.request.path)
    expect(init.method).toBe(next.request.method)
    expect(init.credentials).toBe('same-origin')
    for (const [name, value] of Object.entries(next.request.headers ?? {})) {
      if (name !== 'Idempotency-Key') expect(headers.get(name), name).toBe(value)
    }
    if (next.request.body === undefined) expect(init.body).toBeUndefined()
    else expect(JSON.parse(String(init.body))).toEqual(next.request.body)
    const key = headers.get('Idempotency-Key')
    if (key !== null) expect(key).toMatch(UUID_V4)
    const body = next.response.body === undefined ? null : JSON.stringify(next.response.body)
    return Promise.resolve(new Response(body, { status: next.response.status, headers: next.response.headers }))
  }
  return { fetch, seen }
}
