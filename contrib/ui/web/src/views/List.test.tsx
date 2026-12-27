// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../../testdata/config.golden.json'
import { standInForABrowser } from '../__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from '../__fixtures__/service'
import { HypermediaContext } from '../logic/client'
import { words } from '../logic/fields'
import { saidOf } from '../logic/names'
import { PrefixContext, navigate } from '../router'
import { createHypermedia } from '../sdk'
import exchanges from '../../packages/sdk/src/__fixtures__/exchanges.json'
import { List } from './List'

standInForABrowser()
beforeEach(() => {
  window.innerWidth = 1280
})
afterEach(cleanup)

// The documents the example app answered (exchanges.json of the SDK).
const page1 = exchanges['list-page-1'].response.body
const page2 = exchanges['list-page-2'].response.body
const page3 = exchanges['list-page-3'].response.body
const masked = exchanges['masked-list'].response.body
const customerId = page1._items[0]?.customer_id ?? ''
const firstId = page1._items[0]?.id ?? ''
const cursorOf = (href: string) => new URL(`http://x${href}`).searchParams.get('cursor') ?? ''
const customers = (names: Record<string, string>): Answer => collectionOf('/customers', [{ name: 'name', type: 'string', title: true }], Object.entries(names).map(([id, name]) => ({ id, name })))

