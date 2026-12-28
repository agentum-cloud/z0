// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../../testdata/config.golden.json'
import oldConfig from '../../../testdata/config.v0.7.0.json'
import { problemOf, serve } from '../__fixtures__/service'
import type { MenuConfig, UIConfig } from '../config'
import { HypermediaContext } from '../logic/client'
import { PrefixContext } from '../router'
import { createHypermedia } from '../sdk'
import { cleanMenu, findPlaces, initials, isCurrent, letters, menuOf, placesOf } from './menu'
import { Shell } from './shell'

const old: UIConfig = oldConfig
const OWN: MenuConfig = { group: '', icon: '', system: false, links: [{ path: '/customers', label: 'Customers', one: 'customer' }, { path: '/orders', label: 'Orders', one: 'order' }] }
const SYSTEM: MenuConfig = { group: '', icon: '', system: true, links: [{ path: '/decisions', label: 'Decisions', one: 'decision' }] }

let width = 1200

// jsdom lays nothing out: the width is what `matchMedia` answers, and Radix measures with an observer that never fires. The cookies are a map of names.
beforeEach(() => {
  width = 1200
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: width < Number(/width < (\d+)px/.exec(query)?.[1] ?? 0), addEventListener: () => undefined, removeEventListener: () => undefined }))
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  Element.prototype.scrollIntoView = () => undefined
  document.documentElement.className = ''
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  for (const cookie of ['sidebar_state', 'z0_mode']) document.cookie = `${cookie}=; path=/; max-age=0`
  document.cookie = 'z0_menu=; path=/app; max-age=0'
  window.history.replaceState(null, '', '/')
})

/** The service, which the menu asks what waits; nobody here may read that. */
const Api = ({ children }: { children: ReactNode }) => <HypermediaContext value={createHypermedia(serve(() => problemOf(403, 'Forbidden', 'no')).transport)}>{children}</HypermediaContext>

