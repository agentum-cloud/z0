// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { MenuConfig } from '../config'
import { PrefixContext } from '../router'
import type { Layout } from './layout'
import { Shell } from './shell'

// jsdom has no modal dialog: a test that draws the sheet puts stubs on the prototype, and they go back as they were after each test.
const dialogOriginals = ['showModal', 'close'].map((name) => [name, Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, name)] as const)

afterEach(() => {
  cleanup()
  for (const [name, descriptor] of dialogOriginals) {
    if (descriptor === undefined) Reflect.deleteProperty(HTMLDialogElement.prototype, name)
    else Object.defineProperty(HTMLDialogElement.prototype, name, descriptor)
  }
})

const GROUPS: MenuConfig[] = [
  { group: 'Lookup', links: [{ path: '/customers', label: 'Customers' }, { path: '/products', label: 'Products' }] },
  { group: 'Operations', links: [{ path: '/orders', label: 'Orders' }, { path: '/invoices', label: 'Invoices' }, { path: '/payments', label: 'Payments' }] },
]

/** Six destinations: one more than a phone's bar holds. */
const MANY: MenuConfig[] = [...GROUPS, { group: 'Reports', links: [{ path: '/reports', label: 'Reports' }] }]

function shell(layout: Layout, path = '/', groups: MenuConfig[] = GROUPS, logout?: string) {
  return render(
    <PrefixContext value="/app">
      <Shell layout={layout} groups={groups} path={path} logout={logout}>
        <h1>content</h1>
      </Shell>
    </PrefixContext>,
  )
}

/** What a Tab key visits, in order: the focusable elements in document order (nothing here sets a positive tabindex). */
const tabOrder = (root: HTMLElement) => Array.from(root.querySelectorAll<HTMLElement>('a[href], button, [tabindex]:not([tabindex="-1"])')).map((e) => e.textContent)

describe('Shell on a wide screen', () => {
  it('draws the sidebar with the groups, and the skip link comes first and leads to main', () => {
    const { container } = shell('wide')
    expect(tabOrder(container)).toEqual(['Skip to the content', 'Customers', 'Products', 'Orders', 'Invoices', 'Payments'])
    const skip = screen.getByRole('link', { name: 'Skip to the content' })
    expect(skip.getAttribute('href')).toBe('#main')
    expect(screen.getByRole('main').id).toBe('main')
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual(['Lookup', 'Operations'])
    expect(screen.getByRole('navigation', { name: 'Main menu' })).toBeTruthy()
  })

  it('marks the page shown with aria-current="page", and only that one; the section it is in gets "true"', () => {
    const marked = (value: string) => screen.getAllByRole('link').filter((a) => a.getAttribute('aria-current') === value).map((a) => a.textContent)
    const { unmount } = shell('wide', '/orders')
    expect(marked('page')).toEqual(['Orders'])
    expect(marked('true')).toEqual([])
    unmount()
    shell('wide', '/orders/42')
    expect(marked('page')).toEqual([])
    expect(marked('true')).toEqual(['Orders'])
  })

  it('moves the focus with the arrow keys, Home and End, and leaves other keys alone', () => {
    shell('wide')
    const links = ['Customers', 'Products', 'Orders', 'Invoices', 'Payments'].map((name) => screen.getByRole('link', { name }))
    links[0]?.focus()
    const press = (key: string, init: KeyboardEventInit = {}) => fireEvent.keyDown(document.activeElement ?? document.body, { key, ...init })
    press('ArrowDown')
    expect(document.activeElement).toBe(links[1])
    press('ArrowDown')
    expect(document.activeElement).toBe(links[2])
    press('ArrowUp')
    expect(document.activeElement).toBe(links[1])
    press('End')
    expect(document.activeElement).toBe(links[4])
    press('ArrowDown')
    expect(document.activeElement).toBe(links[0])
    press('ArrowUp')
    expect(document.activeElement).toBe(links[4])
    press('Home')
    expect(document.activeElement).toBe(links[0])
    expect(press('a')).toBe(true)
    expect(press('ArrowDown', { ctrlKey: true })).toBe(true)
    expect(document.activeElement).toBe(links[0])
  })

  it('draws a hostile label as text and never an address that leaves the app', () => {
    const hostile: MenuConfig[] = [
      {
        group: '<script>alert(1)</script>',
        links: [
          { path: '/orders', label: '<img src=x onerror=alert(1)>' },
          { path: 'javascript:alert(1)', label: 'js' },
          { path: '//evil.example/x', label: 'evil' },
          { path: '/../login', label: 'climb' },
        ],
      },
    ]
    const { container } = shell('wide', '/', hostile)
    expect(container.querySelector('img, script')).toBeNull()
    expect(screen.getByText('<img src=x onerror=alert(1)>')).toBeTruthy()
    const hrefs = screen.getAllByRole('link').map((a) => a.getAttribute('href'))
    expect(hrefs).toEqual(['#main', '/app/orders'])
  })

  it('draws no menu from groups that hold nothing a person may open', () => {
    shell('wide', '/', [])
    expect(screen.queryAllByRole('link').map((a) => a.textContent)).toEqual(['Skip to the content'])
  })
})

