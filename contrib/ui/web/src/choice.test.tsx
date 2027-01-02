// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// What nobody may use yet, and the page that chooses its first rule, in the whole app over a service that holds what is sent to it. The way of the owner through a
// real app is e2e/choose.spec.ts; here is what a real app does not do: a save that fails half way, one that keeps something else, a sign-in that says nothing.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, notOpen, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import tables from '../../testdata/ready_made_tables.json'
import type { Template } from './logic/templates'

type Json = Readonly<Record<string, unknown>>
const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [RULE, VERSION] = [uuid(3), uuid(11)]
const INVOICES = { path: '/invoices', label: 'Invoices', one: 'invoice' }
/** The body of a request, which every write of these pages has. */
const bodyOf = ({ body }: RequestInit): Json => JSON.parse(typeof body === 'string' ? body : '{}') as Json
const RULES = { path: '/decisions', label: 'Rules', one: 'rule' }

const config: UIConfig = {
  ...golden,
  closed: {},
  name: 'Shop',
  resources: {},
  menus: [{ group: '', icon: '', system: false, links: [INVOICES] }, { group: '', icon: '', system: true, links: [RULES] }],
  lists: [{ path: '/decision_versions', label: 'Versions of the rules', one: 'version of a rule' }],
}
/** The page of whoever may write a rule; that of anybody else does not say what is closed. */
const owner: UIConfig = { ...config, closed: { invoice: INVOICES } }

const STATUS = { name: 'status', type: 'string', default: 'new', options: ['new', 'approved'], strict: true }
const usual = ['list', 'get', 'create', 'update', 'patch', 'delete', 'restore', 'erase'].map((name) => ({ id: `${name}_invoice`, name, op: name, resource: 'invoice', path: name === 'list' || name === 'create' ? '/invoices' : '/invoices/{id}', effect: ['list', 'get'].includes(name) ? 'read' : 'write', ...(name === 'create' ? { fields: [STATUS] } : {}) }))
const CATALOGUE = {
  resources: [{ name: 'invoice', fields: [] }],
  operations: [...usual, { id: 'approve_invoice', name: 'approve', op: 'patch', resource: 'invoice', path: '/invoices/{id}/approve', effect: 'write', sets: 'status', to: 'approved' }],
}

// What the service offers. A test may change the questions without changing the resource.
const templates = ['owners', 'own', 'read-own', 'read', 'together'].map((name) => ({ name }))
const changesAfter = (...still: string[]) => ({ answers: [false, true], closed: false, still })
const approve = { name: 'approve', state: 'approved', changes_after: changesAfter('approve') }
const invoice = { resource: 'invoice', templates, steps: [approve], parts: [], people: { lists: [] } }
const line = { resource: 'invoice_line', templates, steps: [], parts: [{ edge: 'invoice_id', whole: 'invoice', states: ['approved'], changes_after: changesAfter() }], people: { lists: [] } }
const viewOf = (resource: string | null) => resource === 'invoice_line' ? line : { ...invoice, resource }

/** The service returns both the choice and a whole table. The Go test checks these saved tables against the service. */
function saved(body: Json): Json {
  const sent = body['table'] as { template: { name: Template } } | undefined
  if (sent === undefined) return body
  return { ...body, template: sent.template, table: tables[`invoice-${sent.template.name}`] }
}

const CALLED = [{ name: 'title', type: 'string', maxLength: 120 }, { name: 'description', type: 'text', maxLength: 500 }]
const create = (href: string) => ({ create: { method: 'POST', href, type: 'application/json', fields: [] } })

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
})
afterEach(cleanup)

