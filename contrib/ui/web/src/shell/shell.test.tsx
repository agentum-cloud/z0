// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../../testdata/config.golden.json'
import icons from '../locales/icons.json'
import type { MenuConfig, UIConfig } from '../config'
import { PrefixContext } from '../router'
import { ICONS } from './icons'
import { cleanMenu, initials, isCurrent, letters } from './menu'
import { Shell } from './shell'

const OWN: MenuConfig = { group: '', icon: '', system: false, links: [{ path: '/customers', label: 'Customers', one: 'customer' }, { path: '/orders', label: 'Orders', one: 'order' }] }
const SYSTEM: MenuConfig = { group: '', icon: '', system: true, links: [{ path: '/decisions', label: 'Decisions', one: 'decision' }] }

let width = 1200

// jsdom lays nothing out: the width is what `matchMedia` answers, and Radix measures with an observer that never fires. The cookies are a map of names.
beforeEach(() => {
  width = 1200
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: width < Number(/width < (\d+)px/.exec(query)?.[1] ?? 0), addEventListener: () => undefined, removeEventListener: () => undefined }))
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  document.documentElement.className = ''
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  for (const cookie of ['sidebar_state', 'z0_mode']) document.cookie = `${cookie}=; path=/; max-age=0`
  document.cookie = 'z0_menu=; path=/app; max-age=0'
  window.history.replaceState(null, '', '/')
})

function shell({ path = '/orders', menus = [OWN, SYSTEM], ...more }: { path?: string; menus?: MenuConfig[] } & Partial<UIConfig> = {}) {
  const config: UIConfig = { ...golden, ...more }
  return render(
    <PrefixContext value="/app">
      <Shell config={config} menus={menus} path={path} trail={{ title: 'Orders' }}>
        <h1>content</h1>
      </Shell>
    </PrefixContext>,
  )
}

const system = () => screen.getByRole('button', { name: 'System' })

describe('the shell on a desk', () => {
  it('begins with the skip link, and says the name of the application and where the person is', () => {
    const { container } = shell()
    expect(container.querySelector('a')?.getAttribute('href')).toBe('#content')
    expect(container.querySelector('#content')?.contains(screen.getByRole('heading', { level: 1 }))).toBe(true)
    expect(screen.getByRole('link', { name: 'Northwind Orders' }).getAttribute('href')).toBe('/app/')
    expect(within(screen.getByRole('navigation', { name: 'Where you are' })).getByText('Orders')).toBeTruthy()
  })

  it('marks the page shown with aria-current="page", and the list a record is in with "true"', () => {
    const marked = (value: string) => within(screen.getByRole('navigation', { name: 'Main menu' })).getAllByRole('link').filter((a) => a.getAttribute('aria-current') === value).map((a) => a.textContent)
    shell()
    expect(marked('page')).toEqual(['Orders'])
    cleanup()
    shell({ path: '/orders/42' })
    expect(marked('page')).toEqual([])
    expect(marked('true')).toEqual(['Orders'])
  })

  it('has the group of the system closed at first, open when the page is in it, and none when there is nothing in it', () => {
    shell()
    expect(system().getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('link', { name: 'Decisions' })).toBeNull()
    fireEvent.click(system())
    expect(screen.getByRole('link', { name: 'Decisions' }).getAttribute('href')).toBe('/app/decisions')
    cleanup()
    shell({ path: '/decisions/7' })
    expect(system().getAttribute('aria-expanded')).toBe('true')
    cleanup()
    shell({ menus: [OWN] })
    expect(screen.queryByRole('button', { name: 'System' })).toBeNull()
  })

  it('folds to its icons and back, and the group of the system opens the sidebar when it is folded', () => {
    shell()
    const sidebar = () => document.querySelector('[data-slot="sidebar"]')?.getAttribute('data-state')
    const toggle = document.querySelector<HTMLElement>('[data-sidebar="trigger"]')
    if (toggle === null) throw new Error('no button of the menu')
    fireEvent.click(toggle)
    expect([sidebar(), toggle.getAttribute('aria-expanded')]).toEqual(['collapsed', 'false'])
    // three icons that are the same say nothing: the letters are for the eye, the name of the link is as it was
    const menu = within(screen.getByRole('navigation', { name: 'Main menu' }))
    expect(['Customers', 'Orders'].map((name) => menu.getByRole('link', { name }).firstElementChild?.textContent)).toEqual(['Cu', 'Or'])
    fireEvent.click(system())
    expect([sidebar(), system().getAttribute('aria-expanded')]).toEqual(['expanded', 'true'])
  })

  it('begins folded where the page would have no room for a table beside it, and otherwise as the person left it', () => {
    const state = () => document.querySelector('[data-slot="sidebar"]')?.getAttribute('data-state')
    const was = window.innerWidth
    window.innerWidth = 768
    shell()
    expect(state()).toBe('collapsed')
    cleanup()
    document.cookie = 'sidebar_state=true; path=/'
    shell()
    expect(state()).toBe('expanded')
    window.innerWidth = was
  })

  it('draws a hostile label as text', () => {
    shell({ menus: [{ ...OWN, links: [{ path: '/x', label: '<img src=x onerror=alert(1)>', one: 'x' }] }] })
    expect(document.querySelector('img')).toBeNull()
    expect(screen.getByRole('link', { name: '<img src=x onerror=alert(1)>' })).toBeTruthy()
  })
})

