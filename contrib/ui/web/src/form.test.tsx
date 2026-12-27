// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// The forms, in the whole app, against documents of the kind the example app answers (exchanges.json of the SDK).
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../testdata/config.golden.json'
import exchanges from '../packages/sdk/src/__fixtures__/exchanges.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import { navigate } from './router'

const config: UIConfig = { ...golden, menus: [{ group: '', icon: '', system: false, links: [{ path: '/orders', label: 'Orders', one: 'order' }, { path: '/customers', label: 'Customers', one: 'customer' }] }] }

type Members = Record<string, unknown>
const order = exchanges.record.response.body // SO-1, new, version 1, of a customer
const list = exchanges['list-page-1'].response.body
const { id } = order
const ADA = order.customer_id
const BOB = '11111111-1111-4111-8111-111111111111'
const CUSTOMER_FIELDS = [{ name: 'name', type: 'string', title: true, required: true }]
const CUSTOMER_SEARCH = { search: { method: 'GET', href: '/customers', fields: [{ name: 'name_contains', type: 'string' }] } }
const customers = [{ id: ADA, name: 'Ada' }, { id: BOB, name: 'Bob & Söhne' }]
/** The order at a later version, with the headers of its controls. */
const later = (version: number, members: Members): Members => ({ ...(JSON.parse(JSON.stringify(order).replaceAll('\\"1.z0\\"', `\\"${String(version)}.z0\\"`)) as Members), version, ...members })

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
  window.sessionStorage.clear()
  fireEvent.keyDown(window, { key: 'Shift' }) // somebody is at the page, whoever signed out of the one before
})
afterEach(() => {
  toast.dismiss()
  cleanup()
})

interface Service {
  write?: (asked: Asked, n: number) => Answer | Promise<Answer>
  read?: () => Members
  fields?: readonly object[]
  controls?: object
  mark?: string
  groups?: UIConfig['resources'][string]['groups']
  begins?: Record<string, string>
}

const bodyOf = ({ init: { body } }: Asked) => (typeof body === 'string' ? (JSON.parse(body) as unknown) : body)

/** Opens a page of an app whose writes are answered by `write`; the order reads as `read()` says, and a new one takes `fields`. */
function open(path: string, { write = () => ({ body: order }), read = () => order, fields = list._fields, controls = {}, mark = config.user.mark, groups = [], begins = {} }: Service = {}) {
  window.history.replaceState(null, '', `/app${path}`)
  let n = 0
  const { transport, asked } = serve((a) => {
    if (a.init.method !== 'GET') return write(a, n++)
    if (a.path === '/orders') return { body: { ...list, _fields: fields, _controls: { ...list._controls, ...controls } } }
    if (a.path.startsWith('/orders/')) return { body: read() }
    if (a.path === '/customers') {
      const text = a.query.get('name_contains')?.toLowerCase()
      const ids = a.query.get('id_in')?.split(',')
      return collectionOf('/customers', CUSTOMER_FIELDS, customers.filter((one) => (text === undefined || one.name.toLowerCase().includes(text)) && (ids === undefined || ids.includes(one.id))), undefined, CUSTOMER_SEARCH)
    }
    return collectionOf(a.path, CUSTOMER_FIELDS, [])
  })
  const resources = { order: { link: { path: '/orders', label: 'Orders', one: 'order' }, columns: [], groups, begins, lines: [], widgets: {}, hidden: false, system: false } }
  render(<App config={{ ...config, resources, user: { ...config.user, mark } }} transport={transport} />)
  const sent = () => asked.filter((a) => a.init.method !== 'GET')
  return { asked, sent, bodies: () => sent().map(bodyOf), keys: () => sent().map((a) => new Headers(a.init.headers).get('Idempotency-Key')) }
}

const NEW = '/orders/new'
const EDIT = `/orders/${id}/edit`
const field = (name: string | RegExp) => screen.findByLabelText(name)
const button = (name: string | RegExp) => screen.findByRole('button', { name })
/** Types into a field and leaves it, as a person does. */
const type = async (name: string | RegExp, text: string) => {
  const input = await field(name)
  input.focus()
  fireEvent.change(input, { target: { value: text } })
  fireEvent.blur(input)
  return input
}
/** Chooses a customer by a part of their name. */
const customer = async (part: string, name: string) => {
  fireEvent.click(await screen.findByRole('combobox', { name: /^Customer/ }))
  fireEvent.change(await screen.findByPlaceholderText('Type a part of the name'), { target: { value: part } })
  fireEvent.click(await screen.findByRole('option', { name }))
}
/** Presses a button of the form once it takes a press. */
const press = async (name: string) => {
  const found = await button(name)
  await waitFor(() => { expect(found.getAttribute('aria-disabled')).toBe('false') }, { timeout: 3000 })
  fireEvent.click(found, { detail: 1 })
}
/** Agrees to what the page asks, once its button takes a press. */
const agree = async (name: string) => {
  const yes = within(await screen.findByRole('alertdialog')).getByRole('button', { name })
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).toBe('false') }, { timeout: 3000 })
  fireEvent.click(yes)
}
/** The page goes, as when it is loaded again: nothing of it is left but the storage of the tab. */
const pageGoes = () => {
  fireEvent(window, new Event('pagehide'))
  const kept = window.sessionStorage.getItem('z0.draft')
  cleanup()
  if (kept !== null) window.sessionStorage.setItem('z0.draft', kept)
}
/** The answer of a request whose own answer was lost on the way. */
const cut = (): Answer => { throw new TypeError('Failed to fetch') }
const settled = (ms = 30) => act(() => new Promise((resolve) => setTimeout(resolve, ms)))
/** What is said to be wrong with a field, by the text its input is joined to. */
const faultOf = (input: HTMLElement) => [input.getAttribute('aria-invalid'), ...(input.getAttribute('aria-describedby') ?? '').split(' ').filter((one) => one.endsWith('wrong')).map((one) => document.getElementById(one)?.textContent)]
/** What the form says to whoever does not see it. */
const heard = () => screen.getAllByRole('status').map((one) => one.textContent).join('')
const changed = () => problemOf(412, 'Precondition Failed', 'the record changed since the If-Match version; fetch it again', 'precondition_failed')
const value = (input: HTMLElement) => (input instanceof HTMLInputElement || input instanceof HTMLTextAreaElement || input instanceof HTMLSelectElement ? input.value : '')

describe('a form is there', () => {
  it('as “New” on a list and “Edit” on a record and in the menu of its row, where the document has the control', async () => {
    open('/orders')
    const add = await screen.findByRole('link', { name: 'New order' })
    expect([add.getAttribute('href'), add.textContent]).toEqual(['/app/orders/new', 'New order'])
    const [menu] = await screen.findAllByRole('button', { name: /^Actions: / })
    if (menu !== undefined) fireEvent.keyDown(menu, { key: 'Enter' })
    expect((await screen.findByRole('menuitem', { name: 'Edit' })).getAttribute('href')).toMatch(/^\/app\/orders\/[\da-f-]{36}\/edit$/)
    cleanup()
    open(`/orders/${id}`)
    expect((await screen.findByRole('link', { name: 'Edit' })).getAttribute('href')).toBe(`/app/orders/${id}/edit`)
  })

  it('and nowhere else: the page of one then says why it has none', async () => {
    const only = { ...order, _controls: { pay: order._controls.pay } }
    open(`/orders/${id}`, { read: () => only })
    await button('Pay')
    expect(screen.queryByRole('link', { name: 'Edit' })).toBeNull()
    cleanup()
    open(EDIT, { read: () => only })
    expect(await screen.findByRole('heading', { level: 1, name: 'SO-1 cannot be changed now' })).toBeTruthy()
    cleanup()
    open(NEW, { controls: { create: undefined } })
    expect(await screen.findByRole('heading', { level: 1, name: 'You may not add a record here' })).toBeTruthy()
  })
})

