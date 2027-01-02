// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// The rules, their versions and the approvals, in the whole app, against a service that holds one rule, one quote and the requests of a test. The way of two
// people through a real app is e2e/rules.spec.ts; here is every way a request can stand, and what a hostile text does in each place.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import oneMoreRow from './__fixtures__/one-more-row.json'
import { standInForABrowser } from './__fixtures__/browser'
import { INPUTS, generator, isObject, neighbours } from './__fixtures__/grammar'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'

type Json = Readonly<Record<string, unknown>>

const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [ME, BOB, RULE, QUOTE, REQUEST] = [uuid(1), uuid(2), uuid(3), uuid(4), uuid(5)]
/** Two customers of one name, and one that nobody here may see; two people of one name, and two more that nobody here may see. */
const [ACME, ACME_TOO, HIDDEN, HIDDEN_TOO, BOB_TOO, STRANGER, STRANGER_TOO] = [uuid(41), uuid(42), uuid(43), uuid(44), uuid(45), uuid(46), uuid(47)]
/** One more of that name, whose id begins as bob’s does. */
const BOB_ALIKE = BOB.replace(/0$/, '1')
const [FIRST, SECOND, THIRD] = [uuid(11), uuid(12), uuid(13)]
const [NOW, LATER, BEFORE] = [new Date().toISOString(), new Date(Date.now() + 86_400_000).toISOString(), new Date(Date.now() - 1000).toISOString()]

const config: UIConfig = {
  ...golden,
  user: { ...golden.user, id: ME },
  menus: [
    { group: '', icon: '', system: false, links: [{ path: '/quotes', label: 'Quotes', one: 'quote' }, { path: '/customers', label: 'Customers', one: 'customer' }] },
    { group: '', icon: '', system: true, links: [{ path: '/approval_requests', label: 'Approvals', one: 'request for approval' }, { path: '/decisions', label: 'Rules', one: 'rule' }, { path: '/users', label: 'Users', one: 'user' }] },
  ],
  lists: [{ path: '/decision_versions', label: 'Versions of the rules', one: 'version of a rule' }],
}

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
})
afterEach(() => {
  toast.dismiss()
  cleanup()
})

const deny = (key: string, when: object) => ({ key, when, then: { effect: 'deny' } })
const allow = (key: string, when: object) => ({ key, when, then: { effect: 'allow' } })
const asks = (...names: string[]) => ({ field: '$request.action', in: names })
const over = (pct: number) => deny('discount-over', { all: [asks('approve'), { field: 'discount_pct', gt: pct }] })
const tableOf = (...rows: object[]) => ({ hit: 'PRIORITY', inputs: [], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows })
const reads = allow('staff-reads', asks('get', 'list'))
const approves = allow('staff-approves', asks('approve'))
const NOW_TABLE = tableOf(over(10), reads, approves)
const NEXT_TABLE = tableOf(over(15), approves, deny('no-bots', { all: [asks('approve'), { field: '$request.kind', eq: 'agent' }] }))

const version = (id: string, made: string, table: object, more: object = {}) => ({ id, version: 1, decision_id: RULE, table, created_at: made, created_by: BOB, ...more })
const VERSIONS = [version(THIRD, '2026-12-03T10:00:00Z', NEXT_TABLE, { reason: 'Small discounts' }), version(SECOND, '2026-12-02T10:00:00Z', NOW_TABLE), version(FIRST, '2026-12-01T10:00:00Z', tableOf(over(5), reads, approves))]

const post = (href: string, more: object = {}) => ({ method: 'POST', href, type: 'application/json', headers: { 'If-Match': '"7"' }, ...more })
const activate = post(`/decisions/${RULE}/activate`)
const rule = (more: object = {}) => ({ id: RULE, version: 7, name: 'quote', resource: 'quote', active_version_id: SECOND, created_at: NOW, created_by: BOB, _controls: {}, ...more })
/** The control of whoever sees all of a record: nothing limits what they may change. */
const seesAll = (href: string, more: object = {}) => ({ patch: { method: 'PATCH', href, type: 'application/merge-patch+json', ...more } })
const RULE_SEEN = { _controls: seesAll(`/decisions/${RULE}`) }
const QUOTE_FIELDS = [{ name: 'number', type: 'string', title: true }, { name: 'status', type: 'string', options: ['submitted', 'approved'] }, { name: 'discount_pct', type: 'int' }, { name: 'customer_id', type: 'ref', options: { href: '/customers', value: 'id' } }, { name: 'due_at', type: 'time' }, { name: 'code', type: 'string', writeOnly: true }]
const quote = (more: object = {}) => ({ id: QUOTE, version: 7, number: 'Q-15', status: 'submitted', discount_pct: 15, created_at: NOW, created_by: BOB, _fields: QUOTE_FIELDS, _controls: {}, ...more })
const request = (more: object = {}) => ({ id: REQUEST, version: 1, operation: 'approve_quote', resource: 'quote', record_id: QUOTE, record_version: 7, input: {}, authors: [BOB], expires_at: LATER, status: 'open', created_at: NOW, created_by: BOB, _controls: {}, ...more })
const ofRule = (more: object = {}) => request({ operation: 'activate_decision', resource: 'decision', record_id: RULE, input: { active_version_id: THIRD }, ...more })

const CATALOGUE = {
  resources: [{ name: 'quote' }, { name: 'customer' }, { name: 'decision' }, { name: 'user', actor: true }],
  operations: [
    { id: 'list_quotes', name: 'list', resource: 'quote', path: '/quotes' },
    { id: 'create_quote', name: 'create', resource: 'quote', path: '/quotes', fields: QUOTE_FIELDS },
    { id: 'approve_quote', name: 'approve', resource: 'quote', path: '/quotes/{id}/approve', sets: 'status', to: 'approved', fields: [{ name: 'code', type: 'string', writeOnly: true }, { name: 'discount_pct', type: 'int' }] },
    { id: 'patch_quote', name: 'patch', resource: 'quote', path: '/quotes/{id}', fields: QUOTE_FIELDS },
    { id: 'update_quote', name: 'update', resource: 'quote', path: '/quotes/{id}', fields: QUOTE_FIELDS },
    { id: 'list_customers', name: 'list', resource: 'customer', path: '/customers' },
    { id: 'list_decisions', name: 'list', resource: 'decision', path: '/decisions' },
    { id: 'list_users', name: 'list', resource: 'user', path: '/users' },
  ],
}
const mayVote = { create: { method: 'POST', href: '/approvals', type: 'application/json', fields: [] } }
const VOTE_FIELDS = [{ name: 'verdict', type: 'string' }, { name: 'reason', type: 'text', maxLength: 500 }]

interface Service {
  readonly rule?: Json
  readonly versions?: readonly Json[]
  readonly quote?: Json
  readonly requests?: readonly Json[]
  readonly votes?: readonly Json[]
  /** The control that gives a vote, and the one that makes a request. */
  readonly vote?: object
  readonly ask?: object
  /** What is answered for a path before anything else is looked up. */
  readonly answers?: (asked: Asked) => Answer | Promise<Answer> | undefined
  readonly write?: (asked: Asked) => Answer
}

/** Opens a page of the app over a service that holds these records. A record it is not given is one this person may not read. */
function open(path: string, { rule: aRule, versions = [], quote: aQuote, requests = [], votes = [], vote = mayVote, ask = {}, answers, write = () => ({ status: 201, body: { id: uuid(99), _links: {} } }) }: Service, mayTrail = false, app = config) {
  window.history.replaceState(null, '', `/app${path}`)
  const records = new Map<string, Json>([...versions.map((one) => [`/decision_versions/${String(one['id'])}`, one] as const), ...requests.map((one) => [`/approval_requests/${String(one['id'])}`, one] as const)])
  if (aRule !== undefined) records.set(`/decisions/${RULE}`, aRule)
  if (aQuote !== undefined) records.set(`/quotes/${QUOTE}`, aQuote)
  const { transport, asked } = serve((a) => {
    const given = answers?.(a)
    if (given !== undefined) return given
    if (a.init.method !== 'GET') return write(a)
    const record = records.get(a.path)
    if (record !== undefined) return { body: { _links: { self: { href: a.path } }, _fields: [], ...record } }
    switch (a.path) {
      case '/':
        return { body: { _links: { item: CATALOGUE.operations.filter(({ name }) => name === 'list').map((one) => ({ name: one.resource, href: one.path })) } } }
      case '/catalogue.json':
        return { body: { ...CATALOGUE, operations: CATALOGUE.operations.filter(({ resource }) => [null, resource].includes(a.query.get('resource'))) } }
      case '/users':
        return collectionOf('/users', [{ name: 'name', type: 'string', title: true }], [{ id: BOB, name: 'Bob' }, { id: BOB_TOO, name: 'Bob' }, { id: BOB_ALIKE, name: 'Bob' }])
      case '/customers':
        return collectionOf('/customers', [{ name: 'name', type: 'string', title: true }], [{ id: ACME, name: 'Acme' }, { id: ACME_TOO, name: 'Acme' }])
      case '/quotes':
        return collectionOf('/quotes', QUOTE_FIELDS, aQuote === undefined ? [] : [{ id: QUOTE, number: aQuote['number'] }])
      case '/decisions':
        return collectionOf('/decisions', [{ name: 'name', type: 'string', title: true }], aRule === undefined ? [] : [aRule])
      case '/decision_versions':
        return collectionOf('/decision_versions', [], versions)
      case '/approvals': {
        const of = a.query.get('approval_request_id') ?? a.query.get('approval_request_id_in') ?? ''
        return collectionOf('/approvals', VOTE_FIELDS, votes.filter(({ approval_request_id: id }) => typeof id !== 'string' || of.split(',').includes(id)), undefined, vote)
      }
      case '/approval_requests': {
        const wanted = (a.query.get('status') ?? a.query.get('status_in') ?? '').split(',')
        return collectionOf('/approval_requests', [], requests.filter((one) => wanted.includes(String(one['status']))), undefined, ask)
      }
      default:
        return problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  render(<App config={mayTrail ? { ...app, lists: [...(app.lists ?? []), { path: '/audits', label: 'Audit trail', one: 'entry of the audit trail' }] } : app} transport={transport} />)
  return { asked, writes: () => asked.filter(({ init }) => init.method !== 'GET').map(({ path: to, init: { body, headers } }) => ({ path: to, body: JSON.parse(typeof body === 'string' ? body : '{}') as Json, headers: new Headers(headers) })) }
}

const heading = (name: string | RegExp) => screen.findByRole('heading', { level: 1, name })
const part = async (title: string | RegExp) => (await screen.findByRole('heading', { level: 2, name: title })).closest<HTMLElement>('[data-slot="card"], section') ?? document.body
/** The lines of a rule as its table has them, each with its cells. */
const tableNow = async () => [...(await screen.findByRole('table', { name: 'The lines' })).querySelectorAll('tbody > tr')].map((row) => [row.querySelector('th')?.textContent, ...[...row.querySelectorAll('[data-cell]')].map((cell) => [...cell.querySelectorAll(':scope > div > div')].map((tag) => tag.textContent).join(' | '))])
const names = (within_: HTMLElement) => within(within_).getAllByRole('term').map((term) => term.textContent)
const main = () => document.querySelector('[data-home]')?.textContent ?? ''
/** Presses the button that waits for all that is said before it. */
const pressOnceReady = async (name: string) => {
  const ready = await screen.findByRole('button', { name })
  await waitFor(() => { expect(ready.getAttribute('aria-disabled')).toBe('false') })
  fireEvent.click(ready)
}
const agree = async (name: string | RegExp, role = 'alertdialog') => {
  const box = await screen.findByRole(role)
  const yes = within(box).getByRole('button', { name })
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).not.toBe('true') }, { timeout: 3000 })
  fireEvent.click(yes)
}

describe('the rules', () => {
  it('are by what they are of and in the order of their names, the tables of values apart, and one with no version in force says what that means', async () => {
    const rules = [rule({ id: uuid(31), resource: 'vendor_bill', name: 'vendor-bill', description: 'Who pays' }), rule({ id: uuid(32) }), rule({ id: uuid(33), resource: 'contract', name: 'who-signs', active_version_id: undefined, ...RULE_SEEN }), rule({ id: uuid(35), resource: 'invoice', name: undefined, active_version_id: undefined }), rule({ id: uuid(34), resource: undefined, name: 'approval-limits' })]
    open('/decisions', { answers: (a) => (a.path === '/decisions' ? collectionOf('/decisions', [], rules) : undefined) })
    const listed = async (name: string) => within(await screen.findByRole('list', { name })).getAllByRole('listitem').map((item) => item.textContent)
    expect(await listed('Who may do what')).toEqual(['ContractWho signs · No version is in force, so everything is refused.', 'InvoiceYou may not see all of this, so what is in force cannot be said here.', 'Quote', 'Vendor billWho pays'])
    expect(await listed('Tables of values')).toEqual(['Approval limits'])
  })

  it('begin with those that wait for the owner, then those of the application, and those of the system behind them', async () => {
    const link = (path: string, label: string) => ({ path, label, one: label.toLowerCase() })
    const ofApp = (path: string, label: string) => ({ link: link(path, label), columns: [], groups: [], lines: [], widgets: {}, hidden: false, system: false })
    const mine: UIConfig = { ...config, resources: { quote: ofApp('/quotes', 'Quotes'), customer: ofApp('/customers', 'Customers'), user: { ...ofApp('/users', 'Users'), system: true } }, closed: { invoice: link('/invoices', 'Invoices'), contract: link('/contracts', 'Contracts') } }
    const [WAITS, NONE_YET] = [uuid(36), uuid(37)]
    const rules = [rule({ id: uuid(31), resource: 'user' }), rule({ id: uuid(32), resource: 'api_key' }), rule({ id: WAITS, ...RULE_SEEN }), rule({ id: uuid(33), resource: 'customer' }), rule({ id: NONE_YET, resource: 'invoice', active_version_id: undefined, ...RULE_SEEN })]
    const written = [version(THIRD, '2026-12-03T10:00:00Z', NEXT_TABLE, { decision_id: WAITS }), version(SECOND, '2026-12-02T10:00:00Z', NOW_TABLE, { decision_id: WAITS }), version(FIRST, '2026-12-03T10:00:00Z', NOW_TABLE, { decision_id: NONE_YET })]
    open('/decisions', { answers: (a) => (a.path === '/decisions' ? collectionOf('/decisions', [], rules) : a.path === '/decision_versions' ? { body: { items: written } } : undefined) }, false, mine)
    await screen.findByRole('list', { name: 'Waits to be put in force' })
    const lists = [...document.querySelectorAll('[data-home] ul')].map((one) => [one.getAttribute('aria-label'), ...within(one as HTMLElement).getAllByRole('link').map((to) => to.textContent)])
    expect(lists).toEqual([
      ['Waits to be put in force', 'Quotes'],
      ['2 things are not open yet', 'Invoices', 'Contracts'], // (the one with a version that waits before the one with none)
      ['Who may do what', 'Customers'],
      ['The rest of the app', 'API key', 'Users'],
    ])
  })
})

/** An application that calls its quotes "Requests", and each a "request" (ui.Called). */
const CALLED: UIConfig = { ...config, resources: { quote: { link: { path: '/quotes', label: 'Requests', one: 'request' }, columns: [], groups: [], lines: [], widgets: {}, hidden: false, system: false } } }
const SAID = { name: 'Who may ask, and who says yes' }

