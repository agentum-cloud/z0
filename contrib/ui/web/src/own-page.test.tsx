// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// A page of an application's own, made of what the package gives (index.ts), in the whole app: what holds of z0's own list, form and actions holds there.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { type ComponentType, useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../testdata/config.golden.json'
import exchanges from '../packages/sdk/src/__fixtures__/exchanges.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import { Heading, type Item, Link, RecordActions, RecordDetails, RecordForm, RecordList, RecordValue, start, useClient, useList, useRecord } from './index'

const config: UIConfig = {
  ...golden,
  pages: [{ path: '/desk', title: 'Front desk' }],
  menus: [{ group: '', icon: '', system: false, links: [{ path: '/desk', label: 'Front desk', one: '' }, { path: '/orders', label: 'Orders', one: 'order' }] }],
}
const order = exchanges.record.response.body // SO-1, new, version 1
const list = exchanges['list-page-1'].response.body
const { id } = order

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
  window.sessionStorage.clear()
  fireEvent.keyDown(window, { key: 'Shift' })
})
afterEach(() => {
  toast.dismiss()
  cleanup()
  document.body.replaceChildren()
})

/** Opens the page of the application, whose screen is `Own`; `write` answers what it changes, and `read` a record. */
function open(Own: ComponentType, write: (asked: Asked, n: number) => Answer = () => ({ body: order }), read: () => object = () => order, path = '/app/desk', with_ = config) {
  window.history.replaceState(null, '', path)
  let n = 0
  const { transport, asked } = serve((a) => {
    if (a.init.method !== 'GET') return write(a, n++)
    if (a.path === '/orders') return { body: list }
    if (a.path === '/customers') return collectionOf('/customers', [{ name: 'name', type: 'string', title: true }], [{ id: order.customer_id, name: 'Ada' }])
    return a.path.startsWith('/orders/') ? { body: read() } : { body: { _links: { self: { href: a.path } }, _items: [] } }
  })
  render(<App config={with_} pages={{ '/desk': Own }} transport={transport} />)
  const sent = () => asked.filter((a) => a.init.method !== 'GET')
  return { asked, sent, keys: () => sent().map((a) => new Headers(a.init.headers).get('Idempotency-Key')) }
}

const type = async (name: string | RegExp, text: string) => {
  const input = await screen.findByLabelText(name)
  input.focus()
  fireEvent.keyDown(input, { key: text }) // (a press after a key is one of its own, and not the second of a double click)
  fireEvent.change(input, { target: { value: text } })
  fireEvent.blur(input)
}
const press = async (name: string) => {
  const found = await screen.findByRole('button', { name })
  await waitFor(() => { expect(found.getAttribute('aria-disabled')).toBe('false') }, { timeout: 3000 })
  fireEvent.click(found, { detail: 1 })
}

describe('a page of the application', () => {
  it('is drawn in the shell at its address, under its title, with the client of the page', async () => {
    const Own = () => {
      useClient() // (it throws where there is none)
      return <Heading title="At the desk"><Link to="/orders">All orders</Link></Heading>
    }
    open(Own)
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('At the desk')
    expect(document.title).toBe('Front desk · Northwind Orders')
    expect(screen.getByRole('navigation', { name: 'Where you are' }).textContent).toBe('Front desk')
    expect(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Front desk' }).getAttribute('aria-current')).toBe('page')
    fireEvent.click(screen.getByRole('link', { name: 'All orders' }))
    expect(window.location.pathname).toBe('/app/orders')
    expect(await screen.findByRole('heading', { level: 1, name: 'Orders' })).toBeTruthy()
  })

  it('has the columns of the list and the groups of the record that the application names', async () => {
    const order_ = { ...golden.resources.purchase_order, link: { path: '/orders', label: 'Orders', one: 'order' }, columns: ['customer_id', 'number'], groups: [{ label: 'Whom it is for', members: ['customer_id'] }] }
    const show = (Own: ComponentType) => {
      open(Own, undefined, undefined, '/app/desk', { ...config, resources: { order: order_ } })
    }
    show(() => <RecordList list="/orders" />)
    await screen.findByRole('table')
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Customer', 'Number'])
    cleanup()
    show(() => <RecordDetails record={`/orders/${id}`} />)
    expect(await screen.findByRole('heading', { name: 'Whom it is for' })).toBeTruthy()
    cleanup()
    for (const Own of [() => <RecordForm list="/orders" />, () => <RecordForm record={`/orders/${id}`} />]) {
      show(Own)
      expect(await screen.findByRole('region', { name: 'Whom it is for' })).toBeTruthy()
      cleanup()
    }
  })

  it('that throws says so, and the menu is still there', () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    open(() => { throw new Error('a mistake in the page') })
    expect(screen.getByRole('alert').textContent).toContain('This page has failed')
    expect(screen.getByRole('navigation', { name: 'Main menu' })).toBeTruthy()
    expect(error).toHaveBeenCalled() // the browser has the error for whoever wrote the page
    error.mockRestore()
  })

  it('that asks for a part by a path that is none is told so', () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    open(() => <RecordList list="orders" />)
    expect(screen.getByRole('alert').textContent).toContain('This page has failed')
    expect(String(error.mock.calls.flat().find((one) => one instanceof Error))).toContain('"orders" is no path of a list')
    error.mockRestore()
  })
})

