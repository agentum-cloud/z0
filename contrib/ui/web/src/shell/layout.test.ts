// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { MenuConfig } from '../config'
import { PHONE_MAX, RAIL_MAX, TABS, cleanMenu, glyph, isCurrent, layoutFor, shellClasses, tabSplit, useLayout } from './layout'

const link = (path: string) => ({ path, label: path.slice(1) })

describe('layoutFor', () => {
  it('is a phone at 600 px and below, the rail from 601 to 900, wide above', () => {
    const cases: [number, string][] = [
      [320, 'phone'],
      [PHONE_MAX, 'phone'],
      [PHONE_MAX + 1, 'rail'],
      [768, 'rail'],
      [RAIL_MAX, 'rail'],
      [RAIL_MAX + 1, 'wide'],
      [1440, 'wide'],
    ]
    for (const [width, layout] of cases) expect(layoutFor(width), String(width)).toBe(layout)
  })
})

describe('shellClasses', () => {
  it('gives the sidebar 15rem, the rail 3.5rem, and a phone no sidebar, a 16px gutter and room for the bar', () => {
    expect(shellClasses('wide').side).toContain('w-60')
    expect(shellClasses('rail').side).toContain('w-14')
    expect(shellClasses('phone').side).toBe('hidden')
    expect(shellClasses('phone').main).toContain('px-4')
    expect(shellClasses('phone').main).toContain('pb-20')
    expect(shellClasses('phone').frame).toContain('flex-col')
    expect(shellClasses('wide').frame).not.toContain('flex-col')
  })

  it('holds no inline style and no colour of its own', () => {
    for (const layout of ['wide', 'rail', 'phone'] as const) for (const text of Object.values(shellClasses(layout))) expect(text).not.toMatch(/\[|#|rgb|style/)
  })
})

describe('cleanMenu', () => {
  it('drops a link that leads out of the app and a group left empty, and keeps the order', () => {
    const groups: MenuConfig[] = [
      { group: 'Lookup', links: [link('/customers'), link('//evil.example'), { path: 'javascript:alert(1)', label: 'x' }] },
      { group: 'Hostile', links: [link('/../login'), link('/a\\b')] },
      { group: 'Operations', links: [link('/orders'), link('/orders/new')] },
    ]
    expect(cleanMenu('/app', groups)).toEqual([
      { group: 'Lookup', links: [link('/customers')] },
      { group: 'Operations', links: [link('/orders'), link('/orders/new')] },
    ])
  })
})

describe('tabSplit', () => {
  it('shows up to five links, and with more takes the fifth place for More', () => {
    const five = ['/a', '/b', '/c', '/d', '/e'].map(link)
    expect(tabSplit(five)).toEqual({ tabs: five, more: false })
    expect(tabSplit([])).toEqual({ tabs: [], more: false })
    const six = [...five, link('/f')]
    expect(tabSplit(six)).toEqual({ tabs: five.slice(0, TABS - 1), more: true })
  })
})

describe('glyph and isCurrent', () => {
  it('takes one whole character, in capitals', () => {
    expect(glyph('orders')).toBe('O')
    expect(glyph('\u{1F600}x')).toBe('\u{1F600}')
    expect(glyph('')).toBe('')
  })

  it('is the current page on its own path only, the place the page is under on an ancestor, and not on a longer name', () => {
    expect(isCurrent(link('/orders'), '/orders')).toBe('page')
    expect(isCurrent(link('/orders'), '/orders/42/edit')).toBe('true')
    expect(isCurrent(link('/orders'), '/orders/42')).toBe('true')
    expect(isCurrent(link('/orders'), '/orders_archive')).toBeUndefined()
    expect(isCurrent(link('/orders'), '/')).toBeUndefined()
  })
})

describe('useLayout', () => {
  afterEach(() => {
    Reflect.deleteProperty(window, 'matchMedia')
  })

  /** A window of this width; `resize` tells the listeners the width changed. */
  function window_(width: number) {
    const listeners = new Set<() => void>()
    let current = width
    window.matchMedia = (query: string) => {
      const max = Number(/max-width: (\d+)px/.exec(query)?.[1])
      return {
        get matches() {
          return current <= max
        },
        addEventListener: (_: string, listener: () => void) => listeners.add(listener),
        removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
      } as unknown as MediaQueryList
    }
    return (next: number) => {
      current = next
      for (const listener of listeners) listener()
    }
  }

  it('follows the width of the window with the same two limits', () => {
    const resize = window_(1200)
    const { result } = renderHook(() => useLayout())
    expect(result.current).toBe('wide')
    for (const width of [900, 601, 600, 320, 1000]) {
      act(() => {
        resize(width)
      })
      expect(result.current, String(width)).toBe(layoutFor(width))
    }
  })
})