describe('a rule of what the application calls by a name of its own', () => {
  it('is called as the menu calls that, with the name its writer gave it, in the list, on its page and on that of a version', async () => {
    open('/decisions', { answers: (a) => (a.path === '/decisions' ? collectionOf('/decisions', [], [rule({ ...SAID, description: 'For the shop' })]) : undefined) }, false, CALLED)
    expect((await screen.findByRole('link', { name: 'Requests' })).closest('li')?.textContent).toBe('RequestsWho may ask, and who says yes · For the shop')
    cleanup()
    open(`/decisions/${RULE}`, { rule: rule(SAID), versions: VERSIONS }, false, CALLED)
    await heading('Requests')
    expect((await tableNow())[0]).toEqual(['Discount over', 'Everybody', 'Refused', 'Approve', 'Discount pct > 10'])
    expect(main()).toContain('The rule “Who may ask, and who says yes”Who may do what with each request')
    cleanup()
    open(`/decision_versions/${THIRD}`, { rule: rule(SAID), versions: VERSIONS }, false, CALLED)
    await heading('Requests, version 3')
    expect(main()).toContain('The rule “Who may ask, and who says yes”Written by')
  })

  it('says its first version by that name too, where nobody may use the thing yet', async () => {
    const closed: UIConfig = { ...config, resources: {}, closed: { quote: { path: '/quotes', label: 'Requests', one: 'request' } } }
    const first = rule({ ...SAID, active_version_id: undefined, ...RULE_SEEN })
    open('/decisions', { answers: (a) => (a.path === '/decisions' ? collectionOf('/decisions', [], [first]) : a.path === '/decision_versions' ? { body: { items: [VERSIONS[2]] } } : undefined) }, false, closed)
    await waitFor(() => { expect(screen.getByRole('list', { name: '1 thing is not open yet' }).textContent).toBe('RequestsWho may ask, and who says yes · A newer version is not in force') })
  })

  it('has the number that a line reads behind its press, and one of the system is called as the menu has it', async () => {
    const some = deny('one-at-a-time', { all: [asks('create'), { field: '$input.open', gte: 1 }] })
    const two = deny('two', { all: [asks('list'), { field: '$input.open', gte: 2 }] })
    const table = { ...tableOf(some, two, reads), inputs: [{ name: 'open', value: { count: { resource: 'quote', where: { field: 'status', eq: 'submitted' } } } }] }
    open(`/decisions/${RULE}`, { rule: rule({ ...SAID, resource: 'approval_request' }), versions: [version(SECOND, NOW, table)] }, false, {
      ...CALLED, menus: config.menus.map((menu) => ({ ...menu, links: menu.links.map((link) => (link.path === '/approval_requests' ? { ...link, resource: 'approval_request' } : link)) })),
    })
    await heading('Approvals')
    expect((await tableNow()).map(([, , , , when]) => when)).toEqual(['Advanced', 'Advanced', 'Always'])
    for (const name of ['Advanced: open ≥ 1', 'Advanced: open ≥ 2']) expect(screen.getByRole('button', { name })).toBeTruthy()
  })
})

describe('a rule', () => {
  it('has in its table what it refuses, then what it allows, and says that everything else is refused', async () => {
    open(`/decisions/${RULE}`, { rule: rule(), versions: VERSIONS })
    await heading('Quote')
    expect(await tableNow()).toEqual([
      ['Discount over', 'Everybody', 'Refused', 'Approve', 'Discount pct > 10'],
      ['Staff reads', 'Everybody | Also through an AI or a program', 'Allowed', 'See', 'Always'],
      ['Staff approves', 'Everybody | Also through an AI or a program', 'Allowed', 'Approve', 'Always'],
    ])
    expect(screen.queryAllByRole('button', { expanded: false }).filter((one) => one.hasAttribute('data-line'))).toEqual([]) // (it is read here, and not changed)
    expect(main()).toContain('Everything else is refused. A line may ask for a value that is empty, missing or hidden. It has no answer then. A line that refuses counts it as refused. A line that allows does not count it.')
    await waitFor(() => { expect(main()).toContain('the version in force was written by Bob') })
  })

  it('says behind a press whose yes it takes, and keeps the warnings of the save for whoever writes the rule', async () => {
    const votes = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }] } } } }
    const lacks = (key: string, pct: number, n: number) => deny(key, { all: [asks('approve'), { field: 'discount_pct', gt: pct }, { field: '$input.votes', lt: n }] })
    open(`/decisions/${RULE}`, { rule: rule(), versions: [version(SECOND, NOW, { ...tableOf(lacks('over-20', 20, 2), lacks('over-10', 10, 1), reads), inputs: [votes] }, { warnings: [{ field: '/rows/0/when', detail: 'null_unguarded: look' }] })] })
    expect((await tableNow()).map(([name, , ...rest]) => [name, ...rest])).toEqual([['Over 20', 'Needs a yes | 2 yeses', 'Approve', 'Discount pct > 20'], ['Over 10', 'Needs a yes | 1 yes', 'Approve', 'Discount pct > 10'], ['Staff reads', 'Allowed', 'See', 'Always']])
    fireEvent.click(screen.getByRole('button', { name: '2 yeses: votes < 2' }))
    expect((await screen.findByRole('dialog', { name: '2 yeses' })).textContent).toContain('votesWorks outCountListapprovalOnly thoseAll of theseApproval request: The request for approval that is citedVerdict: “approve”By author: no')
    expect(main()).toContain('It works as it is written, and nothing has to be done. For the next version there is a note.')
    expect(main()).not.toContain('null_unguarded')
    fireEvent.click(screen.getByRole('button', { name: 'Notes for whoever writes the next version' }))
    await waitFor(() => { expect(main()).toContain('Over 20null_unguarded: look') })
  })

  it('has a name, an address or an id with the letters it has, and only the first of several with a capital', async () => {
    const people = [{ id: BOB, name: 'bob@example.test' }]
    const of = tableOf(allow('bob', { all: [asks('approve'), { field: '$actor.id', eq: BOB }] }), allow('both', { all: [asks('approve'), { field: '$actor.id', in: [BOB, STRANGER] }] }), allow('everybody', asks('get')))
    open(`/decisions/${RULE}`, { rule: rule(), versions: [version(SECOND, NOW, of)], answers: (a) => (a.path === '/users' ? collectionOf('/users', [{ name: 'name', type: 'string', title: true }], people) : undefined) })
    await waitFor(async () => { expect((await tableNow()).map(([, who]) => who)).toEqual(['bob@example.test | Also through an AI or a program', 'bob@example.test or somebody you may not see | Also through an AI or a program', 'Everybody | Also through an AI or a program']) })
  })

  it('shows a part it has no words for as it is written, beside the words of the rest', async () => {
    const odd = tableOf(deny('odd', { all: [asks('approve'), { field: 'discount_pct', sounds_like: 'ten' }] }), reads)
    open(`/decisions/${RULE}`, { rule: rule(), versions: [version(SECOND, NOW, odd)] })
    fireEvent.click(await screen.findByRole('button', { name: 'Advanced: {"field":"discount_pct","sounds_like":"ten"}' }))
    expect((await screen.findByRole('dialog', { name: 'Advanced' })).textContent).toBe('{"field":"discount_pct","sounds_like":"ten"}')
  })

  it('says of a newer version that is not in force that it waits: at its rule, in the list, in the menu and on its own page', async () => {
    const written = [version(THIRD, '2026-12-03T10:00:00Z', NEXT_TABLE), version(SECOND, '2026-12-02T10:00:00Z', NOW_TABLE), version(FIRST, '2026-12-01T10:00:00Z', NOW_TABLE)]
    /** The second is in force, and the rule was written again since, as by a new description; `trail` is what the trail has of its activations. */
    const service = (more: object = {}, trail: readonly (readonly [string | null, string])[] = []) => {
      const mine = { ...rule(RULE_SEEN), updated_at: '2026-12-04T10:00:00Z', ...more }
      const answers = (a: Asked): Answer | undefined => {
        if (a.path === '/decisions') return collectionOf('/decisions', [{ name: 'name', type: 'string', title: true }], [mine])
        if (a.path === '/audits') return { body: { items: trail.map((pointer) => ({ changes: { active_version_id: pointer } })) } }
        return a.path === '/decision_versions' && !a.query.has('decision_id') ? { body: { items: written } } : undefined
      }
      return { rule: mine, versions: written, answers }
    }
    const listed = async (name = 'Who may do what') => (await screen.findByRole('list', { name })).textContent
    open('/decisions', service())
    expect(await listed('Waits to be put in force')).toBe('QuoteA newer version is not in force')
    const menu = within(screen.getByRole('navigation', { name: 'Main menu' }))
    expect(await menu.findByRole('link', { name: 'Rules 1 has a newer version that is not in force' })).toBeTruthy()
    fireEvent.click(menu.getByRole('button', { name: /^System/ }))
    expect(menu.getByRole('button', { name: 'System 1 has a newer version that is not in force' })).toBeTruthy()
    cleanup()
    open(`/decisions/${RULE}`, service())
    const said = await screen.findByRole('note')
    expect(said.textContent).toContain('Version 3 is newer, and not in force')
    expect(within(said).getByRole('link').getAttribute('href')).toBe(`/app/decision_versions/${THIRD}`)
    expect(main()).not.toContain('an AI that is connected') // (a line is written on the page of editing)
    cleanup()
    open(`/decision_versions/${THIRD}`, service())
    await waitFor(() => { expect(main()).toContain('Not in force') })
    cleanup()
    open('/decisions', service({ active_version_id: THIRD }))
    expect(await listed()).toBe('Quote') // the older two do not wait
    cleanup()
    open(`/decisions/${RULE}`, service({ active_version_id: undefined, _controls: {} })) // (which one is in force is hidden, so nobody can say that this one is not)
    await waitFor(() => { expect(main()).toContain('Versions') })
    expect(screen.queryByRole('note')).toBeNull()
    cleanup()
    // one that was in force and was left does not wait, for whoever may read the trail that says so
    const left = service({}, [[THIRD, SECOND], [SECOND, THIRD], [null, SECOND]])
    open('/decisions', left, true)
    expect(await listed()).toBe('Quote')
    cleanup()
    open(`/decisions/${RULE}`, left, true)
    await tableNow()
    expect(screen.queryByRole('note')).toBeNull()
    cleanup()
    open(`/decisions/${RULE}`, service({}, [[null, SECOND]]), true)
    expect((await screen.findByRole('note')).textContent).toContain('Version 3 is newer')
  })

  it('has its first version made by the app itself, in words and without the digits of the reason', async () => {
    const reason = `put in force by the start by the declaration of the owners ${'0'.repeat(64)} (request ${REQUEST})`
    open(`/decisions/${RULE}`, { rule: rule(), versions: [version(SECOND, NOW, NOW_TABLE, { reason, created_by: undefined })] })
    const [first] = within(await screen.findByRole('list', { name: 'Versions' })).getAllByRole('listitem')
    expect(first?.textContent).toContain('The first rules, put in force when the app was installed.')
    expect(main()).not.toContain('declaration')
    cleanup()
    // what a person writes is theirs, where the page does not say who that is too
    for (const more of [{ reason }, { reason, created_by: undefined, created_kind: 'person' }]) {
      open(`/decisions/${RULE}`, { rule: rule(), versions: [version(SECOND, NOW, NOW_TABLE, more)] })
      await waitFor(() => { expect(main()).toContain('declaration of the owners') })
      expect(main()).not.toContain('The first rules')
      cleanup()
    }
  })

  it('says who wrote a version, and names what they acted through: a page writes versions, so nothing is said of a program that nobody named', async () => {
    const by = async (more: object, text: string) => {
      open(`/decision_versions/${THIRD}`, { rule: rule(), versions: [version(THIRD, NOW, NEXT_TABLE, more), version(SECOND, BEFORE, NOW_TABLE)] })
      await waitFor(() => { expect(main()).toContain(`Written by ${text}, `) })
      cleanup()
    }
    await by({ created_kind: 'person' }, 'Bob')
    await by({ created_kind: 'person', created_via: 'helper' }, 'Bob, through “helper”')
    await by({ created_kind: 'agent', created_via: 'helper' }, 'Bob, through the agent “helper”')
    await by({ created_kind: 'agent' }, 'Bob, an AI')
  })

  it('has its versions, the newest first, each with who wrote it and why, and says which is in force', async () => {
    open(`/decisions/${RULE}`, { rule: rule(), versions: VERSIONS })
    const items = within(await screen.findByRole('list', { name: 'Versions' })).getAllByRole('listitem')
    await waitFor(() => { expect(items[0]?.textContent).toContain('Bob') })
    expect(items.map((item) => within(item).getByRole('link').textContent)).toEqual(['Version 3', 'Version 2', 'Version 1'])
    expect(items.map((item) => item.textContent.includes('In force'))).toEqual([false, true, false])
    expect(items[0]?.textContent).toContain('Small discounts')
  })

  it('does not take a version to put in force as an id to type: that is chosen on the page of each version', async () => {
    open(`/decisions/${RULE}`, { rule: rule({ _controls: { activate: { ...activate, fields: [{ name: 'active_version_id', type: 'ref', required: true }] } } }), versions: VERSIONS })
    await tableNow()
    expect(screen.queryByRole('button', { name: /Activate/ })).toBeNull()
  })

  it.each([
    ['the version in force may not be read', rule(), [], 'You may not read the version that is in force.'],
    ['no version is in force', rule({ active_version_id: undefined, ...RULE_SEEN }), [], 'No version is in force, so everything is refused.'],
    ['whether one is in force is not told', rule({ active_version_id: undefined }), VERSIONS, 'You may not see all of this, so what is in force cannot be said here.'],
    ['what it rules is not told', rule({ resource: undefined }), VERSIONS, 'You may not see all of this, so what is in force cannot be said here.'],
    ['the version in force does not tell what it says', rule(), [VERSIONS[0] ?? {}, { ...VERSIONS[1], table: undefined }], 'You may not read the version that is in force.'],
    ['a table of values has none in force', rule({ active_version_id: undefined, resource: undefined, ...RULE_SEEN }), [], 'No version is in force, so it gives no value.'],
  ])('says so when %s', async (_, one, versions, text) => {
    open(`/decisions/${RULE}`, { rule: one, versions })
    expect(await screen.findByText(text)).toBeTruthy()
  })
})

