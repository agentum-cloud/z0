// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// A rule tried as somebody else, in the whole app, against a service that says what a table reads as the real one does. Against a real app, by the keyboard and in both
// browsers, it is e2e/choose.spec.ts.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import { dropDraftForGood, dropDraftOfOthers, ruleDraftOf, trialOf } from './logic/drafts'
import { parseJson } from './sdk'

type Json = Readonly<Record<string, unknown>>
const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [ME, BOB, RULE, PRICES, FIRST, OF_PRICES, BILL] = [uuid(1), uuid(2), uuid(4), uuid(5), uuid(11), uuid(12), uuid(21)]
const link = (path: string, label: string, one: string) => ({ path, label, one })
const config: UIConfig = {
  ...golden,
  user: { ...golden.user, id: ME },
  menus: [{ group: '', icon: '', system: false, links: [link('/invoices', 'Invoices', 'invoice')] }, { group: '', icon: '', system: true, links: [link('/decisions', 'Rules', 'rule'), link('/users', 'Users', 'user')] }],
  lists: [link('/decision_versions', 'Versions of the rules', 'version of a rule')],
}

const small = (most: number) => ({ key: 'small', title: 'Small bills', when: { all: [{ field: '$request.action', eq: 'approve' }, { field: '$actor.owner', eq: false }, { field: 'amount', lte: most }] }, then: { effect: 'allow' } })
const table = (most: number) => ({ hit: 'PRIORITY', inputs: [], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [small(most)] })
const VALUES = { hit: 'FIRST', inputs: [{ name: 'n', type: 'int' }], outputs: [{ name: 'level', type: 'string' }], default: { level: 'low' }, rows: [{ key: 'many', when: { field: '$input.n', gt: 5 }, then: { level: 'high' } }] }
const FIELDS = [{ name: 'number', type: 'string', title: true }, { name: 'amount', type: 'decimal' }, { name: 'status', type: 'string', options: ['draft', 'approved'] }]
const CATALOGUE = {
  resources: [{ name: 'invoice' }, { name: 'decision' }, { name: 'user', actor: true }],
  operations: [
    { id: 'list_invoices', name: 'list', resource: 'invoice', path: '/invoices' },
    { id: 'get_invoice', name: 'get', resource: 'invoice', path: '/invoices/{id}' },
    { id: 'create_invoice', name: 'create', resource: 'invoice', path: '/invoices', fields: FIELDS },
    { id: 'approve_invoice', name: 'approve', resource: 'invoice', path: '/invoices/{id}/approve', op: 'patch', effect: 'write', sets: 'status', to: 'approved' },
    { id: 'list_decisions', name: 'list', resource: 'decision', path: '/decisions' },
    { id: 'list_users', name: 'list', resource: 'user', path: '/users' },
  ],
}
const EVALUATE = (id: string) => ({ evaluate: { method: 'POST', href: `/decisions/${id}/evaluate`, type: 'application/json' } })
const rule = (id: string, active: string, more: object = {}) => ({ id, version: 3, name: 'invoice', resource: 'invoice', active_version_id: active, updated_by: ME, _controls: EVALUATE(id), ...more })
const version = (id: string, of: string, holds: unknown) => ({ id, version: 1, decision_id: of, table: holds, created_at: '2026-12-02T10:00:00Z', created_by: ME, created_kind: 'person' })
const refusal = (status: number, code: string, more: object): Answer => ({ status, body: { status, title: 'Refused', code, detail: code, ...more } })
const bodyOf = (a: Asked): Json => parseJson(typeof a.init.body === 'string' ? a.init.body : '{}') as Json