describe('Shell sign-out link', () => {
  it('draws a plain anchor to the path the config gives, after the menu, and none when the config gives none', () => {
    const { unmount } = shell('wide', '/', GROUPS, '/end_session')
    const out = screen.getByRole('link', { name: 'Sign out' })
    expect(out.getAttribute('href')).toBe('/end_session') // not under the prefix: the application's own page, followed by the browser
    expect(out.getAttribute('onclick')).toBeNull()
    expect(screen.getAllByRole('link').at(-1)).toBe(out)
    unmount()
    shell('wide')
    expect(screen.queryByRole('link', { name: 'Sign out' })).toBeNull()
  })

  it('draws no link for an address that leaves the application', () => {
    for (const bad of ['javascript:alert(1)', '//evil.example/x', 'https://evil.example/x', '/a b', '']) {
      const { unmount } = shell('wide', '/', GROUPS, bad)
      expect(screen.queryByRole('link', { name: 'Sign out' }), bad).toBeNull()
      unmount()
    }
  })

  it('keeps its name for a screen reader on the rail, and is in the sheet of a phone that has few destinations', () => {
    const { unmount } = shell('rail', '/', GROUPS, '/end_session')
    expect(screen.getByRole('link', { name: 'Sign out' }).getAttribute('title')).toBe('Sign out')
    unmount()
    Object.assign(HTMLDialogElement.prototype, { showModal: vi.fn(), close: vi.fn() })
    shell('phone', '/', [{ group: 'Operations', links: GROUPS[1]?.links.slice(0, 2) ?? [] }], '/end_session')
    expect(screen.getByRole('button', { name: 'More' })).toBeTruthy()
    const sheet = screen.getByLabelText('All sections', { selector: 'dialog' }) // closed: not in the accessibility tree yet
    expect(within(sheet).getByRole('link', { name: 'Sign out', hidden: true }).getAttribute('href')).toBe('/end_session')
  })

  it('draws no heading for the group of the default menu, which has no name', () => {
    shell('wide', '/', [{ group: '', links: [{ path: '/orders', label: 'Orders' }] }])
    expect(screen.queryAllByRole('heading', { level: 2 })).toEqual([])
    expect(screen.getByRole('link', { name: 'Orders' })).toBeTruthy()
  })
})

describe('Shell as an icon rail', () => {
  it('keeps every label for a screen reader and as the title, and shows a glyph', () => {
    shell('rail')
    const orders = screen.getByRole('link', { name: 'Orders' })
    expect(orders.getAttribute('title')).toBe('Orders')
    expect(within(orders).getByText('O').getAttribute('aria-hidden')).toBe('true')
    expect(within(orders).getByText('Orders').className).toContain('sr-only')
    expect(screen.getAllByRole('heading', { level: 2, hidden: true }).every((h) => h.className.includes('sr-only'))).toBe(true)
  })
})

describe('Shell on a phone', () => {
  it('has no sidebar, a bar of four tabs and More when the menu is longer than five', () => {
    shell('phone', '/products', MANY)
    expect(screen.queryByRole('navigation', { name: 'Main menu' })).toBeNull()
    const bar = screen.getByRole('navigation', { name: 'Main sections' })
    expect(within(bar).getAllByRole('link').map((a) => a.textContent)).toEqual(['Customers', 'Products', 'Orders', 'Invoices'])
    expect(within(bar).getByRole('link', { name: 'Products' }).getAttribute('aria-current')).toBe('page')
    expect(within(bar).getByRole('button', { name: 'More' })).toBeTruthy()
  })

  it('opens the whole menu in a sheet from More, and closes it when a link is followed', () => {
    const showModal = vi.fn(function (this: HTMLDialogElement) {
      this.setAttribute('open', '')
    })
    const close = vi.fn(function (this: HTMLDialogElement) {
      this.removeAttribute('open')
    })
    Object.assign(HTMLDialogElement.prototype, { showModal, close })
    window.history.replaceState(null, '', '/app')
    shell('phone', '/', MANY)
    fireEvent.click(screen.getByRole('button', { name: 'More' }))
    expect(showModal).toHaveBeenCalledTimes(1)
    const sheet = screen.getByRole('dialog', { name: 'All sections' })
    expect(within(sheet).getAllByRole('link').map((a) => a.textContent)).toEqual(['Customers', 'Products', 'Orders', 'Invoices', 'Payments', 'Reports'])
    fireEvent.click(within(sheet).getByRole('link', { name: 'Payments' }))
    expect(close).toHaveBeenCalledTimes(1)
    expect(window.location.pathname).toBe('/app/payments')
  })

  it('has no More button when five destinations fit the bar', () => {
    shell('phone', '/', [{ group: 'Operations', links: GROUPS[1]?.links.slice(0, 2) ?? [] }])
    expect(screen.queryByRole('button', { name: 'More' })).toBeNull()
  })
})

describe('the dialog stubs', () => {
  // The tests above stub the prototype; this one runs after them in the file and finds it as it was.
  it('do not outlive the test that made them', () => {
    for (const [name, descriptor] of dialogOriginals) expect(Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, name), name).toEqual(descriptor)
  })
})