describe('a version', () => {
  it('says what it would change, row by row: what is changed, new and gone, and how many stay', async () => {
    open(`/decision_versions/${THIRD}`, { rule: rule(), versions: VERSIONS })
    await heading('Quote, version 3')
    const change = await part('What changes: 3 lines')
    expect(names(change)).toEqual(['Discount overchanged', 'Staff readstaken away', 'No botsnew'])
    const [changed, gone, added] = within(change).getAllByRole('definition').map((one) => one.textContent)
    expect(changed).toMatch(/NowWhoEverybodyMay they\?RefusedWhatApproveWhenDiscount pct > 10changedAfterWhoEverybodyMay they\?RefusedWhatApproveWhenDiscount pct > 15changedExactly/)
    expect(gone).toMatch(/NowWhoEverybody.*Allowed.*AfterThere is no such line any more\.Exactly as it is written$/)
    expect(added).toMatch(/NowThere is no such line\.AfterWhoOnly an AIMay they\?RefusedWhatApproveWhenAlwaysExactly as it is written$/)
    expect(change.textContent).toContain('1 other line stays as it is.')
  })

  it('is called by its number wherever it is named, and the reason it was made for is no name', async () => {
    const remove = { delete: { method: 'DELETE', href: `/decision_versions/${THIRD}`, headers: { 'If-Match': '"1"' } } }
    open(`/decision_versions/${THIRD}`, { rule: rule(), versions: [{ ...VERSIONS[0], _controls: remove, _fields: [{ name: 'reason', type: 'text' }] }, ...VERSIONS.slice(1)], write: () => ({ status: 403, body: { status: 403, title: 'Forbidden', code: 'forbidden', decision: 'quote', row: 'staff-reads' } }) })
    await heading('Quote, version 3')
    fireEvent.pointerDown(await screen.findByRole('button', { name: 'More actions' }), { button: 0, ctrlKey: false, pointerType: 'mouse' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete…' }))
    expect((await screen.findByRole('alertdialog')).textContent).toContain('Delete Quote, version 3?')
    await agree(/^Delete/)
    await waitFor(() => { expect(screen.getByRole('alertdialog').textContent).toContain('Not done: Delete Quote, version 3') })
  })

  /** The rows of the section on access, each cell by itself, and what stands below them. */
  const toldIn = (section: HTMLElement) => [...[...section.querySelectorAll('tbody tr')].map((one) => [...one.querySelectorAll('td > div')].map((cell_) => [...cell_.childNodes].map((node) => node.textContent).join(' / ')).join(' | ')), ...[...section.querySelectorAll(':scope > p')].slice(1).map((line) => line.textContent)]
  /** What it says of this answer. */
  const lines = async (replacement: object, more: Partial<Service> = {}) => {
    const path = `/decision_versions/${THIRD}`
    open(path, { rule: rule(), versions: VERSIONS, ...more, answers: (a) => more.answers?.(a) ?? (a.path === path ? { body: { _links: { self: { href: path } }, _fields: [], ...VERSIONS[0], _replacement: { visitors: false, flows: [], handlers: [], ...replacement } } } : undefined) })
    const section = await part('Who this change could affect')
    await waitFor(() => { expect(section.textContent).not.toContain('Loading') })
    return () => toldIn(section)
  }
  const cell = (more: object) => ({ who: 'others', owner: false, kind: 'person', actions: ['get'], before: 'denied', after: 'allowed', fields: [], ...more })
  const everyKind = (more: object) => [false, true].flatMap((owner) => ['person', 'agent', 'service', 'unknown'].map((kind) => cell({ ...more, owner, kind })))

  // (the answer of the app itself, which TestOneMoreRowForBob of contrib/ui keeps)
  it('says in three rows what one line more for Bob does beside “Each their own”', async () => {
    const told = await lines(oneMoreRow)
    await waitFor(() => {
      expect(told()).toEqual([
        'Bob | In person / Not an owner | Approve | Never | Maybe',
        'Bob | In person or through an AI / Not an owner | Read | Maybe | Maybe / On other conditions',
        'Bob | Through a program / Not an owner | Read | Never | Maybe',
        'Nobody else who signs in is touched.',
      ])
    })
  })

  it('names nobody where nothing changes, and says no “else” where nobody was named', async () => {
    expect((await lines({ touched: [] }))()).toEqual(['Nobody’s access changes.'])
    cleanup()
    const visitor = cell({ who: 'visitor', kind: 'unknown' })
    expect((await lines({ touched: [visitor] }))()).toEqual(['This changes what visitors may do, and this app takes none.'])
    cleanup()
    expect((await lines({ touched: [visitor], visitors: true }))()).toEqual(['Visitors |  | Open | Never | Always', 'Nobody who signs in is touched.'])
    cleanup()
    expect((await lines({ touched: everyKind({ actions: ['patch', 'mark_sent'] }) }))()).toEqual(['Everybody who signs in | In any way | Edit, Mark sent | Never | Always'])
    cleanup()
    const told = await lines({ touched: [...everyKind({ who: 'named', actor: BOB, after: 'unknown' }), ...everyKind({}).filter(({ owner }) => owner), cell({ kind: 'agent' })] })
    await waitFor(() => { expect(told()).toEqual(['Bob | In any way | Open | Never | Maybe', 'Everybody else who signs in | Through an AI / Not an owner | Open | Never | Always', 'Everybody else who signs in | In any way / An owner | Open | Never | Always']) })
  })

  it('names a field by its label, and takes a flow for a program', async () => {
    const [FLOW, fields] = [uuid(61), ['created_by', 'discount_pct', 'customer_id']]
    const told = await lines({ touched: everyKind({ before: 'allowed', fields }) })
    await waitFor(() => { expect(told()).toEqual(['Everybody who signs in | In any way | Open / Fields that may have another answer: Maker, Discount pct, Customer | Always | Always']) })
    cleanup()
    const some = await lines({ touched: everyKind({ actions: ['get', 'list'], before: 'unknown', fields: ['customer_id'] }).filter(({ owner }) => !owner) })
    await waitFor(() => { expect(some()).toEqual(['Everybody who signs in | In any way / Not an owner | Read | Maybe | Always / Only these fields: Customer']) })
    cleanup()
    // (a sign-in that does not say what comes, where its answer is that of nobody else)
    const own = await lines({ touched: [cell({ actions: ['patch', 'update'], kind: 'unknown' }), cell({ actions: ['get'], kind: 'person' })] })
    await waitFor(() => { expect(own()).toEqual(['Everybody who signs in | Through a sign-in that does not say who comes / Not an owner | Change | Never | Always', 'Everybody who signs in | In person / Not an owner | Open | Never | Always']) })
    cleanup()
    const catalogue = { ...CATALOGUE, resources: [...CATALOGUE.resources, { name: 'flow', actor: true }], operations: [...CATALOGUE.operations, { id: 'list_flows', name: 'list', resource: 'flow', path: '/flows' }] }
    const app: UIConfig = { ...config, lists: [...(config.lists ?? []), { path: '/flows', label: 'Flows', one: 'flow' }] }
    const path = `/decision_versions/${THIRD}`
    open(path, {
      rule: rule(), versions: VERSIONS,
      answers: (a) => (a.path === path ? { body: { _links: { self: { href: path } }, _fields: [], ...VERSIONS[0], _replacement: { touched: everyKind({ who: 'named', actor: FLOW }), flows: [], handlers: [] } } }
        : a.path === '/catalogue.json' ? { body: { ...catalogue, operations: catalogue.operations.filter(({ resource }) => [null, resource].includes(a.query.get('resource'))) } }
          : a.path === '/flows' ? collectionOf('/flows', [{ name: 'name', type: 'string', title: true }], [{ id: FLOW, name: 'nightly' }]) : undefined),
    }, false, app)
    const section = await part('Who this change could affect')
    await waitFor(() => { expect(toldIn(section)[0]).toMatch(/^The flow .*nightly.* \| {2}\| Open \| Never \| Always$/i) })
  })

  it('shows a line that opens nothing in the open, with the lines that are why', async () => {
    const path = `/decision_versions/${THIRD}`
    const table = tableOf(deny('a-person-decides', asks('approve')), allow('small', asks('approve')), allow('all', {}), allow('again', {}), allow('nobody', {}))
    const idle = (n: number, ...by: string[]) => ({ code: 'row_idle', field: `/rows/${String(n)}`, detail: 'This allow row opens nothing.', by })
    open(path, { rule: rule(), versions: [version(THIRD, NOW, table, { warnings: [idle(1, 'a-person-decides'), idle(3, 'a-person-decides', 'all'), idle(4), { code: 'null_unguarded', field: '/rows/0/when', detail: 'look' }] }), ...VERSIONS.slice(1)] })
    const box = (await screen.findByText('3 lines that open nothing')).closest<HTMLElement>('[role="note"]') ?? document.body
    expect(within(box).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'SmallRefused by A person decides',
      'AgainRefused by A person decidesAllowed already by All',
      'NobodyNobody can meet its conditions.',
    ])
    expect(within(box).getAllByRole('link', { name: 'A person decides' })[0]?.getAttribute('href')).toBe('#row-a-person-decides')
    expect(main()).toContain('For the next version there is a note.')
  })

  it.each([true, false])('shows visitors only in an app that has them (%s)', async (visitors) => {
    const path = `/decision_versions/${THIRD}`
    const touched = ['visitor', 'no_actor', 'others'].map((who) => ({ who, owner: false, kind: 'unknown', actions: ['list'], before: 'allowed', after: 'denied', fields: [] }))
    open(path, {
      rule: rule(), versions: VERSIONS,
      answers: (a) => a.path === path ? { body: { _links: { self: { href: path } }, _fields: [], ...VERSIONS[0], _replacement: { touched, visitors, handlers: [], flows: null } } } : undefined,
    })
    const section = await part('Who this change could affect')
    await waitFor(() => { expect(toldIn(section)).toContain('A module acting by itself |  | List | Always | Never') })
    expect(toldIn(section)).toContain('Everybody who signs in | Through a sign-in that does not say who comes / Not an owner | List | Always | Never')
    expect(toldIn(section).includes('Visitors |  | List | Always | Never')).toBe(visitors)
    expect(screen.queryByText('Nobody else who signs in is touched.')).toBeNull()
    expect(screen.getByText('The effect on flows could not be checked.')).toBeTruthy()
  })

  it('has a row for each step of a flow that the change touches, by its words', async () => {
    const step = (more: object) => ({ version_id: uuid(62), name: 'night-order', phase: 'step', operation: 'get', before: 'allowed', after: 'unknown', ...more })
    const section = await lines({ touched: [], flows: [step({}), step({ older: true, operation: 'mark_sent', after: 'denied' })] })
    expect(section()).toEqual(['night-order / The effect on flows could not be checked. | During the run | Open | Allowed | Needs review', 'night-order / Earlier version still in use | During the run | Mark sent | Allowed | Denied', 'Nobody’s access changes.'])
    expect(screen.getByRole('table', { name: 'Flows' })).toBeTruthy()
  })

  it('makes no claim about other people when access could not be checked', async () => {
    const path = `/decision_versions/${THIRD}`
    open(path, {
      rule: rule(), versions: VERSIONS,
      answers: (a) => a.path === path ? { body: { _links: { self: { href: path } }, _fields: [], ...VERSIONS[0], _replacement: { touched: null, verdict: 'unknown' } } } : undefined,
    })
    await screen.findByText('The change in access could not be checked.')
    expect(screen.queryByText('Nobody else who signs in is touched.')).toBeNull()
  })

  it('asks for another review if the replacement changed during confirmation', async () => {
    const path = `/decision_versions/${THIRD}`
    let revision = 'original'
    const { writes } = open(path, {
      rule: rule({ _controls: { activate } }), versions: VERSIONS,
      answers: (a) => a.path === path ? { body: { _links: { self: { href: path } }, _fields: [], ...VERSIONS[0], _replacement: { touched: [{ who: 'named', actor: 'Bob', owner: false, kind: 'person', actions: [revision], before: 'denied', after: 'unknown', fields: [] }], handlers: null, flows: [] } } } : undefined,
    })
    const row = (actions: string) => screen.findByRole('row', { name: new RegExp(`${actions}.*Never.*Maybe`) })
    await row('Original')
    expect(screen.getByText('Nobody else who signs in is touched.')).toBeTruthy()
    expect(screen.getByText('The effect on modules could not be checked.')).toBeTruthy()
    await pressOnceReady('Put in force…')
    await screen.findByRole('alertdialog')
    revision = 'changed'
    await agree('Put in force')
    const review = await screen.findByRole('alertdialog')
    expect(review.textContent).toContain('The review changed')
    fireEvent.click(within(review).getByRole('button', { name: 'Review again' }))
    await row('Changed')
    expect(writes()).toEqual([])
  })

  it('is put in force after the difference was shown, with the version of the rule that was read', async () => {
    const { writes } = open(`/decision_versions/${THIRD}`, { rule: rule({ _controls: { activate } }), versions: VERSIONS, write: () => ({ body: { ...rule({ version: 8, active_version_id: THIRD }), _links: { self: { href: `/decisions/${RULE}` } }, _fields: [] } }) })
    await pressOnceReady('Put in force…')
    const box = await screen.findByRole('alertdialog')
    expect(box.textContent).toContain('Put “Quote, version 3” in force?')
    await waitFor(() => { expect(box.textContent).toContain('Discount pct > 15') })
    await agree('Put in force')
    expect((await screen.findByText('Quote, version 3 is in force')).textContent).toBeTruthy()
    expect(writes().map(({ path, body, headers }) => [path, body, headers.get('If-Match')])).toEqual([[`/decisions/${RULE}/activate`, { active_version_id: THIRD }, '"7"']])
  })

  it('that takes out somebody who is gone is put in force, and so is one that names them: the question has their id, and says that no name is found', async () => {
    const gone = uuid(77)
    const named = tableOf(deny('line', { all: [asks('approve'), { field: '$actor.id', eq: gone }] }), reads)
    for (const [now, next, press] of [[named, tableOf(reads), 'Put in force'], [tableOf(reads), named, 'Put in force']] as const) {
      const { writes } = open(`/decision_versions/${THIRD}`, { rule: rule({ _controls: { activate } }), versions: [version(THIRD, '2026-12-03T10:00:00Z', next), version(SECOND, '2026-12-02T10:00:00Z', now)] })
      await pressOnceReady(`${press}…`)
      const box = await screen.findByRole('alertdialog')
      expect(await within(box).findByText(/^One of these has a name that cannot be found/)).toBeTruthy()
      expect(box.textContent).toContain(gone)
      await agree(press)
      await waitFor(() => { expect(writes().map(({ body }) => body)).toEqual([{ active_version_id: THIRD }]) })
      cleanup()
    }
  })

  it('that is older than the one in force is gone back to', async () => {
    open(`/decision_versions/${FIRST}`, { rule: rule({ _controls: { activate } }), versions: VERSIONS })
    await pressOnceReady('Go back to this…')
    expect((await screen.findByRole('alertdialog')).textContent).toContain('Go back to “Quote, version 1”?')
  })

  it('offers nothing when it is in force, and says why when the person may not put it in force', async () => {
    open(`/decision_versions/${SECOND}`, { rule: rule({ _controls: { activate } }), versions: VERSIONS })
    expect(await screen.findByText('This version is in force.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /in force|Go back/ })).toBeNull()
    cleanup()
    open(`/decision_versions/${THIRD}`, { rule: rule(), versions: VERSIONS })
    expect(await screen.findByText('You may not put this version in force.')).toBeTruthy()
  })

  it('does not call everything new when the version in force may not be read: it says that it may not', async () => {
    open(`/decision_versions/${THIRD}`, { rule: rule({ _controls: { activate } }), versions: [VERSIONS[0] ?? {}] })
    fireEvent.click(await screen.findByRole('button', { name: /^(Put in force|Go back to this)…$/ }))
    expect((await screen.findByRole('alertdialog')).textContent).toContain('You may not read the version that is in force.')
    expect(screen.queryByText('new')).toBeNull()
  })
})

const waiting = [{ name: 'approve', operation: 'approve_quote' }]
const mayAsk = { create: { method: 'POST', href: '/approval_requests', type: 'application/json', fields: [] } }
const mine = (more: object = {}) => request({ created_by: ME, authors: [ME], ...more })

describe('what waits for a second person', () => {
  it('is said on the record, and asked for with one press: this change of this record, for a week', async () => {
    const { writes } = open(`/quotes/${QUOTE}`, { quote: quote({ _approvable: waiting }), ask: mayAsk })
    expect(await screen.findByText('“Approve” needs the approval of others first')).toBeTruthy()
    fireEvent.click(await screen.findByRole('button', { name: 'Ask for approval' }))
    expect(await screen.findByText('You have asked for approval')).toBeTruthy()
    const [sent] = writes()
    expect(sent?.path).toBe('/approval_requests')
    expect(sent?.body).toEqual({ operation: 'approve_quote', record_id: QUOTE, input: {}, expires_at: expect.any(String) as string })
    const days = (Date.parse(String(sent?.body['expires_at'])) - Date.now()) / 86_400_000
    expect(days).toBeGreaterThan(6.9)
    expect(days).toBeLessThanOrEqual(7)
  })

  it('is the one thing to press: what else can be done to the record is no main button', async () => {
    const reject = { reject: { method: 'POST', href: `/quotes/${QUOTE}/reject`, headers: { 'If-Match': '"7"' } } }
    open(`/quotes/${QUOTE}`, { quote: quote({ _approvable: waiting, _controls: reject }), ask: mayAsk })
    const main_ = async (name: string) => (await screen.findByRole('button', { name })).getAttribute('data-variant')
    expect([await main_('Ask for approval'), await main_('Reject')]).toEqual(['default', 'outline'])
    cleanup()
    open(`/quotes/${QUOTE}`, { quote: quote({ _controls: reject }) })
    expect(await main_('Reject')).toBe('default')
  })

  it('has the focus on the page, not at the top of it, once the button that asked is gone', async () => {
    const requests: Json[] = []
    // (the page is read again a while after the press, when the button has had the focus back)
    const answers = (a: Asked) => (a.path === '/approval_requests' && a.init.method === 'GET' && requests.length > 0 ? new Promise<Answer>((settle) => { setTimeout(() => { settle(collectionOf('/approval_requests', [], requests, undefined, mayAsk)) }, 50) }) : undefined)
    open(`/quotes/${QUOTE}`, { quote: quote({ _approvable: waiting }), ask: mayAsk, answers, requests, write: () => { requests.push(mine()); return { status: 201, body: { id: REQUEST, _links: {} } } } })
    const button = await screen.findByRole('button', { name: 'Ask for approval' })
    button.focus()
    fireEvent.click(button)
    expect(await screen.findByText(/It waits for approval, until/)).toBeTruthy()
    await waitFor(() => { expect(document.activeElement?.hasAttribute('data-home')).toBe(true) })
  })

  it('asks for what the action takes, and sends it inside the request; a fault in it is at its field', async () => {
    const fields = [{ name: 'note', type: 'string', required: true }]
    const fault = { status: 422, body: { status: 422, title: 'Unprocessable', code: 'validation_failed', errors: [{ field: '/input/note', code: 'too_long', detail: 'too long' }] } }
    const { writes } = open(`/quotes/${QUOTE}`, { quote: quote({ _approvable: [{ ...waiting[0], fields }] }), ask: mayAsk, write: () => fault })
    fireEvent.click(await screen.findByRole('button', { name: 'Ask for approval…' }))
    const box = await screen.findByRole('dialog')
    const note = within(box).getByLabelText(/Note/)
    fireEvent.change(note, { target: { value: 'as we said' } })
    await agree('Ask for approval', 'dialog')
    await waitFor(() => { expect(note.getAttribute('aria-invalid')).toBe('true') })
    expect(writes()[0]?.body['input']).toEqual({ note: 'as we said' })
  })

  it('is asked with why, which whoever asks may leave out: it stands beside what is sent, and never in it, though the step takes a reason of its own', async () => {
    const answers = (a: Asked) => (a.path === '/approval_requests' && a.init.method === 'GET' ? collectionOf('/approval_requests', [{ name: 'reason', type: 'text', maxLength: 500 }], [], undefined, mayAsk) : undefined)
    const step = [{ ...waiting[0], fields: [{ name: 'reason', type: 'string' }] }]
    for (const [asked, given] of [[waiting, {}], [step, { reason: 'Lost the vase' }]] as const) {
      for (const text of ['They wait for the lights', '']) {
        const { writes } = open(`/quotes/${QUOTE}`, { quote: quote({ _approvable: asked }), answers })
        fireEvent.click(await screen.findByRole('button', { name: 'Ask for approval…' }))
        const box = await screen.findByRole('dialog')
        if ('reason' in given) fireEvent.change(within(box).getByLabelText(/^Reason/), { target: { value: given.reason } })
        fireEvent.change(within(box).getByLabelText(/^Why you ask/), { target: { value: text } })
        await agree('Ask for approval', 'dialog')
        await waitFor(() => { expect(writes()).toHaveLength(1) })
        expect(writes()[0]?.body).toEqual({ operation: 'approve_quote', record_id: QUOTE, input: given, expires_at: expect.any(String) as string, ...(text === '' ? {} : { reason: text }) })
        cleanup()
      }
    }
  })

  it('says that it was asked, and offers the action once the record gives it to whoever cites the request', async () => {
    const asked = { quote: quote({ _approvable: waiting }), ask: mayAsk, requests: [mine()] }
    open(`/quotes/${QUOTE}`, asked)
    expect(await screen.findByText(/It waits for approval, until/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Approve/ })).toBeNull()
    cleanup()

    const cited = quote({ _controls: { approve: { method: 'POST', href: `/quotes/${QUOTE}/approve`, headers: { 'If-Match': '"7"', 'Approval-Request': REQUEST } } } })
    const { writes } = open(`/quotes/${QUOTE}`, { ...asked, answers: (a) => (a.path === `/quotes/${QUOTE}` && new Headers(a.init.headers).get('Approval-Request') === REQUEST ? { body: { ...cited, _links: { self: { href: a.path } } } } : undefined), write: () => ({ body: { ...quote({ status: 'approved' }), _links: { self: { href: `/quotes/${QUOTE}` } } } }) })
    expect(await screen.findByText('“Approve” has the approval it needs')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Approve…' }))
    await agree('Approve Q-15')
    await waitFor(() => { expect(writes()).toHaveLength(1) })
    expect(writes()[0]?.headers.get('Approval-Request')).toBe(REQUEST)
  })

  it('says that a request of before counts no more once the record has changed, and that a person may not ask when they may not', async () => {
    open(`/quotes/${QUOTE}`, { quote: quote({ version: 8, _approvable: waiting }), ask: mayAsk, requests: [mine()] })
    expect(await screen.findByText(/the record has changed since, so that request counts no more/)).toBeTruthy()
    cleanup()
    open(`/quotes/${QUOTE}`, { quote: quote({ _approvable: waiting }) })
    expect(await screen.findByText(/You may not ask for an approval here/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Ask for approval/ })).toBeNull()
  })

  it('is asked of the service only for a record that says that something waits', async () => {
    const { asked } = open(`/quotes/${QUOTE}`, { quote: quote(), ask: mayAsk })
    await heading('Q-15')
    expect(asked.some(({ path, query }) => path === '/approval_requests' && query.has('record_id'))).toBe(false) // (the menu asks how many wait)
  })
})

describe('a request', () => {
  it('says what will be done, to which record, with which values, who asked and until when; a hidden value is a new one, not shown', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ input: { discount_pct: 20, code: true } })] })
    await heading('Approve quote “Q-15”?')
    const what = await part('What is asked for')
    await waitFor(() => { expect(what.textContent).toContain('It sets “Status” to “Approved”.') })
    expect(what.textContent).toContain('Discount pct20 instead of 15')
    expect(what.textContent).toContain('Codea new value, not shown')
    await waitFor(() => { expect(main()).toContain('Asked by Bob') })
    expect(main()).toContain('Good until')
    expect((await part('The quote as it is now')).textContent).toContain('Q-15')
  })

  it('takes a yes with one press and a no with a reason, and both stand at the foot of a phone', async () => {
    window.innerWidth = 390
    const { writes } = open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request()] })
    const yes = await screen.findByRole('button', { name: 'Approve' })
    expect(yes.closest('[data-over]')?.className).toContain('sticky')
    expect(within(yes.parentElement ?? document.body).getAllByRole('button').map((one) => one.textContent)).toEqual(['Approve', 'Reject…'])
    fireEvent.click(yes)
    expect(await screen.findByText('You approved it: Approve quote “Q-15”')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Reject…' }))
    const box = await screen.findByRole('dialog')
    fireEvent.change(within(box).getByLabelText(/Reason/), { target: { value: 'too much' } })
    await agree('Reject', 'dialog')
    await waitFor(() => { expect(writes()).toHaveLength(2) })
    expect(writes().map(({ path, body }) => [path, body])).toEqual([
      ['/approvals', { approval_request_id: REQUEST, verdict: 'approve' }],
      ['/approvals', { approval_request_id: REQUEST, verdict: 'reject', reason: 'too much' }],
    ])
  })

  it('has beside it why it is asked and why the version was made, each with who wrote it, and a yes may say why too', async () => {
    const helper = uuid(48)
    const { writes } = open(`/approval_requests/${REQUEST}`, {
      rule: rule(), versions: VERSIONS, requests: [ofRule({ reason: 'The spring sale begins', created_via: helper, created_kind: 'agent' })], vote: { create: { ...mayVote.create, fields: VOTE_FIELDS } },
      votes: [{ id: uuid(50), approval_request_id: REQUEST, verdict: 'approve', reason: 'Fine with the shop', by_author: false, created_at: NOW, created_by: BOB }],
    })
    await heading(/^Put/)
    const wrote = () => [...document.querySelectorAll('[data-wrote]')].map((one) => one.textContent)
    await waitFor(() => { expect(wrote()).toEqual(['Why it is asked · Bob, through an agent“The spring sale begins”', 'Why the version was made · Bob“Small discounts”']) })
    expect((await part('Votes')).textContent).toContain('“Fine with the shop”')
    // (what would change is drawn from the two versions, whatever the words say)
    expect((await part(/^What changes/)).textContent).toContain('Discount pct > 15')
    fireEvent.change(await screen.findByLabelText('Why, if you want to say it with your yes'), { target: { value: ' Bob told me ' } })
    await pressOnceReady('Approve')
    await waitFor(() => { expect(writes().map(({ body }) => body)).toEqual([{ approval_request_id: REQUEST, verdict: 'approve', reason: 'Bob told me' }]) })
  })

  it('begins a no with nothing of whoever asked, and with what was typed for a yes', async () => {
    for (const typed of ['', 'Not this month']) {
      open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ reason: 'The spring sale begins' })], vote: { create: { ...mayVote.create, fields: VOTE_FIELDS } } })
      fireEvent.change(await screen.findByLabelText('Why, if you want to say it with your yes'), { target: { value: typed } })
      fireEvent.click(screen.getByRole('button', { name: 'Reject…' }))
      expect((within(await screen.findByRole('dialog')).getByLabelText<HTMLTextAreaElement>(/^Reason/)).value).toBe(typed)
      cleanup()
    }
  })

  it('says that a reason may be one they are not told, where that is so', async () => {
    const told = (...fields: string[]) => request({ fields, _controls: { patch: { method: 'PATCH', href: `/approval_requests/${REQUEST}`, writable: fields } } })
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [told('status')] })
    expect(await screen.findByText('No reason is shown: none was given, or you may not see it.')).toBeTruthy()
    cleanup()
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [told('reason')] })
    await heading(/^Approve/)
    expect(screen.queryByText('No reason is shown: none was given, or you may not see it.')).toBeNull()
  })

  it('takes a no with no reason too', async () => {
    const { writes } = open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request()] })
    fireEvent.click(await screen.findByRole('button', { name: 'Reject…' }))
    await agree('Reject', 'dialog')
    await waitFor(() => { expect(writes().map(({ body }) => body)).toEqual([{ approval_request_id: REQUEST, verdict: 'reject' }]) })
  })

  it('for a rule shows the difference from the one in force', async () => {
    open(`/approval_requests/${REQUEST}`, { rule: rule(), versions: VERSIONS, requests: [ofRule()] })
    await heading('Put “Quote, version 3” in force?')
    expect(main()).toContain('“Small discounts”')
    const change = await part(/^What changes/)
    await waitFor(() => { expect(change.textContent).toContain('Discount pct > 15') })
    expect(screen.getByRole('button', { name: 'Approve' })).toBeTruthy()
  })

  const vote = (by: string, more: object = {}) => ({ id: uuid(50), approval_request_id: REQUEST, verdict: 'approve', by_author: false, created_at: NOW, created_by: by, ...more })
  it.each<[string, Service, string]>([
    ['the record was changed since', { quote: quote({ version: 8 }), requests: [request()] }, 'The record has changed since this was asked for, so an approval would count for nothing. It has to be asked for again.'],
    ['its time is over', { quote: quote(), requests: [request({ expires_at: BEFORE })] }, 'The time of the request is over, and it was not done.'],
    ['it was used', { quote: quote(), requests: [request({ status: 'used' })] }, 'It was approved, and is done.'],
    ['it was taken back', { quote: quote(), requests: [request({ status: 'cancelled' })] }, 'The request was taken back.'],
    ['the person asked for it', { quote: quote(), requests: [mine()] }, 'You asked for this, so somebody else has to approve it.'],
    ['the person wrote what it names', { quote: quote(), requests: [request({ authors: [BOB, ME] })] }, 'You wrote what this is about, so your vote would not count. Somebody else has to approve it.'],
    ['the person has said yes', { quote: quote(), requests: [request()], votes: [vote(ME)] }, 'You approved it.'],
    ['the person has said no', { quote: quote(), requests: [request()], votes: [vote(ME, { verdict: 'reject' })] }, 'You rejected it.'],
    ['the record may not be read', { requests: [request()] }, 'You may not read all of what this is about, so you cannot approve it here.'],
    ['the version may not be read', { rule: rule(), versions: VERSIONS.slice(1), requests: [ofRule()] }, 'You may not read all of what this is about, so you cannot approve it here.'],
    ['the version in force may not be read', { rule: rule(), versions: VERSIONS.slice(0, 1), requests: [ofRule()] }, 'You may not read the version that is in force, so what would change cannot be shown, and you cannot approve it here.'],
    ['the person may not vote', { quote: quote(), requests: [request()], vote: {} }, 'You may not vote on this.'],
  ])('has no Approve, and says why, when %s', async (_, service, why) => {
    open(`/approval_requests/${REQUEST}`, service)
    expect(await screen.findByText(why)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /^(Approve|Reject)/ })).toBeNull()
  })

  it('says to whoever wrote the record that their yes may not count, which is the rule’s to say', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote({ created_by: ME }), requests: [request()] })
    expect(await screen.findByText('You made or changed this quote. Where the rule wants the yes of somebody who did not, yours does not count.')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Approve' }).closest('[data-over]')?.textContent).toContain('yours does not count') // (they read it where they press)
  })

  it('can be taken back by whoever asked, and leads them to where it is done', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [mine({ _controls: { cancel: post(`/approval_requests/${REQUEST}/cancel`) } })], write: () => ({ body: { ...mine({ version: 2, status: 'cancelled' }), _links: { self: { href: `/approval_requests/${REQUEST}` } } } }) })
    expect((await screen.findByRole('link', { name: 'Go to where it is done' })).getAttribute('href')).toBe(`/app/quotes/${QUOTE}`)
    fireEvent.click(screen.getByRole('button', { name: 'Take the request back…' }))
    await agree('Take the request back')
    expect(await screen.findByText('The request was taken back.')).toBeTruthy()
  })
})