const id = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`
const NAME = [{ name: 'name', type: 'string', title: true }]
const row = (n: number) => ({ id: id(n), name: `n${String(n)}` })

function open(answer: (asked: Asked) => Answer | Promise<Answer>, address = '/orders', said?: readonly string[]) {
  const plural = address.slice(1).split('?')[0] ?? ''
  window.history.replaceState(null, '', `/app${address}`)
  const { transport, asked } = serve(answer)
  const hm = createHypermedia(transport)
  if (said !== undefined) saidOf(hm).set(`/${plural}`, { ...golden.resources.purchase_order, columns: [...said] })
  render(
    <PrefixContext value="/app">
      <HypermediaContext value={hm}>
        <List plural={plural} title={words(plural)} one="record" />
      </HypermediaContext>
    </PrefixContext>,
  )
  return asked
}

/** An orders service: the recorded pages by address, and the customers named by `names`. */
const orders = (names: Record<string, string> = { [customerId]: 'Ada' }, first: object = page1) => (asked: Asked): Answer => {
  if (asked.path === '/customers') return customers(names)
  if (asked.query.has('cursor')) return { body: asked.query.get('cursor') === cursorOf(page1._links.next.href) ? page2 : page3 }
  return { body: first }
}

const headers = (hidden = false) => screen.getAllByRole('columnheader', { hidden }).map((h) => h.textContent)
const search = () => decodeURIComponent(window.location.search)
const listReads = (asked: readonly Asked[]) => asked.filter((a) => a.path === '/orders').map((a) => decodeURIComponent(a.href))
const press = (name: string | RegExp) => {
  fireEvent.click(screen.getByRole('button', { name }))
}

/** An answer the test gives when it wants to. */
function held() {
  let give: (answer: Answer) => void = () => undefined
  const answer = new Promise<Answer>((resolve) => {
    give = resolve
  })
  return { answer, give: (a: Answer) => { give(a) } }
}

describe('the rows', () => {
  it('have the field that names the record first, then the declared columns, updated last, and the name of a Ref, never its id', async () => {
    const asked = open(orders())
    expect(screen.getByRole('status').textContent).toBe('Loading')
    await screen.findByRole('table', { name: 'Records of Orders' })
    expect(headers()).toEqual(['Number', 'Customer', 'Status', 'Total', 'Contact', 'Updated'])
    await waitFor(() => {
      expect(screen.getAllByText('Ada')).toHaveLength(2)
    })
    expect(document.body.textContent).not.toContain(customerId)
    // ONE read of the list, then ONE id_in read for the two rows that name the same customer; the links the service gives carry its root, which the address has once
    expect(asked.map((a) => a.url)).toEqual(['http://app.test/app/api/orders?sort=-created_at', `http://app.test/app/api/customers?id_in=${customerId}&limit=200`])
    expect(screen.getByRole('link', { name: 'SO-1' }).getAttribute('href')).toBe(`/app/orders/${firstId}`)
    expect(screen.getAllByRole('rowheader').map((cell) => cell.textContent)).toEqual(['SO-1', 'SO-2']) // (whose the other cells of a row are)
  })

  it('leave out what the person may not see: no column, and no filter that would find nothing', async () => {
    open(orders({}, masked))
    await screen.findByRole('table')
    expect(headers()).toEqual(['Number', 'Status', 'Updated'])
    expect(screen.queryByRole('button', { name: 'Customer' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Status' })).toBeTruthy()
    press('Add filter')
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['Placed at', 'Total', 'Created', 'Updated'])
  })

  it('keep their columns when the records found hold less', async () => {
    const poor = { ...page1, _items: page1._items.map((item) => ({ ...item, total: undefined, contact: undefined })) } // JSON has no member for it
    open((a) => (a.query.has('status_in') ? { body: poor } : orders()(a)))
    await screen.findByRole('table')
    const before = headers()
    act(() => {
      navigate('/app/orders?status_in=new')
    })
    await waitFor(() => {
      expect(screen.queryByRole('cell', { name: 'ada@example.com' })).toBeNull()
    })
    expect(headers()).toEqual(before)
  })

  it('ask for no name of a column that is hidden', async () => {
    const other = { ...page1, _items: page1._items.map((item) => ({ ...item, customer_id: id(9) })) }
    const asked = open((a) => (a.query.has('status_in') ? { body: other } : orders()(a)))
    await screen.findAllByText('Ada')
    fireEvent.keyDown(screen.getByRole('button', { name: 'Columns' }), { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Customer' }))
    await waitFor(() => {
      expect(screen.queryByText('Ada')).toBeNull()
    })
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
    act(() => {
      navigate('/app/orders?status_in=new')
    })
    await waitFor(() => {
      expect(listReads(asked)).toEqual(['/orders?sort=-created_at', '/orders?status_in=new&sort=-created_at'])
      expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('false')
    })
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
    expect(asked.filter((a) => a.path === '/customers')).toHaveLength(1)
    expect(window.location.search).toBe('?status_in=new') // which columns there are is no part of the address
  })

  it('have the columns the application names, in its order, the first of them the way to the record whatever it is', async () => {
    const said = ['customer_id', 'created_at', 'number']
    open(orders(), '/orders', said)
    await screen.findByRole('table')
    expect(headers()).toEqual(['Customer', 'Created', 'Number'])
    await waitFor(() => {
      expect(screen.getAllByRole('link', { name: 'Ada' }).map((a) => a.getAttribute('href'))).toContain(`/app/orders/${firstId}`)
    })
    expect(document.body.textContent).not.toContain(customerId)
    cleanup()
    window.innerWidth = 390
    open(orders(), '/orders', said)
    await screen.findAllByRole('link', { name: 'Ada' })
    expect(screen.getAllByRole('term').map((e) => e.textContent).slice(0, 2)).toEqual(['Created', 'Number'])
    cleanup()
    window.innerWidth = 1280
    open(orders({}, masked), '/orders', said) // whoever may not see the customer has no column of it, nor a word that there is one
    await screen.findByRole('table')
    expect(headers()).toEqual(['Created', 'Number'])
  })

  it('are called by the next thing that names them where the first column says nothing, else as their own page calls them, on a phone too', async () => {
    for (const width of [1280, 390]) {
      window.innerWidth = width
      const names = () => [...document.querySelectorAll('a[data-row]')].map((a) => a.textContent)
      open(orders({}), '/orders', ['customer_id', 'total', 'number']) // the customer is one this person may not see, and a total is no name
      await waitFor(() => { expect(names()).toEqual(page1._items.map(({ number }) => number)) })
      cleanup()
      open(orders({}), '/orders', ['customer_id', 'status', 'created_at'])
      await waitFor(() => { expect(names()).toEqual(page1._items.map(({ number }) => number)) }) // (which is what each is called on its page)
      cleanup()
      open(() => collectionOf('/levels', [{ name: 'last_move', type: 'string' }, { name: 'on_hand', type: 'int' }], [{ id: id(1), last_move: id(7), on_hand: 3 }]), '/levels', ['last_move', 'on_hand'])
      await waitFor(() => { expect(names()).toEqual(['Record 00000000']) }) // never an id
      cleanup()
      const drafts = { ...page1, _items: page1._items.map((item, i) => (i === 0 ? { ...item, number: undefined } : item)) }
      open(orders({ [customerId]: 'Ada' }, drafts), '/orders', ['number', 'status', 'customer_id'])
      await waitFor(() => { expect(names()).toEqual(['Ada', ...page1._items.slice(1).map(({ number }) => number)]) })
      cleanup()
    }
  })

  it('have the columns the person has chosen before those the application names, until these are asked for again', async () => {
    open(orders(), '/orders', ['number', 'total'])
    await screen.findByRole('table')
    const menu = async () => {
      fireEvent.keyDown(screen.getByRole('button', { name: 'Columns' }), { key: 'Enter' })
      return within(await screen.findByRole('menu'))
    }
    const first = await menu()
    expect(first.queryByRole('menuitem', { name: 'Back to the default' })).toBeNull() // they are the default
    fireEvent.click(first.getByRole('menuitemcheckbox', { name: 'Total' }))
    fireEvent.click(first.getByRole('menuitemcheckbox', { name: 'Status' }))
    expect(headers(true)).toEqual(['Number', 'Status']) // (behind the menu, which is open)
    fireEvent.click(first.getByRole('menuitem', { name: 'Back to the default' }))
    await waitFor(() => { expect(headers()).toEqual(['Number', 'Total']) })
    expect((await menu()).queryByRole('menuitem', { name: 'Back to the default' })).toBeNull()
  })

  it('say "Unavailable" for a customer the person may not read, not the id', async () => {
    open(orders({}))
    await waitFor(() => {
      expect(screen.getAllByText('Unavailable')).toHaveLength(2)
    })
    expect(document.body.textContent).not.toContain(customerId)
  })

  it('draw a value of a fixed set as a badge and line a number up on the right, as the API gives it', async () => {
    open(orders())
    await screen.findByRole('table')
    expect(within(screen.getByRole('table')).getAllByText('New')[0]?.closest('[data-slot="badge"]')).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'Total' }).className).toContain('text-right')
    expect(screen.getByRole('cell', { name: '10' })).toBeTruthy()
  })

  it('have the whole numbers of a column written alike, and the number a record is called by as its digits', async () => {
    const rows = [[100234, 5159, 2025], [100235, 95240, 2026]].map(([no, total, year], i) => ({ id: id(i), no, total, year }))
    open(() => collectionOf('/bills', [{ name: 'no', type: 'int', title: true }, { name: 'total', type: 'int' }, { name: 'year', type: 'int' }], rows), '/bills')
    await screen.findByRole('table')
    expect(screen.getAllByRole('rowheader').map((cell) => cell.textContent)).toEqual(['100234', '100235'])
    expect(screen.getAllByRole('cell').map((cell) => cell.textContent)).toEqual(['5,159', '2025', '95,240', '2026'])
  })

  it('give the whole of a cut text to a button beside it, and only then draw one', async () => {
    const long = `${'Ngô Thị Bích Phương '.repeat(15)}end`
    open(() => collectionOf('/things', NAME, [{ id: id(1), name: long }, row(2)]), '/things')
    const link = await screen.findByRole('link', { name: /^Ngô/ })
    const [seen, printed] = [...link.querySelectorAll('span')].map((one) => [one.className, one.textContent])
    expect(seen).toEqual(['print:hidden', `${Array.from(long).slice(0, 200).join('')}…`])
    expect(printed).toEqual(['hidden print:inline', long]) // (on paper there is no button to press)
    const [whole, ...others] = screen.getAllByRole('button', { name: /^Show the whole text: Ngô Thị Bích Phương .{1,30}…$/ }) // (each by its own text)
    expect(others).toEqual([])
    if (whole !== undefined) fireEvent.click(whole)
    expect((await screen.findByRole('dialog')).textContent).toBe(long)
    expect(link.contains(whole ?? null)).toBe(false) // a button in a link is neither
  })

  it('draw the words of the server as text, isolate their direction, and still open a record whose name draws as nothing', async () => {
    const hostile = '<img src=x onerror=alert(1)>'
    const bidi = 'abc‮gnp.exe'
    open(() => collectionOf('/things', NAME, [hostile, bidi, '​‍'].map((name, i) => ({ id: id(i), name }))), '/things')
    expect((await screen.findByRole('link', { name: hostile })).textContent).toBe(hostile)
    expect(document.querySelector('img')).toBeNull()
    expect([...document.querySelectorAll('tbody bdi')].some((e) => e.textContent === bidi)).toBe(true)
    expect(screen.getByRole('link', { name: 'Record 00000000' }).getAttribute('href')).toBe(`/app/things/${id(2)}`)
  })

  it('are drawn once when a page repeats one', async () => {
    const errors = vi.spyOn(console, 'error').mockImplementation(() => undefined) // React reports two children with one key here
    open(() => collectionOf('/things', NAME, [row(1), row(2), row(1)]), '/things')
    await screen.findByRole('table')
    expect(screen.getAllByRole('row')).toHaveLength(3)
    expect(errors).not.toHaveBeenCalled()
    errors.mockRestore()
  })

  it('are a list of records with their words where there is no room for a table', async () => {
    window.innerWidth = 390
    open(orders())
    await screen.findAllByText('Ada')
    expect(screen.queryByRole('table')).toBeNull()
    const [first] = within(screen.getByRole('list', { name: 'Records of Orders' })).getAllByRole('listitem')
    expect(within(first ?? document.body).getAllByRole('term').map((e) => e.textContent)).toEqual(['Customer', 'Status', 'Total'])
    expect(within(first ?? document.body).getAllByRole('definition').map((e) => e.textContent)).toEqual(['Ada', 'New', '10'])
  })
})

