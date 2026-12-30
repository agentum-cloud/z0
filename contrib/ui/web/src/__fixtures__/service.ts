// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Test support: a service that answers by a function, for the screens that read through the SDK. `replay.ts` plays recorded exchanges in
// order; this answers whatever address it is asked, so a screen may ask in any order, and notes every address it was asked.
//
// It speaks as the real app does: the API is under `/app/api` (the page handler strips it with `http.StripPrefix`), so every `href` of a
// document it answers carries that root (docs/hypermedia.md section 3; the server builds it from the request as sent). The recorded
// documents have hrefs from a service at the root: `serve` puts the root in front of them. And it checks every address it is asked
// (`assertApiUrl`): a screen that put the root in front of an href twice, or not at all, fails the test that did it.
import { afterEach, expect } from 'vitest'
import { type Transport, createTransport } from '../sdk'

// Not `replay.ts`: that reads a file with node's `fs`, which a test in the jsdom environment cannot do.
const urlOf = (input: RequestInfo | URL): string => (input instanceof Request ? input.url : String(input))

const ROOT = '/app/api'
const BASE = `http://app.test${ROOT}`

/** Every address a service of this kind is asked: under the root, once, and never the root of the API inside the root of the API. */
function assertApiUrl(url: string): void {
  const { pathname } = new URL(url)
  expect(pathname.startsWith(`${ROOT}/`), `${url} is not under ${ROOT}/`).toBe(true)
  expect(pathname.split(`${ROOT}/`), `${url} has ${ROOT}/ more than once`).toHaveLength(2)
  expect(url, `${url} has the root of the API twice`).not.toContain(`${ROOT}${ROOT}`)
}

// A fetch is read by a screen that turns a throw into "the service could not be reached", so a wrong address is noted here and fails the test
// at its end, whatever the screen did with the answer.
const wrong: string[] = []
afterEach(() => {
  expect(wrong.splice(0), 'addresses that are not under the root of the API, once').toEqual([])
})

/** The body as a service mounted at `ROOT` says it: each `href` that is a path of the service has the root in front of it. */
function mounted(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(mounted)
  if (typeof value !== 'object' || value === null) return value
  return Object.fromEntries(Object.entries(value).map(([key, member]) => [key, key === 'href' && typeof member === 'string' && member.startsWith('/') && !member.startsWith('//') ? ROOT + member : mounted(member)]))
}

export interface Asked {
  /** The whole address as sent. */
  readonly url: string
  /** The path under the base, with no query: `/orders`. */
  readonly path: string
  readonly query: URLSearchParams
  /** The path and the query as sent: `/orders?limit=2`. */
  readonly href: string
  readonly init: RequestInit
}

export interface Answer {
  readonly status?: number
  /** Undefined for an answer with none (a 204). */
  readonly body: unknown
  readonly headers?: Readonly<Record<string, string>>
}

/** A fetch that gives each call to `answer`; a refusal (status 400 and over) is a problem document. */
export function serve(answer: (asked: Asked) => Answer | Promise<Answer>): { fetch: typeof globalThis.fetch; transport: Transport; asked: Asked[] } {
  const asked: Asked[] = []
  const fetch: typeof globalThis.fetch = async (input, init = {}) => {
    const full = urlOf(input)
    try {
      assertApiUrl(full)
    } catch (error) {
      wrong.push(error instanceof Error ? error.message : full)
    }
    const url = new URL(full)
    const path = url.pathname.slice(new URL(BASE).pathname.length)
    const call = { url: full, path, query: url.searchParams, href: path + url.search, init }
    asked.push(call)
    const { status = 200, body, headers = {} } = await answer(call)
    const type = status >= 400 ? 'application/problem+json' : 'application/vnd.z0+json'
    return new Response(body === '' && new Headers(headers).get('Content-Type') === 'text/html' ? '' : JSON.stringify(mounted(body)), { status, headers: { 'Content-Type': type, ...headers } })
  }
  return { fetch, transport: createTransport({ baseUrl: BASE, fetch }), asked }
}

/** A problem document (docs/hypermedia.md section 7). A rule that refuses is named with its line, as the service does; `notOpen` is the refusal where there is none. */
export function problemOf(status: number, title: string, detail: string, code = 'forbidden'): Answer {
  return { status, body: { status, title, detail, code, ...(code === 'forbidden' ? { decision: 'a-rule', row: 'default' } : {}) } }
}
export const notOpen = (): Answer => ({ status: 403, body: { status: 403, title: 'Forbidden', detail: 'a policy refused the request', code: 'forbidden' } })

/** A collection document of a resource whose path is `path`: its fields, its rows (each given its `self`), and the next page when asked. */
export function collectionOf(path: string, fields: readonly object[], items: readonly Record<string, unknown>[], more?: string, controls?: object): Answer {
  return {
    body: {
      _links: { self: { href: path }, ...(more === undefined ? {} : { next: { href: more } }) },
      _fields: fields,
      _controls: controls ?? {},
      _items: items.map((item) => ({ _links: { self: { href: `${path}/${String(item.id)}` } }, ...item })),
    },
  }
}
