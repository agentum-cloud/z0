// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../testdata/config.golden.json'
import exchanges from '../packages/sdk/src/__fixtures__/exchanges.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import { ConfigFault } from './components/config-fault'
import { ConfigError, type UIConfig } from './config'
import { reloadToSignIn } from './logic/reload'
import { navigate } from './router'

vi.mock('./logic/reload', () => ({ reloadToSignIn: vi.fn(() => false) }))

const config: UIConfig = golden
const record = exchanges.record.response.body
const rows = exchanges['list-page-1'].response.body

beforeEach(standInForABrowser)

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.mocked(reloadToSignIn).mockClear()
})

/** The orders of the example app; every other list is empty. */
const service = ({ path }: Asked): Answer => {
  if (path === '/orders') return { body: rows }
  if (path.startsWith('/orders/')) return { body: record }
  return collectionOf(path, [{ name: 'name', type: 'string', title: true }], [])
}

function open(path: string, answer: (asked: Asked) => Answer = service, with_: UIConfig = config) {
  window.history.replaceState(null, '', path)
  const { transport } = serve(answer)
  render(<App config={with_} transport={transport} />)
}

const title = () => screen.getByRole('heading', { level: 1 }).textContent
const trail = () => screen.getByRole('navigation', { name: 'Where you are' }).textContent

