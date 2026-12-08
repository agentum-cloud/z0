// The one place a request leaves the browser: every other module of the UI calls the SDK, never `fetch`.

/** Where the API is and how to reach it. `baseUrl` is `/app/api` in the browser, an absolute URL in a test; `fetch` is injected by a test. */
export interface Transport {
  readonly baseUrl: string
  readonly fetch: typeof globalThis.fetch
}

export interface TransportOptions {
  readonly baseUrl: string
  /** Defaults to the platform's `fetch`, looked up at each call. */
  readonly fetch?: typeof globalThis.fetch
}

export function createTransport(options: TransportOptions): Transport {
  return { baseUrl: options.baseUrl, fetch: options.fetch ?? ((input, init) => globalThis.fetch(input, init)) }
}

/** A link that is not a path of this service: it would send the credentials elsewhere (docs/hypermedia.md section 8). */
export class ForeignHrefError extends Error {
  constructor(readonly href: string) {
    super(`not a path of this service: ${href}`)
    this.name = 'ForeignHrefError'
  }
}

/**
 * Puts an `href` of a document (a path beginning with `/`, relative to where the service is mounted) behind the base of the transport.
 * It is the only way a URL is made: a caller never joins strings, and a link to another origin is refused.
 */
export function resolveHref(baseUrl: string, href: string): string {
  if (!href.startsWith('/') || href.startsWith('//') || href.includes('\\')) throw new ForeignHrefError(href)
  return baseUrl.replace(/\/+$/, '') + href
}