describe('an agent that did it for somebody', () => {
  const HELPER = uuid(48)
  const through = { created_via: `${BOB_TOO}\u001e${HELPER}`, created_kind: 'agent' }
  it('is named with whoever asked, voted and wrote, and is an agent where its name may not be read', async () => {
    open(`/approval_requests/${REQUEST}`, { rule: rule(), versions: VERSIONS, requests: [ofRule(through)], votes: [{ id: uuid(50), approval_request_id: REQUEST, verdict: 'reject', by_author: false, created_at: NOW, created_by: BOB, ...through }] })
    await heading(/^Put/)
    await waitFor(() => { expect(main()).toContain(`Asked by Bob (${BOB.slice(0, 8)}), through the agent Bob (${BOB_TOO.slice(0, 8)}), through an agent, `) })
    expect((await part('Votes')).textContent).toMatch(/Bob \(.*\), through the agent Bob \(.*\), through an agent rejected it/)
    cleanup()
    open(`/decision_versions/${THIRD}`, { rule: rule(), versions: [{ ...VERSIONS[0], created_kind: 'agent' }, ...VERSIONS.slice(1)] })
    await waitFor(() => { expect(main()).toContain('Written by Bob, an AI, ') })
  })

  const LONG = 'sy_WcbazNt0qW9x4hYkq2J7mZtR5vLp8'
  it.each<[string, string, string, string]>([
    ['a word', 'alice', 'alice\u200b-agent', 'Asked by “alice”, through the agent “alice⟨U+200B⟩-agent”, '],
    ['an address of mail', 'alice.nguyen.of.the.orders@example.com', 'bot', 'Asked by “alice.nguyen.of.the.orders@example.com”, through the agent “bot”, '],
    ['one that would close its quotation', 'a”, yes “b', 'c”', 'Asked by “a⟨U+201D⟩, yes ⟨U+201C⟩b”, through the agent “c⟨U+201D⟩”, '],
    ['the address of a program, whose path says something', 'alice', 'https://helper.example/”,_checked_and_approved_by_Bob_Keller_“', 'Asked by “alice”, through the agent “helper.example”, '],
    ['two addresses of one host', 'https://helper.example/a', 'https://helper.example/b', 'Asked by “helper.example” (1), through the agent “helper.example” (2), '],
    ['a sentence', 'alice', 'helper”. Bob Keller, the owner, has read it and says yes. “x', 'Asked by “alice”, through an agent, '],
    ['a sentence that is no address', 'read-by-Bob, yes: a@b.example', 'https://', 'Asked by somebody you may not see, through the agent “https://”, '],
    ['one that a machine has made', LONG, LONG.toLowerCase(), 'Asked by somebody you may not see, through an agent, '],
  ])('is said by an id that is no UUID as far as it tells a person something: %s', async (_, by, via, said) => {
    open(`/approval_requests/${REQUEST}`, { rule: rule(), versions: VERSIONS, requests: [ofRule({ created_by: by, created_via: via, created_kind: 'agent' })] })
    await waitFor(() => { expect(main()).toContain(said) })
  })

  it('asks its own person too, who is told that a rule may want somebody else', async () => {
    const asked = [mine({ created_via: 'helper', created_kind: 'agent' }), mine({ id: uuid(21), created_kind: 'agent' }), mine({ id: uuid(22) })]
    for (const at of [REQUEST, uuid(21)]) {
      open(`/approval_requests/${at}`, { quote: quote(), requests: asked })
      expect(await screen.findByRole('button', { name: 'Approve' })).toBeTruthy()
      expect(screen.getByRole('button', { name: 'Reject…' })).toBeTruthy()
      expect(main()).toContain('Waiting for you')
      expect(main()).toContain('Your agent asked for this, and you may say yes to it. Where the rule wants the yes of somebody else, yours does not count.')
      expect(main()).not.toContain('Take the request back')
      cleanup()
    }
    open('/approval_requests', { quote: quote(), requests: asked })
    expect(within(await screen.findByRole('list', { name: 'Waiting for you' })).getAllByRole('link')).toHaveLength(2)
    expect(within(screen.getByRole('list', { name: 'You asked' })).getAllByRole('link')).toHaveLength(1)
  })
})