describe('App', () => {
  it('draws the list of the address in the shell, under the name the menu gives it', () => {
    open('/app/purchase_orders')
    expect(title()).toBe('Purchase orders')
    expect(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Purchase orders' }).getAttribute('aria-current')).toBe('page')
    expect(document.title).toBe('Purchase orders · Northwind Orders')
  })

  it('takes the colours that were chosen in another tab, when it is looked at again', () => {
    open('/app/orders')
    const { classList } = document.documentElement
    const jar = vi.spyOn(document, 'cookie', 'get').mockReturnValue('z0_mode=dark')
    expect(classList.contains('dark')).toBe(false)
    fireEvent(document, new Event('visibilitychange'))
    expect(classList.contains('dark')).toBe(true)
    jar.mockReturnValue('z0_mode=light')
    fireEvent(document, new Event('visibilitychange'))
    expect([...classList]).toEqual(['light'])
    jar.mockRestore()
  })

  it('says where a record is by its name, with a link back to its list, in the header and in the title of the tab', async () => {
    open(`/app/orders/${record.id}`)
    await waitFor(() => {
      expect(trail()).toBe('OrdersSO-1')
    })
    expect(within(screen.getByRole('navigation', { name: 'Where you are' })).getAllByRole('link')[0]?.getAttribute('href')).toBe('/app/orders')
    await waitFor(() => {
      expect(document.title).toBe('SO-1 · Northwind Orders') // set by an effect, after the header is drawn
    })
  })

  it('leads from the first page to the first list of the application, with no entry of its own in the history', () => {
    const before = window.history.length
    open('/app')
    expect(window.location.pathname).toBe('/app/purchase_orders')
    expect(window.history.length).toBe(before)
    expect(document.activeElement).toBe(document.body) // nothing was done yet: the first Tab is the skip link
  })

  it('says why the first page has no list, and what to do', () => {
    open('/app', service, { ...config, menus: [], resources: {} })
    expect(title()).toBe('Nothing is shared with you yet')
    expect(screen.getByRole('button', { name: 'Load the page again' })).toBeTruthy()
    cleanup()
    open('/app', service, { ...config, menus: [], resources: {}, empty: true })
    expect(title()).toBe('This app has no resources yet')
    cleanup()
    open('/app', service, { ...config, menus: [], resources: { order: { ...golden.resources.purchase_order, link: { path: '/orders', label: 'Orders', one: 'order' }, hidden: true } } })
    expect(window.location.pathname).toBe('/app/orders') // left out of the menu is still shared with them
    cleanup()
    const clients = { path: '/oauth_clients', label: 'OAuth clients', one: 'OAuth client' }
    open('/app', service, { ...config, menus: [], lists: [clients], resources: { oauth_client: { ...golden.resources.purchase_order, link: clients } } })
    expect(title()).toBe('Nothing is shared with you yet') // the server keeps it out of their menu: it is for whoever runs the application
  })

  it('calls a list that is left out of the menu, and a record of it, as the application does', async () => {
    const tickets = { ...golden.resources.purchase_order, link: { path: '/it_tickets', label: 'IT tickets', one: 'IT ticket' }, hidden: true }
    open('/app/it_tickets', () => ({ body: { ...rows, _items: [] } }), { ...config, resources: { it_ticket: tickets } })
    expect(title()).toBe('IT tickets')
    expect(await screen.findAllByRole('link', { name: 'New IT ticket' })).toHaveLength(2) // (over the list, and in its place while it is empty)
    expect(within(screen.getByRole('navigation', { name: 'Main menu' })).queryByRole('link', { name: 'IT tickets' })).toBeNull()
  })

  it('draws a list of the application’s own by the general screens when it is called as one of z0’s, though the menu does not have it', async () => {
    const flow = { ...golden.resources.purchase_order, link: { path: '/flows', label: 'Water flows', one: 'water flow' }, columns: [], hidden: true }
    const answer = () => ({ body: { ...rows, _items: [] } })
    open('/app/flows', answer, { ...config, menus: [], resources: { flow } })
    expect(await screen.findAllByRole('link', { name: 'New water flow' })).toHaveLength(2)
    cleanup()
    open('/app/flows', answer, { ...config, menus: [], resources: { flow: { ...flow, system: true } } }) // z0's own, of which the application has said something
    await waitFor(() => { expect(screen.queryByText('Loading')).toBeNull() })
    expect(screen.queryByRole('link', { name: 'New water flow' })).toBeNull()
  })

  it('marks in the menu where the person came from to a list that is not in it, and nothing when nobody knows', () => {
    const link = (path: string) => ({ path, label: path.slice(1), one: 'x' })
    const with_: UIConfig = {
      ...config,
      menus: [{ group: 'Sell', icon: '', system: false, links: [link('/quotes')] }, { group: 'Buy', icon: '', system: false, links: [link('/orders')] }],
      resources: { quote_line: { ...golden.resources.purchase_order, link: link('/quote_lines'), hidden: true } },
    }
    const marked = () => [...document.querySelectorAll('nav[aria-label="Main menu"] a[aria-current]')].map((a) => [a.textContent, a.getAttribute('aria-current')])
    const go = (path: string) => { act(() => { navigate(path) }) }
    open('/app/quote_lines', service, with_)
    expect(marked()).toEqual([])
    go('/app/quotes/1')
    go('/app/quote_lines?quote_id=1')
    expect(marked()).toEqual([['quotes', 'true']])
    go(`/app/quote_lines/${record.id}`)
    expect(marked()).toEqual([['quotes', 'true']])
    go('/app/orders')
    go('/app/secrets') // (no list the page was told of)
    expect(marked()).toEqual([])
    go('/app/quote_lines')
    expect(marked()).toEqual([['orders', 'true']])
  })

  it('has a screen for an address that does not exist, a page of the application that is not there yet among them, with a way out', () => {
    for (const path of ['/app/orders/a%2Fb', '/login', '/app/orders/new/x', '/app/reports']) {
      open(path)
      expect(title(), path).toBe('This page does not exist')
      expect(screen.getByRole('link', { name: 'Go to the first page' })).toBeTruthy()
      cleanup()
    }
  })

  it('does not hide a list that the menu does not hold: its screen is drawn and the API answers for it', async () => {
    open('/app/secrets', () => problemOf(403, 'Forbidden', 'You may not list the secrets.'))
    expect((await screen.findByRole('alert')).textContent).toContain('You may not list the secrets.')
  })

  it('sends a person whose session ended to the login by a page load, and offers it when that was done a moment ago', async () => {
    open('/app/orders', () => problemOf(401, 'Unauthorized', 'This path needs a session.', 'unauthorized'))
    expect((await screen.findByRole('link', { name: 'Sign in' })).getAttribute('href')).toBe('/app/orders')
    expect(reloadToSignIn).toHaveBeenCalledOnce()
  })

  it('keeps a header-only step-up on a read without reloading the page', async () => {
    open('/app/orders', () => ({ status: 401, body: '', headers: { 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", acr_values="mfa", max_age="0"' } }))
    expect((await screen.findByRole('link', { name: 'Sign in again' })).getAttribute('href')).toBe('/login?return=%2Fapp%2Forders&acr_values=mfa')
    expect(reloadToSignIn).not.toHaveBeenCalled()
  })

  it('loads the page again when somebody else has signed in, and says so when that was done a moment ago', async () => {
    open('/app/orders', () => problemOf(401, 'Unauthorized', 'x', 'another_person'))
    const alert = await screen.findByRole('alert')
    expect(reloadToSignIn).toHaveBeenCalledOnce()
    expect(alert.textContent).toContain('Somebody else has signed in')
    expect(alert.textContent).not.toContain('Your session has ended')
    expect(screen.getByRole('link', { name: 'Load the page again' }).getAttribute('href')).toBe('/app/orders')
  })

  it('never loads the page again for a read beside it: the names of a list whose service says 401', async () => {
    open('/app/orders', (asked) => (asked.path === '/customers' ? problemOf(401, 'Unauthorized', 'x', 'unauthorized') : service(asked)))
    expect(await screen.findAllByText('Unavailable')).toHaveLength(2)
    expect(reloadToSignIn).not.toHaveBeenCalled()
  })

  it('follows a click on the menu and the back button with no page load, and gives the focus to the new page', () => {
    open('/app/orders', service, { ...config, menus: [{ group: '', icon: '', system: false, links: [{ path: '/orders', label: 'Orders', one: 'order' }, { path: '/customers', label: 'Customers', one: 'customer' }] }] })
    fireEvent.click(screen.getByRole('link', { name: 'Customers' }))
    expect(window.location.pathname).toBe('/app/customers')
    expect(title()).toBe('Customers')
    expect(document.activeElement?.id).toBe('content')
    act(() => {
      window.history.replaceState(null, '', '/app/orders')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    expect(title()).toBe('Orders')
  })

  it('leads from a record back to its list with the filters it had, and the focus on the row that was opened; the menu leads to the whole list', async () => {
    open('/app/orders?status_in=new', service, { ...config, menus: [{ group: '', icon: '', system: false, links: [{ path: '/orders', label: 'Orders', one: 'order' }] }] })
    fireEvent.click(await screen.findByRole('link', { name: 'SO-1' }))
    await screen.findByRole('article')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Where you are' })).getByRole('link', { name: 'Orders' }))
    expect(window.location.search).toBe('?status_in=new')
    expect(document.activeElement).toBe(screen.getByRole('link', { name: 'SO-1' }))
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Orders' }))
    expect(window.location.search).toBe('')
  })
})

describe('ConfigFault', () => {
  it('names the two versions and what to build again, or the field that is not readable', () => {
    render(<ConfigFault error={new ConfigError('version', '1', '7')} />)
    expect(screen.getByRole('alert').textContent).toContain('for version 7 of the interface, and the interface it ships reads version 1')
    expect(screen.getByRole('alert').textContent).toContain('Build the app again')
    cleanup()
    render(<ConfigFault error={new ConfigError('menus[0].links', 'an array')} />)
    expect(screen.getByRole('alert').textContent).toContain('not readable at menus[0].links: expected an array')
  })
})
