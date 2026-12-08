// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { type Route, appPath, matchRoute, navigate, toHref, useLocation } from './router'

const PAGES = ['/reports', '/deployments/rollout']

describe('matchRoute', () => {
  it('reads the patterns of the app and the pages it declared', () => {
    const cases: [string, Route][] = [
      ['/', { kind: 'home' }],
      ['/orders', { kind: 'list', plural: 'orders' }],
      ['/orders/new', { kind: 'new', plural: 'orders' }],
      ['/orders/3f2a-9', { kind: 'record', plural: 'orders', id: '3f2a-9' }],
      ['/orders/3f2a-9/edit', { kind: 'edit', plural: 'orders', id: '3f2a-9' }],
      ['/purchase_orders', { kind: 'list', plural: 'purchase_orders' }],
      ['/reports', { kind: 'page', path: '/reports' }],
      ['/deployments/rollout', { kind: 'page', path: '/deployments/rollout' }],
    ]
    for (const [path, route] of cases) expect(matchRoute(path, PAGES), path).toEqual(route)
  })

  it('does not read a path that is none of them, and never a hostile name', () => {
    const missing = [
      '/orders/',
      '/orders/1/edit/more',
      '/orders/1/delete',
      '/orders/new/edit/x',
      '/..',
      '/orders/..',
      '/%2e%2e',
      '/orders/%2e%2e/edit',
      '/or%2fders',
      '/orders/a%2fb',
      '/<img src=x onerror=alert(1)>',
      '/orders/a b',
      '/javascript:alert(1)',
      '//evil.example',
      '/orders\\x',
    ]
    for (const path of missing) expect(matchRoute(path, PAGES), path).toEqual({ kind: 'missing' })
  })

  it('lets a declared page win over a resource of the same name', () => {
    expect(matchRoute('/reports', ['/reports'])).toEqual({ kind: 'page', path: '/reports' })
    expect(matchRoute('/reports', [])).toEqual({ kind: 'list', plural: 'reports' })
  })
})

describe('appPath', () => {
  it('strips the prefix and refuses what is outside it', () => {
    expect(appPath('/app', '/app')).toBe('/')
    expect(appPath('/app/orders', '/app')).toBe('/orders')
    expect(appPath('/application', '/app')).toBeUndefined()
    expect(appPath('/login', '/app')).toBeUndefined()
  })
})

describe('toHref', () => {
  it('puts a path of the app behind the prefix', () => {
    expect(toHref('/app', '/orders')).toBe('/app/orders')
    expect(toHref('/app', '/orders/1/edit?tab=lines#x')).toBe('/app/orders/1/edit?tab=lines#x')
    expect(toHref('/app', '/')).toBe('/app/')
  })

  it('refuses a path that leads out of the app (open redirect, scheme, dot segments, controls)', () => {
    const refused = [
      '',
      'orders',
      '//evil.example/x',
      '/\\evil.example',
      '/../login',
      '/orders/../../login',
      '/%2e%2e/login',
      '/.%2E/login',
      'javascript:alert(1)',
      'https://evil.example',
      '/a\tb',
      '/a\nb',
      '/a b',
    ]
    for (const to of refused) expect(toHref('/app', to), JSON.stringify(to)).toBeUndefined()
  })
})

describe('navigate and useLocation', () => {
  it('reads again after navigate and after the back button', () => {
    window.history.replaceState(null, '', '/app/orders')
    const { result } = renderHook(() => useLocation())
    expect(result.current).toBe('/app/orders')

    act(() => {
      navigate('/app/orders/new?x=1')
    })
    expect(result.current).toBe('/app/orders/new?x=1')
    expect(window.history.length).toBeGreaterThan(1)

    act(() => {
      window.history.replaceState(null, '', '/app/products')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    expect(result.current).toBe('/app/products')
  })
})