describe('a new record', () => {
  it('takes each field by its type, calls what may be left out optional, and asks for nothing an action sets', async () => {
    open(NEW, { fields: [...list._fields, { name: 'due', type: 'date' },{ name: 'paid', type: 'bool' }, { name: 'size', type: 'string', options: ['s', 'm', 'l', 'xl'], required: true }, { name: 'pin', type: 'string', writeOnly: true }, { name: 'extra', type: 'json' }, { name: 'price', type: 'decimal', precision: 10, scale: 2, minimum: 0 }] })
    expect(await screen.findByRole('heading', { level: 1, name: 'New order' })).toBeTruthy()
    const about = async (name: string | RegExp) => {
      const input = await field(name)
      return [input.tagName, input.getAttribute('type'), input.getAttribute('inputmode'), input.hasAttribute('required')]
    }
    expect(await about('Number')).toEqual(['INPUT', 'text', null, true])
    expect(await about(/^Total/)).toEqual(['INPUT', 'text', 'numeric', false])
    expect(await about(/^Price/)).toEqual(['INPUT', 'text', 'decimal', false])
    expect(await about(/^Placed at/)).toEqual(['INPUT', 'datetime-local', null, false])
    expect(await about(/^Due/)).toEqual(['INPUT', 'date', null, false])
    expect(await about(/^Contact/)).toEqual(['INPUT', 'text', 'email', false])
    expect(await about(/^Phone/)).toEqual(['INPUT', 'text', 'tel', false])
    expect(await about(/^Note/)).toEqual(['TEXTAREA', null, null, false])
    expect(await about(/^Pin/)).toEqual(['INPUT', 'text', null, false]) // (hidden by its look: a browser offers to keep what is typed in a `password`)
    expect(await about('Size')).toEqual(['SELECT', null, null, true])
    const paid = screen.getByRole('radiogroup', { name: /^Paid/ })
    expect(within(paid).getAllByRole('radio').map((one) => one.getAttribute('aria-checked'))).toEqual(['false', 'false', 'true']) // yes, no, and nothing
    expect(screen.queryByText('Status')).toBeNull()
    expect((await field('Number')).closest('[data-slot="field"]')?.textContent).toBe('Number')
    expect((await field(/^Total/)).closest('[data-slot="field"]')?.textContent).toBe('Totaloptional')
    expect(document.activeElement).toBe(await field('Number')) // the first field, for who goes on typing
  })

  it('is not found fault with while it is typed first, nor by passing a field by; then each fault is at its field, and the focus at the first', async () => {
    const { sent } = open(NEW)
    const total = await field(/^Total/)
    total.focus()
    fireEvent.change(total, { target: { value: 'x' } })
    await settled()
    expect(faultOf(total)).toEqual(['false'])
    fireEvent.blur(total)
    await waitFor(() => { expect(faultOf(total)).toEqual(['true', 'Write a whole number, such as 1200.']) })
    expect(heard()).toBe('Total: Write a whole number, such as 1200.') // once, by the name of the field
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.change(total, { target: { value: 'xy' } })
    await settled()
    expect([faultOf(total), heard()]).toEqual([['false'], '']) // what is typed over is not judged at every letter
    fireEvent.blur(total)
    await waitFor(() => { expect(faultOf(total)[0]).toBe('true') })
    expect(heard()).toMatch(/^Total: /) // the same fault is said again
    fireEvent.change(total, { target: { value: '12' } })
    fireEvent.blur(total)
    await settled()
    expect([faultOf(total), heard()]).toEqual([['false'], ''])

    const number = await field('Number')
    number.focus()
    fireEvent.blur(number)
    await settled()
    expect(faultOf(number)).toEqual(['false'])
    await press('Create')
    await waitFor(() => { expect(faultOf(number)).toEqual(['true', 'Fill this in.']) })
    expect(faultOf(screen.getByRole('combobox', { name: /^Customer/ }))).toEqual(['true', 'Choose one.'])
    await waitFor(() => { expect(document.activeElement).toBe(number) })
    expect(heard()).toBe('2 fields are not right yet. Number: Fill this in.')
    expect(sent()).toEqual([])
  })

  it('is sent with what was given and one key, opens, and is said', async () => {
    const { bodies, keys, asked } = open(NEW, { write: () => ({ status: 201, body: order }) })
    await type('Number', 'SO-1')
    await type(/^Total/, '10')
    fireEvent.keyDown(screen.getByRole('combobox', { name: /^Customer/ }), { key: 'a' }) // a letter typed on it opens it with that letter
    const box = await screen.findByPlaceholderText('Type a part of the name')
    expect(value(box)).toBe('a')
    fireEvent.change(box, { target: { value: 'ad' } })
    await waitFor(() => { expect(asked.flatMap((a) => a.query.get('name_contains') ?? [])).toEqual(['a', 'ad']) }) // found by the service, by the parameter its own list has
    fireEvent.click(await screen.findByRole('option', { name: 'Ada' }))
    expect(screen.getByRole('combobox', { name: /^Customer/ }).textContent).toBe('Ada')
    await press('Create')
    expect(await screen.findByText('SO-1 is created')).toBeTruthy()
    await waitFor(() => { expect(window.location.pathname).toBe(`/app/orders/${id}`) })
    expect(bodies()).toEqual([{ number: 'SO-1', total: 10, customer_id: ADA }])
    expect(keys()[0]).toHaveLength(36)
  })

  it('is sent once by a double press, a second click of it and a held key', async () => {
    let answer: (a: Answer) => void = () => undefined
    const { sent } = open(NEW, { write: () => new Promise((resolve) => { answer = resolve }) })
    await type('Number', 'SO-1')
    await customer('ad', 'Ada')
    await press('Create')
    const working = await button('Working…')
    fireEvent.click(working, { detail: 1 })
    fireEvent.click(working, { detail: 2 })
    fireEvent.keyDown(await field('Number'), { key: 'Enter', ctrlKey: true })
    await settled()
    expect(sent()).toHaveLength(1)
    answer({ status: 201, body: order })
    expect(await screen.findByText('SO-1 is created')).toBeTruthy()
    expect(sent()).toHaveLength(1)
  })

  it('is followed by the next one for who enters many, with nothing left of the one before and a key of its own', async () => {
    const { bodies, keys } = open(NEW, { write: () => ({ status: 201, body: order }) })
    for (const number of ['SO-1', 'SO-2']) {
      await type('Number', number)
      await customer('bob', 'Bob & Söhne')
      await press('Create and add another')
      await waitFor(async () => { expect(value(await field('Number'))).toBe('') })
      expect(screen.getByRole('combobox', { name: /^Customer/ }).textContent).toBe('Choose…')
      await waitFor(async () => { expect(document.activeElement).toBe(await field('Number')) })
    }
    expect(window.location.pathname).toBe('/app/orders/new')
    expect(bodies()).toEqual([{ number: 'SO-1', customer_id: BOB }, { number: 'SO-2', customer_id: BOB }])
    expect(new Set(keys()).size).toBe(2)
  })

  it('is sent by Ctrl or Cmd and Enter, and by no Enter alone: a code that is scanned ends with one', async () => {
    const { sent } = open(NEW, { write: () => ({ status: 201, body: order }) })
    const number = await type('Number', 'SO-1')
    await customer('ad', 'Ada')
    await waitFor(async () => { expect((await button('Create')).getAttribute('aria-disabled')).toBe('false') })
    fireEvent.keyDown(number, { key: 'Enter' })
    const form = number.closest('form')
    if (form !== null) fireEvent.submit(form)
    await settled()
    expect(sent()).toEqual([])
    fireEvent.click(screen.getByRole('combobox', { name: /^Customer/ })) // the choices of a record are open: the keys are theirs
    fireEvent.keyDown(await screen.findByPlaceholderText('Type a part of the name'), { key: 'Enter', ctrlKey: true })
    await settled()
    expect(sent()).toEqual([])
    fireEvent.keyDown(document.body, { key: 'Enter', metaKey: true }) // the focus is nowhere for a moment after a choice
    expect(await screen.findByText('SO-1 is created')).toBeTruthy()
  })

  it('asks for the choices again as the person types, when they could not be read at first', async () => {
    let down = true
    const { transport } = serve((a) => {
      if (a.path === '/orders') return { body: list }
      if (down) return problemOf(503, 'Service Unavailable', 'x', 'unavailable')
      return collectionOf('/customers', CUSTOMER_FIELDS, customers, undefined, CUSTOMER_SEARCH)
    })
    window.history.replaceState(null, '', `/app${NEW}`)
    render(<App config={config} transport={transport} />)
    fireEvent.click(await screen.findByRole('combobox', { name: /^Customer/ }))
    await screen.findByText('Service Unavailable')
    down = false
    fireEvent.change(screen.getByPlaceholderText('Type a part of the name'), { target: { value: 'a' } })
    expect(await screen.findByRole('option', { name: 'Ada' })).toBeTruthy()
  })

  it('shows what the service finds wrong at its field, and what belongs to none over the form', async () => {
    let errors: readonly object[] = [{ code: 'unique_conflict', detail: 'a record with this number already exists', field: '/number' }]
    const { keys } = open(NEW, { write: () => ({ status: 409, body: { status: 409, title: 'Conflict', code: 'unique_conflict', detail: 'x', errors } }) })
    const number = await type('Number', 'SO-1')
    await customer('ad', 'Ada')
    await press('Create')
    await waitFor(() => { expect(faultOf(number)).toEqual(['true', 'Another record has this already. It has to be the only one.']) })
    await waitFor(() => { expect(document.activeElement).toBe(number) })
    errors = [{ code: 'hook_refused', detail: 'The month is closed.' }]
    await press('Create')
    expect((await screen.findByText('The month is closed.')).closest('[role="alert"]')).toBeTruthy()
    expect(faultOf(number)).toEqual(['false'])
    errors = [{ code: 'unique_conflict', detail: 'x', field: '/number' }, { code: 'hook_refused', detail: 'The customer is on hold.' }]
    await press('Create')
    expect((await screen.findByText('The customer is on hold.')).closest('[role="alert"]')).toBeTruthy()
    await waitFor(() => { expect(heard()).toBe('Number: Another record has this already. It has to be the only one.') }) // both are heard, and the focus is at the notice
    await waitFor(() => { expect(document.activeElement?.contains(screen.getByText('The customer is on hold.'))).toBe(true) })
    expect(new Set(keys()).size).toBe(1) // it is the same request, and the service keeps no refusal under a key
    expect(value(number)).toBe('SO-1')
  })

  it('says why a rule refuses it, by the words of the rule, and keeps what was typed', async () => {
    open(NEW, { write: () => ({ status: 403, body: { status: 403, title: 'Forbidden', code: 'forbidden', row: 'needs-a-second-person' } }) })
    await type('Number', 'SO-1')
    await customer('ad', 'Ada')
    await press('Create')
    expect((await screen.findByRole('alert')).textContent).toContain('The rule that says so: Needs a second person')
    expect(value(await field('Number'))).toBe('SO-1')
  })

  it('that nobody knows the end of is sent again with its key, and as another request once it was changed', async () => {
    const { keys } = open(NEW, { write: (_, n) => { if (n < 3) throw new TypeError('Failed to fetch'); return { status: 201, body: order } } })
    await type('Number', 'SO-1')
    await customer('ad', 'Ada')
    await press('Create')
    const said = await screen.findByRole('alert')
    expect(said.textContent).toContain('We do not know whether it was done')
    expect(said.textContent).toContain('If you change anything first, it is another request')
    await press('Create')
    await waitFor(() => { expect(keys()).toHaveLength(2) })
    await screen.findByRole('alert')
    await type('Number', 'SO-2')
    await press('Create')
    await waitFor(() => { expect(keys()).toHaveLength(3) })
    expect(keys()[0]).toBe(keys()[1])
    expect(keys()[2]).not.toBe(keys()[1])
  })

  it('that nobody knows the end of keeps its key until it is done, through a load of the page, a session that ended and a service that is too busy', async () => {
    const seen: (string | null)[] = []
    let service = open(NEW, { write: cut })
    await type('Number', 'SO-9')
    await customer('ad', 'Ada')
    await press('Create')
    await screen.findByRole('alert')
    const again = async (write: () => Answer) => {
      seen.push(...service.keys())
      pageGoes()
      service = open(NEW, { write })
      expect((await screen.findByRole('note')).textContent).toContain('It is safe to send again as it is')
      await press('Create')
      await waitFor(() => { expect(service.sent()).toHaveLength(1) })
    }
    await again(() => problemOf(401, 'Unauthorized', 'x', 'unauthorized'))
    const said = await screen.findByRole('link', { name: 'Sign in' })
    expect(document.body.textContent).toContain('We do not know whether it was done')
    expect(document.body.textContent).not.toContain('Nothing was done')
    said.addEventListener('click', (event) => { event.preventDefault() })
    fireEvent.click(said)
    await again(() => problemOf(429, 'Too Many Requests', 'x', 'unreadable'))
    await waitFor(() => { expect(document.body.textContent).toContain('We do not know whether it was done') })
    expect(document.body.textContent).not.toContain('It was not done')
    await again(() => problemOf(422, 'Unprocessable Entity', 'The month is closed.', 'hook_refused'))
    expect(await screen.findByText('The month is closed.')).toBeTruthy() // the service has looked for the key, and says so in its own words
    expect(document.body.textContent).toContain('It was not done')
    seen.push(...service.keys())
    expect(seen).toHaveLength(4)
    expect(new Set(seen).size).toBe(1)
  })

  it('is one record when the keys that send it are held, also from a text of several lines, where the focus is again after each', async () => {
    const { sent } = open(NEW, { fields: [{ name: 'note', type: 'text' }], write: () => ({ status: 201, body: order }) })
    const note = await type(/^Note/, 'Ring twice.')
    await waitFor(async () => { expect((await button('Create')).getAttribute('aria-disabled')).toBe('false') })
    const keys = { key: 'Enter', ctrlKey: true, shiftKey: true }
    note.focus()
    fireEvent.keyDown(note, keys)
    for (let i = 0; i < 5; i++) {
      await settled()
      fireEvent.keyDown(document.activeElement ?? document.body, { ...keys, repeat: true })
    }
    expect(sent()).toHaveLength(1)
  })
})