/** What the service says of a body: each thing that is read and not there, at its place, then the answer of the line. */
function judged(body: Json, amount: number): Answer {
  const [facts, record] = [body['facts'] as Json | undefined, body['record'] as Json | undefined]
  const missing = [...(facts !== undefined && !('$actor.owner' in facts) ? ['/facts/$actor.owner'] : []), ...(record !== undefined && !('amount' in record) ? ['/record/amount'] : [])]
  if (missing.length > 0) return refusal(400, 'invalid_body', { errors: missing.map((field) => ({ field, code: 'required', detail: 'missing' })) })
  const most = ((body['table'] as ReturnType<typeof table> | undefined) ?? table(100)).rows[0]?.when.all[2]?.lte ?? 0
  const is = record === undefined ? amount : Number(record['amount'])
  const named = { row_title: 'Small bills', ...('table' in body ? {} : { version_id: FIRST }) }
  return { body: is <= most ? { effect: 'allow', row: 'small', fields: ['number', 'amount'], ...named } : { effect: 'deny', row: 'default', near: { row: 'small', failed: ['/rows/0/when/all/2'], ...named }, fields: [], ...('table' in body ? {} : { version_id: FIRST }) } }
}

function world(answers: (a: Asked) => Answer | Promise<Answer> | undefined = () => undefined) {
  const { transport, asked } = serve((a) => {
    const given = answers(a)
    if (given !== undefined) return given
    const document = (one: Json) => ({ body: { _links: { self: { href: a.path } }, _fields: [], _controls: {}, ...one } })
    if (a.path === `/decisions/${RULE}/evaluate`) return judged(bodyOf(a), 150)
    if (a.path === `/decisions/${PRICES}/evaluate`) return { body: { outputs: { level: Number((bodyOf(a)['inputs'] as Json)['n']) > 5 ? 'high' : 'low' }, row: 'many', version_id: OF_PRICES } }
    const rules = [rule(RULE, FIRST), rule(PRICES, OF_PRICES, { resource: '', name: 'prices' })]
    const versions = [version(FIRST, RULE, table(100)), version(OF_PRICES, PRICES, VALUES)]
    const record = [...rules, ...versions].find((one) => a.path === `/decisions/${one.id}` || a.path === `/decision_versions/${one.id}`)
    if (record !== undefined) return document(record)
    const bill = { id: BILL, number: 'INV-7', amount: '150', status: 'draft', created_by: BOB }
    switch (a.path) {
      case '/':
        return { body: { _links: { item: CATALOGUE.operations.filter(({ name }) => name === 'list').map((one) => ({ name: one.resource, href: one.path })) }, _controls: {} } }
      case '/catalogue.json':
        return { body: { ...CATALOGUE, operations: CATALOGUE.operations.filter(({ resource }) => [null, resource].includes(a.query.get('resource'))) } }
      case '/users':
        return collectionOf('/users', [{ name: 'name', type: 'string', title: true }], [{ id: ME, name: 'Lan' }, { id: BOB, name: 'Bob' }])
      case '/invoices':
        return collectionOf('/invoices', FIELDS, [bill])
      case `/invoices/${BILL}`:
        return document({ ...bill, _fields: FIELDS })
      case '/decisions':
        return collectionOf('/decisions', [], rules.filter((one) => a.query.get('resource') === null || one.resource === a.query.get('resource')))
      case '/decision_versions':
        return collectionOf('/decision_versions', [], versions.filter((one) => one.decision_id === a.query.get('decision_id')), undefined, { create: { method: 'POST', href: '/decision_versions', type: 'application/json' } })
      default:
        return problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  return { transport, tried: () => asked.filter(({ path }) => path.endsWith('/evaluate')).map(bodyOf) }
}

const show = (of: ReturnType<typeof world>, path: string) => {
  cleanup()
  window.history.replaceState(null, '', `/app${path}`)
  render(<App config={config} transport={of.transport} />)
}
const said = () => screen.getByRole('region', { name: 'What the rules say' })
const side = async (name: string) => within(await screen.findByRole('region', { name: 'What the rules say' })).findByRole('region', { name })
const pick = (name: string | RegExp, value: string) => { fireEvent.change(screen.getByRole('combobox', { name }), { target: { value } }) }
/** Bob, by his id: the list is a box of its own, tried in a browser. */
async function asBob() {
  fireEvent.change(await screen.findByRole('combobox', { name: 'Who' }), { target: { value: 'elsewhere' } })
  fireEvent.change(screen.getByRole('textbox', { name: 'Their id' }), { target: { value: BOB } })
}

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
  dropDraftOfOthers('nobody')
})
afterEach(cleanup)

it('says of a change that is not saved what it does beside the rule in force, and leads back to the line that was open', async () => {
  const service = world()
  show(service, `/decision_versions/new?decision_id=${RULE}#row-small`)
  fireEvent.click(await screen.findByRole('button', { name: 'Change 100, the amount' }))
  const box = await screen.findByRole('textbox', { name: 'Instead of 100' })
  fireEvent.change(box, { target: { value: '200' } })
  fireEvent.submit(box)
  await screen.findByRole('button', { name: 'Change 200, the amount' })
  fireEvent.click(screen.getByRole('link', { name: 'Try it as…' }))
  await screen.findByRole('heading', { level: 1, name: 'Try “Invoice” as somebody' }) // (and nobody is asked whether they want to leave: the change is kept)
  await screen.findByRole('option', { name: 'INV-7 · made by Bob' })
  expect(within(screen.getByRole('combobox', { name: 'What they do' })).getAllByRole('option').map((one) => one.textContent)).toEqual(['Approve', 'Open', 'Create'])
  pick('The record', BILL)
  await asBob()
  // of Bob the app does not know whether he is an owner: it is asked, begins without an answer, and nothing is said before
  const question = await screen.findByRole('group', { name: 'Suppose that Bob is an owner of the app?' })
  expect(within(question).getAllByRole('button').map((one) => one.getAttribute('aria-pressed'))).toEqual(['false', 'false'])
  expect(said().textContent).not.toMatch(/Allowed|Refused/)
  fireEvent.click(within(question).getByRole('button', { name: 'No' }))
  const [now, mine] = [await side('In force'), await side('Your change')]
  expect(now.textContent).toContain('Refused')
  expect(now.textContent).toContain('No line allows it.')
  expect(now.textContent).toMatch(/The line that comes nearest: Small bills.*What is not so here:.*amount is 100 or less/i)
  expect(mine.textContent).toContain('AllowedBy the line Small bills')
  expect(mine.textContent).toMatch(/Bob would see: Number, Amount\./)
  expect(said().textContent).toContain('A check of the app itself, a value that is taken')
  expect(service.tried().at(-1)).toEqual({ table: table(200), action: 'approve', record_id: BILL, facts: { '$actor.id': BOB, '$actor.owner': false } })
  expect(within(mine).getByRole('link', { name: 'Small bills' }).getAttribute('href')).toBe(`/app/decision_versions/new?decision_id=${RULE}&from=${FIRST}#row-small`)
  expect(trialOf(config.user.mark, RULE)).toContain(BOB)

  fireEvent.click(screen.getByRole('link', { name: 'Back' }))
  await screen.findByRole('button', { name: 'Change 200, the amount' }) // the draft as it was
  expect(window.location.hash).toBe('#row-small')
  expect(ruleDraftOf(config.user.mark, RULE)?.table).toContain('200')
  dropDraftForGood()
  expect(trialOf(config.user.mark, RULE)).toBeUndefined()
  fireEvent.keyDown(window, { key: 'Tab' })
})

it('takes the old answer away at once, and never shows one that comes late', async () => {
  const waiting: ((answer: Answer) => void)[] = []
  const service = world((a) => (a.path.endsWith('/evaluate') && bodyOf(a)['record_id'] === BILL && waiting.length < 1 ? new Promise((resolve) => { waiting.push(resolve) }) : undefined))
  show(service, `/decisions/${RULE}/try?record=${BILL}`)
  await waitFor(() => { expect(waiting).toHaveLength(1) }) // on herself, with nothing asked of her
  expect(service.tried()).toEqual([{ action: 'approve', record_id: BILL }])
  fireEvent.click(screen.getByRole('button', { name: 'One that I make up' }))
  fireEvent.change(await screen.findByRole('textbox', { name: 'Amount' }), { target: { value: '80' } })
  expect((await side('In force')).textContent).toContain('Allowed')
  waiting[0]?.({ body: { effect: 'deny', row: 'late', fields: [], version_id: FIRST } })
  await new Promise((resolve) => { setTimeout(resolve, 50) })
  expect(said().textContent).not.toContain('late')
  expect(screen.getByText('Where a line counts records, this one is not among them.')).toBeTruthy()
  fireEvent.change(screen.getByRole('textbox', { name: 'Amount' }), { target: { value: '800' } })
  expect(said().textContent).not.toContain('Allowed')
  expect((await side('In force')).textContent).toContain('Refused')
})

it('says what a condition reads that this person may not see, and offers to make a record up; and what waits, what cannot be told and what has no such step', async () => {
  let next: Answer | undefined
  const service = world((a) => (a.path.endsWith('/evaluate') ? next : undefined))
  const answer = async (of: Answer) => {
    next = of
    show(service, `/decisions/${RULE}/try?record=${BILL}`)
    return side('In force')
  }
  const hidden = await answer(refusal(422, 'not_shown', { field: '/rows/0/when/all/2' }))
  expect(hidden.textContent).toMatch(/This reads something that you may not see.*amount is 100 or less/i)
  fireEvent.click(within(hidden).getByRole('button', { name: 'Make a record up' }))
  await waitFor(() => { expect(screen.getByRole('button', { name: 'One that I make up' }).getAttribute('aria-pressed')).toBe('true') })
  expect((await answer({ body: { effect: 'deny', row: 'small', approvable: true, fields: [], version_id: FIRST } })).textContent).toContain('Waits for the approval of others')
  expect((await answer(refusal(422, 'undetermined', { row: 'small', version_id: FIRST }))).textContent).toContain('It cannot be told: the real request would be refused')
  expect((await answer({ body: { effect: 'allow', row: 'small', state: { field: 'status', value: 'approved', from: ['draft'] }, fields: [], version_id: FIRST } })).textContent).toContain('Status is Approved, and this step begins from: Draft.')
  expect((await answer(refusal(404, 'not_found', { field: '/facts/$actor.id' }))).textContent).toContain('nobody here with this id whom you may see')
})

it('says of a refusal whose lines read an approval, and whose answer does not say that it waits, that this is not said', async () => {
  const service = world((a) => {
    if (!a.path.endsWith('/evaluate')) return undefined
    const facts = bodyOf(a)['facts'] as Json | undefined
    if (facts !== undefined && !('$request.approval_request' in facts)) return refusal(400, 'invalid_body', { errors: [{ field: '/facts/$request.approval_request', code: 'required', detail: 'missing' }] })
    return { body: { effect: 'deny', row: 'small', fields: [], version_id: FIRST } }
  })
  show(service, `/decisions/${RULE}/try?record=${BILL}`)
  const unsaid = 'Whether others could approve it is not said.'
  expect((await side('In force')).textContent).not.toContain(unsaid)
  await asBob()
  await waitFor(() => { expect(said().textContent).toContain(unsaid) })
  expect(service.tried().at(-1)).toMatchObject({ facts: { '$actor.id': BOB, '$request.approval_request': null } })
})

it('tries a table of values on its inputs, whatever its columns are', async () => {
  const service = world()
  show(service, `/decisions/${PRICES}/try`)
  const n = await screen.findByRole('textbox', { name: 'N' })
  fireEvent.change(n, { target: { value: '7' } })
  expect((await side('In force')).textContent).toMatch(/Level.*high.*By the line Many/)
  expect(service.tried().at(-1)).toEqual({ inputs: { n: 7 } })
})

it('offers the way from a record to whoever may try its rule', async () => {
  show(world(), `/invoices/${BILL}`)
  expect((await screen.findByRole('link', { name: 'Try as…' })).getAttribute('href')).toBe(`/app/decisions/${RULE}/try?record=${BILL}`)
  show(world((a) => (a.path === '/decisions' ? collectionOf('/decisions', [], [{ ...rule(RULE, FIRST), _controls: {} }]) : undefined)), `/invoices/${BILL}`)
  await screen.findByRole('heading', { level: 1 })
  expect(screen.queryByRole('link', { name: 'Try as…' })).toBeNull()
})