describe('what a list says when it has no rows', () => {
  it('shows the problem of a 403, with its title and detail', async () => {
    open(() => problemOf(403, 'Forbidden', 'You may not list orders.'))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Forbidden')
    expect(alert.textContent).toContain('You may not list orders.')
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('says that an empty list is empty, and draws no tool that would work on nothing', async () => {
    open(() => ({ body: { ...page1, _items: [], _links: { self: page1._links.self } } }))
    expect((await screen.findByRole('heading', { level: 2 })).textContent).toBe('Nothing here yet')
    expect(screen.queryAllByRole('button')).toEqual([])
    expect(screen.queryByRole('searchbox')).toBeNull()
  })

  it('says of an empty list what the first step is, with its button, and to whoever may not take it that they may not', async () => {
    const said = async (controls: object) => {
      open(() => ({ body: { ...page1, _items: [], _links: { self: page1._links.self }, _controls: controls } }))
      const notice = (await screen.findByRole('heading', { level: 2 })).closest<HTMLElement>('[data-slot="empty"]')
      const links = within(notice ?? document.body).queryAllByRole('link').map((link) => [link.textContent, link.getAttribute('href')])
      return [notice?.querySelector('[data-slot="empty-description"]')?.textContent, links]
    }
    expect(await said({ create: { method: 'POST', href: '/orders', fields: [] } })).toEqual(['Records show up here once they are made.', [['New record', '/app/orders/new']]])
    cleanup()
    expect(await said({})).toEqual(['What is added shows up here.', []])
  })

  it('says that nothing matches the filters, and takes them away', async () => {
    const asked = open((a) => (a.query.has('status_in') ? { body: { ...page1, _items: [], _links: { self: page1._links.self } } } : orders()(a)), '/orders?status_in=shipped&sort=-updated_at')
    expect((await screen.findByRole('heading', { level: 2 })).textContent).toBe('Nothing matches these filters')
    fireEvent.click(within(screen.getByRole('heading', { level: 2 }).closest('[data-slot="empty"]') ?? document.body).getByRole('button', { name: 'Reset' }))
    await screen.findByRole('table')
    expect(search()).toBe('?sort=-updated_at') // the order is no filter
    expect(listReads(asked).at(-1)).toBe('/orders?sort=-updated_at')
  })

  it('keeps the filters in sight when the list of them is refused, so that they can be taken away', async () => {
    open((a) => (a.query.has('number') ? problemOf(400, 'Bad Request', 'number must be something else', 'invalid_query') : orders()(a)), '/orders?number=x')
    expect((await screen.findByRole('alert')).textContent).toContain('number must be something else')
    press('Remove the filter: Number')
    await screen.findByRole('table')
    expect(search()).toBe('')
  })
})

describe('the address', () => {
  it('is what the list shows: it is checked first, then asked for, and what does not fit is left out and said', async () => {
    const asked = open(orders(), '/orders?status_in=paid,%3Cscript%3E&colour=red&sort=-updated_at')
    await screen.findByRole('table')
    expect(listReads(asked)).toEqual(['/orders?sort=-created_at', '/orders?status_in=paid&sort=-updated_at'])
    expect(screen.getByRole('alert').textContent).toBe('A part of the address does not fit this list and is left out: Status, colour') // said to a screen reader too
    expect(screen.getByRole('button', { name: /^Status/ }).textContent).toBe('StatusPaid')
    expect(screen.getByRole('columnheader', { name: 'Updated' }).getAttribute('aria-sort')).toBe('descending')
  })

  it('keeps the filters after a second question mark, in what is asked and in what is said', async () => {
    const asked = open(orders(), '/orders?number_contains=SO?5&status_in=paid')
    await screen.findByRole('table')
    expect(listReads(asked)).toEqual(['/orders?sort=-created_at', '/orders?number_contains=SO?5&status_in=paid&sort=-created_at'])
    expect(screen.getByRole('button', { name: /^Status/ }).textContent).toBe('StatusPaid')
    expect(screen.getByRole<HTMLInputElement>('searchbox').value).toBe('SO?5')
  })

  it('gets a ticked option, one step of the history for a filter however many are ticked, and Back takes the filter away', async () => {
    const asked = open(orders())
    await screen.findByRole('table')
    press('Status')
    fireEvent.click(screen.getByRole('option', { name: 'New' }))
    const steps = window.history.length
    fireEvent.click(screen.getByRole('option', { name: 'Paid' }))
    expect(search()).toBe('?status_in=new,paid')
    expect(window.history.length).toBe(steps)
    expect(screen.getByRole('option', { name: 'Paid' }).getAttribute('aria-checked')).toBe('true')
    act(() => {
      window.history.back()
    })
    await waitFor(() => {
      expect(search()).toBe('')
    })
    expect(screen.getByRole('button', { name: /^Status/ }).textContent).toBe('Status')
    await waitFor(() => {
      expect(listReads(asked).filter((href) => href === '/orders?sort=-created_at')).toHaveLength(2) // the list was still here, and is asked for again behind it
    })
  })

  it('gets the text of the search box once the person stops typing, and the call of the letters before is given up', async () => {
    const slow = held()
    const asked = open((a) => (a.query.get('number_contains') === 'SO' ? slow.answer : a.query.get('number_contains') === 'SO-3' ? { body: page2 } : orders()(a)))
    await screen.findByRole('table')
    const box = screen.getByRole('searchbox', { name: 'Number contains…' })
    for (const text of ['S', 'SO']) fireEvent.change(box, { target: { value: text } })
    expect(listReads(asked)).toEqual(['/orders?sort=-created_at'])
    await waitFor(() => {
      expect(listReads(asked).slice(1)).toEqual(['/orders?number_contains=SO&sort=-created_at'])
    })
    expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('true')
    fireEvent.change(box, { target: { value: 'SO-3' } })
    fireEvent.submit(box) // Enter does not wait
    expect(await screen.findByRole('link', { name: 'SO-3' })).toBeTruthy()
    expect(asked[asked.findIndex((a) => a.query.get('number_contains') === 'SO')]?.init.signal?.aborted).toBe(true)
    slow.give({ body: page1 }) // the answer of the letters before comes last
    await act(async () => {
      await slow.answer
    })
    expect(screen.queryByRole('link', { name: 'SO-1' })).toBeNull()
    expect(search()).toBe('?number_contains=SO-3')
    expect((box as HTMLInputElement).value).toBe('SO-3')
  })

  it('has no letters that were typed just before a reset', async () => {
    const asked = open(orders(), '/orders?status_in=new')
    await screen.findByRole('table')
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'zz' } })
    press('Reset')
    await new Promise((resolve) => setTimeout(resolve, 400))
    expect(search()).toBe('')
    expect(screen.getByRole<HTMLInputElement>('searchbox').value).toBe('')
    expect(listReads(asked).some((href) => href.includes('zz'))).toBe(false)
  })

  it('gets the order of a header that the API can sort by, down, up and off, and no other header is a button', async () => {
    open(orders())
    await screen.findByRole('table')
    expect(screen.getAllByRole('columnheader').filter((h) => h.hasAttribute('aria-sort')).map((h) => h.textContent)).toEqual(['Updated'])
    const updated = () => screen.getByRole('columnheader', { name: 'Updated' })
    expect(updated().getAttribute('aria-sort')).toBe('none')
    for (const [sort, address] of [['descending', '?sort=-updated_at'], ['ascending', '?sort=updated_at'], ['none', '']]) {
      fireEvent.click(within(updated()).getByRole('button'))
      expect(updated().getAttribute('aria-sort')).toBe(sort)
      expect(search()).toBe(address)
    }
  })

  it('names no order while the list has its usual one, the newest first, which is said over the rows; on a phone too', async () => {
    const control = { search: { method: 'GET', href: '/things', fields: [{ name: 'sort', type: 'string', options: ['created_at', '-created_at', 'size', '-size'], default: 'created_at' }] } }
    const things = () => collectionOf('/things', [...NAME, { name: 'size', type: 'int' }], [{ ...row(1), size: 3 }], undefined, control)
    open(things, '/things')
    await screen.findByRole('table')
    expect(screen.getByText('Newest first')).toBeTruthy()
    press('Size')
    expect(search()).toBe('?sort=-size')
    expect(screen.queryByText('Newest first')).toBeNull()
    expect(screen.getByText('Size, highest first')).toBeTruthy()
    cleanup()
    window.innerWidth = 390
    open(things, '/things')
    await screen.findByRole('list', { name: 'Records of Things' })
    expect(screen.getByText('Newest first')).toBeTruthy()
    press(/^Filters/)
    const sheet = within(await screen.findByRole('dialog'))
    fireEvent.click(sheet.getByRole('button', { name: /^Sort by/ }))
    const group = within(sheet.getByRole('group', { name: 'Sort by' }))
    expect(group.getAllByRole('button').map((e) => [e.textContent, e.getAttribute('aria-pressed')])).toEqual([
      ['Created, newest first', 'true'], ['Created, oldest first', 'false'], ['Size, highest first', 'false'], ['Size, lowest first', 'false'],
    ])
    fireEvent.click(group.getByRole('button', { name: 'Created, oldest first' }))
    expect(search()).toBe('?sort=created_at')
  })
})