describe('a secret', () => {
  const secrets = [{ name: 'pin', type: 'string' }, { name: 'story', type: 'text' }, { name: 'data', type: 'json' }, { name: 'born', type: 'date' }, { name: 'rate', type: 'int' }, { name: 'ill', type: 'bool' }].map((one) => ({ ...one, writeOnly: true }))
  const fields = [...list._fields, ...secrets]

  it('of any type is hidden until the person asks to see it, and the browser neither keeps it nor sends it to be checked', async () => {
    open(NEW, { fields })
    for (const { name } of secrets) {
      const label = name.charAt(0).toUpperCase() + name.slice(1)
      const input = await field(new RegExp(`^${label}`))
      const hidden = () => input.className.includes('[-webkit-text-security:disc]')
      expect([hidden(), input.getAttribute('autocomplete'), input.getAttribute('spellcheck'), input.getAttribute('autocorrect'), input.getAttribute('autocapitalize')], name).toEqual([true, 'off', 'false', 'off', 'none'])
      fireEvent.click(await button(`Show: ${label}`))
      expect(hidden(), name).toBe(false)
      fireEvent.click(await button(`Hide: ${label}`))
      expect(hidden(), name).toBe(true)
    }
    const data = document.getElementById((await field(/^Data/)).getAttribute('aria-describedby')?.split(' ')[0] ?? '')
    expect(data?.textContent).not.toContain('stays as it is')
  })

  it('of JSON says that what is typed is merged into what nobody can see, and sends it as it was typed', async () => {
    const { bodies } = open(EDIT, { read: () => ({ ...order, _fields: fields }), write: () => ({ body: later(2, {}) }) })
    const data = await type(/^Data/, '{"a": 1, "old": null}')
    expect(document.getElementById(data.getAttribute('aria-describedby')?.split(' ')[0] ?? '')?.textContent).toContain('a name you do not write stays as it is')
    await press('Save')
    await waitFor(() => { expect(bodies()).toEqual([{ data: { a: 1, old: null } }]) })
  })

  it('that was sent, and whose answer was lost, is in no storage though its field is empty now; that it was sent is said', async () => {
    const service = open(NEW, { fields, write: cut })
    await type('Number', 'SO-9')
    await customer('ad', 'Ada')
    await type(/^Pin/, 'hunter2')
    await press('Create')
    await screen.findByRole('alert')
    await type(/^Pin/, '')
    fireEvent(window, new Event('pagehide'))
    expect(window.sessionStorage.getItem('z0.draft')).toContain('SO-9')
    expect(JSON.stringify(Object.values(window.sessionStorage))).not.toContain('hunter2')
    pageGoes()
    open(NEW, { fields })
    expect((await screen.findByRole('note')).textContent).toContain('Look whether it was done before you send it again')
    expect(service.sent()).toHaveLength(1)
  })

  it('that was sent, and whose answer was lost, is said though nothing else is left of the form', async () => {
    open(NEW, { fields: [{ name: 'pin', type: 'string', writeOnly: true }], write: cut })
    await type(/^Pin/, 'hunter2')
    await press('Create')
    await screen.findByRole('alert')
    await type(/^Pin/, '')
    pageGoes()
    open(NEW, { fields: [{ name: 'pin', type: 'string', writeOnly: true }] })
    expect((await screen.findByRole('note')).textContent).toContain('Look whether it was done before you send it again')
  })
})