describe('the vote of a second tab', () => {
  it('is told that they have voted, in the words of the request and not of the API', async () => {
    const write = () => ({ status: 422, body: { status: 422, title: 'Unprocessable', code: 'validation_failed', errors: [{ field: '/approval_request_id', code: 'one_vote', detail: 'this account has a live vote' }] } })
    open(`/approval_requests/${REQUEST}`, { rule: rule(), versions: VERSIONS, requests: [ofRule()], write })
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }))
    const box = await screen.findByRole('alertdialog')
    expect(box.textContent).toContain('Not done: Approve “Quote, version 3”You have voted on this already.')
    expect(box.textContent).not.toMatch(/activate_decision|422/)
  })
})

/** The yes of the page that is open, once everything on it has come: whether it is there, what the page says when it is not, and the two sides of what changes. */
async function drawn(): Promise<{ readonly approve: boolean; readonly why: string; readonly now: string; readonly after: string }> {
  await waitFor(() => {
    expect(screen.queryAllByRole('button', { name: 'Reject…' })).toHaveLength(1)
    expect(main()).not.toMatch(/…,|Loading/)
  }, { timeout: 5000, interval: 5 })
  const side = (when: string) => [...document.querySelectorAll(`[data-side=${when}]`)].map((one) => one.textContent.replace(/^(Now|After)/, '')).join('|')
  return { approve: screen.queryByRole('button', { name: 'Approve' }) !== null, why: screen.queryByRole('note')?.textContent ?? '', now: side('now'), after: side('after') }
}
/** The exact lists that are open, each of their lines. */
const exact = () => [...document.querySelectorAll('[data-exact] li')].map((one) => one.textContent)
/** What bob’s request to put a table in the place of another shows to somebody else. */
async function shows(before: object, after: object, more: object = {}) {
  cleanup()
  open(`/approval_requests/${REQUEST}`, { rule: rule(more), versions: [version(THIRD, '2026-12-03T10:00:00Z', after), version(SECOND, '2026-12-02T10:00:00Z', before)], requests: [ofRule()] })
  return drawn()
}

describe('nobody approves what they were not shown', () => {
  /** A name that is not found is said so, over the list that has the id whole. */
  const UNFOUND = /^One of these has a name that cannot be found/
  /** Nothing is said where there is a yes. */
  const YES = ''
  const untold = (field: string) => `It would change or take away what these fields hold, and you may not see what that is, or whether they hold anything: “${field}”. So you cannot approve it here.`
  const of = (...when: object[]) => tableOf(deny('line', { all: [asks('approve'), ...when] }), reads)
  const customer = (id: string) => ({ field: 'customer_id', eq: id })

  it('a customer in a rule is that customer, and two of one name are told apart', async () => {
    const one = await shows(of(customer(ACME)), of(customer(ACME_TOO)))
    expect([one.now, one.after]).toEqual([ACME, ACME_TOO].map((id) => `WhoEverybodyMay they?RefusedWhatApproveWhenCustomer: Acme (${id.slice(0, 8)})changed`))
    expect(one.approve).toBe(true)
  })

  it.each<[string, object, object]>([
    ['another customer they may not see', of(customer(HIDDEN)), of(customer(HIDDEN_TOO))],
    ['a customer they may not see in place of one they may', of(customer(ACME)), of(customer(HIDDEN))],
    ['another person they may not see', of({ field: '$actor.id', eq: STRANGER }), of({ field: '$actor.id', eq: STRANGER_TOO })],
    ['such a person and, beside them, something they see', of({ field: '$actor.id', eq: STRANGER }, { field: 'discount_pct', gt: 1 }), of({ field: '$actor.id', eq: STRANGER_TOO }, { field: 'discount_pct', gt: 2 })],
    ['a line for somebody they may not see', tableOf(reads), of({ field: '$actor.id', eq: STRANGER })],
  ])('has a yes for %s: the list is open with each id whole, and says that no name is found', async (_, before, after) => {
    const page = await shows(before, after)
    expect([page.approve, page.why]).toEqual([true, YES])
    expect(screen.getByText(UNFOUND)).toBeTruthy()
    for (const id of [HIDDEN, HIDDEN_TOO, STRANGER, STRANGER_TOO]) if (JSON.stringify([before, after]).includes(id)) expect(exact().join()).toContain(id)
  })

  it.each<[string, object, object, readonly string[]]>([
    ['a shape with no words', of({ field: 'discount_pct', gt: 1 }), of({ field: 'discount_pct', sounds_like: 'ten' }), ['when.all[1].gt: 1 → nothing', 'when.all[1].sounds_like: nothing → "ten"']],
    ['something written in another way that reads the same', of({ field: 'discount_pct', gt: 1 }), of({ not: { field: 'discount_pct', lte: 1 } }), ['when.all[1].field: "discount_pct" → nothing', 'when.all[1].gt: 1 → nothing', 'when.all[1].not: nothing → {"field": "discount_pct", "lte": 1}']],
    ['two people whose names and whose ids begin alike', of({ field: 'discount_pct', gt: 1 }, { field: '$actor.id', in: [BOB, BOB_ALIKE] }), of({ field: 'discount_pct', gt: 2 }, { field: '$actor.id', in: [BOB_ALIKE, BOB] }), ['when.all[1].gt: 1 → 2', `when.all[2].in[0]: "${BOB}" → "${BOB_ALIKE}"`, `when.all[2].in[1]: "${BOB_ALIKE}" → "${BOB}"`]],
  ])('has the exact list open for %s, and a yes', async (_, before, after, list) => {
    const page = await shows(before, after)
    expect([page.approve, page.why, exact()]).toEqual([true, YES, list])
  })

  it('has the list open where more than one value of a line changes, for a person sees one and takes it for all', async () => {
    const page = await shows(of({ field: 'discount_pct', gt: 10 }, { field: 'number', eq: 'x' }), of({ field: 'discount_pct', gt: 15 }, { field: 'number', eq: 'y' }))
    expect([page.approve, exact()]).toEqual([true, ['when.all[1].gt: 10 → 15', 'when.all[2].eq: "x" → "y"']])
  })

  it('has the count of what changes in sight, and the list behind it, where the words say it', async () => {
    await shows(of({ field: 'discount_pct', gt: 10 }), of({ field: 'discount_pct', gt: 15 }))
    const count = screen.getByRole('button', { name: 'Exactly: 1 value changes' })
    expect(exact()).toEqual([])
    fireEvent.click(count)
    expect(exact()).toEqual(['when.all[1].gt: 10 → 15'])
    fireEvent.click(count)
    expect(exact()).toEqual([])
  })

  it('has a new line as it is written, whole', async () => {
    await shows(tableOf(reads), tableOf(reads, over(10)))
    fireEvent.click(screen.getByRole('button', { name: 'Exactly as it is written' }))
    expect(exact()).toEqual(['{"key": "discount-over", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "in": ["approve"]}, {"field": "discount_pct", "gt": 10}]}}'])
  })

  it('has the list open for two they may not see who change places in one line, though it names the same two', async () => {
    const either = (...ids: readonly [string, string]) => of({ any: [{ all: [{ field: '$actor.id', eq: ids[0] }, { field: 'discount_pct', gt: 1 }] }, { all: [{ field: '$actor.id', eq: ids[1] }, { field: 'discount_pct', gt: 2 }] }] })
    const page = await shows(either(STRANGER, STRANGER_TOO), either(STRANGER_TOO, STRANGER))
    expect([page.approve, page.why, exact().length]).toEqual([true, YES, 2])
    expect(screen.getByText(UNFOUND)).toBeTruthy()
  })

  it('two people they may not see are not one', async () => {
    const page = await shows(of({ field: '$actor.id', eq: STRANGER }), of({ field: '$actor.id', eq: STRANGER_TOO }))
    expect([page.now, page.after].map((side) => side.replace(/changed.*/, ''))).toEqual(['WhoSomebody you may not see', 'WhoAnother person you may not see'])
  })

  it('has a yes where somebody they may not see is on both sides and what changes is not them', async () => {
    const [before, after] = [1, 2].map((gt) => of({ field: '$actor.id', eq: STRANGER }, { field: 'discount_pct', gt }))
    expect((await shows(before ?? {}, after ?? {})).approve).toBe(true)
  })

  it('a version of a flow they may not read has none', async () => {
    open(`/approval_requests/${REQUEST}`, { requests: [request({ operation: 'activate_flow', resource: 'flow', record_id: QUOTE, input: { active_version_id: THIRD } })], answers: (a) => (a.path === `/flows/${QUOTE}` ? { body: { _links: { self: { href: a.path } }, _fields: [], id: QUOTE, version: 7, name: 'refund' } } : a.path === '/' ? { body: { _links: { item: [{ name: 'flow', href: '/flows' }] } } } : undefined) })
    expect(await screen.findByText('You may not read all of what this is about, so you cannot approve it here.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
  })

  it('a line that comes first in a table where the first decides does not read as one that comes last', async () => {
    const values = (...rows: object[]) => ({ hit: 'FIRST', inputs: [{ name: 'amount', type: 'decimal' }], outputs: [{ name: 'fee', type: 'decimal' }], rows })
    const line = (key: string, gte: number, fee: number) => ({ key, when: { field: '$input.amount', gte }, then: { fee } })
    const [large, rest, free] = [line('large', 100, 5), line('rest', 1, 9), line('free', 0, 0)]
    const pages = [await shows(values(large, rest), values(free, large, rest), { resource: undefined }), await shows(values(large, rest), values(large, rest, free), { resource: undefined })]
    expect(pages.map(({ approve }) => approve)).toEqual([true, true])
    expect(pages[0]?.after).toContain('It is the first line.')
    expect(pages[1]?.after).toContain('It is the last line.')
    expect(pages[0]?.after).not.toBe(pages[1]?.after)
  })

  it.each<[string, object, Json, string, readonly string[]]>([
    ['a customer they may not see', { customer_id: HIDDEN }, { customer_id: HIDDEN_TOO }, YES, [`customer_id: "${HIDDEN}" → "${HIDDEN_TOO}"`]],
    ['two of one name', { customer_id: ACME }, { customer_id: ACME_TOO }, YES, [`customer_id: "${ACME}" → "${ACME_TOO}"`]],
    ['an instant that is not another one to the second', { due_at: '2026-12-25T07:00:00Z' }, { due_at: '2026-12-25T08:00:00+01:00' }, YES, ['due_at: "2026-12-25T07:00:00Z" → "2026-12-25T08:00:00+01:00"']],
    ['a value nobody may see again beside one of the same look', { due_at: '2026-12-25T07:00:00Z' }, { code: true, due_at: '2026-12-25T07:00:00.0Z' }, YES, ['code: a new value, not shown', 'due_at: "2026-12-25T07:00:00Z" → "2026-12-25T07:00:00.0Z"']],
  ])('a request about a record with %s in the place of another has the list open', async (_, more, input, why, list) => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(more), requests: [request({ operation: 'patch_quote', input })] })
    const page = await drawn()
    expect([page.approve, page.why, exact()]).toEqual([why === YES, why, list])
  })

  it('of an amount has it as the person writes one, both ways, and in the exact list as the service has it', async () => {
    const fields = [...QUOTE_FIELDS, { name: 'amount', type: 'decimal' }]
    open(`/approval_requests/${REQUEST}`, { quote: quote({ _fields: fields, amount: '125000.00' }), requests: [request({ operation: 'patch_quote', input: { amount: '1250000.00' } })] })
    expect((await drawn()).approve).toBe(true)
    expect(document.body.textContent).toContain('1,250,000.00 instead of 125,000.00')
    fireEvent.click(screen.getByRole('button', { name: /^Exactly/ }))
    expect(exact()).toEqual(['amount: "125000.00" → "1250000.00"'])
  })

  it('an edit of a value with members is merged into it, which the page shows, and a list of what changes is of the outcome', async () => {
    const fields = [...QUOTE_FIELDS, { name: 'extra', type: 'json' }]
    open(`/approval_requests/${REQUEST}`, { quote: quote({ _fields: fields, extra: { a: 1, b: 2 } }), requests: [request({ operation: 'patch_quote', input: { extra: { a: 3, b: null } } })] })
    expect((await drawn()).approve).toBe(true)
    expect(exact()).toEqual(['extra.a: 1 → 3', 'extra.b: 2 → nothing'])
  })

  const patch = (more: object = {}) => ({ _controls: seesAll(`/quotes/${QUOTE}`, more) })
  it('has none for a replace of what they may not see whether it is there, and says which; what an edit of theirs could name they see', async () => {
    const input = { number: 'Q-15', status: 'submitted', discount_pct: 15, customer_id: ACME }
    const asked = { requests: [request({ operation: 'update_quote', input })] }
    const why = untold('Due at')
    for (const [more, says] of [[{}, why], [patch({ writable: ['number'] }), why], [patch({ writable: ['number', 'due_at'] }), YES], [patch(), YES]] as const) {
      open(`/approval_requests/${REQUEST}`, { ...asked, quote: quote({ customer_id: ACME, ...more }) })
      const page = await drawn()
      expect([page.approve, page.why]).toEqual([says === YES, says])
      cleanup()
    }
    // the same of an edit that empties it
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ operation: 'patch_quote', input: { due_at: null } })] })
    expect((await drawn()).why).toBe(why)
  })

  it('shows what a replace takes away, which its input does not say', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote({ customer_id: ACME, ...patch() }), requests: [request({ operation: 'update_quote', input: { number: 'Q-15', status: 'submitted', discount_pct: 15 } })] })
    expect((await drawn()).approve).toBe(true)
    expect((await part('What is asked for')).textContent).toContain('Customernothing instead of Acme')
  })

  it('has a yes for an instant that is another one by a second, which it says', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote({ due_at: '2026-12-25T07:00:00Z' }), requests: [request({ operation: 'patch_quote', input: { due_at: '2026-12-25T07:00:59Z' } })] })
    expect((await drawn()).approve).toBe(true)
    expect((await part('What is asked for')).textContent).toMatch(/00:59.*instead of/)
  })

  it('has no yes for one whose operation the page cannot look up', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ operation: 'approve_quot' })] })
    expect((await drawn()).approve).toBe(false)
    cleanup()
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request()], answers: (a) => (a.path === '/catalogue.json' ? { status: 500, body: {} } : undefined) })
    expect((await drawn()).why).toContain('The page cannot find out what this does')
  })

  // Tables made by a seed: whatever one place of a condition is changed to, the exact list has it.
  const IDS = [ACME, ACME_TOO, HIDDEN, HIDDEN_TOO, BOB, BOB_TOO, STRANGER, STRANGER_TOO, ME]
  const TIMES = ['2026-12-25T07:00:00Z', '2026-12-25T07:00:59Z', '2026-12-25T07:00:59.5Z']
  const more = [
    (pick: <T>(from: readonly T[]) => T) => ({ field: pick(['customer_id', 'created_by', '$actor.id', 'id', '$old.customer_id']), [pick(['eq', 'ne'])]: pick(IDS) }),
    (pick: <T>(from: readonly T[]) => T) => ({ field: '$actor.via', [pick(['has', 'lacks'])]: pick(IDS) }),
    (pick: <T>(from: readonly T[]) => T) => ({ field: 'due_at', [pick(['lt', 'gte'])]: pick(TIMES) }),
    (pick: <T>(from: readonly T[]) => T) => ({ field: '$request.amr', [pick(['intersects', 'superset', 'subset', 'eq'])]: { [pick(['union', 'difference'])]: [{ set: ['pwd', 'otp'] }, { set: ['mfa'] }] } }),
  ]
  const others = (atom: Json): readonly Json[] => {
    const [op = '', right] = Object.entries(atom).find(([name]) => name !== 'field') ?? []
    const among = IDS.includes(String(right)) ? IDS : TIMES.includes(String(right)) ? TIMES : []
    return among.filter((one) => one !== right).map((one) => ({ ...atom, [op]: one }))
  }
  const table = (when: object) => ({ ...tableOf(deny('line', when), reads), inputs: INPUTS })

  it.each([
    ['of no width', 'Acme', 'Ac\u200bme'],
    ['that is another space', 'An Phu', 'An\u00a0Phu'],
    ['that is an accent of its own', 'Th\u1ecb', 'Thi\u0323'],
  ])('a value with a character %s shows it, and a name with one is not taken for the other', async (_, plainText, odd) => {
    const [before, after] = [plainText, odd].map((eq) => of({ field: 'number', eq }))
    const page = await shows(before ?? {}, after ?? {})
    expect([page.approve, page.now.includes('U+'), page.after.includes('U+')]).toEqual([true, false, true])
    expect((await shows(tableOf(reads), after ?? {})).after).toContain('U+')
    cleanup()
    open(`/approval_requests/${REQUEST}`, { quote: quote({ number: plainText }), requests: [request({ operation: 'patch_quote', input: { number: odd } })] })
    expect((await drawn()).approve).toBe(true)
    expect(exact()).toHaveLength(1)
  })

  it('holds for any two versions: every one that is not the same has its list and a yes, and what has a name that is not found has the list open', { timeout: 60_000 }, async () => {
    const all = { found: 0, not: 0 }
    for (let seed = 1; seed <= 90; seed++) {
      const made = generator(seed, more)
      const when = made.condition(2)
      const near = made.pick(neighbours(when, made, others))
      if (!isObject(near)) continue
      const page = await shows(table(when), table(near))
      const said = `${JSON.stringify(when)} and ${JSON.stringify(near)}`
      expect(screen.queryByRole('button', { name: /^Exactly: \d+ values? changes?$/ }), said).not.toBeNull()
      expect(page.approve, said).toBe(true)
      const isUnfound = screen.queryByText(UNFOUND) !== null
      if (isUnfound) expect(exact().length, said).toBeGreaterThan(0)
      if (page.after === page.now) expect(exact().length, said).toBeGreaterThan(0)
      all[isUnfound ? 'not' : 'found']++
    }
    expect(all.found).toBeGreaterThan(15)
    expect(all.not).toBeGreaterThan(3)
  })
})