describe('a page that is not this person’s', () => {
  it('is said to be so at the address that was asked for, with a way out, and nothing is read for it', () => {
    window.history.replaceState(null, '', '/app/late')
    const { transport, asked } = serve(() => ({ body: list }))
    render(<App config={{ ...config, refused: true }} transport={transport} />)
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('This page is not yours to open')
    expect(asked).toHaveLength(0)
    fireEvent.click(screen.getByRole('link', { name: 'Orders' }))
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Orders')
  })
})

describe('start', () => {
  const page = (doc: object) => {
    window.history.replaceState(null, '', '/app/desk')
    const [root, slot] = [document.createElement('div'), document.createElement('script')]
    root.id = 'root'
    Object.assign(slot, { type: 'application/json', id: 'z0-ui', textContent: JSON.stringify(doc) })
    document.body.append(root, slot)
  }

  it('says which pages of the application have no screen, and draws nothing else', async () => {
    page({ ...config, pages: [...config.pages, { path: '/late', title: 'Late' }, { path: '/toString', title: 'x' }] })
    act(() => { start({ pages: { '/desk': () => null } }) })
    expect((await screen.findByRole('alert')).textContent).toContain('The app has pages at /late, /toString, and the interface it ships has no screen for them.')
    expect(screen.queryByRole('navigation')).toBeNull()
  })

  it('says that the page was written for another version', async () => {
    page({ ...config, version: 2 })
    act(() => { start({ pages: { '/desk': () => null } }) })
    expect((await screen.findByRole('alert')).textContent).toContain('for version 2 of the interface, and the interface it ships reads version 1')
  })
})

describe('the records of a page', () => {
  const Card = ({ item }: { item: Item<{ status?: string }> }) => (
    <li>
      <Link to={item.path}>{item.name}</Link> <span>{item.doc.status}</span> <RecordValue item={item} field="status" /><RecordValue item={item} field="nothing" />
      <RecordActions item={item} card />
    </li>
  )

  it('are named, linked and moved by their actions, and drawn as the answer says with nothing read again', async () => {
    const paid = { ...order, status: 'paid', version: 2, _controls: {} }
    const { asked, sent } = open(() => {
      const orders = useList<{ status?: string }>('/orders?status=new&limit=2')
      return orders.state !== 'ready' ? orders.state : <ul>{orders.data.items.map((item) => <Card key={item.key} item={item} />)}<li>{String(orders.data.more)} {String(orders.data.create)}</li></ul>
    }, () => ({ body: paid }))
    const link = await screen.findByRole('link', { name: 'SO-1' })
    expect(link.getAttribute('href')).toBe(`/app/orders/${id}`)
    expect(screen.getByText('true true')).toBeTruthy() // there are more, and one may be added
    const reads = asked.filter(({ path }) => path === '/orders')
    expect(reads.map(({ href }) => href)).toEqual(['/orders?status=new&limit=2'])
    const group = screen.getByRole('group', { name: 'Actions: SO-1' })
    const pay = within(group).getByRole('button', { name: 'Pay' })
    pay.focus()
    fireEvent.click(pay, { detail: 1 })
    const card = link.closest('li')
    await waitFor(() => { expect(card?.textContent).toContain('paid Paid') })
    expect(sent().map(({ path }) => path)).toEqual([`/orders/${id}/pay`])
    expect(asked.filter(({ path }) => path === '/orders')).toHaveLength(1)
    expect(within(card ?? document.body).queryByRole('button')).toBeNull() // nothing more is offered
  })

  it('one alone is read by its path, and drawn whole under the title of the page', async () => {
    open(() => {
      const one = useRecord<{ number?: string }>(`/orders/${id}`)
      return <><Heading title="Desk" />{one.state === 'ready' && <p>it is {one.data?.doc.number}</p>}<RecordDetails record={`/orders/${id}`} /></>
    })
    expect(await screen.findByText('it is SO-1')).toBeTruthy()
    expect((await screen.findByRole('heading', { level: 2, name: 'SO-1' })).tagName).toBe('H2')
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    expect(document.title).toBe('Front desk · Northwind Orders')
  })

  it('a refusal is given to the page, and never thrown', async () => {
    open(() => {
      const one = useRecord('/orders/none')
      return one.state === 'failed' ? <p>{one.problem.code}</p> : one.state
    }, undefined, () => { throw new TypeError('Failed to fetch') })
    expect(await screen.findByText('unreadable')).toBeTruthy()
  })
})

