// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { ForeignHrefError, resolveHref } from './index.ts'

// What is refused: what a browser's URL parser would do with the joined string, not what the string looks like.
const refused = [
  '',
  'orders',
  '//h/orders',
  'http://h/orders',
  '/a\\b',
  '/../../admin',
  '/%2e%2e/%2e%2e/admin',
  '/%2E%2E/x',
  '/.%2e/x',
  '/%2e./x',
  '/a/./b',
  '/a/%2e/b',
  '/a/..',
  '/a/%2e%2E?x=1',
  '/\t/evil.test/x',
  '/\n/evil.test',
  '/\r\n/evil.test',
  '/ /evil.test',
  '/a\u0000b',
  '/a\u007fb',
  '/a\u001fb',
  // An empty segment: the service's mux answers it with a clean-path 307, which the client would take for a sign-in.
  '/orders//1',
  '/orders//',
  '/a//b?x=1',
]

describe('hrefs', () => {
  it('are put behind the base and nowhere else', () => {
    expect(resolveHref('/app/api', '/orders?cursor=a')).toBe('/app/api/orders?cursor=a')
    expect(resolveHref('/app/api/', '/orders')).toBe('/app/api/orders')
    expect(resolveHref('http://h:1/app/api/', '/orders')).toBe('http://h:1/app/api/orders')
    expect(resolveHref('', '/orders')).toBe('/orders')
    expect(resolveHref('/', '/orders?a=%2e')).toBe('/orders?a=%2e')
    expect(resolveHref('/app/api', '/orders/..x/y.z')).toBe('/app/api/orders/..x/y.z')
  })

  it('that hold the path of the base already, as a server under a prefix writes them, are taken as they are', () => {
    const table: [base: string, href: string, url: string][] = [
      ['/app/api', '/app/api/orders?cursor=a', '/app/api/orders?cursor=a'],
      ['/app/api/', '/app/api/orders', '/app/api/orders'],
      ['/app/api', '/app/api/', '/app/api/'],
      ['/app/api', '/app/api?limit=2', '/app/api?limit=2'],
      ['http://h:1/app/api', '/app/api/orders/1#a', 'http://h:1/app/api/orders/1#a'],
      ['http://h:1/app/api/', '/orders', 'http://h:1/app/api/orders'],
      ['', '/app/api/orders', '/app/api/orders'],
      ['/', '/app/api/orders', '/app/api/orders'],
      ['http://h:1', '/app/api/orders', 'http://h:1/app/api/orders'],
      // Only whole segments, spelled as the base is, are the base's path: anything else is a path of the service, and goes behind it.
      ['/app/api', '/app/apix/orders', '/app/api/app/apix/orders'],
      ['/app/api', '/app/orders', '/app/api/app/orders'],
      ['/app/api', '/app/API/orders', '/app/api/app/API/orders'],
      ['/app/api', '/app/%61pi/orders', '/app/api/app/%61pi/orders'],
      ['/app/api', '/orders?back=/app/api/orders', '/app/api/orders?back=/app/api/orders'],
      // A service at the path of one of its own resources: `/notes` is the service, its notes are `/notes/notes` (README, Links).
      ['/notes', '/notes', '/notes'],
      ['/notes', '/notes/notes', '/notes/notes'],
      ['/notes', '/orders', '/notes/orders'],
    ]
    for (const [base, href, url] of table) expect(resolveHref(base, href), `${href} at ${base}`).toBe(url)
  })

  for (const base of ['/app/api', '/app/api/', '', '/', 'http://app.test/app/api']) {
    it(`refuse every probe under the base "${base}"`, () => {
      for (const bad of refused.flatMap((probe) => (probe.startsWith('/') ? [probe, `/app/api${probe}`] : [probe]))) {
        expect(() => resolveHref(base, bad), JSON.stringify(bad)).toThrow(ForeignHrefError)
      }
      expect(() => resolveHref(base, '/app/api/../admin')).toThrow(ForeignHrefError)
    })
  }

  it('are refused behind a base whose own path the parser would change', () => {
    expect(() => resolveHref('https://h//app', '/orders')).toThrow(ForeignHrefError)
  })

  it('never leave the base path or the origin, whatever the input', () => {
    // A path that stays inside the grammar the SDK accepts must resolve under the base.
    for (const ok of ['/orders', '/orders/1/lines?x=%2F..', '/a%2fb', '/a?b=/../c', '/a#/../b', '/app/api/orders', '/app/api/a%2f..%2fb', '/app/apix/orders']) {
      const out = new URL(resolveHref('/app/api', ok), 'https://app.test')
      expect(out.origin).toBe('https://app.test')
      expect(out.pathname.startsWith('/app/api/')).toBe(true)
    }
  })
})
