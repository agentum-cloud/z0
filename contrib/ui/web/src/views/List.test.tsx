// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { HypermediaContext } from '../logic/client'
import { words } from '../logic/fields'
import { PrefixContext } from '../router'
import { createHypermedia } from '../sdk'
import exchanges from '../../packages/sdk/src/__fixtures__/exchanges.json'
import { type Answer, type Asked, collectionOf, problemOf, serve } from '../__fixtures__/service'
import { List, MAX_ROWS } from './List'

afterEach(cleanup)

// The documents the example app answered (exchanges.json of the SDK), with `number` marked as the title field, which the
// example's schema does not do.
const withTitle = <B extends { readonly _fields: readonly { readonly name: string }[] }>(body: B) => ({ ...body, _fields: body._fields.map((f) => (f.name === 'number' ? { ...f, title: true } : f)) })
const page1 = withTitle(exchanges['list-page-1'].response.body)
const page2 = withTitle(exchanges['list-page-2'].response.body)
const page3 = withTitle(exchanges['list-page-3'].response.body)
const masked = withTitle(exchanges['masked-list'].response.body)
const customerId = exchanges['list-page-1'].response.body._items[0]?.customer_id ?? ''
const firstId = exchanges['list-page-1'].response.body._items[0]?.id ?? ''
const customers = (names: Record<string, string>): Answer => collectionOf('/customers', [{ name: 'name', type: 'string', title: true }], Object.entries(names).map(([id, name]) => ({ id, name })))

function open(answer: (asked: Asked) => Answer | Promise<Answer>, plural = 'orders') {
  const { transport, asked } = serve(answer)
  render(
    <PrefixContext value="/app">
      <HypermediaContext value={createHypermedia(transport)}>
        <List plural={plural} title={words(plural)} />
      </HypermediaContext>
    </PrefixContext>,
  )
  return asked
}

/** An orders service: the recorded pages by address, and the customers named by `names`. */
const orders = (names: Record<string, string> = { [customerId]: 'Ada' }, first: object = page1) => (asked: Asked): Answer => {
  if (asked.path === '/customers') return customers(names)
  if (asked.query.has('cursor')) return { body: asked.query.get('cursor') === new URL(`http://x${page1._links.next.href}`).searchParams.get('cursor') ? page2 : page3 }
  return { body: first }
}

const headers = () => screen.getAllByRole('columnheader').map((h) => h.textContent)