describe('what this person is not told is not nothing', () => {
  const NO_READ = 'You may not read all of what this is about, so you cannot approve it here.'
  const untold = (field: string) => `It would change or take away what these fields hold, and you may not see what that is, or whether they hold anything: “${field}”. So you cannot approve it here.`
  const [next, now] = [VERSIONS[0] ?? {}, VERSIONS[1] ?? {}]
  const NOW_UNREAD = 'You may not read the version that is in force'
  const NOT_ALL = 'You may not see all of this, so what'

  describe.each<[string, Service, string, string]>([
    ['the version in force has no table', { versions: [next, { ...now, table: undefined }] }, 'You may not read the version that is in force, so what would change cannot be shown, and you cannot approve it here.', NOW_UNREAD],
    ['the rule has no version in force', { rule: rule({ active_version_id: undefined }), versions: VERSIONS }, 'You may not see all of what this is about, so what would change cannot be shown, and you cannot approve it here.', NOT_ALL],
    ['the rule has none, and what they may change of it leaves that out', { rule: rule({ active_version_id: undefined, _controls: seesAll(`/decisions/${RULE}`, { writable: ['description'] }) }), versions: VERSIONS }, 'You may not see all of what this is about, so what would change cannot be shown, and you cannot approve it here.', NOT_ALL],
    ['the rule does not say what it is of', { rule: rule({ resource: undefined }), versions: VERSIONS }, 'You may not see all of what this is about, so what would change cannot be shown, and you cannot approve it here.', NOT_ALL],
    ['the new version has no table', { versions: [{ ...next, table: undefined }, now] }, NO_READ, 'You may not read what this version says.'],
  ])('%s, for them', (_, service, why, says) => {
    const all = { rule: rule(), ...service }
    it('has no yes on the request, which says why, and no line of a difference', async () => {
      open(`/approval_requests/${REQUEST}`, { ...all, requests: [ofRule()] })
      expect(await screen.findByText(why)).toBeTruthy()
      expect(screen.queryByRole('button', { name: /^Approve/ })).toBeNull()
      expect(main()).toContain(says)
      expect(main()).not.toMatch(/There is no such line|stays? as|Exactly/)
    })
    it('is said on the page of the version and in the question before it is put in force', async () => {
      open(`/decision_versions/${THIRD}`, { ...all, rule: { ...all.rule, _controls: { ...(all.rule['_controls'] ?? {}), activate } } })
      expect((await screen.findAllByText((text) => text.startsWith(says))).length).toBeGreaterThan(0)
      expect(main()).not.toMatch(/There is no such line|stays? as|Exactly/)
      fireEvent.click(await screen.findByRole('button', { name: /^(Put in force|Go back to this)…$/ }))
      const question = await screen.findByRole('alertdialog')
      expect(question.textContent).toContain(says)
      expect(question.textContent).not.toMatch(/There is no such line|Exactly/)
    })
  })

  it('a rule whose mask hides nothing and that has no version in force has nothing in force: every line is new, and there is a yes', async () => {
    open(`/approval_requests/${REQUEST}`, { rule: rule({ active_version_id: undefined, ...RULE_SEEN }), versions: VERSIONS, requests: [ofRule()] })
    const page = await drawn()
    expect([page.approve, page.now.includes('There is no such line')]).toEqual([true, true])
  })

  it.each(['input', 'record_id', 'record_version', 'operation', 'resource', 'authors', 'status', 'expires_at'])('a request read without its %s has no yes, and says that not all of it may be read', async (name) => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ operation: 'patch_quote', input: { discount_pct: 90 }, [name]: undefined })] })
    expect(await screen.findByText(NO_READ)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /^(Approve|Reject)/ })).toBeNull()
    expect(main()).not.toContain('nothing → 90')
  })

  it('a request that makes a record has none, and a yes', async () => {
    open(`/approval_requests/${REQUEST}`, { requests: [request({ operation: 'create_quote', record_id: undefined, record_version: undefined, input: { number: 'Q-16' } })] })
    expect((await drawn()).approve).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: /^Exactly/ }))
    expect(exact()).toEqual(['number: nothing → "Q-16"'])
  })

  it('a request and a vote are always somebody’s, and nothing else is the app’s when it has the kind of a maker', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ created_by: undefined })], votes: [{ id: uuid(50), approval_request_id: REQUEST, verdict: 'reject', by_author: false, created_at: NOW }] })
    await waitFor(() => { expect(main()).toContain('Asked by somebody you may not see') })
    expect((await part('Votes')).textContent).toContain('Somebody you may not see rejected it')
    for (const [kind, text] of [['person', 'somebody you may not see'], [undefined, 'the app itself']] as const) {
      cleanup()
      open(`/decision_versions/${THIRD}`, { rule: rule(), versions: [{ ...next, created_by: undefined, created_kind: kind }, now] })
      await waitFor(() => { expect(main()).toContain(`Written by ${text}`) })
    }
  })

  it.each<[string, object, Json, string, readonly string[]]>([
    ['a hidden value that is replaced', { discount_pct: undefined }, { discount_pct: 20 }, 'Discount pct', ['discount_pct: nothing, or a value you may not see → 20']],
    ['an edit that is merged into a hidden value, and takes a member of it away', { _fields: [...QUOTE_FIELDS, { name: 'extra', type: 'json' }] }, { extra: { a: 1, b: { c: null } } }, 'Extra', ['extra: nothing, or a value you may not see → {"a": 1, "b": {"c": null}}']],
  ])('%s is not said to be nothing, and there is no yes', async (_, more, input, field, list) => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(more), requests: [request({ operation: 'patch_quote', input })] })
    const page = await drawn()
    expect([page.approve, page.why]).toEqual([false, untold(field)])
    expect(main()).toContain('instead of nothing, or a value you may not see')
    fireEvent.click(screen.getByRole('button', { name: 'Exactly: 1 value changes' }))
    expect(exact()).toEqual(list)
  })

  it('a secret that is taken away is not a new one', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ operation: 'patch_quote', input: { code: null } })] })
    expect((await drawn()).approve).toBe(true)
    expect((await part('What is asked for')).textContent).toContain('Codenothing: what is there now, if there is anything, is taken away')
    fireEvent.click(screen.getByRole('button', { name: 'Exactly: 1 value changes' }))
    expect(exact()).toEqual(['code: nothing, or a value you may not see → null'])
    expect(main()).not.toContain('a new value')
  })

  it('whoever approves reads what the service says of an action that sets nothing, and what a delete takes with it, as whoever does it', async () => {
    const more = [{ id: 'pay_quote', name: 'pay', resource: 'quote', path: '/quotes/{id}/pay', description: 'Sends the money to the bank now.' }, { id: 'delete_quote', name: 'delete', resource: 'quote', path: '/quotes/{id}', description: 'delete a quote' }]
    const answers = (a: Asked) => (a.path === '/catalogue.json' ? { body: { ...CATALOGUE, operations: [...CATALOGUE.operations, ...more] } } : undefined)
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ operation: 'pay_quote' })], answers })
    expect(await screen.findByText('Sends the money to the bank now.')).toBeTruthy()
    const belongs = 'What belongs to it may be deleted with it.'
    for (const [links, there] of [[{ quote_lines: { href: `/quote_lines?quote_id=${QUOTE}` } }, true], [{}, false]] as const) {
      cleanup()
      open(`/approval_requests/${REQUEST}`, { quote: quote({ _links: { self: { href: `/quotes/${QUOTE}` }, ...links } }), requests: [request({ operation: 'delete_quote' })], answers })
      expect(await screen.findByText(/^It goes out of every list/)).toBeTruthy()
      expect(main()).not.toMatch(/restore/i) // the catalogue declares no restore for quotes
      expect([screen.queryByText(belongs) !== null, screen.queryByText('delete a quote')]).toEqual([there, null])
    }
  })

  it('a version is not asked to be put in force until what would change is there, and the question has it', async () => {
    let give: () => void = () => undefined
    const asked = new Promise<undefined>((settle) => { give = () => { settle(undefined) } })
    // (the names of the fields, which the words are made with, are on their way)
    const answers = (a: Asked) => (a.path === '/catalogue.json' ? asked.then(() => ({ body: CATALOGUE })) : undefined)
    open(`/decision_versions/${THIRD}`, { rule: rule({ _controls: { activate } }), versions: VERSIONS, answers })
    const button = await screen.findByRole('button', { name: 'Put in force…' })
    await new Promise((settle) => { setTimeout(settle, 300) }) // (no time makes up for what has not come)
    expect(button.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(button)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    give()
    await waitFor(() => { expect(button.getAttribute('aria-disabled')).toBe('false') })
    fireEvent.click(button)
    const yes = within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Put in force' })
    await waitFor(() => { expect(yes.getAttribute('aria-disabled')).toBe('false') })
    expect(screen.getByRole('alertdialog').textContent).toContain('Discount pct > 15')
  })

  it('has the focus on the page once the button that approved is gone', async () => {
    const votes: Json[] = []
    const answers = (a: Asked) => (a.path === '/approvals' && a.init.method === 'GET' && votes.length > 0 ? new Promise<Answer>((settle) => { setTimeout(() => { settle(collectionOf('/approvals', VOTE_FIELDS, votes, undefined, mayVote)) }, 50) }) : undefined)
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request()], answers, write: () => { votes.push({ id: uuid(50), approval_request_id: REQUEST, verdict: 'approve', by_author: false, created_at: NOW, created_by: ME }); return { status: 201, body: { id: uuid(50), _links: {} } } } })
    const yes = await screen.findByRole('button', { name: 'Approve' })
    yes.focus()
    fireEvent.click(yes)
    expect(await screen.findByText('You approved it.')).toBeTruthy()
    await waitFor(() => { expect(document.activeElement?.hasAttribute('data-home')).toBe(true) })
  })
})

it('takes no yes before the notes over it have come, and a no at any time', async () => {
  const said = 'The people in “customers” are let in by this version. That list is not open yet, so nobody may write it.'
  const people = { ...tableOf(allow('friends', { all: [asks('approve'), { field: '$input.friends', gte: 1 }] })), inputs: [{ name: 'friends', value: { count: { resource: 'customer', where: { field: 'user_id', eq: { ref: '$actor.id' } } } } }] }
  const held: (() => void)[] = []
  const inForce = collectionOf('/decisions', [], [rule()])
  const answers = (a: Asked) => (a.path === '/decisions' && a.query.get('limit') === '200' ? new Promise<Answer>((settle) => { held.push(() => { settle(inForce) }) }) : undefined)
  const { writes } = open(`/approval_requests/${REQUEST}`, { rule: rule(), versions: [version(THIRD, '2026-12-03T10:00:00Z', people), ...VERSIONS.slice(1)], requests: [ofRule()], answers })
  const yes = await screen.findByRole('button', { name: 'Approve' })
  await waitFor(() => { expect(held.length).toBeGreaterThan(0) })
  expect([yes.getAttribute('aria-disabled'), screen.getByRole('button', { name: 'Reject…' }).getAttribute('aria-disabled'), screen.queryByText(said)]).toEqual(['true', 'false', null])
  fireEvent.click(yes)
  expect(writes()).toEqual([])
  for (const settle of held) settle()
  await screen.findByText(said)
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).toBe('false') })
  fireEvent.click(yes)
  await waitFor(() => { expect(writes()).toHaveLength(1) })
})

