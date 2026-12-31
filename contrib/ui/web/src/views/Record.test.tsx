// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { standInForABrowser } from '../__fixtures__/browser'
import { MeContext } from '../logic/actors'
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
const [ME, BOB] = ['00000001-0000-4000-8000-000000000000', '00000002-0000-4000-8000-000000000000']

function open(answer: (asked: Asked) => Answer | Promise<Answer>, lists: readonly string[] = []) {
  const { transport, asked } = serve(answer)
  render(
    <PrefixContext value="/app">
      <HypermediaContext value={createHypermedia(transport)}>
        <MeContext value={{ id: ME, lists: new Set(lists) }}>
          <RecordScreen plural="orders" id={id} title="Orders" />
        </MeContext>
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
    expect(terms()).toEqual(['Number', 'Status', 'Total', 'Contact', 'Customer'])
    fireEvent.click(screen.getByRole('button', { name: 'About this record' }))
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
    expect(terms()).toEqual(['Number', 'Status'])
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

describe('a step that is somebody else’s', () => {
  const step = { name: 'pay', sets: 'status', decision: 'orders', row: 'only-an-owner-pays' }
  const note = async (doc: object) => {
    open(service(doc))
    await screen.findByRole('heading', { level: 1 })
    const said = screen.queryByRole('note')?.textContent.trim()
    cleanup()
    return said
  }

  it('is said in the words of the row that keeps it', async () => {
    expect(await note({ ...full, _refused: [step] })).toBe('Not possible for you now“Pay”: Only an owner pays.')
    expect(await note({ ...full, _refused: [{ ...step, row_title: 'Chỉ chủ\u202e trả' }] })).toBe('Not possible for you now“Pay”: Chỉ chủ⟨U+202E⟩ trả.')
  })

  it('that no row allows is said even beside another step, and none is made up', async () => {
    const nobodys = [{ ...step, row: 'default' }]
    expect(Object.keys(full._controls)).toContain('cancel')
    expect(await note({ ...full, _refused: nobodys })).toBe('Not possible for you nowThe rules do not let you pay this record now. If you need it, ask whoever runs the app.')
    expect(await note({ ...full, _controls: {}, _refused: nobodys })).toBe('Not possible for you nowThe rules do not let you pay this record now. If you need it, ask whoever runs the app.')
    expect(await note({ ...full, _controls: {} })).toBeUndefined()
  })
})

describe('the trail of a record', () => {
  const at = (minute: number) => `2026-12-27T14:0${String(minute)}:00Z`
  const entry = (n: number, more: object) => ({ id: `0000000${String(n)}-1111-4000-8000-000000000000`, resource: 'order', record_id: id, record_version: n, created_at: at(n), created_by: BOB, created_kind: 'person', changes: {}, ...more })
  const entries = [
    entry(3, { op: 'patch', action: 'pay', handler: 'application', changes: { status: ['new', 'paid'] } }),
    entry(2, { op: 'patch', created_by: ME, changes: { total: [10, 12], contact: { changed: true }, customer_id: [customerId, BOB], salary: [1, 2] } }),
    entry(1, { op: 'create', created_by: null, handler: 'deliver', changes: { number: 'SO-1' } }),
  ]
  const kept = (rows: readonly Record<string, unknown>[] = entries) => (asked: Asked): Answer => {
    if (asked.path === '/') return { body: { _links: { item: [{ name: 'order', href: '/orders' }] } } }
    if (asked.path === '/audits') return collectionOf('/audits', [], rows)
    if (asked.path === '/catalogue.json') return { body: { resources: [{ name: 'user', actor: true }], operations: [{ id: 'list_users', name: 'list', resource: 'user', path: '/users' }] } }
    if (asked.path === '/users') return collectionOf('/users', [{ name: 'name', type: 'string', title: true }], [{ id: BOB, name: 'Bob' }])
    return service()(asked)
  }

  it('says who did what and when, the newest first, to whoever may read it', async () => {
    const asked = open(kept(), ['/audits', '/users'])
    const list = await screen.findByRole('list', { name: 'What happened' })
    await waitFor(() => { expect(list.textContent).toContain('Bob') })
    const said = within(list).getAllByRole('listitem').map((item) => [...item.querySelectorAll('p')].map((p) => p.textContent.replace(/, \w+ \d+, 2026.*$/, '')))
    expect(said).toEqual([
      ['Pay · Bob, through the application', 'Status: New → Paid'],
      ['Changed · You', 'Total: 10 → 12', 'Contact', 'Customer', 'Salary'], // (no value of a field the page does not show, nor of one the trail keeps none of)
      ['Created · The app itself'],
    ])
    expect(within(list).getAllByRole('time').map((time) => time.getAttribute('datetime'))).toEqual([at(3), at(2), at(1)])
    expect(asked.filter(({ path }) => path === '/audits').map(({ href }) => href)).toEqual([`/audits?resource=order&record_id=${id}&sort=-created_at&limit=20`])
  })

  it('names the agent that somebody acted through, to whoever may read its name', async () => {
    const KEY = 'cccccccc-1111-4000-8000-000000000000'
    const via = [entry(3, { op: 'patch', action: 'pay', created_kind: 'agent', created_via: KEY })]
    const keyed = (mayRead: boolean) => (asked: Asked): Answer => {
      if (asked.path === '/catalogue.json') return { body: { resources: [{ name: 'user', actor: true }, { name: 'api_key', actor: true }], operations: [{ id: 'list_users', name: 'list', resource: 'user', path: '/users' }, { id: 'list_api_keys', name: 'list', resource: 'api_key', path: '/api_keys' }] } }
      if (asked.path === '/api_keys') return collectionOf('/api_keys', [{ name: 'name', type: 'string' }], mayRead ? [{ id: KEY, name: 'Claude' }] : [])
      return kept(via)(asked)
    }
    for (const [mayRead, said] of [[true, /^Pay · Bob, through the agent Claude, /], [false, /^Pay · Bob, through an agent, /]] as const) {
      open(keyed(mayRead), ['/audits', '/users', '/api_keys'])
      const list = await screen.findByRole('list', { name: 'What happened' })
      await waitFor(() => { expect(within(list).getByRole('listitem').textContent).toMatch(said) })
      cleanup()
    }
  })

  it('names whoever began a flow, and calls nobody an agent of whom it does not know it', async () => {
    const [KEY, OTHER, FLOW, OUTER] = ['cccccccc-1111-4000-8000-000000000000', 'ffffffff-1111-4000-8000-000000000000', 'dddddddd-1111-4000-8000-000000000000', 'eeeeeeee-1111-4000-8000-000000000000']
    const lists = [['user', '/users'], ['api_key', '/api_keys'], ['flow', '/flows']] as const
    const flowed = (mayRead: readonly string[], rows: readonly Record<string, unknown>[]) => (asked: Asked): Answer => {
      if (asked.path === '/catalogue.json') return { body: { resources: lists.map(([name]) => ({ name, actor: true })), operations: lists.map(([resource, path]) => ({ id: `list_${resource}`, name: 'list', resource, path })) } }
      const names = { '/api_keys': [{ id: KEY, name: 'Claude' }], '/flows': [{ id: FLOW, name: 'Follow-up' }, { id: OUTER, name: 'Month end' }] }[asked.path]
      return names === undefined ? kept(rows)(asked) : collectionOf(asked.path, [{ name: 'name', type: 'string' }], mayRead.includes(asked.path) ? names : [])
    }
    const did = (by: string, ...via: readonly string[]) => entry(3, { op: 'patch', action: 'pay', created_by: by, created_kind: 'service', created_via: via.join('\u001e') })
    const all = ['/audits', '/users', '/api_keys', '/flows']
    for (const [mayRead, one, said] of [
      [all, did(FLOW, ME), /^Pay · The flow Follow-up, begun by you, \w/],
      [all, did(FLOW, BOB), /^Pay · The flow Follow-up, begun by Bob, \w/],
      [all, did(FLOW, KEY, BOB, OUTER), /^Pay · The flow Follow-up, begun by the flow Month end, begun by Bob, through Claude, \w/],
      [['/flows'], did(FLOW, KEY, BOB), /^Pay · The flow Follow-up, begun by Bob, through a program, \w/],
      [[], did(FLOW, BOB), /^Pay · Something you may not see, begun by Bob, \w/],
      [[], did(FLOW, KEY, BOB), /^Pay · Something you may not see, begun by Bob, through a program, \w/],
      [[], did(FLOW, KEY, BOB, OUTER), /^Pay · Something you may not see, begun by somebody you may not see, begun by Bob, through a program, \w/],
      [['/flows'], did(FLOW, KEY, OTHER), /^Pay · The flow Follow-up, begun by somebody you may not see, (?!another|through|begun)\w/],
      [[], did(FLOW), /^Pay · Something you may not see, (?!begun|through)\w/],
      [[], { ...did(BOB, KEY), created_kind: 'person' }, /^Pay · Bob, through a program, \w/],
      [all, { ...did(BOB, KEY), created_kind: 'person' }, /^Pay · Bob, through Claude, \w/],
      [all, did(BOB, KEY), /^Pay · Bob, through Claude, \w/],
      [all, did(FLOW), /^Pay · The flow Follow-up, (?!begun|through)\w/],
    ] as const) {
      open(flowed(mayRead, [one]), all)
      const list = await screen.findByRole('list', { name: 'What happened' })
      await waitFor(() => { expect(within(list).getByRole('listitem').textContent).toMatch(said) })
      expect(list.textContent).not.toContain('agent')
      cleanup()
    }
  })

  it('says in words that a side of a change is hidden', async () => {
    const hidden = { changed: true }
    open(kept([entry(3, { op: 'patch', action: 'pay', changes: { status: [hidden, 'paid'], total: [10, hidden] } }), entry(2, { op: 'patch', changes: { status: [hidden, null], total: hidden } })]), ['/audits', '/users'])
    const list = await screen.findByRole('list', { name: 'What happened' })
    const said = within(list).getAllByRole('listitem').map((item) => [...item.querySelectorAll('p')].slice(1).map((p) => p.textContent))
    expect(said).toEqual([['Status: hidden → Paid', 'Total: 10 → hidden'], ['Status: hidden → nothing', 'Total']])
  })

  it('is not asked for, and not spoken of, on the page of anybody else', async () => {
    const asked = open(kept(), ['/users'])
    await screen.findByRole('link', { name: 'Ada' })
    expect(asked.some(({ path }) => path === '/audits')).toBe(false)
    expect(document.body.textContent).not.toMatch(/What happened|trail/i)
  })

  it('is left out where it cannot be read, or has nothing', async () => {
    for (const answer of [kept([]), (asked: Asked) => (asked.path === '/audits' ? problemOf(403, 'Forbidden', 'no') : kept()(asked))]) {
      const asked = open(answer, ['/audits'])
      await waitFor(() => { expect(asked.some(({ path }) => path === '/audits')).toBe(true) })
      await screen.findByRole('link', { name: 'Ada' })
      expect(screen.queryByRole('heading', { name: 'What happened' })).toBeNull()
      cleanup()
    }
  })
})
