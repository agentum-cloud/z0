// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { App } from './app'
import type { UIConfig } from './config'

const config: UIConfig = golden

/** A wide window: no query matches. */
beforeEach(() => {
  window.matchMedia = () => ({ matches: false, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as MediaQueryList
})

afterEach(() => {
  cleanup()
  Reflect.deleteProperty(window, 'matchMedia')
})

function open(path: string) {
  window.history.replaceState(null, '', path)
  render(<App config={config} />)
}

describe('App', () => {
  it('draws the page of the address in the shell, with the menu of the config', () => {
    open('/app/purchase_orders')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('List of purchase_orders')
    expect(screen.getByRole('link', { name: 'Purchase orders' }).getAttribute('aria-current')).toBe('page')
    expect(screen.getByRole('main').contains(screen.getByRole('heading', { level: 1 }))).toBe(true)
  })

  it('does not hide a page that the menu does not list: its screen is drawn and the API answers for it', () => {
    open('/app/secrets/1f2e/edit')
    expect(screen.queryByRole('link', { name: /secrets/i })).toBeNull()
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Edit record 1f2e of secrets')
  })

  it('draws the declared pages, the home page, and a page that does not exist', () => {
    open('/app/reports')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Page /reports')
    cleanup()
    open('/app')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Home')
    cleanup()
    open('/app/orders/a%2Fb')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('This page does not exist')
    cleanup()
    open('/login')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('This page does not exist')
  })

  it('follows a click on the menu and the back button, with no page load', () => {
    open('/app')
    fireEvent.click(screen.getByRole('link', { name: 'Purchase orders' }))
    expect(window.location.pathname).toBe('/app/purchase_orders')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('List of purchase_orders')
    expect(document.activeElement).toBe(screen.getByRole('main'))
    act(() => {
      window.history.replaceState(null, '', '/app')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Home')
  })
})
