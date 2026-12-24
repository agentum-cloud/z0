// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one place a request leaves: every other module of the SDK calls the transport, never `fetch`.

/** Where the API is and how to reach it. `baseUrl` is absolute in Node; in a browser it may be a path of the page's own origin (`/app/api`). */
export interface Transport {
  readonly baseUrl: string
  readonly fetch: typeof globalThis.fetch
}

export interface TransportOptions {
  readonly baseUrl: string
  /** Defaults to the platform's `fetch`, looked up at each call. Give one of your own to add a credential to each request. */
  readonly fetch?: typeof globalThis.fetch
}

/**
 * Every call leaves with the session cookie of its own origin and no redirect followed: a 307 or 308 would send the body of a write again to
 * the place it names, and a redirect to a sign-in page would come back as a document. The two are set here, in the one place a request leaves.
 */
export function createTransport(options: TransportOptions): Transport {
  const send = options.fetch ?? ((input, init) => globalThis.fetch(input, init))
  return { baseUrl: options.baseUrl, fetch: (input, init) => send(input, { ...init, credentials: 'same-origin', redirect: 'manual' }) }
}

/** A link that is not a path of this service: it would send the credentials elsewhere (docs/hypermedia.md section 8). */
export class ForeignHrefError extends Error {
  constructor(readonly href: string) {
    super(`not a path of this service: ${href}`)
    this.name = 'ForeignHrefError'
  }
}

// What the URL parser of a browser drops or reads as something else: a C0 control (TAB, LF and CR vanish, so `/\t/h` becomes `//h`), a space,
// DEL and a backslash (a slash to the parser).
// eslint-disable-next-line no-control-regex -- the control characters are what this pattern refuses
const FORBIDDEN = /[\u0000- \u007f\\]/
// A path segment that is a dot segment once percent-decoded: `.`, `..`, `%2e`, `%2E`, `.%2e` and so on.
const DOT_SEGMENT = /^(?:\.|%2e){1,2}$/i
// The origin a path-only base is resolved against, to look at what the parser makes of it; it is never part of the answer.
const PLACEHOLDER = 'http://z0.invalid'

/**
 * The URL of an `href`, a path beginning with `/`. A path that is the base's path or lies under it is taken as it is: a service behind a prefix
 * writes the prefix into every href. Any other path is one of the service (`/orders`) and is put behind the base. It is the only way a URL is
 * made: a caller never joins strings. The href is refused unless the URL it makes is on the base's origin and under the base's path: a link to
 * another origin, a control character and a dot segment (`..`, `%2e%2e`) never get past it.
 */
export function resolveHref(baseUrl: string, href: string): string {
  if (!href.startsWith('/') || href.startsWith('//') || FORBIDDEN.test(href)) throw new ForeignHrefError(href)
  const path = href.split(/[?#]/, 1)[0] ?? ''
  if (path.includes('//') || path.split('/').some((segment) => DOT_SEGMENT.test(segment))) throw new ForeignHrefError(href) // `//` is the mux's clean-path 307
  const base = new URL(baseUrl, PLACEHOLDER)
  const basePath = base.pathname.replace(/\/+$/, '')
  const under = (url: URL): boolean => url.origin === base.origin && (url.pathname === basePath || url.pathname.startsWith(basePath + '/'))
  const given = new URL(href, base)
  const url = under(given) ? given : new URL(basePath + href, base)
  if (!under(url)) throw new ForeignHrefError(href)
  return /^[a-z][a-z0-9+.-]*:/i.test(baseUrl) ? url.href : url.pathname + url.search + url.hash
}