describe('an edit', () => {
  it('begins from the record, shows what is not written here and why, and sends what was changed with the version that was read', async () => {
    const { bodies, sent } = open(EDIT, { write: () => ({ body: later(2, { total: 12 }) }) })
    expect(value(await field('Number'))).toBe('SO-1')
    expect(screen.getByText('It is not changed here, but by: Pay, Cancel.')).toBeTruthy()
    expect(screen.queryByText(/an action of the record/)).toBeNull()
    await waitFor(() => { expect(screen.getByRole('combobox', { name: /^Customer/ }).textContent).toBe('Ada') })
    await type(/^Total/, '12')
    await type(/^Contact/, '')
    await press('Save')
    expect(await screen.findByText('SO-1 is saved')).toBeTruthy()
    expect(bodies()).toEqual([{ total: 12, contact: null }])
    const [one] = sent()
    expect([one?.init.method, new Headers(one?.init.headers).get('If-Match')]).toEqual(['PATCH', '"1.z0"'])
    await waitFor(() => { expect(window.location.pathname).toBe(`/app/orders/${id}`) })
  })

  it('goes back to the list it was opened from', async () => {
    open('/orders?status_in=new', { write: () => ({ body: later(2, { total: 12 }) }) })
    await screen.findByRole('table')
    act(() => { navigate(`/app${EDIT}`) })
    await type(/^Total/, '12')
    await press('Save')
    await waitFor(() => { expect(window.location.pathname + window.location.search).toBe('/app/orders?status_in=new') })
  })

  it('that changes nothing is not sent, and says so', async () => {
    const { sent } = open(EDIT)
    await field('Number')
    await press('Save')
    expect((await screen.findByRole('alert')).textContent).toBe('You have not changed anything yet')
    expect(sent()).toEqual([])
  })

  it('is the whole record where the service offers no patch, and says what that means', async () => {
    const { update } = order._controls
    const { sent, bodies } = open(EDIT, { read: () => ({ ...order, _controls: { update } }) })
    await type(/^Total/, '12')
    expect(screen.getByText(/^Saving writes the whole record/)).toBeTruthy()
    await press('Save')
    await waitFor(() => { expect(sent()).toHaveLength(1) })
    expect([sent()[0]?.init.method, bodies()[0]]).toEqual(['PUT', { number: 'SO-1', status: 'new', total: 12, contact: 'ada@example.com', customer_id: ADA }])
  })

  it('of a record somebody else has changed meanwhile sends nothing by itself: their changes come in, and where both changed a field the two stand side by side', async () => {
    let now: Members = order
    const { sent, bodies } = open(EDIT, {
      read: () => now,
      write: (_, n) => {
        if (n > 0) return { body: later(3, {}) }
        now = later(2, { total: 99, contact: 'bob@example.com', website: 'https://example.com' })
        return changed()
      },
    })
    await type(/^Total/, '12')
    await type(/^Phone/, '+84912345678')
    await press('Save')
    const said = await screen.findByRole('alert')
    expect(said.textContent).toContain('SO-1 has changed since you last saw it')
    expect(said.textContent).toContain('Changed meanwhile, and here now as it is saved: Contact, Website.')
    expect([value(await field(/^Total/)), value(await field(/^Phone/)), value(await field(/^Contact/)), value(await field(/^Website/))]).toEqual(['12', '+84912345678', 'bob@example.com', 'https://example.com'])
    expect(screen.getAllByRole('definition').map((one) => one.textContent)).toEqual(['12', '99'])
    expect((await button('Keep mine')).getAttribute('aria-pressed')).toBe('true')
    await settled(50)
    expect(sent()).toHaveLength(1)

    fireEvent.click(await button('Take theirs'))
    expect(value(await field(/^Total/))).toBe('99')
    fireEvent.click(await button('Keep mine'))
    await press('Save')
    await waitFor(() => { expect(sent()).toHaveLength(2) })
    expect(bodies()[1]).toEqual({ total: 12, phone: '+84912345678' })
    expect(new Headers(sent()[1]?.init.headers).get('If-Match')).toBe('"2.z0"')
  })

  it('of a record that is not offered any more says so, keeps what was typed, and takes no press', async () => {
    let now: Members = order
    const { sent } = open(EDIT, { read: () => now, write: () => { now = { ...later(2, { status: 'paid' }), _controls: {} }; return changed() } })
    await type(/^Total/, '12')
    await press('Save')
    expect((await screen.findByRole('alert')).textContent).toContain('The record does not offer “Save” any more.')
    expect((await button('Save')).getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(await button('Save'))
    await settled()
    expect(sent()).toHaveLength(1)
  })

  describe('of a field that may not be written any more', () => {
    const only = (version: number, writable: readonly string[], members: Members = {}) => {
      const now = later(version, members)
      const { patch } = now['_controls'] as typeof order._controls
      return { ...now, _controls: { patch: { ...patch, writable } } }
    }
    const lost = async () => (await screen.findByText('This can no longer be written here. It is what you typed, to be copied:')).closest('[role="note"]')

    it('keeps what was typed in sight, to be copied, when somebody else has changed the record, until the page is left, and through a load of it', async () => {
      const copied: string[] = []
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: (text: string) => { copied.push(text); return Promise.resolve() } } })
      let now: Members = order
      const { sent } = open(EDIT, { read: () => now, write: (_, n) => { if (n > 0) return { status: 503, body: {} }; now = only(2, ['total', 'number']); return changed() } })
      await type(/^Website/, 'https://example.com/mine')
      await type(/^Contact/, 'me@example.com') // (which has a value, and is shown with why it is not written)
      await type(/^Total/, '12')
      await press('Save')
      await screen.findByRole('alert')
      const text = async () => (await lost())?.textContent
      expect(await text()).toContain('Websitehttps://example.com/mine')
      expect(await text()).toContain('Contactme@example.com')
      expect(await text()).not.toContain('Total')
      expect(screen.queryByLabelText(/^Website/)).toBeNull()
      fireEvent.click(within((await lost()) as HTMLElement).getAllByRole('button', { name: /^Copy: (Website|Contact)$/ })[0] ?? document.body)
      await waitFor(() => { expect(copied).toHaveLength(1) })
      expect(await screen.findByRole('button', { name: /^Copied: / })).toBeTruthy()
      await waitFor(() => { expect(screen.queryByRole('button', { name: /^Copied: / })).toBeNull() }, { timeout: 4000 }) // it can be pressed again
      expect(['https://example.com/mine', 'me@example.com']).toContain(copied[0])
      await press('Save') // which takes the notice away, and not this
      await waitFor(() => { expect(sent()).toHaveLength(2) })
      expect(await text()).toContain('https://example.com/mine')
      pageGoes()
      open(EDIT, { read: () => now })
      expect(await text()).toContain('https://example.com/mine')
      expect(await text()).toContain('me@example.com')
      expect(value(await field(/^Total/))).toBe('12')
    })

    it('gives it back to the form when it may be written again', async () => {
      let now: Members = order
      const { bodies } = open(EDIT, { read: () => now, write: (_, n) => { if (n > 1) return { body: later(4, {}) }; now = n === 0 ? only(2, ['total']) : later(3, {}); return changed() } })
      await type(/^Website/, 'https://example.com/mine')
      await type(/^Total/, '12')
      await press('Save')
      await lost()
      await press('Save')
      await waitFor(async () => { expect(value(await field(/^Website/))).toBe('https://example.com/mine') })
      expect(screen.queryByText(/^This can no longer be written here/)).toBeNull()
      await press('Save')
      await waitFor(() => { expect(bodies()).toHaveLength(3) })
      expect(bodies()[2]).toEqual({ total: 12, website: 'https://example.com/mine' })
    })

    it('says so on the page of a form that is not there any more: of a record that takes no change, is gone, or of a list that takes no new one', async () => {
      open(EDIT)
      await type(/^Website/, 'https://example.com/mine')
      pageGoes()
      const kept = window.sessionStorage.getItem('z0.draft') ?? ''
      open(EDIT, { read: () => ({ ...order, _controls: {} }) })
      expect((await lost())?.textContent).toContain('Websitehttps://example.com/mine')
      cleanup()

      window.sessionStorage.setItem('z0.draft', kept)
      window.history.replaceState(null, '', `/app${EDIT}`)
      const { transport } = serve(() => problemOf(404, 'Not Found', 'x', 'not_found'))
      render(<App config={config} transport={transport} />)
      expect((await lost())?.textContent).toContain('Websitehttps://example.com/mine')
      cleanup()

      open(NEW)
      await type('Number', 'SO-9')
      pageGoes()
      open(NEW, { controls: { create: undefined } })
      expect((await lost())?.textContent).toContain('NumberSO-9')
    })
  })

  it('leads from the notice to each field that both have changed: on a phone they are out of sight', async () => {
    let now: Members = order
    open(EDIT, { read: () => now, write: () => { now = later(2, { total: 99 }); return changed() } })
    await type(/^Total/, '12')
    await press('Save')
    const said = await screen.findByRole('alert')
    fireEvent.click(within(said).getByRole('button', { name: 'Total' }))
    await waitFor(async () => { expect(document.activeElement).toBe(await field(/^Total/)) })
  })

  it('whose answer was lost is done when the record holds what was sent', async () => {
    let now: Members = order
    open(EDIT, { read: () => now, write: () => { now = later(2, { total: 12 }); throw new TypeError('Failed to fetch') } })
    await type(/^Total/, '12')
    await press('Save')
    expect(await screen.findByText('SO-1 is saved')).toBeTruthy()
  })
})

