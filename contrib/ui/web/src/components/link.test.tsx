// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PrefixContext } from '../router'
import { Link } from './link'

afterEach(cleanup)

/** Clicks and says whether the app took the click over (it called `preventDefault`); the browser's own navigation is cancelled after, as jsdom has none. */
function click(element: Element, init?: MouseEventInit): boolean {
  let taken = false
  const last = (event: Event) => {
    taken = event.defaultPrevented
    event.preventDefault()
  }
  document.addEventListener('click', last)
  fireEvent.click(element, init)
  document.removeEventListener('click', last)
  return taken
}

function link(to: string, props: Record<string, unknown> = {}) {
  render(
    <PrefixContext value="/app">
      <Link to={to} {...props}>
        go
      </Link>
    </PrefixContext>,
  )
  return screen.getByText('go')
}

describe('Link', () => {
  it('is a real anchor with the address behind the prefix', () => {
    expect(link('/orders/42').getAttribute('href')).toBe('/app/orders/42')
  })

  it('takes a plain left click over: the history gets the address and onNavigate is called', () => {
    window.history.replaceState(null, '', '/app')
    const onNavigate = vi.fn()
    expect(click(link('/orders', { onNavigate }))).toBe(true)
    expect(window.location.pathname).toBe('/app/orders')
    expect(onNavigate).toHaveBeenCalledTimes(1)
  })

  it('leaves to the browser a click with a modifier, another button, a target or a download', () => {
    window.history.replaceState(null, '', '/app')
    const onNavigate = vi.fn()
    const a = link('/orders', { onNavigate, target: '_blank' })
    expect(click(a)).toBe(false)
    cleanup()
    const b = link('/orders', { onNavigate, download: '' })
    expect(click(b)).toBe(false)
    cleanup()
    const c = link('/orders', { onNavigate })
    for (const init of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }, { button: 2 }]) expect(click(c, init), JSON.stringify(init)).toBe(false)
    expect(window.location.pathname).toBe('/app')
    expect(onNavigate).not.toHaveBeenCalled()
  })

  it('makes no address of a path that leads out of the app, and never navigates to it', () => {
    window.history.replaceState(null, '', '/app')
    for (const to of ['//evil.example/x', 'javascript:alert(1)', 'https://evil.example', '/../login', '/\\evil.example']) {
      const a = link(to)
      expect(a.hasAttribute('href'), to).toBe(false)
      expect(click(a), to).toBe(false)
      cleanup()
    }
    expect(window.location.pathname).toBe('/app')
  })
})