describe('List', () => {
  it('draws the title field first, the declared columns the rows hold, updated last, and the name of a Ref, never its id', async () => {
    const asked = open(orders())
    expect(screen.getByRole('status').textContent).toBe('Loading')
    await screen.findByRole('table', { name: 'Records of Orders' })
    expect(headers()).toEqual(['Number', 'Customer', 'Status', 'Total', 'Contact', 'Updated'])
    await waitFor(() => {
      expect(screen.getAllByText('Ada')).toHaveLength(2)
    })
    expect(document.body.textContent).not.toContain(customerId)
    // one list read, then ONE id_in read for the two rows that name the same customer
    expect(asked.map((a) => a.path)).toEqual(['/orders', '/customers'])
    expect(asked[1]?.query.get('id_in')).toBe(customerId)
    // the options of the field and the links the service gives carry its root (`/app/api/customers`): the address has it once
    expect(asked.map((a) => a.url)).toEqual(['http://app.test/app/api/orders', `http://app.test/app/api/customers?id_in=${customerId}&limit=200`])
    expect(screen.getByRole('link', { name: 'SO-1' }).getAttribute('href')).toBe(`/app/orders/${firstId}`)
  })

  it('follows next when asked, appends the rows, and stops offering more at the last page', async () => {
    const asked = open(orders())
    await screen.findByRole('table')
    expect(screen.getAllByRole('row')).toHaveLength(3)
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => {
      expect(screen.getAllByRole('row')).toHaveLength(5)
    })
    expect(asked.find((a) => a.query.has('cursor'))?.href).toBe(page1._links.next.href)
    expect(asked.find((a) => a.query.has('cursor'))?.url).toBe(`http://app.test/app/api${page1._links.next.href}`)
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => {
      expect(screen.getAllByRole('row')).toHaveLength(6)
    })
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
    expect(screen.getByText('5 rows')).toBeTruthy()
  })

  it('draws no action of the controls of a row (no screen runs one yet), and no column for them', async () => {
    open(orders())
    await screen.findByRole('table')
    expect(screen.queryByRole('link', { name: 'Edit' })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Delete' })).toBeNull()
    cleanup()
    open(orders({}, masked)) // the second person reads rows with no controls at all
    await screen.findByRole('table')
    expect(headers()).toEqual(['Number', 'Status', 'Updated']) // the masked fields are no columns
  })

  it('says "Unavailable" for a customer outside the person scope, not the id', async () => {
    open(orders({}))
    await screen.findByRole('table')
    await waitFor(() => {
      expect(screen.getAllByText('Unavailable')).toHaveLength(2)
    })
    expect(document.body.textContent).not.toContain(customerId)
  })

  it('shows the problem of a 403, with its title and detail', async () => {
    open(() => problemOf(403, 'Forbidden', 'You may not list orders.'))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Forbidden')
    expect(alert.textContent).toContain('You may not list orders.')
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('says that an empty list is empty, and what will be in it', async () => {
    open(() => collectionOf('/things', [{ name: 'name', type: 'string', title: true }], []))
    expect((await screen.findByRole('heading', { level: 2 })).textContent).toBe('Nothing here yet')
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('draws a value of a fixed set as a badge and lines a number up on the right', async () => {
    open(orders())
    await screen.findByRole('table')
    expect(screen.getAllByText('New')[0]?.closest('[data-slot="badge"]')).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'Total' }).className).toContain('text-right')
  })

  it('keeps 200 rows with very long names inside the table: the text is cut with its full value in the title', async () => {
    const long = `${'Ngô Thị Bích Phương '.repeat(15)}end`
    const items = Array.from({ length: 200 }, (_, i) => ({ id: `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`, name: `${long}${String(i)}` }))
    const { container } = render(<></>)
    expect(container).toBeTruthy()
    cleanup()
    open(() => collectionOf('/things', [{ name: 'name', type: 'string', title: true }], items), 'things')
    await screen.findByRole('table')
    expect(screen.getAllByRole('row')).toHaveLength(201)
    const name = screen.getByTitle(`${long}7`)
    expect(name.textContent).toBe(`${Array.from(`${long}7`).slice(0, 200).join('')}…`)
    expect(name.className).toContain('truncate')
    expect(document.querySelector('[style]')).toBeNull() // no inline style: layout is by class alone (jsdom measures no layout)
    expect(document.querySelector('[data-slot="table-container"]')?.className).toContain('overflow-x-auto')
  })

  it('draws the words of the server as text, and a hostile next link is refused, not followed', async () => {
    const hostile = '<img src=x onerror=alert(1)>'
    const rows = [{ id: firstId, name: hostile }]
    const asked = open((a) => (a.path === '/things' ? collectionOf('/things', [{ name: 'name', type: 'string', title: true }], rows, 'https://evil.test/things?cursor=1') : problemOf(404, 'Not Found', 'x')), 'things')
    await screen.findByRole('table')
    expect(document.querySelector('img')).toBeNull()
    expect(screen.getByRole('link', { name: hostile })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect((await screen.findByRole('alert')).textContent).toContain('The service could not be reached')
    expect(asked.map((a) => a.href)).toEqual(['/things'])
  })

  it('stops offering more at MAX_ROWS', async () => {
    const items = Array.from({ length: MAX_ROWS }, (_, i) => ({ id: `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`, name: `n${String(i)}` }))
    open(() => collectionOf('/things', [{ name: 'name', type: 'string', title: true }], items, '/things?cursor=2'), 'things')
    await screen.findByRole('table')
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
    expect(screen.getByText(`The first ${String(MAX_ROWS)} rows are shown. Narrow the list to see the others.`)).toBeTruthy()
  })

  it('draws a row once when a later page repeats it, and counts it once', async () => {
    const fields = [{ name: 'name', type: 'string', title: true }]
    const row = (n: number) => ({ id: `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`, name: `n${String(n)}` })
    const errors = vi.spyOn(console, 'error').mockImplementation(() => undefined) // React reports two children with one key here
    open((a) => collectionOf('/things', fields, a.query.has('cursor') ? [row(1), row(2), row(3)] : [row(1), row(2)], a.query.has('cursor') ? undefined : '/things?cursor=2'), 'things')
    await screen.findByRole('table')
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByRole('link', { name: 'n3' })
    expect(screen.getAllByRole('row')).toHaveLength(4)
    expect(screen.getByText('3 rows')).toBeTruthy()
    expect(errors).not.toHaveBeenCalled()
    errors.mockRestore()
  })

  it('isolates the direction of a name, takes a name of zero-width characters as none, and cuts a very long one with its whole text in the title', async () => {
    const fields = [{ name: 'name', type: 'string', title: true }]
    const bidi = 'abc‮gnp.exe'
    const long = 'x'.repeat(10_000)
    const rows = [bidi, '​‍', long].map((name, i) => ({ id: `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`, name }))
    open(() => collectionOf('/things', fields, rows), 'things')
    await screen.findByRole('table')
    expect(screen.getByTitle(bidi).querySelector('bdi')?.textContent).toBe(bidi)
    expect(screen.getByRole('link', { name: 'Open' }).getAttribute('href')).toBe(`/app/things/${rows[1]?.id ?? ''}`) // a row of no name is still a link
    expect(screen.getByTitle(long).textContent).toBe(`${'x'.repeat(200)}…`)
    cleanup()
    open(orders({ [customerId]: '​' })) // a customer named by nothing that draws is no name
    await waitFor(() => {
      expect(screen.getAllByText('Unavailable')).toHaveLength(2)
    })
  })

  it('keeps the button that loads more focusable while a page loads, ignores a second click, and says so on its status line and the table', async () => {
    const fields = [{ name: 'name', type: 'string', title: true }]
    const row = (n: number) => ({ id: `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`, name: `n${String(n)}` })
    let release: (answer: Answer) => void = () => undefined
    const pending = new Promise<Answer>((resolve) => {
      release = resolve
    })
    const asked = open((a) => (a.query.has('cursor') ? pending : collectionOf('/things', fields, [row(1)], '/things?cursor=2')), 'things')
    await screen.findByRole('table')
    const button = screen.getByRole('button', { name: 'Load more' })
    button.focus()
    fireEvent.click(button)
    await waitFor(() => {
      expect(button.getAttribute('aria-disabled')).toBe('true')
    })
    expect(button.hasAttribute('disabled')).toBe(false) // a disabled button that has the focus loses it
    expect(document.activeElement).toBe(button)
    expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('true')
    expect(screen.getByRole('status').textContent).toBe('Loading more')
    fireEvent.click(button)
    release(collectionOf('/things', fields, [row(2)]))
    await screen.findByRole('link', { name: 'n2' })
    expect(asked.filter((a) => a.query.has('cursor'))).toHaveLength(1)
    expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('false')
    expect(screen.getByRole('status').textContent).toBe('2 rows')
  })
})