describe('the groups an application has made of its menu', () => {
  const SELL: MenuConfig = { group: 'Sell', icon: 'cart', system: false, links: [{ path: '/quotes', label: 'Quotes', one: 'quote' }, { path: '/orders', label: 'Orders', one: 'order' }] }
  const STOCK: MenuConfig = { group: 'Stock and shelves', icon: '', system: false, links: [{ path: '/products', label: 'Products', one: 'product' }] }
  const LEFT: MenuConfig = { group: '', icon: '', system: false, links: [{ path: '/customers', label: 'Customers', one: 'customer' }] }
  const menus = [SELL, STOCK, LEFT, SYSTEM]
  const group = (name: string) => screen.getByRole('button', { name })
  const open = () => ['Sell', 'Stock and shelves', 'System'].filter((name) => group(name).getAttribute('aria-expanded') === 'true')
  const menu = () => within(screen.getByRole('navigation', { name: 'Main menu' }))

  it('stand before what is in none and before the system, and the one the page is in is open', () => {
    shell({ menus })
    expect([...screen.getByRole('navigation', { name: 'Main menu' }).querySelectorAll('button, a')].map((e) => e.textContent)).toEqual(['Sell', 'Quotes', 'Orders', 'Stock and shelves', 'Customers', 'System'])
    expect(open()).toEqual(['Sell'])
    cleanup()
    const PAGES: MenuConfig = { group: '', icon: '', system: false, links: [{ path: '/board', label: 'Board', one: '' }] }
    shell({ menus: [PAGES, ...menus], path: '/board' }) // the pages of the application stand before its groups
    expect([...screen.getByRole('navigation', { name: 'Main menu' }).querySelectorAll('button, a')].map((e) => e.textContent)).toEqual(['Board', 'Sell', 'Stock and shelves', 'Customers', 'System'])
  })

  it('open and close, and are the next time as this person has left them, and as they were for another', () => {
    window.history.replaceState(null, '', '/app/customers') // (a cookie of the pages is read under their prefix alone)
    shell({ menus, path: '/customers' })
    expect(open()).toEqual([])
    fireEvent.click(group('Stock and shelves'))
    fireEvent.click(group('System'))
    fireEvent.click(group('Sell'))
    fireEvent.click(group('Sell'))
    expect(open()).toEqual(['Stock and shelves', 'System'])
    expect(document.cookie).not.toContain('shelves') // no word of the menu stays in the browser
    cleanup()
    shell({ menus, path: '/orders' })
    expect(open()).toEqual(['Sell', 'Stock and shelves', 'System'])
    cleanup()
    shell({ menus, path: '/customers' }) // the page was in "Sell", which nobody opened
    expect(open()).toEqual(['Stock and shelves', 'System'])
    cleanup()
    shell({ menus, path: '/customers', user: { ...golden.user, mark: 'fedcba9876543210' } })
    expect(open()).toEqual([])
  })

  it('have their icon, or the letters of their name where the menu is folded, and each name of Go has a picture', () => {
    shell({ menus, path: '/customers' })
    expect(group('Sell').querySelectorAll('svg')).toHaveLength(2) // and the arrow
    expect(group('Stock and shelves').querySelectorAll('svg')).toHaveLength(1)
    const toggle = document.querySelector<HTMLElement>('[data-sidebar="trigger"]')
    if (toggle === null) throw new Error('no button of the menu')
    fireEvent.click(toggle)
    expect(group('Stock and shelves').firstElementChild?.textContent).toBe('SS')
    fireEvent.click(group('Stock and shelves'))
    expect(menu().getByRole('link', { name: 'Products' })).toBeTruthy()
    expect(Object.keys(ICONS)).toEqual(icons)
  })
})

