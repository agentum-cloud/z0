// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { type Route, appPath, cameBack, goBack, guardLeaving, matchRoute, navigate, onPersonsStep, stepNow, toHref, useLocation, useStep } from './router'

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

  // A dot segment, plain or percent-encoded, is refused before the URL parser reads it: read as a path it can climb, and with an empty
  // segment left behind it makes `//host`, an address that leaves the site.
  const climbing = [
    '/a/..//evil',
    '/.//evil',
    '/%2e%2e//evil',
    '/%2E%2E//evil',
    '/a/%2e%2e//evil',
    '/.%2e/x',
    '/%2e./x',
    '/%2e/x',
    '/a/./b',
    '/a/..',
    '/a/%2e%2E?x=1',
    '/a/../b#h',
  ]
  const hostile = [...climbing, '//evil.example/x', '/\\evil', '/a\\b', '/a\tb', '/a\nb', '/a\rb', '/a b', '/a\u0000b', 'javascript:alert(1)', 'data:text/html,x', 'https://evil.example', '']

  it('refuses a dot segment, plain or percent-encoded, and every hostile text, under any prefix', () => {
    for (const prefix of ['/app', '/a/b', '', '/', 'app', '//evil', '/app/']) {
      for (const to of hostile) expect(toHref(prefix, to), `${JSON.stringify(prefix)} ${JSON.stringify(to)}`).toBeUndefined()
    }
  })

  it('does not build an address with no prefix, or with one that is not a clean path of the application', () => {
    for (const prefix of ['', '/', 'app', '//evil', '/app/', '/a//b', '/a/../b', '/a b', '/a\\b']) {
      expect(toHref(prefix, '/orders'), JSON.stringify(prefix)).toBeUndefined()
    }
  })

  it('keeps what it makes inside the prefix: an escaped dot (double encoding) is a plain name, and a dot in the query is data', () => {
    expect(toHref('/app', '/a/%252e%252e//evil')).toBe('/app/a/%252e%252e//evil')
    expect(toHref('/app', '/a/...')).toBe('/app/a/...')
    expect(toHref('/app', '/orders?next=/../x#/./y')).toBe('/app/orders?next=/../x#/./y')
    for (const to of ['/a/%252e%252e//evil', '/a/%5c..', '/%u002e%u002e//x', '/　/x']) {
      const href = toHref('/app', to)
      expect(href?.startsWith('/app/'), to).toBe(true)
    }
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

describe('the steps of the history', () => {
  it('each have a name of their own and the note of the screen, and a step can be gone back to by a link', () => {
    window.history.replaceState(null, '', '/app/orders')
    const { result } = renderHook(() => useStep())
    expect(result.current).toEqual({ name: '' })
    act(() => {
      navigate('/app/orders?a=1', { note: { places: [] } })
    })
    const first = result.current
    expect(first).toEqual({ name: stepNow().name, note: { places: [] } })
    act(() => {
      navigate('/app/orders?a=2')
    })
    expect(result.current.name).not.toBe(first.name)
    const steps = window.history.length
    act(() => {
      navigate('/app/orders?a=1', { step: first, replace: true })
    })
    expect(result.current).toEqual(first)
    expect(window.history.length).toBe(steps)
  })

  it('takes a state another script wrote for none', () => {
    for (const state of [7, 'x', { name: 7 }, []]) {
      window.history.replaceState(state, '', '/app/orders')
      expect(stepNow(), JSON.stringify(state)).toEqual({ name: '' })
    }
  })

  describe('while something typed would be lost', () => {
    const gone = () => new Promise<void>((resolve) => {
      window.addEventListener('popstate', () => { resolve() }, { once: true })
    })
    const settled = () => new Promise((resolve) => setTimeout(resolve, 60))

    it('ask before a link leads away, and lead there once the person says so', () => {
      window.history.replaceState(null, '', '/app/orders/new')
      const { result } = renderHook(() => useLocation())
      let go: (() => void) | undefined
      let typed = true
      const release = guardLeaving({ holds: () => typed, ask: (next) => { go = next } })
      act(() => { navigate('/app/orders') })
      expect([result.current, window.location.pathname, typeof go]).toEqual(['/app/orders/new', '/app/orders/new', 'function'])
      act(() => { typed = false; go?.() })
      expect(result.current).toBe('/app/orders')
      release()
      typed = true
      act(() => { navigate('/app/products') })
      expect(result.current).toBe('/app/products')
    })

    it('take back a step of the back button, tell no screen of it, and go once the person says so', async () => {
      window.history.replaceState(null, '', '/app/orders')
      navigate('/app/orders/new')
      const seen: string[] = []
      const { result } = renderHook(() => {
        const at = useLocation()
        seen.push(at)
        return at
      })
      let go: (() => void) | undefined
      let typed = true
      const release = guardLeaving({ holds: () => typed, ask: (next) => { go = next } })
      act(() => { window.history.back() })
      await act(settled)
      expect([window.location.pathname, result.current, typeof go]).toEqual(['/app/orders/new', '/app/orders/new', 'function'])
      expect(new Set(seen)).toEqual(new Set(['/app/orders/new']))
      typed = false
      const left = gone()
      act(() => { go?.() })
      await act(() => left)
      expect(result.current).toBe('/app/orders')
      release()
    })

    it('leave a step in the page alone, as a skip link makes one', () => {
      window.history.replaceState(null, '', '/app/orders/new')
      const ask = vi.fn()
      const release = guardLeaving({ holds: () => true, ask })
      window.history.replaceState(null, '', '/app/orders/new#content')
      window.dispatchEvent(new PopStateEvent('popstate'))
      expect(ask).not.toHaveBeenCalled()
      release()
    })
  })

  it('lead back to the screen a page was opened from, or, where there is none in this tab, to the one that is given', async () => {
    window.history.replaceState(null, '', '/app/orders?status_in=new')
    navigate('/app/orders/1/edit')
    goBack('/app/orders/1')
    await waitFor(() => { expect(window.location.search).toBe('?status_in=new') })
    window.history.replaceState(null, '', '/app/orders/1/edit') // an address that was typed
    goBack('/app/orders/1')
    expect(window.location.pathname).toBe('/app/orders/1')
  })

  it('tells of the steps the person makes by the back button, and of none the app makes by itself: after a save the page goes back too', async () => {
    const told = vi.fn()
    const stop = onPersonsStep(told)
    window.history.replaceState(null, '', '/app/orders')
    navigate('/app/orders/1/edit')
    goBack('/app/orders/1')
    await waitFor(() => { expect(window.location.pathname).toBe('/app/orders') })
    expect(told).not.toHaveBeenCalled()
    navigate('/app/orders/1')
    window.history.back()
    await waitFor(() => { expect(told).toHaveBeenCalledOnce() })
    stop()
    window.dispatchEvent(new PopStateEvent('popstate'))
    expect(told).toHaveBeenCalledOnce()
  })

  it('knows a page the back button led to from one a link did', () => {
    window.dispatchEvent(new PopStateEvent('popstate'))
    expect(cameBack()).toBe(true)
    navigate('/app/orders')
    expect(cameBack()).toBe(false)
  })
})
