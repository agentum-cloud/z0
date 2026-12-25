// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// The rules, their versions and the approvals, in the whole app, against a service that holds one rule, one quote and the requests of a test. The way of two
// people through a real app is e2e/rules.spec.ts; here is every way a request can stand, and what a hostile text does in each place.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'

type Json = Readonly<Record<string, unknown>>

const uuid = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`
const [ME, BOB, RULE, QUOTE, REQUEST] = [uuid(1), uuid(2), uuid(3), uuid(4), uuid(5)]
const [FIRST, SECOND, THIRD] = [uuid(11), uuid(12), uuid(13)]
const [NOW, LATER, BEFORE] = [new Date().toISOString(), new Date(Date.now() + 86_400_000).toISOString(), new Date(Date.now() - 1000).toISOString()]

const config: UIConfig = {
  ...golden,
  user: { ...golden.user, id: ME },
  menus: [
    { group: '', system: false, links: [{ path: '/quotes', label: 'Quotes', one: 'quote' }] },
    { group: '', system: true, links: [{ path: '/approval_requests', label: 'Approvals', one: 'request for approval' }, { path: '/decisions', label: 'Rules', one: 'rule' }, { path: '/users', label: 'Users', one: 'user' }] },
  ],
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
const QUOTE_FIELDS = [{ name: 'number', type: 'string', title: true }, { name: 'status', type: 'string', options: ['submitted', 'approved'] }, { name: 'discount_pct', type: 'int' }, { name: 'code', type: 'string', writeOnly: true }]
const quote = (more: object = {}) => ({ id: QUOTE, version: 7, number: 'Q-15', status: 'submitted', discount_pct: 15, created_at: NOW, created_by: BOB, _fields: QUOTE_FIELDS, _controls: {}, ...more })
const request = (more: object = {}) => ({ id: REQUEST, version: 1, operation: 'approve_quote', resource: 'quote', record_id: QUOTE, record_version: 7, input: {}, authors: [BOB], expires_at: LATER, status: 'open', created_at: NOW, created_by: BOB, _controls: {}, ...more })
const ofRule = (more: object = {}) => request({ operation: 'activate_decision', resource: 'decision', record_id: RULE, input: { active_version_id: THIRD }, ...more })

const CATALOGUE = {
  resources: [{ name: 'quote' }, { name: 'decision' }, { name: 'user', actor: true }],
  operations: [
    { id: 'list_quotes', name: 'list', resource: 'quote', path: '/quotes' },
    { id: 'create_quote', name: 'create', resource: 'quote', path: '/quotes', fields: QUOTE_FIELDS },
    { id: 'approve_quote', name: 'approve', resource: 'quote', path: '/quotes/{id}/approve', sets: 'status', to: 'approved', fields: [{ name: 'code', type: 'string', writeOnly: true }, { name: 'discount_pct', type: 'int' }] },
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
  readonly answers?: (asked: Asked) => Answer | undefined
  readonly write?: (asked: Asked) => Answer
}

/** Opens a page of the app over a service that holds these records. A record it is not given is one this person may not read. */
function open(path: string, { rule: aRule, versions = [], quote: aQuote, requests = [], votes = [], vote = mayVote, ask = {}, answers, write = () => ({ status: 201, body: { id: uuid(99), _links: {} } }) }: Service) {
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
        return collectionOf('/users', [{ name: 'name', type: 'string', title: true }], [{ id: BOB, name: 'Bob' }])
      case '/quotes':
        return collectionOf('/quotes', QUOTE_FIELDS, aQuote === undefined ? [] : [{ id: QUOTE, number: aQuote['number'] }])
      case '/decisions':
        return collectionOf('/decisions', [{ name: 'name', type: 'string', title: true }], aRule === undefined ? [] : [{ id: RULE, name: aRule['name'] }])
      case '/decision_versions':
        return collectionOf('/decision_versions', [], versions)
      case '/approvals':
        return collectionOf('/approvals', VOTE_FIELDS, votes, undefined, vote)
      case '/approval_requests': {
        const wanted = (a.query.get('status') ?? a.query.get('status_in') ?? '').split(',')
        return collectionOf('/approval_requests', [], requests.filter((one) => wanted.includes(String(one['status']))), undefined, ask)
      }
      default:
        return problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  render(<App config={config} transport={transport} />)
  return { asked, writes: () => asked.filter(({ init }) => init.method !== 'GET').map(({ path: to, init: { body, headers } }) => ({ path: to, body: JSON.parse(typeof body === 'string' ? body : '{}') as Json, headers: new Headers(headers) })) }
}

const heading = (name: string | RegExp) => screen.findByRole('heading', { level: 1, name })
const part = async (title: string) => (await screen.findByRole('heading', { level: 2, name: title })).closest<HTMLElement>('[data-slot="card"], section') ?? document.body
const names = (within_: HTMLElement) => within(within_).getAllByRole('term').map((term) => term.textContent)
const main = () => document.querySelector('[data-home]')?.textContent ?? ''
const agree = async (name: string | RegExp, role = 'alertdialog') => {
  const box = await screen.findByRole(role)
  const yes = within(box).getByRole('button', { name })
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).not.toBe('true') }, { timeout: 3000 })
  fireEvent.click(yes)
}

describe('the rules', () => {
  it('are by what they are of and in the order of their names, the tables of values apart, and one with no version in force says what that means', async () => {
    const rules = [rule({ id: uuid(31), resource: 'vendor_bill', description: 'Who pays' }), rule({ id: uuid(32) }), rule({ id: uuid(33), resource: 'contract', active_version_id: undefined }), rule({ id: uuid(34), resource: undefined, name: 'approval-limits' })]
    open('/decisions', { answers: (a) => (a.path === '/decisions' ? collectionOf('/decisions', [], rules) : undefined) })
    const listed = async (name: string) => within(await screen.findByRole('list', { name })).getAllByRole('listitem').map((item) => item.textContent)
    expect(await listed('Who may do what')).toEqual(['ContractNo version is in force, so everything is refused.', 'Quote', 'Vendor billWho pays'])
    expect(await listed('Tables of values')).toEqual(['Approval limits'])
  })
})

describe('a rule', () => {
  it('says in sentences what it refuses, then what it allows, and that everything else is refused', async () => {
    open(`/decisions/${RULE}`, { rule: rule(), versions: VERSIONS })
    await heading('Quote')
    const [refused, allowed] = [await part('Refused when'), await part('Allowed when')]
    expect(names(refused)).toEqual(['Discount over'])
    expect(refused.textContent).toContain('somebody asks to approve a quote whose discount pct is above 10')
    expect(names(allowed)).toEqual(['Staff reads', 'Staff approves'])
    expect(refused.compareDocumentPosition(allowed) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(main()).toContain('Everything else is refused.')
    await waitFor(() => { expect(main()).toContain('the version in force was written by Bob') })
  })

  it('shows a part it has no words for as it is written, beside the words of the rest', async () => {
    const odd = tableOf(deny('odd', { all: [asks('approve'), { field: 'discount_pct', sounds_like: 'ten' }] }), reads)
    open(`/decisions/${RULE}`, { rule: rule(), versions: [version(SECOND, NOW, odd)] })
    expect((await part('Refused when')).textContent).toContain('{"field":"discount_pct","sounds_like":"ten"}')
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
    await part('Allowed when')
    expect(screen.queryByRole('button', { name: /Activate/ })).toBeNull()
  })

  it.each([
    ['the version in force may not be read', rule(), [], 'You may not read the version that is in force.'],
    ['no version is in force', rule({ active_version_id: undefined }), [], 'No version is in force, so everything is refused.'],
    ['a table of values has none in force', rule({ active_version_id: undefined, resource: undefined }), [], 'No version is in force, so it gives no value.'],
  ])('says so when %s', async (_, one, versions, text) => {
    open(`/decisions/${RULE}`, { rule: one, versions })
    expect(await screen.findByText(text)).toBeTruthy()
  })
})

describe('a version', () => {
  it('says what it would change, row by row: what is changed, new and gone, and how many stay', async () => {
    open(`/decision_versions/${THIRD}`, { rule: rule(), versions: VERSIONS })
    await heading('Quote, version 3')
    const change = await part('What changes')
    await waitFor(() => { expect(names(change)).toEqual(['Discount overchanged', 'Staff readstaken away', 'No botsnew']) })
    const [changed, gone, added] = within(change).getAllByRole('definition').map((one) => one.textContent)
    expect(changed).toMatch(/^NowRefused when.*is above 10.*AfterRefused when.*is above 15/)
    expect(gone).toMatch(/^NowAllowed when.*AfterThere is no such line any more\.$/)
    expect(added).toMatch(/^NowThere is no such line\.AfterRefused when.*an AI asks to approve a quote$/)
    expect(change.textContent).toContain('1 other line stays as it is.')
  })

  it('is put in force after the difference was shown, with the version of the rule that was read', async () => {
    const { writes } = open(`/decision_versions/${THIRD}`, { rule: rule({ _controls: { activate } }), versions: VERSIONS, write: () => ({ body: { ...rule({ version: 8, active_version_id: THIRD }), _links: { self: { href: `/decisions/${RULE}` } }, _fields: [] } }) })
    fireEvent.click(await screen.findByRole('button', { name: 'Put in force…' }))
    const box = await screen.findByRole('alertdialog')
    expect(box.textContent).toContain('Put “Quote, version 3” in force?')
    await waitFor(() => { expect(box.textContent).toContain('is above 15') })
    await agree('Put in force')
    expect((await screen.findByText('Quote, version 3 is in force')).textContent).toBeTruthy()
    expect(writes().map(({ path, body, headers }) => [path, body, headers.get('If-Match')])).toEqual([[`/decisions/${RULE}/activate`, { active_version_id: THIRD }, '"7"']])
  })

  it('that is older than the one in force is gone back to', async () => {
    open(`/decision_versions/${FIRST}`, { rule: rule({ _controls: { activate } }), versions: VERSIONS })
    fireEvent.click(await screen.findByRole('button', { name: 'Go back to this…' }))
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
    fireEvent.click(await screen.findByRole('button', { name: 'Ask for approval: Approve' }))
    expect(await screen.findByText('You have asked for approval')).toBeTruthy()
    const [sent] = writes()
    expect(sent?.path).toBe('/approval_requests')
    expect(sent?.body).toEqual({ operation: 'approve_quote', record_id: QUOTE, input: {}, expires_at: expect.any(String) as string })
    const days = (Date.parse(String(sent?.body['expires_at'])) - Date.now()) / 86_400_000
    expect(days).toBeGreaterThan(6.9)
    expect(days).toBeLessThanOrEqual(7)
  })

  it('asks for what the action takes, and sends it inside the request; a fault in it is at its field', async () => {
    const fields = [{ name: 'note', type: 'string', required: true }]
    const fault = { status: 422, body: { status: 422, title: 'Unprocessable', code: 'validation_failed', errors: [{ field: '/input/note', code: 'too_long', detail: 'too long' }] } }
    const { writes } = open(`/quotes/${QUOTE}`, { quote: quote({ _approvable: [{ ...waiting[0], fields }] }), ask: mayAsk, write: () => fault })
    fireEvent.click(await screen.findByRole('button', { name: 'Ask for approval: Approve…' }))
    const box = await screen.findByRole('dialog')
    const note = within(box).getByLabelText(/Note/)
    fireEvent.change(note, { target: { value: 'as we said' } })
    await agree('Ask for approval', 'dialog')
    await waitFor(() => { expect(note.getAttribute('aria-invalid')).toBe('true') })
    expect(writes()[0]?.body['input']).toEqual({ note: 'as we said' })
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
    expect(asked.some(({ path }) => path === '/approval_requests')).toBe(false)
  })
})

describe('a request', () => {
  it('says what will be done, to which record, with which values, who asked and until when; a hidden value is a new one, not shown', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [request({ input: { discount_pct: 20, code: true } })] })
    await heading('Approve quote Q-15?')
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
    expect(yes.parentElement?.className).toContain('sticky')
    expect(within(yes.parentElement ?? document.body).getAllByRole('button').map((one) => one.textContent)).toEqual(['Approve', 'Reject…'])
    fireEvent.click(yes)
    expect(await screen.findByText('You approved it: Approve quote Q-15')).toBeTruthy()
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
    const change = await part('What changes')
    await waitFor(() => { expect(change.textContent).toContain('is above 15') })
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
    expect(await screen.findByText('You made or changed this quote. Where the rule wants the yes of somebody who did not, your vote does not count.')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Approve' })).toBeTruthy()
  })

  it('can be taken back by whoever asked, and leads them to where it is done', async () => {
    open(`/approval_requests/${REQUEST}`, { quote: quote(), requests: [mine({ _controls: { cancel: post(`/approval_requests/${REQUEST}/cancel`) } })], write: () => ({ body: { ...mine({ version: 2, status: 'cancelled' }), _links: { self: { href: `/approval_requests/${REQUEST}` } } } }) })
    expect((await screen.findByRole('link', { name: 'Go to where it is done' })).getAttribute('href')).toBe(`/app/quotes/${QUOTE}`)
    fireEvent.click(screen.getByRole('button', { name: 'Take the request back…' }))
    await agree('Take the request back')
    expect(await screen.findByText('The request was taken back.')).toBeTruthy()
  })
})

describe('the approvals', () => {
  it('are in three lists: what waits for the person, what they asked, and what is over or has their vote', async () => {
    const at = (n: number, more: object) => request({ id: uuid(20 + n), ...more })
    const requests = [at(1, {}), at(2, { created_by: ME, authors: [ME] }), at(3, { status: 'used' }), at(4, { expires_at: BEFORE }), at(5, {}), at(6, { authors: [BOB, ME] }), at(7, { operation: 'create_quote', record_id: undefined })]
    open('/approval_requests', { quote: quote(), requests, votes: [{ id: uuid(60), approval_request_id: uuid(25), verdict: 'approve', created_by: ME, created_at: NOW }] })
    const listed = async (name: string) => within(await screen.findByRole('list', { name })).getAllByRole('link').map((link) => Number(link.getAttribute('href')?.slice(-2)) - 20)
    expect(await listed('Waiting for you')).toEqual([1, 7])
    expect(await listed('You asked')).toEqual([2, 6])
    expect(await listed('Done')).toEqual([4, 5, 3])
    await waitFor(() => { expect(main()).toContain('Approve quote Q-15?') })
    expect(main()).toContain('Create a new quote?')
  })

  it.each<[string, Service]>([
    ['may not vote', { quote: quote(), requests: [request()], vote: {} }],
    ['may not read what it is about', { requests: [request()] }],
  ])('do not say that something waits for a person who %s', async (_, service) => {
    open('/approval_requests', service)
    expect(within(await screen.findByRole('list', { name: 'Others asked, and you cannot approve it' })).getAllByRole('link')).toHaveLength(1)
    expect(main()).toContain('Nothing waits for you.')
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
    Element.prototype.scrollIntoView = function (this: Element) { seen.push(this.id) }
    open(`/decisions/${RULE}#row-staff-approves`, { rule: rule(), versions: VERSIONS })
    await part('Allowed when')
    expect(seen).toEqual(['row-staff-approves'])
    cleanup()
    open(`/decisions/${RULE}#%`, { rule: rule(), versions: VERSIONS })
    await part('Allowed when')
    expect(seen).toHaveLength(1)
  })

  it('that no row decided says that no rule allows it, and one that others can lift says so', async () => {
    expect((await refused({ row: 'default' })).textContent).toContain('No rule allows this.')
    cleanup()
    expect((await refused({ row: 'discount-over', approvable: true })).textContent).toContain('It can be done once others have approved it.')
  })
})

describe('a hostile text', () => {
  const EVIL = '<img src=x onerror=alert(1)>\u202Egnp.exe'
  const evil = tableOf(deny(EVIL, { all: [asks('approve'), { field: EVIL, eq: EVIL }] }), allow('javascript:alert(1)', { [EVIL]: EVIL }))
  const nothingRuns = () => {
    expect(document.querySelectorAll('img, script, iframe')).toHaveLength(0)
    for (const link of document.querySelectorAll('a[href]')) expect(link.getAttribute('href')).toMatch(/^(\/app[/?#]|#|\/app$)/)
  }

  it('in a rule, its rows and its reasons is text, and stands alone', async () => {
    const texts = { title: EVIL, description: EVIL }
    open(`/decisions/${RULE}`, { rule: rule(texts), versions: [version(SECOND, NOW, evil, { reason: EVIL, warnings: [{ field: '/rows/0/when', detail: EVIL }] })] })
    const refused = await part('Refused when')
    expect(refused.textContent).toContain('<img src=x onerror=alert(1)>')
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
