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
import { ruledOf, tableOf } from './logic/templates'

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

const create = (href: string) => ({ create: { method: 'POST', href, type: 'application/json', fields: [] } })

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
})
afterEach(cleanup)

/** Opens a page of the app over a service that keeps what is made, as `keep` has it. */
function open(path: string, { with: with_ = owner, keep = (body) => body, refuse = () => undefined, mayWrite = true, closed = notOpen, catalogue = () => CATALOGUE }: { closed?: () => Answer; catalogue?: (resource: string | null) => object;  with?: UIConfig; keep?: (body: Json) => Json; refuse?: (asked: Asked, times: number) => Answer | undefined; mayWrite?: boolean } = {}) {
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
        return { body: catalogue(a.query.get('resource')) }
      case '/decisions':
      case '/decision_versions':
        return collectionOf(a.path, [], [...made].flatMap(([at, one]) => (at.startsWith(`${a.path}/`) ? [one] : [])), undefined, mayWrite ? create(a.path) : {})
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
    expect(JSON.stringify(writes()[1]?.body['table'])).toContain('the-invoice-is-decided')
    cleanup()
    const others = open('/decisions/new?resource=invoice_line', { with: both, catalogue: of })
    fireEvent.click(await radio(/^Owners only/))
    fireEvent.click(within(screen.getByRole('radiogroup', { name: 'Once its invoice is approved, may it still be changed?' })).getByRole('radio', { name: 'Yes' }))
    next()
    await waitFor(() => { expect(others()).toHaveLength(2) })
    expect(JSON.stringify(others()[1]?.body['table'])).not.toContain('is-decided')
  })

  it('say what can still be done with one that nobody changes any more, and what is written with it', async () => {
    const step = (resource: string, name: string, more: object) => ({ id: `${name}_${resource}`, name, op: 'patch', resource, path: `/${resource}s/{id}/${name}`, effect: 'write', ...more })
    const more = [
      step('invoice_line', 'send', { sets: 'status', to: 'sent', from: ['new'], fields: [{ name: 'sent_on', type: 'date' }, { name: 'by', type: 'string', label: 'Carrier' }] }),
      step('invoice_line', 'grant', { fields: [{ name: 'credit', type: 'int', strict: true }] }),
      step('invoice', 'void', { sets: 'status', to: 'void', from: ['new', 'approved'] }),
    ]
    const catalogue = (resource: string | null) => ({ ...of(resource), operations: [...of(resource).operations, ...more.filter((one) => [null, one.resource].includes(resource))] })
    open('/decisions/new?resource=invoice_line', { with: both, catalogue })
    fireEvent.click(await radio(/^Owners only/))
    const said = 'It is still possible to send (with “Sent on” and “Carrier”).'
    const no = (question: string) => {
      const answer = within(screen.getByRole('radiogroup', { name: question })).getByRole('radio', { name: 'No, by nobody' })
      return document.getElementById(answer.getAttribute('aria-describedby') ?? '')?.textContent
    }
    expect(no('Once its invoice is approved or void, may it still be changed?')).toBe(said)
    expect(no('Once sent, may it still be changed?')).toBeUndefined() // (nothing begins there)
    cleanup()
    open('/decisions/new?resource=invoice', { with: both, catalogue })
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
  it('saves the whole of the rule that was chosen, puts nothing in force, and shows what the service kept', async () => {
    const other = tableOf(ruledOf(CATALOGUE), { template: 'read' })
    const writes = open('/decisions/new?resource=invoice', { keep: (body) => ('table' in body ? { ...body, table: other } : body) })
    expect(screen.queryAllByRole('radio', { checked: true })).toEqual([])
    fireEvent.click(await radio(/^Each their own/))
    expect(main()).toContain('An AI takes no such step, whomever it works for.')
    next()
    await screen.findByRole('heading', { level: 1, name: 'Invoice, version 1' })
    const chosen = tableOf(ruledOf(CATALOGUE), { template: 'own' })
    expect(writes()).toEqual([
      { path: '/decisions', body: { name: 'who-may-use-invoices', resource: 'invoice' } },
      { path: '/decision_versions', body: { decision_id: RULE, table: chosen, reason: 'Chosen on a page of the app: Each their own' } },
    ])
    // a table that is not the one that was chosen: the words are of its lines, and so is its name, whatever its reason says
    await waitFor(() => { expect(main()).toContain('“Everybody reads, owners write”, one of the ready-made rules') })
    expect(main()).toMatch(/a person or an AI asks to read an invoice/i)
    expect(main()).not.toContain('that they made')
  })

  it('speaks of no list that is of the sign-in, though its records name a person', async () => {
    const naming = (name: string) => ({ id: `create_${name}`, name: 'create', op: 'create', resource: name, path: `/${name}s`, effect: 'write', input: ['user_id'], fields: [{ name: 'user_id', type: 'ref', options: { href: '/users', value: 'id' } }] })
    const others = ['member', 'client'].flatMap((name) => [naming(name), { ...naming(name), id: `list_${name}`, name: 'list', op: 'list', effect: 'read', fields: [] }])
    const catalogue = (resource: string | null) => ({
      resources: [...CATALOGUE.resources, { name: 'user', actor: true, fields: [] }, { name: 'member', fields: [] }, { name: 'client', fields: [] }].filter(({ name }) => [null, name].includes(resource)),
      operations: [...CATALOGUE.operations, ...others, { id: 'list_user', name: 'list', op: 'list', resource: 'user', path: '/users', effect: 'read' }].filter((one) => [null, one.resource].includes(resource)),
    })
    const closed = { invoice: INVOICES, member: { path: '/members', label: 'Members', one: 'member' }, client: { path: '/clients', label: 'Who may join', one: 'app', signIn: true } }
    open('/decisions/new?resource=invoice', { with: { ...owner, closed }, catalogue })
    fireEvent.click(await radio(/^Owners only/))
    fireEvent.click(await radio(/^The owners, and the people in a list/))
    await waitFor(() => { expect(main()).toContain('“Members” cannot be chosen: it is not open yet.') })
    expect(main()).not.toContain('Who may join')
  })

  it('gives an AI its way in, and the documents of the release that runs', async () => {
    for (const [with_, at] of [[owner, 'v0.9.0'], [{ ...owner, release: undefined }, 'main']] as const) {
      open('/decisions/new?resource=invoice', { with: with_ as UIConfig })
      fireEvent.click(await radio(/^None fits/))
      expect(main()).toContain('at http://localhost:3000/mcp, or with a key of the kind “agent” that I make for you. Such a key needs these scopes: decisions:list decisions:read decisions:create decision_versions:list decision_versions:read decision_versions:create. If you have neither yet, stop and ask me for it, and never for my password.')
      expect(main()).toContain('Nest the conditions of each line at most two deep, an “any” in an “all”')
      for (const page of ['start.md#6-let-an-ai-agent-in', 'identity.md#making-a-key', 'ui.md#how-a-rule-is-changed']) expect(main()).toContain(`https://github.com/agentum-cloud/z0/blob/${at}/docs/${page}`)
      expect(main().match(/\/blob\//g)).toHaveLength(3)
      cleanup()
    }
  })

  it('goes on where it stopped: a version that could not be saved makes no second rule', async () => {
    const writes = open('/decisions/new?resource=invoice', { refuse: (_, times) => (times === 2 ? problemOf(422, 'Unprocessable', 'the table is refused', 'hook_refused') : undefined) })
    fireEvent.click(await radio(/^Owners only/))
    next()
    await screen.findByText('the table is refused')
    next()
    await screen.findByRole('heading', { level: 1, name: 'Invoice, version 1' })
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
    open('/decisions/new?resource=invoice', { catalogue: () => loose })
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