describe('what was typed', () => {
  const leaving = () => screen.findByRole('alertdialog')

  it('is asked about before a link, the back button and Cancel take it away, and only when something was typed', async () => {
    open('/orders')
    await screen.findByRole('table')
    act(() => { navigate('/app/orders/new') })
    await field('Number')
    fireEvent.click(await button('Cancel'))
    await waitFor(() => { expect(window.location.pathname).toBe('/app/orders') })

    act(() => { navigate('/app/orders/new') })
    await type('Number', 'SO-9')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Customers' }))
    expect((await leaving()).textContent).toContain('What you typed here is lost if you leave.')
    fireEvent.click(await button('Stay here'))
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
    act(() => { window.history.back() })
    await leaving()
    fireEvent.click(await button('Stay here'))
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
    expect([window.location.pathname, value(await field('Number'))]).toEqual(['/app/orders/new', 'SO-9'])

    fireEvent.click(await button('Cancel'))
    await leaving()
    const yes = await button('Leave')
    await waitFor(() => { expect(yes.getAttribute('aria-disabled')).toBe('false') }, { timeout: 3000 })
    fireEvent.click(yes)
    await waitFor(() => { expect(window.location.pathname).toBe('/app/orders') })
    act(() => { navigate('/app/orders/new') })
    expect(value(await field('Number'))).toBe('') // it was let go
  })

  it('is asked about by the browser before the tab is closed', async () => {
    open(NEW)
    await field('Number')
    const close = () => fireEvent(window, new Event('beforeunload', { cancelable: true }))
    expect(close()).toBe(true)
    await type('Number', 'SO-9')
    expect(close()).toBe(false)
  })

  it('is there again after the login, for the same person, with nothing of a secret kept', async () => {
    const fields = [...list._fields, { name: 'pin', type: 'string', writeOnly: true }]
    open(NEW, { fields, write: () => problemOf(401, 'Unauthorized', 'x', 'unauthorized') })
    await type('Number', 'SO-9')
    await type(/^Pin/, 'hunter2')
    await customer('ad', 'Ada')
    await press('Create')
    const link = await screen.findByRole('link', { name: 'Sign in' })
    expect(link.getAttribute('href')).toBe('/app/orders/new')
    link.addEventListener('click', (event) => { event.preventDefault() })
    fireEvent.click(link)
    expect(fireEvent(window, new Event('beforeunload', { cancelable: true }))).toBe(true) // nothing is lost, so nothing is asked
    pageGoes()
    const kept = window.sessionStorage.getItem('z0.draft')
    expect(kept).toContain('SO-9')
    expect(kept).not.toContain('hunter2')

    open(NEW, { fields })
    expect(value(await field('Number'))).toBe('SO-9')
    expect(value(await field(/^Pin/))).toBe('')
    expect(screen.getByRole('note').textContent).toContain('What you typed is here again')
    expect(screen.getByRole('note').textContent).toContain('Not kept, to be given again: Pin')
    expect(screen.getByRole('note').textContent).not.toContain('no answer came') // a 401 says that it was not done
    fireEvent.click(await button('Start over')) // which asks, for it takes what was typed since too
    fireEvent.click(await button('Keep it'))
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
    expect(value(await field('Number'))).toBe('SO-9')
    fireEvent.click(await button('Start over'))
    await agree('Start over')
    await waitFor(async () => { expect(value(await field('Number'))).toBe('') })
    expect(window.sessionStorage.length).toBe(0)
  })

  it('and taken back by the person is not there again, though the page was out of sight in between', async () => {
    open('/orders')
    await screen.findByRole('table')
    act(() => { navigate('/app/orders/new') })
    await type('Number', 'SO-9')
    fireEvent(document, new Event('visibilitychange')) // another tab, and back
    expect(window.sessionStorage.length).toBe(1)
    await type('Number', '')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Customers' }))
    await screen.findByRole('heading', { level: 1, name: 'Customers' })
    expect(window.sessionStorage.length).toBe(0)
    act(() => { navigate('/app/orders/new') })
    expect(value(await field('Number'))).toBe('')
  })

  it('is taken away when somebody else signs in, and when the person signs out', async () => {
    open(NEW)
    await type('Number', 'SO-9')
    pageGoes()
    expect(window.sessionStorage.length).toBe(1)
    open('/customers', { mark: 'fedcba9876543210' })
    await screen.findByRole('heading', { level: 1, name: 'Customers' })
    expect(window.sessionStorage.length).toBe(0)
    cleanup()

    open(NEW)
    await type('Number', 'SO-9')
    fireEvent.keyDown(await button(/Ada Lovelace/), { key: 'Enter' })
    const out = await screen.findByRole('menuitem', { name: 'Sign out' })
    out.addEventListener('click', (event) => { event.preventDefault() })
    fireEvent.click(out)
    fireEvent(window, new Event('pagehide'))
    expect(window.sessionStorage.length).toBe(0)
  })

  it('and sent is not called undone when the form was left and the answer was lost', async () => {
    let lose: () => void = () => undefined
    open(NEW, { write: () => new Promise((_, reject) => { lose = () => { reject(new TypeError('Failed to fetch')) } }) })
    await type('Number', 'SO-9')
    await customer('ad', 'Ada')
    await press('Create')
    await button('Working…')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Customers' }))
    await agree('Leave')
    await screen.findByRole('heading', { level: 1, name: 'Customers' })
    lose()
    const told = (await screen.findByText(/^We do not know whether it was done: Create/)).closest('li') ?? document.body
    fireEvent.click(within(told).getByRole('button', { name: 'Close' })) // (it stays until then: whoever looks away has to learn it)
    expect(screen.queryByText(/^Not done/)).toBeNull()
  })

  it('and sent before the page was loaded again is the same request, with the same key', async () => {
    const first = open(NEW, { write: () => { throw new TypeError('Failed to fetch') } })
    await type('Number', 'SO-9')
    await customer('ad', 'Ada')
    await press('Create')
    await screen.findByRole('alert')
    pageGoes()
    const again = open(NEW, { write: () => ({ status: 201, body: order }) })
    expect((await screen.findByRole('note')).textContent).toContain('It is safe to send again as it is')
    await press('Create')
    await waitFor(() => { expect(again.sent()).toHaveLength(1) })
    expect(again.keys()).toEqual(first.keys())
  })

  it('goes into the field the person has gone to: the form takes the focus as it is drawn, and not a moment later', async () => {
    const seen: (Element | null)[] = []
    const drawn = new MutationObserver(() => {
      const total = screen.queryByLabelText(/^Total/)
      if (total === null || seen.length > 0) return
      seen.push(document.activeElement)
      total.focus()
    })
    drawn.observe(document.body, { childList: true, subtree: true })
    open(NEW)
    const total = await field(/^Total/)
    await settled(50)
    drawn.disconnect()
    expect(seen).toEqual([await field('Number')])
    expect(document.activeElement).toBe(total)
  })

  it('is sent no more once it was done, while the page is on its way back', async () => {
    const { sent } = open(`/orders/${id}`, { write: () => ({ body: later(2, { total: 12 }) }) })
    fireEvent.click(await screen.findByRole('link', { name: 'Edit' }))
    await type(/^Total/, '12')
    const save = await button('Save')
    const back = vi.spyOn(window.history, 'go').mockImplementation(() => undefined) // (a slow browser)
    try {
      fireEvent.click(save, { detail: 1 })
      await waitFor(() => { expect(back).toHaveBeenCalledTimes(1) })
      await waitFor(() => { expect(save.getAttribute('aria-disabled')).toBe('false') })
      fireEvent.click(save, { detail: 1 })
      fireEvent.keyDown(document.body, { key: 'Enter', ctrlKey: true })
      await settled()
      expect(sent()).toHaveLength(1)
    } finally {
      back.mockRestore()
    }
  })

  it('begins at the choice that is made, not at the first of the choices, and in a dialog with the text it holds selected', async () => {
    open(NEW, { fields: [{ name: 'paid', type: 'bool' }] })
    const paid = await screen.findByRole('radiogroup', { name: /^Paid/ })
    expect(document.activeElement).toBe(within(paid).getAllByRole('radio')[2]) // yes, no, and nothing, which it holds
    cleanup()
    const move = { method: 'POST', href: `/orders/${id}/recount`, type: 'application/json', headers: { 'If-Match': '"1.z0"' }, fields: [{ name: 'total', type: 'int' }] }
    open(`/orders/${id}`, { read: () => ({ ...order, total: 10, _controls: { recount: move } }) })
    fireEvent.click(await button('Recount…'))
    const total = await within(await screen.findByRole('dialog')).findByLabelText(/^Total/)
    if (!(total instanceof HTMLInputElement)) throw new Error('no input')
    expect([document.activeElement === total, total.value, total.selectionStart, total.selectionEnd]).toEqual([true, '10', 0, 2])
  })

  it('and changed since it was sent, or sent more than a day ago, is another request: the page says to look first', async () => {
    const lost = async () => {
      open(NEW, { write: cut })
      await type('Number', 'SO-9')
      await customer('ad', 'Ada')
      await press('Create')
      await screen.findByRole('alert')
    }
    const saysToLook = async () => {
      pageGoes()
      open(NEW)
      const { textContent } = await screen.findByRole('note')
      expect(textContent).toContain('Look whether it was done before you send it again')
      expect(textContent).not.toContain('It is safe to send again')
      cleanup()
      window.sessionStorage.clear()
    }
    await lost()
    await type('Number', 'SO-9 b')
    await saysToLook()

    const { now } = Date
    try {
      await lost()
      Date.now = () => now() + 25 * 3_600_000 // the service has forgotten the key
      await saysToLook()
    } finally {
      Date.now = now
    }
  })

  it('meets the record as it is when the page comes back, as two people meet', async () => {
    open(EDIT)
    await type(/^Total/, '12')
    pageGoes()
    open(EDIT, { read: () => later(2, { total: 99, contact: 'bob@example.com' }) })
    expect([value(await field(/^Total/)), value(await field(/^Contact/))]).toEqual(['12', 'bob@example.com'])
    expect(screen.getAllByRole('definition').map((one) => one.textContent)).toEqual(['12', '99'])
  })
})