describe('a record that names another', () => {
  it('is drawn with the name, a link to it, read once for the list; one they may not read is no id', async () => {
    const { asked } = open(() => {
      const orders = useList('/orders?limit=2')
      return orders.state !== 'ready' ? orders.state : <ul>{orders.data.items.map((item) => <li key={item.key}><RecordValue item={item} field="customer_id" /></li>)}</ul>
    })
    await waitFor(() => { expect(screen.getAllByRole('listitem').some((one) => one.textContent === 'Ada')).toBe(true) })
    expect(screen.getAllByRole('link', { name: 'Ada' })[0]?.getAttribute('href')).toBe(`/app/customers/${order.customer_id}`)
    expect(asked.filter(({ path }) => path === '/customers')).toHaveLength(1)
    expect(document.querySelector('article')?.textContent).not.toMatch(/[\da-f]{8}-[\da-f]{4}/)
  })

  it('is so in one that is read alone, which has its self link as its key', async () => {
    open(() => {
      const one = useRecord(`/orders/${id}`)
      return one.state !== 'ready' || one.data === undefined ? null : <p>{one.data.key} {one.data.path} <RecordValue item={one.data} field="customer_id" /></p>
    })
    expect((await screen.findByText(/^\/app\/api/)).textContent).toContain(`/app/api/orders/${id} /orders/${id} `)
    expect(await screen.findByRole('link', { name: 'Ada' })).toBeTruthy()
  })
})

describe('the list of a page', () => {
  it('has its search and filters in the address of that page', async () => {
    open(() => <><Heading title="Desk" /><RecordList list="/orders" /></>)
    expect(await screen.findByRole('heading', { level: 2, name: 'Orders' })).toBeTruthy()
    await screen.findByRole('link', { name: 'SO-1' })
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'SO' } })
    await waitFor(() => { expect(window.location.search).toContain('SO') }, { timeout: 3000 })
    expect(window.location.pathname).toBe('/app/desk')
  })
})