describe('the pages', () => {
  it('are turned by the cursor of the API, count the rows that were read, and end', async () => {
    const asked = open(orders())
    await screen.findByRole('table')
    expect(screen.getByText('Rows 1 to 2. There are more.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Previous' })).toBeNull()
    press('Next')
    await screen.findByText('Rows 3 to 4. There are more.')
    expect(new URLSearchParams(window.location.search).get('cursor')).toBe(cursorOf(page1._links.next.href))
    expect(document.activeElement?.contains(screen.getByRole('table'))).toBe(true) // the focus is where the new page begins
    press('Next')
    await screen.findByText('Row 5. This is the last page.')
    expect(screen.queryByRole('button', { name: 'Next' })).toBeNull()
    press('Previous')
    await screen.findByText('Rows 3 to 4. There are more.')
    press('Previous')
    await screen.findByText('Rows 1 to 2. There are more.')
    expect(window.location.search).toBe('')
    expect(asked.filter((a) => a.path === '/orders')).toHaveLength(5) // a page, a read
  })

  it('begin at their top as they are drawn, not a moment later: nobody sees the end of a page first', async () => {
    open(orders())
    await screen.findByRole('table')
    const seen: (boolean | undefined)[] = []
    const drawn = new MutationObserver(() => {
      if (seen.length === 0 && screen.queryByText('Rows 3 to 4. There are more.') !== null) seen.push(document.activeElement?.contains(screen.getByRole('table')) === true && document.activeElement !== document.body)
    })
    drawn.observe(document.body, { childList: true, subtree: true, characterData: true })
    press('Next')
    await screen.findByText('Rows 3 to 4. There are more.')
    drawn.disconnect()
    expect(seen).toEqual([true])
  })

  it('begin at their top in Safari too, where a button that is pressed takes no focus: what is around the list has it', async () => {
    open(orders())
    const around = (await screen.findByRole('table')).closest('section')?.parentElement
    if (around === null || around === undefined) throw new Error('nothing is around the list')
    around.tabIndex = -1
    around.focus()
    press('Next')
    await screen.findByText('Rows 3 to 4. There are more.')
    expect(document.activeElement).not.toBe(around)
    expect(document.activeElement?.contains(screen.getByRole('table'))).toBe(true)
  })

  it('begin again when a filter or the order changes: a cursor of other filters is never sent', async () => {
    const asked = open(orders())
    await screen.findByRole('table')
    press('Next')
    await screen.findByText('Rows 3 to 4. There are more.')
    press('Updated')
    await waitFor(() => {
      expect(listReads(asked).at(-1)).toBe('/orders?sort=-updated_at')
    })
    expect(await screen.findByText('Rows 1 to 2. There are more.')).toBeTruthy()
  })

  it('of a copied address say that nobody knows what is before them, and lead to the first', async () => {
    open(orders(), page2._links.self.href.replace('limit=2&', ''))
    await screen.findByText('2 rows, from further down the list')
    expect(screen.queryByRole('button', { name: 'Previous' })).toBeNull()
    press('First page')
    await screen.findByText('Rows 1 to 2. There are more.')
  })

  it('go on from the first when the API does not take the cursor, and that is said', async () => {
    open((a) => (a.query.has('cursor') ? problemOf(400, 'Bad Request', 'the cursor is of other filters', 'invalid_query') : orders()(a)), '/orders?cursor=abc')
    await screen.findByText('Rows 1 to 2. There are more.')
    expect(screen.getByRole('alert').textContent).toMatch(/left out: the page$/)
  })

  it('leave the focus where the person has put it while the next one is on its way', async () => {
    const next = held()
    open((a) => (a.query.has('cursor') ? next.answer : orders()(a)))
    await screen.findByRole('table')
    press('Next')
    const box = screen.getByRole('searchbox')
    box.focus()
    next.give({ body: page2 })
    await screen.findByText('Rows 3 to 4. There are more.')
    expect(document.activeElement).toBe(box)
  })

  it('end when the API gives a cursor that was read already', async () => {
    open((a) => collectionOf('/things', NAME, a.query.has('cursor') ? [row(2)] : [row(1)], '/things?cursor=again'), '/things')
    await screen.findByRole('table')
    press('Next')
    await screen.findByText('Row 2. This is the last page.')
    expect(screen.queryByRole('button', { name: 'Next' })).toBeNull()
  })

  it('keep the old rows, quieter, and the button in its place while the next page is on its way, and pass a second press over', async () => {
    const next = held()
    const asked = open((a) => (a.query.has('cursor') ? next.answer : orders()(a)))
    await screen.findByRole('table')
    const button = screen.getByRole('button', { name: 'Next' })
    button.focus()
    fireEvent.click(button)
    expect(button.getAttribute('aria-disabled')).toBe('true')
    expect(button.hasAttribute('disabled')).toBe(false) // a disabled button that has the focus loses it
    expect(document.activeElement).toBe(button)
    expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('true')
    expect(screen.getByRole('link', { name: 'SO-1' })).toBeTruthy()
    expect(screen.getByText('Loading')).toBeTruthy()
    fireEvent.click(button)
    next.give({ body: page2 })
    await screen.findByRole('link', { name: 'SO-3' })
    expect(asked.filter((a) => a.query.has('cursor'))).toHaveLength(1)
    expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('false')
  })
})