describe('an action that takes values', () => {
  const note = { method: 'POST', href: `/orders/${id}/return`, type: 'application/json', high_impact: true, sets: 'status', headers: { 'If-Match': '"1.z0"' }, fields: [{ name: 'return_reason', type: 'text', description: 'What was wrong with it.', strict: true }] }
  const shipped = { ...order, status: 'shipped', _controls: { return: note } }

  it('asks for them in a dialog, over what will happen, and is done and said as any other', async () => {
    const { bodies, sent } = open(`/orders/${id}`, { read: () => shipped, write: () => ({ body: { ...shipped, version: 2, status: 'cancelled', _controls: {} } }) })
    const from = await button('Return…')
    from.focus()
    fireEvent.click(from)
    const dialog = await screen.findByRole('dialog', { name: 'Return SO-1?' })
    expect(dialog.textContent).toContain('It changes “Status”, which is “Shipped” now.')
    expect(dialog.textContent).toContain('What was wrong with it.')
    await type(/^Return reason/, 'Broken\nat the edge')
    await press('Return SO-1')
    expect(await screen.findByText('Done: Return SO-1')).toBeTruthy()
    expect(screen.getByText('Status is now “Cancelled”')).toBeTruthy()
    expect(bodies()).toEqual([{ return_reason: 'Broken\nat the edge' }])
    expect(sent()[0]?.path).toBe(`/orders/${id}/return`)
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
  })

  it('is put away by Escape at once, or with a question when something was typed', async () => {
    const { sent } = open(`/orders/${id}`, { read: () => shipped })
    fireEvent.click(await button('Return…'))
    fireEvent.keyDown(await screen.findByRole('dialog'), { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    fireEvent.click(await button('Return…'))
    await type(/^Return reason/, 'Broken')
    fireEvent.keyDown(await screen.findByRole('dialog'), { key: 'Escape' })
    expect(await screen.findByRole('alertdialog')).toBeTruthy()
    fireEvent.click(await button('Stay here'))
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
    expect(value(await field(/^Return reason/))).toBe('Broken')
    expect(sent()).toEqual([])
  })

  it('is open again, with what was typed, when the person comes back from the login, and says so when it is not offered any more', async () => {
    const leave = async () => {
      open(`/orders/${id}`, { read: () => shipped, write: () => problemOf(401, 'Unauthorized', 'x', 'unauthorized') })
      fireEvent.click(await button('Return…'))
      await type(/^Return reason/, 'Broken\nat the edge')
      await press('Return SO-1')
      const link = await screen.findByRole('link', { name: 'Sign in' })
      link.addEventListener('click', (event) => { event.preventDefault() })
      fireEvent.click(link)
      pageGoes()
    }
    await leave()
    const back = open(`/orders/${id}`, { read: () => shipped })
    const dialog = await screen.findByRole('dialog', { name: 'Return SO-1?' })
    expect(within(dialog).getByRole('note').textContent).toContain('What you typed is here again')
    expect(value(await field(/^Return reason/))).toBe('Broken\nat the edge')
    expect(document.activeElement).toBe(await field(/^Return reason/)) // and not on "Start over", the first button there
    await settled(50)
    expect(back.sent()).toEqual([])
    cleanup()

    await leave()
    open('/customers') // another page than the one it was left on
    await screen.findByRole('heading', { level: 1, name: 'Customers' })
    await settled(50)
    expect(screen.queryByRole('dialog')).toBeNull()
    cleanup()

    window.sessionStorage.clear() // (it waited there)
    await leave()
    open(`/orders/${id}`, { read: () => ({ ...shipped, _controls: {} }) })
    const over = await screen.findByRole('alertdialog', { name: '“Return” is not offered any more' })
    expect(over.textContent).toContain('Return reasonBroken\nat the edge')
    fireEvent.click(within(over).getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
    expect(window.sessionStorage.length).toBe(0)
  })

  it('is not opened again over another page, when the person has gone on before its record was read', async () => {
    open(`/orders/${id}`, { read: () => shipped })
    fireEvent.click(await button('Return…'))
    await type(/^Return reason/, 'Broken')
    pageGoes()
    open(`/orders/${id}`, { read: () => shipped })
    act(() => { navigate('/app/customers') })
    await screen.findByRole('heading', { level: 1, name: 'Customers' })
    await settled(50)
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})

describe('a file', () => {
  const fields = [{ name: 'photo', type: 'file', accept: ['image/png'], maxSize: 10 }]
  const controls = { upload_photo: { method: 'POST', href: '/orders/photo/upload' } }
  const choose = async (name: string, content: string, mime = 'image/png') => {
    fireEvent.change(await field(/^Photo/), { target: { files: [new File([content], name, { type: mime })] } })
  }

  it('is looked at before it is sent, sent as it is chosen, waited for, and named by its id', async () => {
    let answer: (a: Answer) => void = () => undefined
    const { sent, bodies } = open(NEW, { fields, controls, write: (a) => (a.path.endsWith('/upload') ? new Promise((resolve) => { answer = resolve }) : { status: 201, body: order }) })
    await choose('a.html', 'x', 'text/html')
    await waitFor(async () => { expect(faultOf(await field(/^Photo/))).toEqual(['true', 'This takes PNG, and no other kind of file.']) })
    await choose('a.png', 'more than ten')
    await waitFor(async () => { expect(faultOf(await field(/^Photo/))[1]).toMatch(/this takes 10 bytes at most/) })
    expect(sent()).toEqual([])

    await choose('ảnh.png', 'small')
    expect(await screen.findByText('Sending ảnh.png…')).toBeTruthy()
    await press('Create')
    await settled()
    expect(sent()).toHaveLength(1) // the form waits for the file
    answer({ status: 201, body: { id: 'f1', name: 'ảnh.png', size: 5, content_type: 'image/png' } })
    expect(await screen.findByText(/is created$/)).toBeTruthy()
    expect(bodies()[1]).toEqual({ photo: 'f1' })
  })

  it('that is not taken is put away by a button: a new record goes without it, and an edit has the file it had; the same one can be chosen again', async () => {
    const { bodies } = open(NEW, { fields: [...fields, { name: 'number', type: 'string' }], controls, write: () => ({ status: 201, body: order }) })
    await type(/^Number/, 'SO-1')
    await choose('a.png', 'more than ten')
    const photo = await field(/^Photo/)
    await waitFor(() => { expect(faultOf(photo)[0]).toBe('true') })
    expect(value(photo)).toBe('')
    fireEvent.click(await button('Take away: Photo'))
    await waitFor(() => { expect(faultOf(photo)).toEqual(['false']) })
    await press('Create')
    await waitFor(() => { expect(bodies()).toEqual([{ number: 'SO-1' }]) })
    cleanup()

    const has = { ...order, photo: { id: 'f0', name: 'old.png', size: 5, content_type: 'image/png' }, _fields: [...fields, { name: 'number', type: 'string' }] }
    const edit = open(EDIT, { read: () => has, write: () => ({ body: has }) })
    await choose('a.html', 'x', 'text/html')
    fireEvent.click(await button('Keep old.png'))
    await waitFor(async () => { expect(faultOf(await field(/^Photo/))).toEqual(['false']) })
    expect(screen.getByText('old.png (5 bytes)')).toBeTruthy()
    await type(/^Number/, 'SO-2')
    await press('Save')
    await waitFor(() => { expect(edit.bodies()).toEqual([{ number: 'SO-2' }]) })
  })

  it('that the service does not take says so at its field, and the form is not sent without it', async () => {
    const { sent } = open(NEW, { fields, controls, write: () => problemOf(415, 'Unsupported Media Type', 'the body is HTML or XML, which this file’s media type does not say', 'unsupported_media') })
    await choose('a.png', 'small')
    await waitFor(async () => { expect(faultOf(await field(/^Photo/))[1]).toMatch(/HTML or XML/) })
    await press('Create')
    await settled()
    expect(sent()).toHaveLength(1)
  })
})

describe('what a service shows once', () => {
  it('is shown until the person says they have it, and nowhere again', async () => {
    const issued = { ...order, key: 'z0k_secret-value' }
    open(NEW, { write: () => ({ status: 201, body: issued }) })
    await type('Number', 'SO-1')
    await customer('ad', 'Ada')
    await press('Create')
    const dialog = await screen.findByRole('alertdialog', { name: 'Keep this now: SO-1' })
    expect(value(within(dialog).getByLabelText('Key'))).toBe('z0k_secret-value')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined }) // (over plain http there is none)
    fireEvent.click(within(dialog).getByRole('button', { name: 'Copy: Key' }))
    expect(await within(dialog).findByRole('button', { name: 'Copy it by hand: Key' })).toBeTruthy() // a button that did nothing would be taken for one that did
    fireEvent.keyDown(dialog, { key: 'Escape' })
    expect(screen.getByRole('alertdialog')).toBeTruthy()
    fireEvent.click(await button('I have kept it'))
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
    expect(document.body.textContent).not.toContain('z0k_')
  })
})

describe('a hostile text', () => {
  it('is text wherever a form shows it', async () => {
    const hostile = '<img src=x onerror=alert(1)>'
    let now: Members = { ...order, number: hostile }
    open(EDIT, {
      fields: [],
      read: () => ({ ...now, _fields: [...order._fields.map((one) => (one.name === 'total' ? { ...one, label: hostile, description: hostile } : one))] }),
      write: () => {
        now = later(2, { number: hostile, contact: hostile, phone: hostile })
        return changed()
      },
    })
    await type(/^Contact/, 'x@example.com')
    await press('Save')
    await screen.findByRole('alert')
    expect(document.querySelector('img')).toBeNull()
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe(`Edit ${hostile}`)
    expect(screen.getAllByRole('definition').map((one) => one.textContent)).toContain(hostile)
  })
})

it('no address and no hash fills in or sends a form', async () => {
  const { sent } = open(`${NEW}?number=SO-9&send=1#send`)
  expect(value(await field('Number'))).toBe('')
  await settled(50)
  expect(sent()).toEqual([])
})

describe('the groups an application has made', () => {
  const groups = [
    { label: 'Whom it is for', members: ['contact', 'customer_id'] },
    { label: 'What nobody here may see', members: ['salary'] }, // (masked from this person: the documents they read have no such field)
    { label: 'Money', members: ['total'] },
  ]
  /** What stands under each heading of the page, by the labels in `of`. */
  const under = (of: string) => screen.getAllByRole('heading', { level: 2 }).map((h) => [h.textContent, [...(h.closest('section, [data-slot="card"]')?.querySelectorAll(of) ?? [])].map((e) => e.firstElementChild?.textContent)])

  it('are the parts of the record and of its form, the same ones; what is in none comes last, and one with nothing in it is not there', async () => {
    open(`/orders/${id}`, { groups })
    await screen.findByRole('link', { name: 'Ada' })
    expect(under('dt')).toEqual([
      ['Whom it is for', ['Contact', 'Customer']],
      ['Money', ['Total']],
      ['Other', ['Number', 'Status']],
      ['About this record', []], // (closed until it is opened)
    ])
    cleanup()
    open(NEW, { groups })
    await field(/^Number/)
    const asked = under('label')
    expect(asked.map(([heading]) => heading)).toEqual(['Whom it is for', 'Money', 'Other'])
    expect(asked.slice(0, 2)).toEqual([['Whom it is for', ['Contact', 'Customer']], ['Money', ['Total']]])
    expect(document.activeElement).toBe(await field(/^Contact/)) // the first that is drawn
    cleanup()
    open(EDIT, { groups: groups.slice(1, 2) }) // of no group there is anything: the form is as it is without
    await field(/^Number/)
    expect(screen.queryAllByRole('heading', { level: 2 })).toEqual([])
  })

  it('are no place for a fault to hide in: the focus goes to the first there is, in the last group too', async () => {
    const { sent } = open(NEW, { groups })
    await customer('Ada', 'Ada')
    await press('Create')
    const number = await field(/^Number/)
    await waitFor(() => { expect(document.activeElement).toBe(number) })
    expect(faultOf(number)[0]).toBe('true')
    expect(number.closest('section')?.querySelector('h2')?.textContent).toBe('Other')
    expect(sent()).toEqual([])
  })

  it('one that is folded is closed, opens by its line, and by a fault in it', async () => {
    const folded = [{ label: 'Whom it is for', members: ['contact', 'customer_id'] }, { label: 'For the office', members: ['number'], folded: true }]
    const { bodies } = open(NEW, { groups: folded })
    const number = await field(/^Number/)
    const part = number.closest('details')
    expect(part?.open).toBe(false)
    expect(part?.querySelector('summary h2')?.textContent).toBe('For the office')
    await customer('Ada', 'Ada')
    await press('Create')
    await waitFor(() => { expect(document.activeElement).toBe(number) })
    expect([part?.open, faultOf(number)[0]]).toEqual([true, 'true'])
    await type(/^Number/, 'SO-9')
    await press('Create')
    await waitFor(() => { expect(bodies()).toMatchObject([{ number: 'SO-9' }]) })
    cleanup()
    open(NEW, { groups: folded, begins: { number: 'SO-1' } })
    expect(value(await field(/^Number/))).toBe('SO-1')
    expect((await field(/^Number/)).closest('details')?.open).toBe(false) // what the application proposes is no reason to open it
    cleanup()
    open(EDIT, { groups: folded, begins: { number: 'SO-8' } })
    expect(value(await field(/^Number/))).toBe('SO-1') // the record's own
  })

  it('nor for one of the service', async () => {
    open(NEW, { groups, write: () => ({ status: 409, body: { status: 409, title: 'Conflict', code: 'unique_conflict', detail: 'taken', errors: [{ code: 'unique_conflict', detail: 'a record with this number already exists', field: '/number' }] } }) })
    await customer('Ada', 'Ada')
    const number = await type(/^Number/, 'SO-1')
    await press('Create')
    await waitFor(() => { expect(document.activeElement).toBe(number) })
    expect(number.closest('section')?.textContent).toContain('Another record has this')
  })
})