/** Opens a page of the app over a service that keeps what is made, as `keep` has it. */
function open(path: string, { with: with_ = owner, keep = saved, refuse = () => undefined, mayWrite = true, closed = notOpen, catalogue = () => CATALOGUE, view = viewOf }: { closed?: () => Answer; catalogue?: (resource: string | null) => object; view?: (resource: string | null) => object; with?: UIConfig; keep?: (body: Json) => Json; refuse?: (asked: Asked, times: number) => Answer | undefined; mayWrite?: boolean } = {}) {
  window.history.replaceState(null, '', `/app${path}`)
  const made = new Map<string, Json>()
  let times = 0
  const { transport, asked } = serve((a) => {
    if (a.init.method !== 'GET') {
      const refused = refuse(a, ++times)
      if (refused !== undefined) return refused
      const id = a.path === '/decisions' ? RULE : VERSION
      const record = { ...keep(bodyOf(a.init)), id, version: 1, created_kind: 'person', created_by: golden.user.id, created_at: '2026-12-27T10:00:00Z' }
      made.set(`${a.path}/${id}`, record)
      return { status: 201, body: { _links: { self: { href: `${a.path}/${id}` } }, ...record } }
    }
    const record = made.get(a.path)
    if (record !== undefined) return { body: { _links: { self: { href: a.path } }, _fields: [], _controls: { patch: { method: 'PATCH', href: a.path, type: 'application/merge-patch+json' } }, ...record } }
    switch (a.path) {
      case '/catalogue.json':
        return { body: (a.query.get('view') === 'templates' ? view : catalogue)(a.query.get('resource')) }
      case '/decisions':
      case '/decision_versions':
        return collectionOf(a.path, a.path === '/decisions' ? CALLED : [], [...made].flatMap(([at, one]) => (at.startsWith(`${a.path}/`) ? [one] : [])), undefined, mayWrite ? create(a.path) : {})
      default:
        return a.path.startsWith('/invoices') ? closed() : problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  render(<App config={with_} transport={transport} />)
  return () => asked.filter(({ init }) => init.method !== 'GET').map(({ path: to, init }) => ({ path: to, body: bodyOf(init) }))
}
const main = () => document.querySelector('main')?.textContent ?? ''
const radio = (name: RegExp) => screen.findByRole('radio', { name })
const next = () => { fireEvent.click(screen.getByRole('button', { name: 'Next: read the rule' })) }

describe('a list with no rule in force', () => {
  it('leads whoever may write one to the choice, and says so in the menu', async () => {
    open('/invoices')
    expect((await screen.findByRole('heading', { name: 'Invoices are not open yet' })).tagName).toBe('H2')
    expect(screen.getByRole('link', { name: 'Choose who may use them' }).getAttribute('href')).toBe('/app/decisions/new?resource=invoice')
    expect(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Invoices not open yet' })).toBeTruthy()
  })

  it('tells anybody else whom to wait for, on the page of the list, of a record and of a new one', async () => {
    for (const path of ['/invoices', `/invoices/${uuid(1)}`, '/invoices/new']) {
      open(path, { with: { ...config, menus: [] } })
      await screen.findByRole('heading', { name: 'Invoices are not open yet' })
      expect(main()).toContain('An owner of Shop has to choose who may use them.')
      expect(screen.queryByRole('link', { name: 'Choose who may use them' })).toBeNull()
      cleanup()
    }
  })
})

describe('a rule that the app cannot judge by', () => {
  it('shows why the module has no ready-made replacement', async () => {
    const why = 'The module supplies the first table for this resource.'
    open('/decisions/new?resource=invoice', { view: () => ({ ...invoice, templates: [], left_out: { why } }) })
    expect(await screen.findByText(why)).toBeTruthy()
    expect(screen.queryByRole('radio')).toBeNull()
  })

  it('is said to be broken to whoever may write another, and to nobody else', async () => {
    const shut: UIConfig = { ...config, shut: { invoice: INVOICES } }
    open('/invoices', { with: shut })
    await screen.findByRole('heading', { name: 'The rule of Invoices does not work any more' })
    expect(main()).not.toContain('not open yet')
    expect(screen.getByRole('link', { name: 'Choose who may use them' }).getAttribute('href')).toBe('/app/decisions/new?resource=invoice')
    cleanup()
    // and a resource of the app's own is chosen for, though its rule leaves this person out
    open('/decisions/new?resource=invoice', { with: shut })
    expect(await radio(/^Owners only/)).toBeTruthy()
    expect(main()).not.toContain('This belongs to a part')
  })

  it('is said to leave out whoever may write another, where it is the rule that refused them', async () => {
    const closed = () => problemOf(403, 'Forbidden', 'a policy refused the request')
    open('/invoices', { with: { ...config, shut: { invoice: INVOICES } }, closed })
    await screen.findByRole('heading', { name: 'The rule of Invoices leaves you out' })
    expect(screen.getByRole('link', { name: 'Choose who may use them' }).getAttribute('href')).toBe('/app/decisions/new?resource=invoice')
    cleanup()
    open('/invoices', { with: config, closed }) // (somebody who may write none)
    await screen.findByRole('heading', { name: 'Forbidden' })
    expect(screen.queryByRole('link', { name: 'Choose who may use them' })).toBeNull()
  })
})

describe('the parts of a record', () => {
  const LINES = { path: '/invoice_lines', label: 'Invoice lines', one: 'invoice line' }
  const EDGE = { name: 'invoice_id', type: 'ref', required: true, options: { href: '/invoices', value: 'id' } }
  const lines = CATALOGUE.operations.filter(({ name }) => name !== 'approve').map((one) => ({ ...one, id: `${one.name}_invoice_line`, resource: 'invoice_line', path: one.path.replace('/invoices', '/invoice_lines'), ...(one.name === 'create' ? { fields: [EDGE], input: ['invoice_id'] } : {}) }))
  /** The page of all, and that of each: what the service answers for `?resource=`. */
  const of = (resource: string | null) => ({
    resources: [...CATALOGUE.resources, { name: 'invoice_line', fields: [{ name: 'invoice_id', kind: 'ref', part: 'invoice' }] }].filter(({ name }) => [null, name].includes(resource)),
    operations: [...CATALOGUE.operations, ...lines].filter((one) => [null, one.resource].includes(resource)),
  })
  const both: UIConfig = { ...owner, closed: { invoice: INVOICES, invoice_line: LINES } }

  it('ask whether they may be changed once the whole is decided, and nobody may unless it is said', async () => {
    const writes = open('/decisions/new?resource=invoice_line', { with: both, catalogue: of })
    fireEvent.click(await radio(/^Owners only/))
    const asked = within(screen.getByRole('radiogroup', { name: 'Once its invoice is approved, may it still be changed?' }))
    expect(asked.getByRole('radio', { name: 'No, by nobody' }).getAttribute('aria-checked')).toBe('true')
    next()
    await waitFor(() => { expect(writes()).toHaveLength(2) })
    expect(writes()[1]?.body['table']).toEqual({ template: { name: 'owners', steps: {}, parts: { invoice_id: { changes_after: false } } } })
    cleanup()
    const others = open('/decisions/new?resource=invoice_line', { with: both, catalogue: of })
    fireEvent.click(await radio(/^Owners only/))
    fireEvent.click(within(screen.getByRole('radiogroup', { name: 'Once its invoice is approved, may it still be changed?' })).getByRole('radio', { name: 'Yes' }))
    next()
    await waitFor(() => { expect(others()).toHaveLength(2) })
    expect(others()[1]?.body['table']).toEqual({ template: { name: 'owners', steps: {}, parts: { invoice_id: { changes_after: true } } } })
  })

  it('say what can still be done with one that nobody changes any more, and what is written with it', async () => {
    const step = (resource: string, name: string, more: object) => ({ id: `${name}_${resource}`, name, op: 'patch', resource, path: `/${resource}s/{id}/${name}`, effect: 'write', ...more })
    const more = [
      step('invoice_line', 'send', { sets: 'status', to: 'sent', from: ['new'], fields: [{ name: 'sent_on', type: 'date' }, { name: 'by', type: 'string', label: 'Carrier' }] }),
      step('invoice_line', 'grant', { fields: [{ name: 'credit', type: 'int', strict: true }] }),
      step('invoice', 'void', { sets: 'status', to: 'void', from: ['new', 'approved'] }),
    ]
    const catalogue = (resource: string | null) => ({ ...of(resource), operations: [...of(resource).operations, ...more.filter((one) => [null, one.resource].includes(resource))] })
    const view = (resource: string | null) => resource === 'invoice_line' ? {
      ...line,
      steps: [{ name: 'send', state: 'sent', takes: [{ name: 'sent_on' }, { name: 'by', label: 'Carrier' }], changes_after: changesAfter() }, { name: 'grant', takes: [{ name: 'credit' }] }],
      parts: [{ edge: 'invoice_id', whole: 'invoice', states: ['approved', 'void'], changes_after: changesAfter('send') }],
    } : { ...invoice, steps: [{ ...approve, changes_after: changesAfter('approve', 'void') }, { name: 'void', state: 'void', changes_after: changesAfter('approve') }] }
    open('/decisions/new?resource=invoice_line', { with: both, catalogue, view })
    fireEvent.click(await radio(/^Owners only/))
    const said = 'It is still possible to send (with “Sent on” and “Carrier”).'
    const no = (question: string) => {
      const answer = within(screen.getByRole('radiogroup', { name: question })).getByRole('radio', { name: 'No, by nobody' })
      return document.getElementById(answer.getAttribute('aria-describedby') ?? '')?.textContent
    }
    expect(no('Once its invoice is approved or void, may it still be changed?')).toBe(said)
    expect(no('Once sent, may it still be changed?')).toBeUndefined() // (nothing begins there)
    cleanup()
    open('/decisions/new?resource=invoice', { with: both, catalogue, view })
    fireEvent.click(await radio(/^Owners only/))
    expect(no('Once approved, may it still be changed?')).toBe('It is still possible to approve or void.') // (that step begins anywhere)
    expect(no('Once void, may it still be changed?')).toBe('It is still possible to approve.')
  })

  it('are named on the page of the whole, with what their own rule does', async () => {
    open('/decisions/new?resource=invoice', { with: both, catalogue: of })
    fireEvent.click(await radio(/^Owners only/))
    await waitFor(() => { expect(main()).toContain('“Invoice lines” have a rule of their own, which is still to be chosen. It says whether they may be changed once their invoice is approved.') })
    expect(screen.getByRole('link', { name: 'Choose their rule' }).getAttribute('href')).toBe('/app/decisions/new?resource=invoice_line')
  })
})

describe('the choice of a rule', () => {
  it('offers nothing without the service’s view of this resource', async () => {
    for (const missing of [{}, line]) {
      const writes = open('/decisions/new?resource=invoice', { view: () => missing })
      await screen.findByText('This page does not exist')
      expect(screen.queryAllByRole('radio')).toEqual([])
      expect(screen.queryByRole('button', { name: 'Next: read the rule' })).toBeNull()
      expect(writes()).toEqual([])
      cleanup()
    }
  })

  it('sends the choice, puts nothing in force, and shows the whole rule that the service kept', async () => {
    const other = tables['invoice-read']
    const writes = open('/decisions/new?resource=invoice', { keep: (body) => ('table' in body ? { ...body, table: other, template: { name: 'read' } } : body) })
    expect(screen.queryAllByRole('radio', { checked: true })).toEqual([])
    fireEvent.click(await radio(/^Each their own/))
    expect(main()).toContain('An AI takes no such step, whomever it works for.')
    next()
    await screen.findByRole('heading', { level: 1, name: 'Invoices, version 1' })
    const chosen = { template: { name: 'own', steps: { approve: { changes_after: false } }, parts: {} } }
    expect(writes()).toEqual([
      { path: '/decisions', body: { name: 'who-may-use-invoices', resource: 'invoice' } },
      { path: '/decision_versions', body: { decision_id: RULE, table: chosen } },
    ])
    // The name comes from the stored choice. The words are of the saved lines.
    await waitFor(() => { expect(main()).toContain('“Everybody reads, owners write”, one of the ready-made rules') })
    expect(main()).toContain('EverybodyAlso through an AIMay they?AllowedWhatSeeWhenAlways')
    expect(main()).not.toContain('that they made')
  })

  it('has the name and the description that somebody gives the rule, and writes none for them', async () => {
    const writes = open('/decisions/new?resource=invoice', { keep: (body) => body })
    fireEvent.click(await radio(/^Each their own/))
    fireEvent.change(screen.getByLabelText(/^What you call this rule/), { target: { value: ' The shop floor ' } })
    fireEvent.change(screen.getByLabelText(/^What it is for/), { target: { value: 'Each sells to their own customers' } })
    next()
    await waitFor(() => { expect(writes()).toHaveLength(2) })
    expect(writes()[0]?.body).toEqual({ name: 'who-may-use-invoices', resource: 'invoice', title: 'The shop floor', description: 'Each sells to their own customers' })
    expect(writes()[1]?.body).not.toHaveProperty('reason')
  })

  it('asks only what the service offers and sends the answer for the chosen rule', async () => {
    const by = { templates: ['together'], answers: ['owner', 'somebody_else'], closed: 'owner' }
    const view = () => ({ ...invoice, templates: [{ name: 'together' }], steps: [{ name: 'approve', by }] })
    const writes = open('/decisions/new?resource=invoice', { view })
    fireEvent.click(await radio(/^Everybody together/))
    expect(screen.queryByRole('radio', { name: /^Owners only/ })).toBeNull()
    expect(screen.queryByRole('radiogroup', { name: /may it still be changed/ })).toBeNull()
    fireEvent.click(await radio(/^Somebody who did not write it/))
    next()
    await waitFor(() => { expect(writes()).toHaveLength(2) })
    expect(writes()[1]?.body['table']).toEqual({ template: { name: 'together', steps: { approve: { by: 'somebody_else' } }, parts: {} } })
  })

  it('keeps the words of an earlier version without inferring a choice from its lines', async () => {
    const read = tables['invoice-read']
    open('/decisions/new?resource=invoice', { keep: (body) => ('table' in body ? { ...body, table: read } : body) })
    fireEvent.click(await radio(/^Everybody reads, owners write/))
    next()
    await screen.findByRole('heading', { level: 1, name: 'Invoices, version 1' })
    await waitFor(() => { expect(main()).toContain('EverybodyAlso through an AIMay they?AllowedWhatSeeWhenAlways') })
    expect(main()).not.toContain('one of the ready-made rules')
  })

  it('speaks of no list that is of the sign-in, though its records name a person', async () => {
    const naming = (name: string) => ({ id: `create_${name}`, name: 'create', op: 'create', resource: name, path: `/${name}s`, effect: 'write', input: ['user_id'], fields: [{ name: 'user_id', type: 'ref', options: { href: '/users', value: 'id' } }] })
    const others = ['member', 'client'].flatMap((name) => [naming(name), { ...naming(name), id: `list_${name}`, name: 'list', op: 'list', effect: 'read', fields: [] }])
    const catalogue = (resource: string | null) => ({
      resources: [...CATALOGUE.resources, { name: 'user', actor: true, fields: [] }, { name: 'member', fields: [] }, { name: 'client', fields: [] }].filter(({ name }) => [null, name].includes(resource)),
      operations: [...CATALOGUE.operations, ...others, { id: 'list_user', name: 'list', op: 'list', resource: 'user', path: '/users', effect: 'read' }].filter((one) => [null, one.resource].includes(resource)),
    })
    const closed = { invoice: INVOICES, member: { path: '/members', label: 'Members', one: 'member' }, client: { path: '/clients', label: 'Who may join', one: 'app', signIn: true } }
    const view = (resource: string | null) => ({ ...viewOf(resource), people: { lists: [{ resource: 'member', edge: 'user_id', only: [] }] } })
    open('/decisions/new?resource=invoice', { with: { ...owner, closed }, catalogue, view })
    fireEvent.click(await radio(/^Owners only/))
    fireEvent.click(await radio(/^The owners, and the people in a list/))
    await waitFor(() => { expect(main()).toContain('“Members” cannot be chosen: it is not open yet.') })
    expect(main()).not.toContain('Who may join')
  })

  it('gives the words for an AI that is connected to the app, with no key and no scope of one, and the documents of the release that runs', async () => {
    for (const [with_, at] of [[owner, 'v0.9.0'], [{ ...owner, release: undefined }, 'main']] as const) {
      open('/decisions/new?resource=invoice', { with: with_ as UIConfig })
      fireEvent.click(await radio(/^None fits/))
      expect(main()).toContain('give it to an AI that is connected to this app, as a separate request, even in the same conversation')
      expect(main()).not.toContain('empty folder')
      expect(main()).toContain('no part of writing its code. You work through its MCP server, http://localhost:3000/mcp, as an AI and never as me.')
      expect(main()).toContain('Then say so and stop: take no other way, and never ask for my password.')
      expect(main()).not.toMatch(/decisions:|a key/)
      expect(main()).toContain('Nest the conditions of each line at most two deep, an “any” in an “all”')
      for (const page of ['mcp.md#an-ai-that-operates-an-application', 'policy.md']) expect(main()).toContain(`https://github.com/agentum-cloud/z0/blob/${at}/docs/${page}`)
      expect(main().match(/\/blob\//g)).toHaveLength(2)
      cleanup()
    }
  })

  it('goes on where it stopped: a version that could not be saved makes no second rule', async () => {
    const writes = open('/decisions/new?resource=invoice', { refuse: (_, times) => (times === 2 ? problemOf(422, 'Unprocessable', 'the table is refused', 'hook_refused') : undefined) })
    fireEvent.click(await radio(/^Owners only/))
    next()
    await screen.findByText('the table is refused')
    next()
    await screen.findByRole('heading', { level: 1, name: 'Invoices, version 1' })
    expect(writes().map(({ path }) => path)).toEqual(['/decisions', '/decision_versions', '/decision_versions'])
  })

  it('offers no rule that would let nobody in, where the sign-in does not say what somebody is', async () => {
    open('/decisions/new?resource=invoice', { with: { ...owner, user: { ...owner.user, kind: 'unknown' } } })
    await waitFor(() => { expect(main()).toContain('The ready-made rules let only a person take a step such as “approve”, so nobody could.') })
    expect(screen.queryAllByRole('radio')).toEqual([])
    expect(main()).toContain('What to give to your AI')
    expect(screen.queryByRole('button', { name: 'Next: read the rule' })).toBeNull()
  })

  it('offers only what lets nobody else write, where a step can be written by hand', async () => {
    const loose = { ...CATALOGUE, operations: CATALOGUE.operations.map((one) => (one.name === 'approve' ? { ...one, sets: '', to: '', fields: [{ name: 'note', type: 'text' }] } : one.name === 'create' ? { ...one, fields: [STATUS, { name: 'note', type: 'text' }] } : one)) }
    const view = () => ({ ...invoice, steps: [{ name: 'approve', takes: [{ name: 'note' }] }], templates: [{ name: 'owners' }, { name: 'read' }], left_out: { step: 'approve', templates: ['own', 'read-own', 'together'] } })
    open('/decisions/new?resource=invoice', { catalogue: () => loose, view })
    await waitFor(() => { expect(main()).toContain('Whoever may change one of these may also write by hand what “approve” writes.') })
    expect(screen.getAllByRole('radio').map((one) => one.getAttribute('value'))).toEqual(['owners', 'read', 'ai'])
    fireEvent.click(await radio(/^Owners only/))
    expect(main()).toContain('An AI that works for an owner may write by hand what “approve” writes.')
    expect(main()).not.toContain('An AI takes no such step')
  })

  it('offers none for a part that brought its own rule, and says who may write one', async () => {
    open('/decisions/new?resource=invoice', { with: config })
    await waitFor(() => { expect(main()).toContain('This belongs to a part that the app was built with') })
    expect(screen.queryAllByRole('radio')).toEqual([])
    cleanup()
    open('/decisions/new?resource=invoice', { mayWrite: false })
    await waitFor(() => { expect(main()).toContain('You may not write this rule. Ask an owner of the app.') })
    expect(screen.queryByRole('button', { name: 'Next: read the rule' })).toBeNull()
  })
})