describe('the filters', () => {
  it('find a record by its name on the server, a page at a time, and the chip says the name', async () => {
    const [ada, grace, linus] = [customerId, id(7), id(8)]
    const service = (a: Asked): Answer => {
      if (a.path !== '/customers') return orders()(a)
      if (a.query.has('id_in')) return customers({ [ada]: 'Ada' })
      if (a.query.get('name_contains') === 'gr') return customers({ [grace]: 'Grace' })
      return a.query.has('cursor') ? customers({ [linus]: 'Linus' }) : collectionOf('/customers', NAME, [{ id: ada, name: 'Ada' }], '/customers?cursor=2')
    }
    const asked = open(service)
    await screen.findByRole('table')
    press('Customer')
    await screen.findByRole('option', { name: 'Ada' })
    fireEvent.click(screen.getByRole('option', { name: 'Load more' }))
    await screen.findByRole('option', { name: 'Linus' })
    expect(screen.queryByRole('option', { name: 'Load more' })).toBeNull()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'gr' } })
    fireEvent.keyDown(screen.getByRole('combobox'), { key: 'Enter' }) // the options are still those of no text: none of them is what was typed
    expect(search()).toBe('')
    await screen.findByRole('option', { name: 'Grace', selected: true })
    fireEvent.keyDown(screen.getByRole('combobox'), { key: 'Enter' })
    expect(search()).toBe(`?customer_id_in=${grace}`)
    expect(screen.getByRole('button', { name: /^Customer/ }).textContent).toBe('CustomerGrace') // no read more: the list had the name
    expect(asked.filter((a) => a.query.get('name_contains') === 'gr')).toHaveLength(1)
    expect(asked.some((a) => a.query.get('id_in') === grace)).toBe(false)
  })

  it('only page the choices when the API cannot find among them, and say it when they are refused', async () => {
    const plain = { ...page1, _controls: { ...page1._controls, search: { ...page1._controls.search, fields: page1._controls.search.fields.map((f) => (f.name === 'customer_id_in' ? { ...f, options: { href: '/customers', value: 'id' } } : f)) } } }
    const asked = open((a) => (a.path === '/customers' && !a.query.has('id_in') ? problemOf(403, 'Forbidden', 'Not yours.') : orders(undefined, plain)(a)))
    await screen.findByRole('table')
    press('Customer')
    expect((await screen.findByRole('alert')).textContent).toContain('Not yours.')
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'gr' } })
    await new Promise((resolve) => setTimeout(resolve, 400))
    expect(asked.filter((a) => a.path === '/customers' && !a.query.has('id_in'))).toHaveLength(1)
  })

  it('of numbers wait for Apply, refuse what is none, and take Empty in their place', async () => {
    open(orders())
    await screen.findByRole('table')
    press('Total')
    const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
    type('From', '1.5')
    press('Apply')
    expect(screen.getByRole('alert').textContent).toBe('Write a whole number, such as 1200.')
    const wrong = () => ['From', 'To'].map((end) => { const input = screen.getByLabelText(end); return [input.getAttribute('aria-invalid'), document.getElementById(input.getAttribute('aria-describedby') ?? '')?.textContent] })
    expect(wrong()).toEqual([['true', 'Write a whole number, such as 1200.'], [null, undefined]])
    type('From', '9')
    type('To', '5')
    press('Apply')
    expect(screen.getByRole('alert').textContent).toBe('From is more than To.')
    expect(wrong().map(([invalid]) => invalid)).toEqual(['true', 'true']) // (it is of the two)
    expect(search()).toBe('')
    type('To', '50')
    press('Apply')
    expect(search()).toBe('?total_gte=9&total_lte=50')
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })
    press(/^Total/)
    press('Empty')
    expect(search()).toBe('?total_null=true')
    press('Remove the filter: Total')
    expect(search()).toBe('')
  })

  it('of numbers are read as a form reads one, and a phone has the keys for a sign where one may be typed', async () => {
    const signed = { ...page1, _fields: page1._fields.map((one) => (one.name === 'total' ? { name: 'total', type: 'int' } : one)) }
    for (const [first, keys] of [[page1, 'numeric'], [signed, 'text']] as const) {
      open(orders(undefined, first))
      await screen.findByRole('table')
      press('Total')
      expect(screen.getByLabelText('To').getAttribute('inputmode')).toBe(keys)
      fireEvent.change(screen.getByLabelText('From'), { target: { value: ' -0100 ' } })
      fireEvent.change(screen.getByLabelText('To'), { target: { value: '+12000.' } })
      press('Apply')
      expect(search()).toBe('?total_gte=-100&total_lte=12000')
      expect(screen.getByRole('button', { name: /^Total/ }).textContent).toBe('Total-100 to 12,000')
      press(/^Total/)
      expect(screen.getByLabelText<HTMLInputElement>('To').value).toBe('12000') // (an input and the address have the number as the API does)
      cleanup()
    }
  })

  it('that leave nothing are heard, from an element that was there before, and so are choices that are none', async () => {
    open((a) => (a.query.has('status_in') ? collectionOf('/orders', page1._fields, []) : orders()(a)))
    const said = screen.getByRole('status')
    expect(said.textContent).toBe('Loading')
    await screen.findByRole('table')
    expect(said.textContent).toBe('Rows 1 to 2. There are more.')
    press('Status')
    const [, of] = screen.getAllByRole('status', { hidden: true })
    expect(of?.textContent).toBe('')
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'xyz' } })
    await waitFor(() => { expect(of?.textContent).toBe('Nothing found.') })
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '' } })
    fireEvent.click(await screen.findByRole('option', { name: 'New' }))
    await waitFor(() => { expect(said.textContent).toBe('Nothing matches these filters') })
    expect(said.isConnected).toBe(true)
  })

  it('of days take the days typed and the spans asked for most', async () => {
    open(orders())
    await screen.findByRole('table')
    press('Add filter')
    fireEvent.click(screen.getByRole('option', { name: 'Created' }))
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-08-01' } })
    press('Apply')
    expect(search()).toBe(`?created_at_gte=${new Date(2026, 7, 1).toISOString().replace('.000Z', 'Z')}`)
    press(/^Created/)
    press('Today')
    const [now, params] = [new Date(), new URLSearchParams(window.location.search)]
    expect(params.get('created_at_gte')).toBe(new Date(now.getFullYear(), now.getMonth(), now.getDate()).toISOString().replace('.000Z', 'Z'))
    expect(params.get('created_at_lt')).toBe(new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1).toISOString().replace('.000Z', 'Z'))
  })

  it('of days say what to type when a day is not whole, and leave none of it out in silence', async () => {
    open(orders(), '/orders?placed_at_null=false')
    await screen.findByRole('table')
    press(/^Placed at/)
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-08-01' } })
    const whole = vi.spyOn(HTMLInputElement.prototype, 'checkValidity').mockImplementation(function (this: HTMLInputElement) { return this.name !== 'from' }) // jsdom has no date that is typed by halves
    press('Apply')
    const day = new Intl.DateTimeFormat(undefined, { year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(2026, 8, 17))
    expect(screen.getByRole('alert').textContent).toBe(`Type a whole day, such as ${day}.`)
    expect([...['From', 'To'].map((end) => screen.getByLabelText(end).getAttribute('aria-invalid'))]).toEqual(['true', null])
    expect(document.getElementById(screen.getByLabelText('From').getAttribute('aria-describedby') ?? '')?.textContent).toBe(screen.getByRole('alert').textContent)
    expect(search()).toBe('?placed_at_null=false')
    whole.mockRestore()
    press('Apply')
    expect(new URLSearchParams(window.location.search).has('placed_at_lt')).toBe(true)
  })

  it('the address holds and no control here makes are chips that can be taken away', async () => {
    open(orders(), `/orders?id_in=${firstId}&status_ne=paid`)
    await screen.findByRole('table')
    expect(screen.getByRole('button', { name: /^Status/ }).textContent).toBe('Statusnot Paid')
    expect(screen.getByText('1 chosen')).toBeTruthy()
    press('Remove the filter: Id')
    expect(search()).toBe('?status_ne=paid')
  })

  it('that stand in the toolbar only while they are on stay as long as their panel is open, and leave the focus beside them', async () => {
    open(orders(), '/orders?placed_at_null=true')
    await screen.findByRole('table')
    press(/^Placed at/)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Empty' })) // pressed again: taken away, and the panel closes
    expect(search()).toBe('')
    await waitFor(() => {
      expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Add filter' }))
    })
    expect(screen.queryByRole('button', { name: /^Placed at/ })).toBeNull()

    act(() => {
      navigate('/app/orders?placed_at_null=true')
    })
    press('Remove the filter: Placed at')
    await waitFor(() => {
      expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Add filter' }))
    })
    press('Status')
    fireEvent.click(screen.getByRole('option', { name: 'New' }))
    fireEvent.click(screen.getByRole('option', { name: 'New' }))
    expect(screen.getByRole('dialog', { name: 'Status' })).toBeTruthy()
  })

  it('are in a sheet on a phone, which says how many are on, and so is the order', async () => {
    window.innerWidth = 390
    open(orders(), '/orders?status_in=new&total_gte=1')
    await screen.findByRole('list', { name: 'Records of Orders' })
    press(/^Filters/)
    const sheet = within(await screen.findByRole('dialog'))
    expect(sheet.getByText('2 filters are on.')).toBeTruthy()
    fireEvent.click(sheet.getByRole('button', { name: /^Status/ }))
    fireEvent.click(sheet.getByRole('option', { name: 'New' }))
    expect(search()).toBe('?total_gte=1')
    fireEvent.click(sheet.getByRole('button', { name: /^Sort by/ }))
    fireEvent.click(sheet.getByRole('button', { name: 'Updated, newest first' }))
    expect(search()).toBe('?total_gte=1&sort=-updated_at')
    fireEvent.click(sheet.getByRole('button', { name: 'Reset' }))
    expect(search()).toBe('?sort=-updated_at')
  })

  it('stay as they were set when the back button closes the sheet, and the next step back takes them away', async () => {
    window.innerWidth = 390
    open(orders())
    await screen.findByRole('list', { name: 'Records of Orders' })
    const back = () => {
      act(() => {
        window.history.back()
      })
    }
    const closed = () => waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })
    press(/^Filters/)
    await screen.findByRole('dialog')
    back()
    await closed()
    expect(window.location.pathname + search()).toBe('/app/orders')

    press(/^Filters/)
    const sheet = within(await screen.findByRole('dialog'))
    fireEvent.click(sheet.getByRole('button', { name: /^Status/ }))
    fireEvent.click(sheet.getByRole('option', { name: 'New' }))
    fireEvent.click(sheet.getByRole('button', { name: /^Total/ }))
    fireEvent.click(sheet.getAllByRole('button', { name: 'Not empty' }).at(-1) ?? document.body)
    expect(search()).toBe('?status_in=new&total_null=false')
    back()
    await closed()
    expect(search()).toBe('?status_in=new&total_null=false')
    back()
    await waitFor(() => {
      expect(search()).toBe('')
    })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('leave no step behind in the history when the sheet is closed by its button with nothing changed', async () => {
    window.innerWidth = 390
    open(orders())
    await screen.findByRole('list', { name: 'Records of Orders' })
    act(() => {
      navigate('/app/orders?status_in=new')
    })
    press(/^Filters/)
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Show the list' }))
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })
    expect(search()).toBe('?status_in=new')
    act(() => {
      window.history.back()
    })
    await waitFor(() => {
      expect(search()).toBe('')
    })
  })
})

