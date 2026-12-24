// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { standInForABrowser } from '../__fixtures__/browser'
import { HypermediaContext } from '../logic/client'
import { PrefixContext } from '../router'
import { createHypermedia } from '../sdk'
import exchanges from '../../packages/sdk/src/__fixtures__/exchanges.json'
import { type Answer, type Asked, collectionOf, problemOf, serve } from '../__fixtures__/service'
import { Record as RecordScreen } from './Record' // not `Record`: the name of the TypeScript type is used below

standInForABrowser()
afterEach(cleanup)

// The documents the example app answered (exchanges.json of the SDK): the record as its owner reads it, and as a person with
// fewer rights reads it (fields masked, no controls).
const full = exchanges.record.response.body
const masked = exchanges['masked-record'].response.body
const id = full.id
const customerId = full.customer_id

function open(answer: (asked: Asked) => Answer | Promise<Answer>) {
  const { transport, asked } = serve(answer)
  render(
    <PrefixContext value="/app">
      <HypermediaContext value={createHypermedia(transport)}>
        <RecordScreen plural="orders" id={id} title="Orders" />
      </HypermediaContext>
    </PrefixContext>,
  )
  return asked
}

/** An orders service: this record, and the customers named by `names`. */
const service =
  (doc: object = full, names: Record<string, string> = { [customerId]: 'Ada' }) =>
  (asked: Asked): Answer => {
    if (asked.path === '/customers') return collectionOf('/customers', [{ name: 'name', type: 'string', title: true }], Object.entries(names).map(([key, name]) => ({ id: key, name })))
    return { body: doc }
  }

const terms = () => [...document.querySelectorAll('dt')].map((dt) => dt.textContent)
const sections = () => screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)

describe('Record', () => {
  it('draws the fields the record holds, what the service stamps last, and the name of a Ref as a link, never its id', async () => {
    const asked = open(service())
    expect(screen.getByRole('status').textContent).toBe('Loading')
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toBe('SO-1') // no title field is marked: the first field the record holds names it
    expect(sections()).toEqual(['Details', 'About this record'])
    expect(terms()).toEqual(['Number', 'Status', 'Total', 'Contact', 'Customer', 'Id', 'Created', 'Updated', 'Version'])
    const ref = await screen.findByRole('link', { name: 'Ada' })
    expect(ref.getAttribute('href')).toBe(`/app/customers/${customerId}`)
    expect(document.body.textContent).not.toContain(customerId)
    expect(asked.map((a) => a.path)).toEqual([`/orders/${id}`, '/customers'])
    // the Ref field's href is `/app/api/customers` as the service gives it: the root of the API is in the address once
    expect(asked.map((a) => a.url)).toEqual([`http://app.test/app/api/orders/${id}`, `http://app.test/app/api/customers?id_in=${customerId}&limit=200`])
  })

  it('leads to each list the document names, with its filter, and to none it does not name', async () => {
    const customer = exchanges['customer-created'].response.body
    open(service({ ...customer, _links: { ...customer._links, visits_by: { href: `/visits?customer_id=${customer.id}&kind=x%20y` } } }))
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toBe('Ada')
    expect(sections()).toEqual(['Details', 'Lists of this record', 'About this record'])
    const links = within(screen.getByRole('list')).getAllByRole('link')
    expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
      ['Orders', `/app/orders?customer_id=${customer.id}`],
      ['Visits by', `/app/visits?customer_id=${customer.id}&kind=x%20y`],
    ])
  })

  it('has no row for a field the viewer is masked from', async () => {
    open(service(masked))
    await screen.findByRole('heading', { level: 1 })
    expect(terms()).toEqual(['Number', 'Status', 'Id', 'Created', 'Updated', 'Version'])
    expect(screen.queryByText('Total')).toBeNull()
    expect(screen.queryByText('Customer')).toBeNull()
  })

  it('says "Unavailable" for a customer outside the person scope, not the id', async () => {
    open(service(full, {}))
    expect((await screen.findByText('Unavailable')).tagName).toBe('SPAN')
    expect(document.body.textContent).not.toContain(customerId)
  })

  it('shows the problem of a 404 and of a 403, with its title and detail', async () => {
    open(() => problemOf(404, 'Not Found', 'There is no such order.', 'not_found'))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Not Found')
    expect(alert.textContent).toContain('There is no such order.')
    cleanup()
    open(() => problemOf(403, 'Forbidden', 'You may not read this order.'))
    const refused = await screen.findByRole('alert')
    expect(refused.textContent).toContain('Forbidden')
    expect(refused.textContent).toContain('You may not read this order.')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Forbidden')
    expect(screen.getByRole('link', { name: 'Go to the first page' }).getAttribute('href')).toBe('/app/')
  })

  it('reads again when asked after a failure that may pass', async () => {
    let down = true
    const asked = open((a) => (down ? problemOf(503, 'Unavailable', 'The database is starting.') : service()(a)))
    const button = await screen.findByRole('button', { name: 'Try again' })
    down = false
    fireEvent.click(button)
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toBe('SO-1')
    expect(asked.filter((a) => a.path === `/orders/${id}`)).toHaveLength(2)
  })

  it('draws the words of the server as text, and asks for no name when a Ref value is no id', async () => {
    const hostile = '<img src=x onerror=alert(1)>'
    const asked = open(service({ ...full, contact: hostile, customer_id: '../../admin' }))
    await screen.findByRole('heading', { level: 1 })
    expect(document.querySelector('img')).toBeNull()
    expect(screen.getByText(hostile)).toBeTruthy()
    expect(screen.queryByRole('link', { name: /admin/ })).toBeNull() // shown as the text it is, never a link
    expect(asked.map((a) => a.path)).toEqual([`/orders/${id}`])
  })

  it('never names a record by the id of a Ref: the first field that can name it, else the word and the short id', async () => {
    const ref = full._fields.filter((f) => f.name === 'customer_id')
    const others = full._fields.filter((f) => f.name !== 'customer_id')
    const heading = async () => (await screen.findByRole('heading', { level: 1 })).textContent
    open(service({ ...full, _fields: [...ref, ...others] })) // the Ref is declared first and no title is marked
    expect(await heading()).toBe('SO-1')
    cleanup()
    open(service({ ...full, _fields: [...ref.map((f) => ({ ...f, title: true })), ...others] })) // the Ref is marked as the title
    expect(await heading()).toBe('SO-1')
    cleanup()
    open(service({ ...full, _fields: ref })) // nothing else can name it
    expect(await heading()).toBe(`Record ${id.slice(0, 8)}`)
    expect(document.querySelector('h1 code')?.textContent.trim()).toBe(id.slice(0, 8))
    expect(document.querySelector('h1')?.textContent).not.toContain(customerId)
  })
})