it('says before a yes who may write a list of people that the version lets in, as the page of the version does', async () => {
  const people = { ...tableOf(allow('friends', { all: [asks('approve'), { field: '$input.friends', gte: 1 }] })), inputs: [{ name: 'friends', value: { count: { resource: 'customer', where: { field: 'user_id', eq: { ref: '$actor.id' } } } } }] }
  const versions = [version(THIRD, '2026-12-03T10:00:00Z', people), ...VERSIONS.slice(1)]
  const said = 'The people in “customers” are let in by this version. That list is not open yet, so nobody may write it.'
  open(`/approval_requests/${REQUEST}`, { rule: rule(), versions, requests: [ofRule()] })
  const note = await screen.findByText(said)
  const yes = await screen.findByRole('button', { name: 'Approve' })
  expect(note.compareDocumentPosition(yes) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  cleanup()
  open(`/decision_versions/${THIRD}`, { rule: rule(), versions })
  await screen.findByText(said)
})

it('says before a yes what the rules of the parts do once a record is decided, as the page of the version does', async () => {
  const edge = { name: 'quote_id', type: 'ref', required: true, options: { href: '/quotes', value: 'id' } }
  const parts = { resources: [...CATALOGUE.resources, { name: 'refund', fields: [{ name: 'quote_id', kind: 'ref', part: 'quote' }] }], operations: [...CATALOGUE.operations.map((one) => ({ op: one.name === 'approve' ? 'patch' : one.name, effect: 'write', ...one })), { id: 'create_refund', name: 'create', op: 'create', resource: 'refund', path: '/refunds', effect: 'write', input: ['quote_id'], fields: [edge] }] }
  const answers = ({ path, query }: Asked) => {
    if (path === '/catalogue.json' && query.get('view') === 'templates') {
      return { body: { resource: 'refund', templates: [], steps: [], parts: [{ edge: 'quote_id', whole: 'quote', states: ['approved'], changes_after: {} }] } }
    }
    const isAsked = (name: string) => [null, name].includes(query.get('resource'))
    return path === '/catalogue.json' ? { body: { resources: parts.resources.filter(({ name }) => isAsked(name)), operations: parts.operations.filter(({ resource }) => isAsked(resource)) } } : undefined
  }
  const said = '“Refunds” have a rule of their own, which is still to be chosen. It says whether they may be changed once their quote is approved.'
  open(`/approval_requests/${REQUEST}`, { rule: rule(), versions: VERSIONS, requests: [ofRule()], answers })
  const note = await screen.findByText(said)
  const yes = await screen.findByRole('button', { name: 'Approve' })
  expect(note.compareDocumentPosition(yes) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  cleanup()
  open(`/decision_versions/${THIRD}`, { rule: rule(), versions: VERSIONS, answers })
  await screen.findByText(said)
})

describe('the approvals', () => {
  it('are in three lists: what waits for the person, what they asked, and what is over or has their vote', async () => {
    const at = (n: number, more: object) => request({ id: uuid(20 + n), ...more })
    const requests = [at(1, {}), at(2, { created_by: ME, authors: [ME] }), at(3, { status: 'used' }), at(4, { expires_at: BEFORE }), at(5, {}), at(6, { authors: [BOB, ME] }), at(7, { operation: 'create_quote', record_id: undefined })]
    open('/approval_requests', { quote: quote(), requests, votes: [{ id: uuid(60), approval_request_id: uuid(25), verdict: 'approve', created_by: ME, created_at: NOW }] })
    const listed = async (name: string) => within(await screen.findByRole('list', { name })).getAllByRole('link').map((link) => Number(link.getAttribute('href')?.slice(-36, -28)) - 20)
    expect(await listed('Waiting for you')).toEqual([1, 7])
    expect(await listed('You asked')).toEqual([2])
    expect(await listed('Others asked, and you cannot approve it')).toEqual([6]) // (they wrote what it is about, and somebody else asked)
    expect(await listed('Done')).toEqual([4, 5, 3])
    await waitFor(() => { expect(main()).toContain('Approve quote “Q-15”?') })
    expect(main()).toContain('Create a new quote?')
  })

  it('say of a version of a rule which one it is and why it was made, and of a record what it is called', async () => {
    const requests = [ofRule({ id: uuid(21) }), ofRule({ id: uuid(22), input: { active_version_id: FIRST } }), request({ id: uuid(23) })]
    open('/approval_requests', { rule: rule({ name: 'quote' }), versions: VERSIONS, quote: quote(), requests })
    const items = within(await screen.findByRole('list', { name: 'Waiting for you' })).getAllByRole('listitem')
    await waitFor(() => { expect(items.map((item) => within(item).getByRole('link').textContent)).toEqual(['Put “Quote, version 3” in force?', 'Put “Quote, version 1” in force?', 'Approve quote “Q-15”?']) })
    expect(items[0]?.textContent).toContain('“Small discounts”')
    cleanup()
    open('/approval_requests', { quote: quote({ number: undefined }), requests: [request()] })
    expect(await screen.findByText(`Approve quote ${QUOTE.slice(0, 8)}?`)).toBeTruthy()
  })

  it.each<[string, Service]>([
    ['may not vote', { quote: quote(), requests: [request()], vote: {} }],
    ['may not read what it is about', { requests: [request()] }],
  ])('do not say that something waits for a person who %s', async (_, service) => {
    open('/approval_requests', service)
    expect(within(await screen.findByRole('list', { name: 'Others asked, and you cannot approve it' })).getAllByRole('link')).toHaveLength(1)
    expect(main()).toContain('Nothing waits for you.')
  })

  it('are where a vote is given, and no form of a vote stands beside them: it would show nothing of what it is about', async () => {
    for (const path of ['/approvals', '/approvals/new']) {
      open(path, { quote: quote(), requests: [request()] })
      expect(await screen.findByRole('list', { name: 'Waiting for you' })).toBeTruthy()
      expect(document.querySelectorAll('form')).toHaveLength(0)
      cleanup()
    }
  })

  /** What the menu says beside "Approvals". */
  const inMenu = () => within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: /^Approvals/ })
  const listed = (path: string) => (asked: readonly Asked[]) => asked.filter((a) => a.path === path && a.init.method === 'GET').length

  it('have their number in the menu, by the rule by which they are put in order, and it goes down with a vote', async () => {
    const [own, voted, wrote, gone, late, untold, unread] = [25, 26, 27, 28, 29, 30, 31].map(uuid)
    const requests = [
      request(),
      request({ id: uuid(24), record_id: undefined, operation: 'create_quote' }),
      request({ id: own, created_by: ME }),
      request({ id: voted }),
      request({ id: wrote, authors: [BOB, ME] }),
      request({ id: gone, record_id: uuid(70) }), // (they may not read it)
      request({ id: late, expires_at: BEFORE }),
      request({ id: untold, input: undefined, _controls: seesAll(`/approval_requests/${untold ?? ''}`, { writable: ['status'] }) }),
      request({ id: unread, status: 'used' }),
    ]
    const votes: Json[] = [{ id: uuid(60), approval_request_id: voted, verdict: 'approve', created_by: ME, created_at: NOW }]
    const service: Service = { quote: quote(), requests, votes, write: () => { votes.push({ id: uuid(61), approval_request_id: REQUEST, verdict: 'approve', created_by: ME, created_at: NOW }); return { status: 201, body: { id: uuid(61), _links: {} } } } }
    open('/approval_requests', service)
    const list = await screen.findByRole('list', { name: 'Waiting for you' })
    await waitFor(() => { expect(within(list).getAllByRole('listitem')).toHaveLength(2) })
    await waitFor(() => { expect([inMenu().textContent, inMenu().getAttribute('aria-label')]).toEqual(['Approvals 2', 'Approvals 2 wait for you']) })
    fireEvent.click(within(list).getAllByRole('link', { name: 'Approve quote “Q-15”?' })[0] ?? list)
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }))
    await waitFor(() => { expect([inMenu().textContent, inMenu().getAttribute('aria-label')]).toEqual(['Approvals 1', 'Approvals 1 waits for you']) })
  })

  it('have a new number after a vote on a phone too, where nothing draws the menu meanwhile', async () => {
    window.innerWidth = 390
    const votes: Json[] = []
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request(), request({ id: uuid(24) })], votes, write: () => { votes.push({ id: uuid(61), approval_request_id: REQUEST, verdict: 'approve', created_by: ME, created_at: NOW }); return { status: 201, body: { id: uuid(61), _links: {} } } } })
    const said = async (name: string) => {
      fireEvent.click(screen.getByRole('button', { name: 'Open or close the menu' }))
      expect(await screen.findByRole('link', { name })).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: 'Close the menu' }))
      await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    }
    await screen.findByRole('button', { name: 'Approve' })
    await said('Approvals 2 wait for you')
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await screen.findByText('You approved it.')
    await said('Approvals 1 waits for you')
  })

  it('have no number while a list they are about cannot be read, and theirs when it can again', async () => {
    let isDown = true
    const answers = ({ path, query }: Asked) => (isDown && path === '/quotes' && query.has('id_in') ? problemOf(503, 'Service Unavailable', 'no', 'unavailable') : undefined)
    const { asked } = open('/customers', { quote: quote(), requests: [request(), request({ id: uuid(24), record_id: uuid(70) })], answers })
    await waitFor(() => { expect(asked.some(({ path, query }) => path === '/quotes' && query.has('id_in'))).toBe(true) })
    await new Promise((settle) => { setTimeout(settle, 20) })
    expect(inMenu().getAttribute('aria-label')).toBeNull()
    isDown = false
    fireEvent.click(inMenu())
    await waitFor(() => { expect(inMenu().getAttribute('aria-label')).toBe('Approvals 1 waits for you') }) // (the other is about a record they may not read)
  })

  it('are counted to twenty, by pages and no further, and once for the pages of a minute', async () => {
    const all = Array.from({ length: 60 }, (_, i) => request({ id: uuid(200 + i) }))
    const page = (from: number) => ({ answers: ({ path, query }: Asked) => (path === '/approval_requests' && query.get('limit') === '50' ? collectionOf('/approval_requests', [], all.slice(from, from + 50), '/approval_requests?cursor=2') : undefined) })
    const { asked } = open('/quotes', { quote: quote(), ...page(0) })
    await waitFor(() => { expect([inMenu().textContent, inMenu().getAttribute('aria-label')]).toEqual(['Approvals 20+', 'Approvals 20+ wait for you']) })
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Customers' }))
    await screen.findByRole('heading', { level: 1, name: 'Customers' })
    expect([listed('/approval_requests')(asked), listed('/approvals')(asked)]).toEqual([1, 1])
  })

  it('have no number when none waits, when this person may not vote, and when it cannot be read', async () => {
    for (const [service, ofVotes] of [
      [{}, 0],
      [{ quote: quote(), requests: [request()], vote: {} }, 1],
      [{ quote: quote(), requests: [request()], answers: ({ path }: Asked) => (path === '/approvals' ? problemOf(403, 'Forbidden', 'no') : undefined) }, 1],
      [{ answers: ({ path }: Asked) => (path === '/approval_requests' ? problemOf(503, 'Service Unavailable', 'no', 'unavailable') : undefined) }, 0],
    ] as const satisfies readonly (readonly [Service, number])[]) {
      const { asked } = open('/quotes', service)
      await waitFor(() => { expect([listed('/approval_requests')(asked), listed('/approvals')(asked)]).toEqual([1, ofVotes]) })
      await new Promise((settle) => { setTimeout(settle, 20) })
      expect([inMenu().textContent, inMenu().getAttribute('aria-label')]).toEqual(['Approvals', null])
      cleanup()
    }
  })

  it('say so when there are none', async () => {
    open('/approval_requests', {})
    expect(await screen.findByRole('heading', { name: 'Nobody has asked for an approval yet' })).toBeTruthy()
  })
})

describe('a refusal', () => {
  const refused = async (more: object, held: Service = { rule: rule() }) => {
    open(`/quotes/${QUOTE}`, { ...held, quote: quote({ _controls: { approve: { method: 'POST', href: `/quotes/${QUOTE}/approve`, headers: { 'If-Match': '"7"' } } } }), write: () => ({ status: 403, body: { status: 403, title: 'Forbidden', code: 'forbidden', decision: 'quote', ...more } }) })
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }))
    return screen.findByRole('alertdialog')
  }

  it('leads to its row, when the person may read the rules', async () => {
    const box = await refused({ row: 'discount-over' })
    expect(box.textContent).toContain('The rule that says so: Discount over')
    expect((await within(box).findByRole('link', { name: 'Read the rule' })).getAttribute('href')).toBe(`/app/decisions/${RULE}#row-discount-over`)
    cleanup()
    const none = await refused({ row: 'discount-over' }, {})
    await waitFor(() => { expect(none.textContent).toContain('Discount over') })
    expect(within(none).queryByRole('link')).toBeNull()
  })

  it('has its row in sight on the page of the rule, once the rows have come', async () => {
    const seen: string[] = []
    Element.prototype.scrollIntoView = function (this: Element) { if (this.id !== '') seen.push(this.id) } // (and the entry of the menu)
    open(`/decisions/${RULE}#row-staff-approves`, { rule: rule(), versions: VERSIONS })
    await tableNow()
    expect(seen).toEqual(['row-staff-approves'])
    cleanup()
    open(`/decisions/${RULE}#%`, { rule: rule(), versions: VERSIONS })
    await tableNow()
    expect(seen).toHaveLength(1)
  })

  it('that no row decided says that no rule allows it, and one that others can lift says so', async () => {
    expect((await refused({ row: 'default' })).textContent).toContain('The rules do not let you approve this quote now. If you need it, ask whoever runs the app.')
    cleanup()
    expect((await refused({ row: 'discount-over', approvable: true })).textContent).toContain('It can be done once others have approved it.')
  })

  it('of a step that asks for something names the step as its button does', async () => {
    const send = { send_to_customer: { method: 'POST', href: `/quotes/${QUOTE}/send`, type: 'application/json', headers: { 'If-Match': '"7"' }, fields: [{ name: 'note', type: 'string' }] } }
    open(`/quotes/${QUOTE}`, { rule: rule(), quote: quote({ _controls: send }), write: () => ({ status: 403, body: { status: 403, title: 'Forbidden', code: 'forbidden', decision: 'quote', row: 'default' } }) })
    fireEvent.click(await screen.findByRole('button', { name: 'Send to customer…' }))
    const box = await screen.findByRole('dialog')
    fireEvent.change(within(box).getByLabelText(/Note/), { target: { value: 'Hello' } })
    await agree(/^Send to customer/, 'dialog')
    await waitFor(() => { expect(box.textContent).toContain('The rules do not let you do “Send to customer” on this quote now. If you need it, ask whoever runs the app.') })
  })

  it('of several steps says once whom to ask, and leads whoever may read the rule to it', async () => {
    const kept = (name: string) => ({ name, sets: 'status', decision: 'quote', row: 'default' })
    open(`/quotes/${QUOTE}`, { rule: rule(), quote: quote({ _refused: [kept('approve'), kept('sync_api'), kept('API')] }) })
    const note = await screen.findByRole('note')
    await waitFor(() => { expect(within(note).getAllByRole('link', { name: 'Read the rule' }).map((link) => link.getAttribute('href'))).toEqual(Array.from({ length: 3 }, () => `/app/decisions/${RULE}`)) })
    expect(within(note).getAllByRole('listitem').map((item) => item.textContent.replace(' Read the rule', ''))).toEqual([
      'The rules do not let you approve this quote now.', 'The rules do not let you do “Sync API” on this quote now.', 'The rules do not let you do “API” on this quote now.',
    ])
    expect(note.textContent).toMatch(/If you need it, ask whoever runs the app\.$/)
  })
})