describe('the way back', () => {
  it('finds the list as it was left, at once: its rows, how far it was scrolled and the focus on the row that was opened, and reads it again behind them', async () => {
    let now: ((asked: Asked) => Answer | Promise<Answer>) = orders()
    const { transport, asked } = serve((a) => now(a))
    const hm = createHypermedia(transport)
    const scrolled = vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
    window.history.replaceState(null, '', '/app/orders')
    const list = () => (
      <PrefixContext value="/app">
        <HypermediaContext value={hm}>
          <List plural="orders" title="Orders" one="order" />
        </HypermediaContext>
      </PrefixContext>
    )
    const view = render(list())
    await screen.findAllByText('Ada')
    Object.defineProperty(window, 'scrollY', { configurable: true, value: 321 })
    fireEvent.scroll(window)
    fireEvent.click(screen.getByRole('link', { name: 'SO-2' }))
    expect(window.location.pathname).toMatch(/^\/app\/orders\/.+/)
    view.unmount()
    act(() => {
      window.history.back()
    })
    await waitFor(() => {
      expect(window.location.pathname).toBe('/app/orders')
    })
    const reads = asked.length
    const times = scrolled.mock.calls.length
    const fresh = held()
    now = () => fresh.answer
    const second = render(list())
    expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('false') // at once, not after a read
    expect(screen.getAllByText('Ada')).toHaveLength(2)
    expect(scrolled).toHaveBeenLastCalledWith(0, 321)
    expect(document.activeElement).toBe(screen.getByRole('link', { name: 'SO-2' }))
    await waitFor(() => {
      expect(asked).toHaveLength(reads + 1)
    })
    fresh.give({ body: { ...page1, _items: page1._items.map((item) => ({ ...item, status: 'shipped' })) } })
    await waitFor(() => {
      expect(screen.getAllByText('Shipped')).toHaveLength(2)
    })
    expect(document.activeElement).toBe(screen.getByRole('link', { name: 'SO-2' })) // what came behind moved nothing
    expect(scrolled.mock.calls).toHaveLength(times + 1)

    // and again, when the list is no longer this person's
    second.unmount()
    now = () => problemOf(403, 'Forbidden', 'You may not list orders.')
    render(list())
    expect(screen.getByRole('table')).toBeTruthy()
    expect(document.activeElement).toBe(screen.getByRole('link', { name: 'SO-2' }))
    await screen.findByRole('alert')
    expect(screen.queryByText('SO-2')).toBeNull()
    cleanup()
    render(list())
    expect(screen.queryByText('SO-2')).toBeNull() // the rows of before are gone, not hidden
    await screen.findByRole('alert')
    scrolled.mockRestore()
    Object.defineProperty(window, 'scrollY', { configurable: true, value: 0 })
  })
})
