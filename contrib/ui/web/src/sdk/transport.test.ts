// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { ForeignHrefError, resolveHref } from './index'

// Every probe of the review of S1 (M1): what a browser's URL parser would do with the joined string, not what the string looks like.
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

  for (const base of ['/app/api', '/app/api/', '', '/', 'http://app.test/app/api']) {
    it(`refuse every probe under the base "${base}"`, () => {
      for (const bad of refused) {
        expect(() => resolveHref(base, bad), JSON.stringify(bad)).toThrow(ForeignHrefError)
      }
    })
  }

  it('never leave the base path or the origin, whatever the input', () => {
    // A path that stays inside the grammar the SDK accepts must resolve under the base.
    for (const ok of ['/orders', '/orders/1/lines?x=%2F..', '/a%2fb', '/a?b=/../c', '/a#/../b']) {
      const out = new URL(resolveHref('/app/api', ok), 'https://app.test')
      expect(out.origin).toBe('https://app.test')
      expect(out.pathname.startsWith('/app/api/')).toBe(true)
    }
  })
})