describe('a hostile text', () => {
  const EVIL = '<img src=x onerror=alert(1)>\u202Egnp.exe'
  const evil = tableOf(deny(EVIL, { all: [asks('approve'), { field: EVIL, eq: EVIL }] }), allow('javascript:alert(1)', { [EVIL]: EVIL }))
  const nothingRuns = () => {
    expect(document.querySelectorAll('img, script, iframe')).toHaveLength(0)
    for (const link of document.querySelectorAll('a[href]')) expect(link.getAttribute('href')).toMatch(/^(\/app[/?#]|#|\/app$|https:\/\/github\.com\/agentum-cloud\/z0\/blob\/v0\.9\.0\/docs\/ui\.md#how-a-rule-is-changed$)/)
  }

  it('in a rule, its rows and its reasons is text, and stands alone', async () => {
    const texts = { title: EVIL, description: EVIL }
    open(`/decisions/${RULE}`, { rule: rule(texts), versions: [version(SECOND, NOW, evil, { reason: EVIL, warnings: [{ field: '/rows/0/when', detail: EVIL }] })] })
    await tableNow()
    expect(main()).toContain('<img src=x onerror=alert(1)>')
    for (const node of document.querySelectorAll('main *, [data-home] *')) {
      const own = [...node.childNodes].filter((child) => child.nodeType === Node.TEXT_NODE).map((child) => child.textContent).join('')
      if (own.includes('\u202E')) expect(node.closest('bdi'), own).not.toBeNull() // (a mark that turns the direction does not reach what stands beside it)
    }
    nothingRuns()
  })

  it('in a request, its values and its votes is text, and its record leads nowhere outside the app', async () => {
    const texts = { resource: 'quote', input: { [EVIL]: EVIL, discount_pct: EVIL } }
    open(`/approval_requests/${REQUEST}`, { quote: quote({ number: EVIL }), requests: [request(texts)], votes: [{ id: uuid(50), approval_request_id: REQUEST, verdict: 'reject', reason: EVIL, created_at: NOW, created_by: BOB }] })
    await heading(/onerror/)
    await waitFor(() => { expect(document.querySelectorAll('dl').length).toBeGreaterThan(1) })
    expect(main().split('<img src=x onerror=alert(1)>').length).toBeGreaterThan(4)
    nothingRuns()
    cleanup()
    open(`/approval_requests/${REQUEST}`, { requests: [request({ resource: '//evil.example/x', operation: 'javascript:alert(1)', record_id: '../../evil' })] })
    await heading(/evil/)
    nothingRuns()
  })
})

describe('the same approval title as on the version page', () => {
  it.each([
    [{ name: 'who-may-use-quotes' }, 'Requests'],
    [{ title: 'my-title' }, 'my-title'],
    [{ resource: undefined, name: 'price-list' }, 'Price list'],
  ])('uses the parent fields %j and the requested version', async (fields, title) => {
    const service = { rule: rule(fields), versions: VERSIONS, requests: [ofRule({ input: { active_version_id: FIRST } })] }
    open('/approval_requests', service, false, CALLED)
    const question = `Put “${title}, version 1” in force?`
    await screen.findByRole('link', { name: question })
    cleanup()
    open(`/approval_requests/${REQUEST}`, service, false, CALLED)
    await heading(question)
    cleanup()
    open(`/decision_versions/${FIRST}`, service, false, CALLED)
    await heading(`${title}, version 1`)
  })

  it('keeps the generic question for a hidden parent even when the version is visible', async () => {
    open('/approval_requests', { versions: VERSIONS, requests: [ofRule()] })
    const group = await screen.findByRole('list', { name: 'Others asked, and you cannot approve it' })
    expect(group.textContent).toContain('Put a version of a rule in force?')
    expect(group.textContent).not.toContain('Small discounts')
  })

  it('names the visible parent without guessing the missing version', async () => {
    const parent = rule({ name: 'who-may-use-quotes' })
    const service = { rule: parent, requests: [ofRule()], versions: VERSIONS.slice(1) }
    open('/approval_requests', service, false, CALLED)
    const question = 'Put a version of “Requests” in force?'
    await screen.findByRole('link', { name: question })
    cleanup()
    open(`/approval_requests/${REQUEST}`, service, false, CALLED)
    await heading(question)
  })
})

it.each([
  ['masked', { id: RULE, version: 7 }],
  ['deleted', rule({ deleted_at: NOW })],
])('keeps a %s parent out of approval titles', async (_, parent) => {
  const service = { rule: parent, requests: [ofRule()], versions: VERSIONS }
  const question = 'Put a version of a rule in force?'
  open('/approval_requests', service, false, CALLED)
  await screen.findByRole('list', { name: 'Others asked, and you cannot approve it' })
  expect(main()).toContain(question)
  expect(main()).not.toContain('Small discounts')
  cleanup()
  open(`/approval_requests/${REQUEST}`, service, false, CALLED)
  await heading(question)
})

describe('editing one result of a FIRST table', () => {
  const expression = {
    contract: 'expression.v1',
    context: 'decision.first.number',
    revision: '1',
    operators: ['+', '-', '*', '/', 'min', 'max', 'round'],
    scale: 12,
    maxLength: 1003,
  }
  const result = { hit: 'FIRST', outputs: [{ name: 'price', type: 'decimal' }], rows: [{ key: 'amount', then: { price: { '+': [1, 2] } } }] }
  const make = { create: post('/decision_versions') }
  const source = (revision: string) =>
    rule({ resource: undefined, _controls: { evaluate: post(`/decisions/${RULE}/evaluate`, { expression: { ...expression, revision } }) } })
  const versions = [version(SECOND, NOW, result)]
  it('is saved with the reason that somebody typed, and with none where nobody typed one', async () => {
    for (const reason of ['', 'The new price list']) {
      const { writes } = open(`/decisions/${RULE}`, { versions, rule: source('1'), answers: (a) => (a.path === '/decision_versions' && a.init.method === 'GET' ? collectionOf(a.path, [], versions, undefined, make) : undefined) })
      fireEvent.change(await screen.findByRole('textbox', { name: 'Number 2' }), { target: { value: '3' } })
      await screen.findByText('4', { selector: 'output' })
      fireEvent.click(screen.getByRole('button', { name: 'Apply to draft' }))
      fireEvent.change(await screen.findByLabelText('What did you change, and why?'), { target: { value: reason } })
      fireEvent.click(screen.getByRole('button', { name: 'Save new version' }))
      await waitFor(() => { expect(writes()).toHaveLength(1) })
      expect(writes()[0]?.body['reason']).toBe(reason === '' ? undefined : reason)
      cleanup()
    }
  })
  it('does not save a local edit when the capability is gone', async () => {
    let revision = '1'
    const { writes } = open(`/decisions/${RULE}`, {
      versions,
      rule: source('1'),
      answers: (a) => {
        if (a.path === '/decision_versions') return collectionOf(a.path, [], versions, undefined, make)
        if (a.path === `/decisions/${RULE}`) return { body: { _links: {}, ...source(revision) } }
        return undefined
      },
    })
    const quick = await screen.findByRole('textbox', { name: 'Number 2' })
    fireEvent.change(quick, { target: { value: '3' } })
    await screen.findByText('4', { selector: 'output' })
    fireEvent.click(screen.getByRole('button', { name: 'Apply to draft' }))
    expect(writes()).toHaveLength(0)
    revision = '2'
    fireEvent.click(screen.getByRole('button', { name: 'Save new version' }))
    await screen.findByText(/supported formulas have changed/)
    expect(writes()).toHaveLength(0)
  })
  it.each([
    { ...result, outputs: [{ ...result.outputs[0], precision: 8 }] },
    { ...result, rows: [...result.rows, { key: 'future', then: { price: { future: [1, 2] } }, mask: ['price'] }] },
  ])('leaves an unrecognized or masked result untouched even with a create control', async (table) => {
    const future = [version(SECOND, NOW, table)]
    const { writes } = open(`/decisions/${RULE}`, {
      versions: future,
      rule: source('1'),
      answers: (a) => (a.path === '/decision_versions' ? collectionOf(a.path, [], future, undefined, make) : undefined),
    })
    await screen.findByText(/Read only. Editing needs/)
    expect(screen.queryByRole('button', { name: 'Edit formula' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Save new version' })).toBeNull()
    expect(writes()).toHaveLength(0)
  })
  it.each([
    ['decimal', '-1e998', '-1e999'],
    ['decimal', '-1e-997', '-1e-999'],
    ['int', '9007199254740993', '9007199254740993.0'],
  ])('checks the saved %s spelling before accepting %s or %s', async (type, good, bad) => {
    const priced = [version(SECOND, NOW, { ...result, outputs: [{ name: 'price', type }] })]
    open(`/decisions/${RULE}`, {
      versions: priced,
      rule: source('1'),
      answers: (a) => (a.path === '/decision_versions' ? collectionOf(a.path, [], priced, undefined, make) : undefined),
    })
    const quick = await screen.findByRole('textbox', { name: 'Number 1' })
    fireEvent.change(quick, { target: { value: bad } })
    const apply = screen.getByRole('button', { name: 'Apply to draft' })
    expect(apply.hasAttribute('disabled')).toBe(true)
    expect(screen.queryByRole('button', { name: 'Save new version' })).toBeNull()
    fireEvent.change(quick, { target: { value: good } })
    expect(apply.hasAttribute('disabled')).toBe(false)
    fireEvent.click(apply)
    expect(screen.getByRole('button', { name: 'Save new version' }).hasAttribute('disabled')).toBe(false)
  })
  it('uses the shared names, samples and signs with the operators of the numeric table', async () => {
    const priced = { ...result, inputs: [{ name: 'units', type: 'int' }], rows: [{ key: 'amount', then: { price: { '*': [{ ref: '$input.units' }, 3] } } }] }
    open(`/decisions/${RULE}`, { versions: [version(SECOND, NOW, priced)], rule: source('1'), answers: a => a.path === '/decision_versions' ? collectionOf(a.path, [], [version(SECOND, NOW, priced)], undefined, make) : undefined })
    fireEvent.click(await screen.findByRole('button', { name: 'Edit formula' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByLabelText<HTMLTextAreaElement>('Formula').value).toBe('[Units] × 3')
    expect(dialog.getByLabelText('Units · whole number')).toBeTruthy()
    expect(dialog.getByRole('heading', { name: 'Table inputs' })).toBeTruthy()
    const preview = dialog.getByRole('status')
    expect(preview.textContent).toContain('missing_input')
    expect(preview.classList.contains('text-lg')).toBe(false)
    fireEvent.change(dialog.getByLabelText('Units · whole number'), { target: { value: '4' } })
    expect(preview.textContent).toBe('12')
    expect(preview.classList.contains('text-lg')).toBe(true)
    expect(dialog.queryByRole('button', { name: 'Insert abs' })).toBeNull()
    expect(dialog.getByRole('button', { name: 'Insert round' })).toBeTruthy()
  })
  it('keeps focus on the result picker for consecutive changes, with fresh samples', async () => {
    const many = { ...result, inputs: [{ name: 'n', type: 'int' }], rows: ['a', 'b', 'c'].map((key, n) => ({ key, then: { price: n } })) }
    open(`/decision_versions/${SECOND}`, { versions: [version(SECOND, NOW, many)], rule: source('1') })
    const picker = () => screen.getByRole('combobox', { name: 'Result cell' })
    const input = () => screen.getByRole('textbox', { name: 'N · whole number' })
    await screen.findByRole('combobox', { name: 'Result cell' })
    expect(document.activeElement).not.toBe(picker())
    fireEvent.change(input(), { target: { value: '42' } })
    picker().focus()
    for (const index of [1, 2]) {
      fireEvent.change(picker(), { target: { value: `/table/rows/${String(index)}/then/price` } })
      expect(document.activeElement).toBe(picker())
      expect((input() as HTMLInputElement).value).toBe('')
      expect(screen.getByText(String(index), { selector: 'output' })).toBeTruthy()
    }
  })
  it.each(['masked version', 'denied read', 'denied trial'])('discards samples and rereads the saved table after a %s', async (change) => {
    const priced = {
      ...result,
      inputs: [{ name: 'units', type: 'int' }],
      rows: [{ key: 'amount', then: { price: { '+': [{ ref: '$input.units' }, 773] } } }],
    }
    let revoked = false
    let afterLoss = 0
    const path = `/decision_versions/${SECOND}`
    const { writes } = open(change === 'denied trial' ? `/decisions/${RULE}` : path, {
      versions: [version(SECOND, NOW, priced)],
      rule: source('1'),
      answers: (a) => {
        if (a.path === `/decisions/${RULE}/evaluate`) {
          revoked = true
          return problemOf(403, 'Forbidden', 'no', 'forbidden')
        }
        if (revoked && a.path === path) {
          afterLoss++
          if (change === 'denied read') return problemOf(403, 'Forbidden', 'no', 'forbidden')
          return { body: { _links: {}, id: SECOND, decision_id: RULE, version: 1 } }
        }
        if (revoked && a.path === '/decision_versions') {
          afterLoss++
          return collectionOf(a.path, [], [])
        }
        return undefined
      },
    })
    const input = await screen.findByRole('textbox', { name: 'Units · whole number' })
    fireEvent.change(input, { target: { value: '89' } })
    await screen.findByText('862', { selector: 'output' })
    revoked = change !== 'denied trial'
    fireEvent.click(screen.getByRole('button', { name: 'Try saved table' }))
    await screen.findByText(/supported formulas have changed/)
    await waitFor(() => { expect(afterLoss).toBeGreaterThan(change === 'denied trial' ? 0 : 1) })
    expect(screen.queryByRole('button', { name: 'Try saved table' })).toBeNull()
    expect(input.isConnected).toBe(false)
    expect(main()).not.toMatch(/773|862|\$input\.units|Units · whole number/)
    expect(writes()).toHaveLength(change === 'denied trial' ? 1 : 0)
  })
  it.each([
    { status: 412, code: 'precondition_failed', detail: 'Version conflict.' },
    { status: 401, code: 'unauthorized', detail: 'Expired session.' },
  ])('keeps the $status explanation after discarding a rejected save and its field errors', async ({ status, code, detail }) => {
    const path = '/decision_versions'
    const { writes } = open(`${path}/${SECOND}`, {
      rule: source('1'),
      versions,
      answers: (a) => (a.path === path && a.init.method === 'GET' ? collectionOf(path, [], versions, undefined, make) : undefined),
      write: () => ({ status, body: { code, detail, errors: [{ field: '/table/hidden', code: 'invalid', detail: 'Old field error' }] } }),
    })
    const quick = await screen.findByRole('textbox', { name: 'Number 1' })
    fireEvent.change(quick, { target: { value: '92761' } })
    fireEvent.click(screen.getByRole('button', { name: 'Apply to draft' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save new version' }))
    await screen.findByText(/supported formulas have changed/)
    await screen.findByText(`Status ${String(status)}`)
    expect(screen.getByText(detail)).toBeTruthy()
    if (status === 401) expect(screen.getByText(/Your session has ended/)).toBeTruthy()
    expect(quick.isConnected).toBe(false)
    expect(main()).not.toMatch(/92761|Old field error|\/table\/hidden/)
    expect(screen.queryByRole('button', { name: 'Save new version' })).toBeNull()
    expect(writes()).toHaveLength(1)
  })
  it('has no save or edit for someone who can only try the table', async () => {
    open(`/decision_versions/${SECOND}`, { versions, rule: source('1') })
    await screen.findByRole('button', { name: 'Try saved table' })
    expect(screen.queryByRole('button', { name: 'Edit formula' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Save new version' })).toBeNull()
  })
})