describe('the shell on a phone', () => {
  const open = () => {
    fireEvent.click(screen.getByRole('button', { name: 'Open or close the menu' }))
    return screen.getByRole('dialog')
  }

  it('has no sidebar until the button opens the sheet, and a click on a link closes it', async () => {
    width = 390
    shell()
    expect(screen.queryByRole('navigation', { name: 'Main menu' })).toBeNull()
    fireEvent.click(within(open()).getByRole('link', { name: 'Customers' }))
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })
  })

  it('gives the focus back to its button when the sheet is closed with Escape', async () => {
    width = 390
    shell()
    fireEvent.keyDown(open(), { key: 'Escape' })
    await waitFor(() => {
      expect(document.activeElement?.getAttribute('data-sidebar')).toBe('trigger')
    })
  })

  it('takes the width at which the menu is a sheet from the config', () => {
    width = 900
    shell({ breakpoint: 1024 })
    expect(document.querySelector('[data-slot="sidebar"]')).toBeNull()
    cleanup()
    width = 700
    shell({ breakpoint: 600 })
    expect(document.querySelector('[data-slot="sidebar"]')).toBeTruthy()
  })

  it('keeps the person and the theme in reach when the menu holds nothing', () => {
    width = 390
    shell({ menus: [] })
    expect(within(open()).getByRole('button', { name: /Ada Lovelace/ })).toBeTruthy()
  })
})

describe('the person at the foot', () => {
  const menu = () => {
    fireEvent.keyDown(screen.getByRole('button', { name: /Ada Lovelace/ }), { key: 'Enter' })
    return screen.getByRole('menu')
  }

  it('sets the theme at once and keeps it in the cookie', () => {
    shell()
    expect(within(menu()).getAllByRole('menuitemradio').map((item) => [item.textContent, item.getAttribute('aria-checked')])).toEqual([
      ['Light', 'false'],
      ['Dark', 'false'],
      ['System', 'true'],
    ])
    const jar = vi.spyOn(document, 'cookie', 'set')
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Dark' }))
    expect(document.documentElement.className).toBe('dark')
    expect(jar).toHaveBeenCalledWith(expect.stringMatching(/^z0_mode=dark; Path=\/app; /))
    jar.mockRestore()
  })

  it('leads to the account and signs out by plain links of the application, and has none when the application gave none or one that is no path of it', () => {
    shell()
    expect(within(menu()).getAllByRole('menuitem').map((item) => [item.textContent, item.getAttribute('href')])).toEqual([
      ['Your account', '/account'],
      ['Sign out', '/end_session'],
    ])
    for (const href of [undefined, 'javascript:alert(1)', '//evil.example/x']) {
      cleanup()
      const config: UIConfig = { ...golden }
      delete config.logout
      delete config.account
      render(
        <PrefixContext value="/app">
          <Shell config={href === undefined ? config : { ...config, logout: href, account: href }} menus={[OWN]} path="/orders" trail={{ title: 'Orders' }}>
            x
          </Shell>
        </PrefixContext>,
      )
      expect(within(menu()).queryByRole('menuitem')).toBeNull()
    }
  })
})

describe('the menu', () => {
  it('drops a link that leads out of the app and a group left empty, and keeps the order', () => {
    const link = (path: string) => ({ path, label: path.slice(1), one: 'x' })
    const hostile = { group: 'Hostile', icon: '', system: false, links: [link('/../login'), link('/a\\b')] }
    const mixed = { group: 'Lookup', icon: '', system: false, links: [link('/customers'), link('//evil.example'), { path: 'javascript:alert(1)', label: 'x', one: 'x' }] }
    expect(cleanMenu('/app', [mixed, hostile, SYSTEM])).toEqual([{ ...mixed, links: [link('/customers')] }, SYSTEM])
  })

  it('is not in a list whose name only begins the same way', () => {
    expect(isCurrent({ path: '/orders', label: 'Orders', one: 'order' }, '/orders_archive')).toBeUndefined()
  })

  it('shortens a name to its first and last letters, whole characters', () => {
    expect(['Ada Lovelace', 'Nguyễn Thị Ánh', 'ada@example.com', 'ada.lovelace@example.com', '\u{1F600} x', 'orders', ''].map(initials)).toEqual(['AL', 'NÁ', 'A', 'AL', '\u{1F600}X', 'O', ''])
    expect(['Orders', 'purchase orders', 'x', 'Ánh', ''].map(letters)).toEqual(['Or', 'PO', 'X', 'Án', ''])
  })
})