function shell({ path = '/orders', menus = [OWN, SYSTEM], title = 'Orders', ...more }: { path?: string; menus?: MenuConfig[]; title?: string } & Partial<UIConfig> = {}) {
  const config: UIConfig = { ...golden, ...more }
  return render(
    <PrefixContext value="/app">
      <Api>
        <Shell config={config} menus={menus} path={path} trail={{ title }}>
          <h1>content</h1>
        </Shell>
      </Api>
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

  it('has a way to read a name whole that is cut in the line at the top, and none for one that is not', async () => {
    const long = 'Cancel what nobody approves: Bakery of the old town and its four daughters'
    const whole = { name: /^Show the whole text/ }
    shell({ title: long })
    expect(screen.queryByRole('button', whole)).toBeNull()
    cleanup()
    const isCut = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockReturnValue(900)
    shell({ title: long })
    const trail = screen.getByRole('navigation', { name: 'Where you are' })
    fireEvent.click(within(trail).getByRole('button', whole))
    expect((await screen.findByRole('dialog')).textContent).toBe(long)
    isCut.mockRestore()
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

  it('folds to its icons and back', () => {
    shell()
    const sidebar = () => document.querySelector('[data-slot="sidebar"]')?.getAttribute('data-state')
    const toggle = document.querySelector<HTMLElement>('[data-sidebar="trigger"]')
    if (toggle === null) throw new Error('no button of the menu')
    fireEvent.click(toggle)
    expect([sidebar(), toggle.getAttribute('aria-expanded')]).toEqual(['collapsed', 'false'])
    // three icons that are the same say nothing: the letters are for the eye, the name of the link is as it was
    const menu = within(screen.getByRole('navigation', { name: 'Main menu' }))
    expect(['Customers', 'Orders'].map((name) => menu.getByRole('link', { name }).firstElementChild?.textContent)).toEqual(['Cu', 'Or'])
    fireEvent.click(toggle)
    expect(sidebar()).toBe('expanded')
  })

  it('opens what is under an entry beside its icon when it is folded, gives the icon the focus again, and gives it to the page a link of it leads to', async () => {
    document.cookie = 'sidebar_state=false; path=/'
    shell()
    system().focus()
    fireEvent.keyDown(system(), { key: 'Enter' })
    const panel = await screen.findByRole('menu')
    expect(document.querySelector('[data-slot="sidebar"]')?.getAttribute('data-state')).toBe('collapsed')
    expect(within(panel).getByRole('menuitem', { name: 'Decisions' }).getAttribute('href')).toBe('/app/decisions')
    fireEvent.keyDown(panel, { key: 'Escape' })
    await waitFor(() => { expect(document.activeElement).toBe(system()) })
    fireEvent.keyDown(system(), { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Decisions' }))
    expect(window.location.pathname).toBe('/app/decisions')
    await waitFor(() => { expect(document.activeElement?.id).toBe('content') })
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
  const link = (name: string, more: object = {}) => ({ path: `/${name}`, label: name.charAt(0).toUpperCase() + name.slice(1), one: name, ...more })
  const paid = { submenu: 'Payments', submenuIcon: 'banknote' }
  const SELL: MenuConfig = { group: 'Sell', icon: 'cart', system: false, links: [link('quotes'), link('orders')] }
  const MONEY: MenuConfig = { group: 'Money', icon: '', system: false, links: [link('invoices', { icon: 'receipt-text' }), link('payments', paid), link('runs', paid), link('accounts')] }
  const LEFT: MenuConfig = { group: '', icon: '', system: false, links: [link('customers')] }
  const menus = [SELL, MONEY, LEFT, SYSTEM]
  const menu = () => within(screen.getByRole('navigation', { name: 'Main menu' }))
  const button = (name: string) => menu().getByRole('button', { name })
  const drawn = () => [...screen.getByRole('navigation', { name: 'Main menu' }).querySelectorAll('button, a')].map((e) => e.textContent)
  const open = () => ['Sell', 'Money', 'Payments', 'System'].filter((name) => menu().queryByRole('button', { name })?.getAttribute('aria-expanded') === 'true')

  it('are sections that are open and entries that open, in the order given, before what is in none and the system', () => {
    shell({ menus, path: '/customers' })
    expect(drawn()).toEqual(['Sell', 'Money', 'Invoices', 'Payments', 'Accounts', 'Customers', 'System'])
    expect(open()).toEqual(['Money'])
    fireEvent.click(button('Payments'))
    expect(drawn()).toEqual(['Sell', 'Money', 'Invoices', 'Payments', 'All payments', 'Runs', 'Accounts', 'Customers', 'System'])
    cleanup()
    shell({ menus: [{ ...LEFT, links: [link('board', { one: '' })] }, ...menus], path: '/runs' })
    expect(drawn()).toEqual(['Board', 'Sell', 'Money', 'Invoices', 'Payments', 'All payments', 'Runs', 'Accounts', 'Customers', 'System'])
    expect(open()).toEqual(['Money', 'Payments']) // the page is in both
  })

  it('have a line between a section and what is in none, which is there when the section is closed too', () => {
    const lines = () => [...document.querySelectorAll('nav [data-slot="sidebar-separator"]')].map((e) => [e.previousElementSibling?.textContent, e.nextElementSibling?.textContent])
    shell({ menus: [{ ...MONEY, group: 'Buy' }, LEFT, SYSTEM], path: '/orders' })
    expect(lines()).toEqual([['BuyInvoicesPaymentsAccounts', 'Customers']])
    fireEvent.click(button('Buy'))
    expect(lines()).toEqual([['Buy', 'Customers']])
    cleanup()
    shell({ menus: [MONEY, SELL], path: '/customers' }) // an entry that opens, behind a section
    expect(lines()).toEqual([['MoneyInvoicesPaymentsAccounts', 'Sell']])
    cleanup()
    shell({ menus: [LEFT, MONEY], path: '/customers' })
    expect(lines()).toEqual([])
  })

  it('say where the page is when what it is in is closed', () => {
    const marked = () => [...document.querySelectorAll('nav[aria-label="Main menu"] [aria-current]')].map((e) => [e.textContent, e.getAttribute('aria-current')])
    shell({ menus, path: '/runs' })
    expect(marked()).toEqual([['Runs', 'page']])
    fireEvent.click(button('Payments'))
    expect(marked()).toEqual([['Payments', 'true']])
    fireEvent.click(button('Money'))
    expect(marked()).toEqual([['Money', 'true']])
  })

  it('open and close, and are the next time as this person has left them, and as they were for another', () => {
    window.history.replaceState(null, '', '/app/customers') // (a cookie of the pages is read under their prefix alone)
    shell({ menus, path: '/customers' })
    fireEvent.click(button('Payments'))
    fireEvent.click(button('System'))
    fireEvent.click(button('Money'))
    fireEvent.click(button('Sell'))
    fireEvent.click(button('Sell'))
    expect(open()).toEqual(['System'])
    expect(document.cookie).not.toMatch(/money|payments/i) // no word of the menu stays in the browser
    cleanup()
    shell({ menus, path: '/orders' })
    expect(open()).toEqual(['Sell', 'System'])
    fireEvent.click(button('Money'))
    expect(open()).toEqual(['Sell', 'Money', 'Payments', 'System'])
    cleanup()
    shell({ menus, path: '/customers' }) // the page was in "Sell", which nobody opened
    expect(open()).toEqual(['Money', 'Payments', 'System'])
    cleanup()
    shell({ menus, path: '/customers', user: { ...golden.user, mark: 'fedcba9876543210' } })
    expect(open()).toEqual(['Money'])
    cleanup()
    document.cookie = `z0_menu=${golden.user.mark}.0.x.-.9_9_9; path=/app` // (what v0.7.0 wrote, and what is none)
    shell({ menus, path: '/customers' })
    expect(open()).toEqual(['Sell', 'Money'])
  })

  it('have the icons of the config and never another, and the letters of a name that has none where the menu is folded, with nothing folded away', () => {
    shell({ menus, path: '/customers' })
    const paths = (name: string, role = 'link') => [...menu().getByRole(role, { name }).querySelectorAll('path')].map((e) => e.getAttribute('d'))
    expect(paths('Invoices')).toEqual([golden.icons['receipt-text']])
    expect(paths('Sell', 'button')).toEqual([golden.icons.cart, 'm9 18 6-6-6-6']) // and the arrow
    expect(paths('Customers')).toEqual([])
    expect(menu().getByRole('link', { name: 'Customers' }).querySelectorAll('circle')).toHaveLength(1) // (a mark that is the same for each: no gap, and no guess)
    fireEvent.click(button('Money'))
    const toggle = document.querySelector<HTMLElement>('[data-sidebar="trigger"]')
    if (toggle === null) throw new Error('no button of the menu')
    fireEvent.click(toggle)
    expect(drawn()).toEqual(['Sell', 'Invoices', 'Payments', 'AcAccounts', 'CuCustomers', 'System'])
  })

  it('are read of a config of v0.7.0, which has the names of its icons and no drawing', () => {
    render(
      <PrefixContext value="/app">
        <Api>
          <Shell config={old} menus={old.menus} path="/purchase_orders" trail={{ title: 'Purchase orders' }}>
            x
          </Shell>
        </Api>
      </PrefixContext>,
    )
    expect(drawn()).toEqual(['Operations', 'Purchase orders', 'System'])
  })
})

describe('the search', () => {
  const press = (init: KeyboardEventInit, on: Element = document.body) => fireEvent.keyDown(on, { key: 'k', ...init })
  const box = () => screen.queryByRole('dialog', { name: 'Go to a page' })

  it('goes to a page by a part of its name, with the keys alone, and gives the focus to it', async () => {
    shell()
    press({ ctrlKey: true })
    const typed = within(await screen.findByRole('dialog', { name: 'Go to a page' })).getByRole('combobox')
    expect(document.activeElement).toBe(typed)
    expect(screen.getAllByRole('option').map((e) => e.textContent)).toEqual(['Customers', 'Orders', 'DecisionsSystem'])
    fireEvent.change(typed, { target: { value: 'DÉCI' } })
    expect(screen.getAllByRole('option')).toHaveLength(1)
    fireEvent.keyDown(typed, { key: 'Enter' })
    expect(window.location.pathname).toBe('/app/decisions')
    await waitFor(() => { expect(document.activeElement?.id).toBe('content') })
    expect(box()).toBeNull()
  })

  it('is closed with Escape, and gives the focus back to the button that opened it', async () => {
    shell()
    const search = screen.getByRole('button', { name: 'Search' })
    search.focus()
    fireEvent.click(search)
    fireEvent.change(await screen.findByRole('combobox'), { target: { value: 'nothing' } })
    expect(screen.getAllByText(/^No page is called so\. This finds pages, and no records/).length).toBeGreaterThan(0)
    fireEvent.keyDown(screen.getByRole('combobox'), { key: 'Escape' })
    await waitFor(() => { expect(document.activeElement).toBe(search) })
  })

  it('goes with the page on a desk when the person steps back', async () => {
    window.history.replaceState(null, '', '/app/customers')
    window.history.pushState({ name: 'an order', place: 1 }, '', '/app/orders')
    shell()
    press({ ctrlKey: true })
    await screen.findByRole('dialog', { name: 'Go to a page' })
    window.history.back()
    await waitFor(() => { expect(box()).toBeNull() })
    expect(window.location.pathname).toBe('/app/customers')
  })

  it('takes no key from a field somebody types in, from another combination, or from what lies over the page', () => {
    shell()
    const field = document.createElement('textarea')
    document.body.append(field)
    expect(press({ ctrlKey: true }, field)).toBe(true) // (not prevented)
    field.remove()
    for (const init of [{}, { ctrlKey: true, shiftKey: true }, { metaKey: true, altKey: true }, { ctrlKey: true, metaKey: true }, { ctrlKey: true, repeat: true }]) expect(press(init)).toBe(true)
    fireEvent.keyDown(screen.getByRole('button', { name: /Ada Lovelace/ }), { key: 'Enter' }) // the menu of the person
    expect(press({ metaKey: true })).toBe(true)
    expect(box()).toBeNull()
  })

  it('is not there where there is no page to go to', () => {
    shell({ menus: [] })
    expect(screen.queryByRole('button', { name: 'Search' })).toBeNull()
    expect(press({ ctrlKey: true })).toBe(true)
  })

  it('finds every word that was typed, in any order, and says what a place stands under', () => {
    const places = placesOf(menuOf(golden.menus, golden.icons))
    expect(places.map(({ label, within: over }) => [label, ...over])).toEqual([['Purchase orders', 'Operations'], ['Invoices', 'Money'], ['All payments', 'Money', 'Payments'], ['Payment runs', 'Money', 'Payments'], ['Decisions', 'System']])
    const find = (typed: string) => findPlaces(places, typed).map(({ label }) => label)
    expect([find(''), find('  '), find('runs PAY'), find('ord'), find('x')]).toEqual([places.map(({ label }) => label), places.map(({ label }) => label), ['Payment runs'], ['Purchase orders'], []])
  })

  it('gives first what begins with the text, whatever it is called in the menu, then what has a word that does, then the others; and finds a letter by the plain one', () => {
    const names = (group: string, ...all: string[]): MenuConfig => ({ group, icon: '', system: false, links: all.map((label, i) => ({ path: `/${group}${String(i)}`, label, one: label })) })
    const find = (menus: readonly MenuConfig[], typed: string) => findPlaces(placesOf(menuOf(menus)), typed).map(({ label }) => label)
    const [shop, money] = [names('Shop', 'Repayments', 'Shop payments'), { ...names('Payments', 'Payments', 'Payroll'), icon: 'banknote' }]
    expect(find([shop, money], 'pay')).toEqual(['All payments', 'Payroll', 'Shop payments', 'Repayments'])
    const letters_ = [names('A', 'Đơn hàng', 'Łódź', 'Ørsted', 'Straße', 'İstanbul')]
    expect(['don', 'lodz', 'orsted', 'strasse', 'ist'].map((typed) => find(letters_, typed))).toEqual([['Đơn hàng'], ['Łódź'], ['Ørsted'], ['Straße'], ['İstanbul']])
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

  it('has a button that closes it, and is one step of the history, which the back button takes', async () => {
    width = 390
    window.history.replaceState({ name: 'a list', note: { places: [] }, place: 4 }, '', '/app/orders')
    shell()
    const shut = () => waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    const before = window.history.length
    open()
    expect([window.history.length, window.history.state]).toEqual([before + 1, { name: 'a list', note: { places: [] }, place: 5, over: true }])
    window.history.back()
    await shut()
    expect([window.location.pathname, window.history.state]).toEqual(['/app/orders', { name: 'a list', note: { places: [] }, place: 4 }])
    fireEvent.click(within(open()).getByRole('button', { name: 'Close the menu' }))
    await shut()
    await waitFor(() => { expect(window.history.state).toMatchObject({ place: 4 }) })
    // the page a link leads to takes the place of the menu: one step back is where the person was
    fireEvent.click(within(open()).getByRole('link', { name: 'Customers' }))
    await shut()
    expect(window.history.state).toMatchObject({ place: 5 })
    window.history.back()
    await waitFor(() => { expect(window.location.pathname).toBe('/app/orders') })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('is closed with the search over it by one step back, and the next leaves the page', async () => {
    width = 390
    window.history.replaceState(null, '', '/app/customers')
    window.history.pushState({ name: 'an order', place: 1 }, '', '/app/orders')
    shell()
    fireEvent.click(within(open()).getByRole('button', { name: 'Search' }))
    await screen.findByRole('dialog', { name: 'Go to a page' })
    window.history.back()
    await waitFor(() => { expect(screen.queryAllByRole('dialog', { hidden: true })).toEqual([]) })
    expect(window.location.pathname).toBe('/app/orders')
    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true }) // (a keyboard at a phone: the search alone is a step too)
    await screen.findByRole('dialog', { name: 'Go to a page' })
    expect(window.history.state).toMatchObject({ over: true })
    window.history.back()
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(window.location.pathname).toBe('/app/orders')
    window.history.back()
    await waitFor(() => { expect(window.location.pathname).toBe('/app/customers') })
  })

  it('leaves the step of the menu when the page is loaded again on it', async () => {
    width = 390
    window.history.replaceState({ name: 'a list', place: 4 }, '', '/app/orders')
    window.history.pushState({ name: 'a list', place: 5, over: true }, '')
    shell()
    await waitFor(() => { expect(window.history.state).toEqual({ name: 'a list', place: 4 }) })
  })

  it('has no empty landmark while the sheet is closed', () => {
    width = 390
    shell()
    expect(screen.queryByRole('complementary')).toBeNull()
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
    expect(screen.getByRole('menu')).toBeTruthy() // it stays, for whoever compares two
    expect(jar).toHaveBeenCalledWith(expect.stringMatching(/^z0_mode=dark; Path=\/app; /))
    jar.mockRestore()
  })

  it('leads to the account by a link and signs out by a form, plain ones of the application, and has none when the application gave none or one that is no path of it', () => {
    shell()
    const [account, out] = within(menu()).getAllByRole('menuitem')
    expect([account?.textContent, account?.getAttribute('href')]).toEqual(['Your account', '/account'])
    expect(out?.textContent).toBe('Sign out')
    if (!(out instanceof HTMLButtonElement) || out.form === null) throw new Error('"Sign out" is no button of a form')
    expect([out.type, out.form.method, out.form.getAttribute('action')]).toEqual(['submit', 'post', '/end_session'])
    expect(out.form.elements).toHaveLength(1) // (it sends nothing but the press)
    // the form is still in the page when the browser sends it: one that went away with its menu sends nothing
    const sent = vi.fn((event: Event) => {
      event.preventDefault()
      return (event.target as HTMLFormElement).isConnected
    })
    out.form.addEventListener('submit', sent)
    fireEvent.click(out)
    expect(sent).toHaveReturnedWith(true)
    for (const href of [undefined, 'javascript:alert(1)', '//evil.example/x']) {
      cleanup()
      const config: UIConfig = { ...golden }
      delete config.logout
      delete config.account
      render(
        <PrefixContext value="/app">
          <Api>
            <Shell config={href === undefined ? config : { ...config, logout: href, account: href }} menus={[OWN]} path="/orders" trail={{ title: 'Orders' }}>
              x
            </Shell>
          </Api>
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
    expect(isCurrent({ path: '/orders' }, '/orders_archive')).toBeUndefined()
  })

  it('shortens a name to its first and last letters, whole characters', () => {
    expect(['Ada Lovelace', 'Nguyễn Thị Ánh', 'ada@example.com', 'ada.lovelace@example.com', '\u{1F600} x', 'orders', ''].map(initials)).toEqual(['AL', 'NÁ', 'A', 'AL', '\u{1F600}X', 'O', ''])
    expect(['Orders', 'purchase orders', 'x', 'Ánh', ''].map(letters)).toEqual(['Or', 'PO', 'X', 'Án', ''])
  })
})