describe('the form of a page', () => {
  const changed = () => problemOf(412, 'Precondition Failed', 'the record changed', 'precondition_failed')
  const Edit = ({ onDone }: { onDone?: () => void }) => <><Heading title="Desk" /><RecordForm record={`/orders/${id}`} {...(onDone === undefined ? {} : { onDone })} /></>

  it('sends the same request with the same key after a lost answer, tells the page, and begins anew', async () => {
    const done = vi.fn()
    const after = { ...order, total: 7, version: 2 }
    const { keys } = open(() => {
      const [n, setN] = useState(0)
      return <><p>saved {n}</p><Edit onDone={() => { done(); setN(n + 1) }} /></>
    }, (_, n) => { if (n === 0) throw new TypeError('Failed to fetch'); return { body: after } })
    await type(/^Total/, '7')
    await press('Save')
    await waitFor(() => { expect(keys()).toHaveLength(1) })
    await screen.findByRole('alert')
    await press('Save')
    expect(await screen.findByText('saved 1')).toBeTruthy()
    expect(keys()).toHaveLength(2)
    expect(new Set(keys()).size).toBe(1)
    expect(done).toHaveBeenCalledOnce()
    expect(window.location.pathname).toBe('/app/desk')
    // the next edit is of the record as it is now, with a key of its own
    await waitFor(() => { expect(screen.getByLabelText<HTMLInputElement>(/^Total/).value).toBe('7') })
    await type(/^Total/, '8')
    await press('Save')
    await waitFor(() => { expect(keys()).toHaveLength(3) })
    expect(new Set(keys()).size).toBe(2)
  })

  // beside the form the page reads the record itself, so it draws again with each change that is known
  const Beside = () => {
    const one = useRecord(`/orders/${id}`)
    return <><Edit />{one.state === 'ready' && one.data !== undefined && <RecordActions item={one.data} />}</>
  }
  /** The order as it is once it is paid: it offers no edit. */
  const over = { ...order, status: 'paid', version: 2, _controls: {} }

  it('stays with what was typed when somebody else has moved the record on and no edit is offered any more', async () => {
    let now: object = order
    const { sent } = open(Beside, () => { now = over; return changed() }, () => now)
    await type(/^Total/, '7')
    await press('Save')
    expect((await screen.findByRole('alert')).textContent).toContain('has changed since you last saw it')
    expect(screen.getByLabelText<HTMLInputElement>(/^Total/).value).toBe('7')
    expect(screen.getByRole('button', { name: 'Save' }).getAttribute('aria-disabled')).toBe('true')
    expect(screen.queryByText(/cannot be changed now/)).toBeNull()
    expect(sent()).toHaveLength(1)
  })

  it('stays with what was typed when an action beside it ends the edit', async () => {
    let now: object = order
    open(Beside, ({ path }) => { if (!path.endsWith('/pay')) return changed(); now = over; return { body: over } }, () => now)
    await type(/^Total/, '7')
    await press('Pay')
    await waitFor(() => { expect(screen.queryByRole('button', { name: 'Pay' })).toBeNull() })
    expect(screen.getByLabelText<HTMLInputElement>(/^Total/).value).toBe('7')
    fireEvent.keyDown(document.body, { key: 'Tab' }) // (with no key between them it would be the second press of a double click)
    await press('Save') // which the service refuses, and then the form says why and keeps the text
    expect((await screen.findByRole('alert')).textContent).toContain('has changed since you last saw it')
    expect(screen.getByLabelText<HTMLInputElement>(/^Total/).value).toBe('7')
  })

  it('leads to the record when the page says nothing of what comes next, and back from there to the page', async () => {
    const steps = window.history.length
    open(Edit, () => ({ body: { ...order, total: 7, version: 2 } }))
    await type(/^Total/, '7')
    await press('Save')
    await waitFor(() => { expect(window.location.pathname).toBe(`/app/orders/${id}`) })
    expect(window.history.length).toBe(steps + 1)
  })

  it('puts what somebody else has changed under what was typed, and sends nothing by itself', async () => {
    let now: object = order
    const { sent } = open(Edit, () => { now = { ...(JSON.parse(JSON.stringify(order).replaceAll('\\"1.z0\\"', '\\"2.z0\\"')) as object), version: 2, note: 'Ring twice.' }; return changed() }, () => now)
    await type(/^Total/, '7')
    await press('Save')
    expect((await screen.findByRole('alert')).textContent).toContain('has changed since you last saw it')
    expect(screen.getByLabelText<HTMLInputElement>(/^Total/).value).toBe('7')
    expect(screen.getByLabelText<HTMLTextAreaElement>(/^Note/).value).toBe('Ring twice.')
    expect(sent()).toHaveLength(1)
  })

  it('has back what was typed after the page was loaded again, there and not in z0’s own form of the same record', async () => {
    open(Edit)
    await type(/^Total/, '7')
    const goes = () => {
      fireEvent(window, new Event('pagehide'))
      const kept = window.sessionStorage.getItem('z0.draft')
      cleanup()
      if (kept !== null) window.sessionStorage.setItem('z0.draft', kept)
      return kept
    }
    expect(goes()).toContain('/desk:/orders/')
    open(Edit)
    await waitFor(() => { expect(screen.getByLabelText<HTMLInputElement>(/^Total/).value).toBe('7') })
    goes()
    open(Edit, undefined, undefined, `/app/orders/${id}/edit`)
    await waitFor(() => { expect(screen.getByLabelText<HTMLInputElement>(/^Total/).value).toBe(String(order.total)) })
  })
})
