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
import { slotOf } from './logic/form'
import { type Said, beginningOf, onRecord, saidIn, turned, wrongIn } from './logic/trial'
import { canonicalJson, parseJson } from './sdk'

type Json = Readonly<Record<string, unknown>>
const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [ME, BOB, RULE, PRICES, FIRST, OF_PRICES, BILL] = [uuid(1), uuid(2), uuid(4), uuid(5), uuid(11), uuid(12), uuid(21)]
const link = (path: string, label: string, one: string, resource?: string) => ({ path, label, one, ...(resource === undefined ? {} : { resource }) })
const config: UIConfig = {
  ...golden,
  user: { ...golden.user, id: ME },
  menus: [{ group: '', icon: '', system: false, links: [link('/invoices', 'Invoice', 'invoice', 'invoice')] }, { group: '', icon: '', system: true, links: [link('/decisions', 'Rules', 'rule'), link('/users', 'Users', 'user')] }],
  lists: [link('/decision_versions', 'Versions of the rules', 'version of a rule')],
}

/** What the page of a record asks the service, and asked before a rule could be tried from it. */
const OF_A_RECORD: readonly string[] = ['/decisions', '/decision_versions', `/invoices/${BILL}`] // (the first two are the count beside “Rules” in the menu)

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
    if (a.path === `/decisions/${PRICES}/evaluate`) return { body: { outputs: { level: Number((bodyOf(a)['inputs'] as Json)['n']) > 5 ? 'high' : 'low', asks: true }, row: 'many', version_id: OF_PRICES } }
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
  // (but for the question what the lines read of a stored record, which is asked beside an answer)
  return { transport, asked, tried: () => asked.filter(({ path }) => path.endsWith('/evaluate')).map(bodyOf).filter(({ record }) => record === undefined || Object.keys(record as Json).length > 0) }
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
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'One that I make up' })) // (the button that was pressed is gone)
  expect((await answer({ body: { effect: 'deny', row: 'small', approvable: true, fields: [], version_id: FIRST } })).textContent).toContain('Waits for the approval of others')
  expect((await answer(refusal(422, 'undetermined', { row: 'small', version_id: FIRST }))).textContent).toContain('It cannot be told: the real request would be refused, unless the app itself fills in what is missing')
  // what waits is said where the table has no number of the votes; and what the app fills in by itself is named
  const unsure = await answer(refusal(422, 'undetermined', { row: 'small', version_id: FIRST, approvable: true, hook_set: ['number'] }))
  expect(unsure.textContent).toContain('Waits for the approval of others')
  expect(unsure.textContent).toContain('The lines read what the app fills in by itself: Number.')
  // the head says what the request would get, and what the rules say stands under it
  const stuck = await answer({ body: { effect: 'allow', row: 'small', row_title: 'Small bills', state: { field: 'status', value: 'approved', from: ['draft'] }, fields: [], version_id: FIRST } })
  expect(stuck.textContent).toMatch(/Not possible now.*Status is Approved, and this step begins from: Draft\..*The rules would let you do it\. By the line Small bills/)
  expect(stuck.textContent).not.toContain('Allowed')
  expect(said().textContent).not.toContain('A check of the app itself')
  const list = await answer(refusal(422, 'list_not_shown', { field: '/rows/0/when/all/2' }))
  expect(list.textContent).toMatch(/Nobody can tell you this.*amount is 100 or less.*It reads a list that you may not see whole/i)
  expect(within(list).queryByRole('button')).toBeNull()
  expect((await answer(refusal(422, 'not_shown', { field: '/new' }))).textContent).toContain('The request leaves a field out that you may not see.')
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
  expect((await side('In force')).textContent).toMatch(/Level.*high.*Asks.*Yes.*By the line Many/)
  expect(service.tried().at(-1)).toEqual({ inputs: { n: 7 } })
})

it('supposes of the next one nothing that was supposed of the last, and says what stood in the record', async () => {
  const CARA = '00000003-0000-4000-8000-000000000000'
  const service = world()
  show(service, `/decisions/${RULE}/try?record=${BILL}`)
  await asBob()
  const asked = async (name: string) => within(await screen.findByRole('group', { name: `Suppose that ${name} is an owner of the app?` }))
  fireEvent.click((await asked('Bob')).getByRole('button', { name: 'No' }))
  expect((await side('In force')).textContent).toContain('Refused')
  expect(screen.getByLabelText('What the lines looked at').textContent).toBe('Amount150')
  fireEvent.change(screen.getByRole('textbox', { name: 'Their id' }), { target: { value: CARA } })
  await waitFor(() => { expect(said().textContent).toContain('Answer what is still open') })
  expect(within(screen.getByRole('group', { name: /is an owner of the app\?$/ })).getAllByRole('button').map((one) => one.getAttribute('aria-pressed'))).toEqual(['false', 'false'])
  expect(service.tried().filter(({ facts }) => (facts as Json | undefined)?.['$actor.id'] === CARA && '$actor.owner' in (facts as Json))).toEqual([])
})

it('forgets of a sign-in and of a record what hangs on them, and keeps the rest', () => {
  const bob: Said = { ...beginningOf(BOB), action: 'approve', record: BILL, facts: { '$actor.owner': 'yes', '$request.amr': 'yes', '$request.auth_age': '5', '$request.scopes': 'a', '$request.writers': 'yes' } }
  expect(Object.keys(turned(bob, { how: 'agent' }).facts)).toEqual(['$actor.owner', '$request.writers'])
  for (const next of [{ record: RULE }, { made: true }, { action: 'restore' }]) expect(Object.keys(turned(bob, next).facts), JSON.stringify(next)).toEqual(['$actor.owner', '$request.amr', '$request.auth_age', '$request.scopes'])
  expect(turned(bob, { sends: { amount: '1' } }).facts).toEqual(bob.facts)
  expect(turned(bob, { who: RULE }).facts).toEqual({})
  // the record of the address is the one that is there, whatever was tried before
  expect(onRecord({ ...bob, made: true }, BILL)).toMatchObject({ made: false, record: BILL, action: 'approve' })
  expect(onRecord({ ...bob, action: 'create', sends: { amount: '1' } }, BILL)).toMatchObject({ made: false, action: '', sends: {} })
  expect(saidIn(JSON.stringify({ ...bob, who: '', list: '/flows' }))).toMatchObject({ who: '', list: '/flows', action: 'approve' })
})

it('takes no number that can be read in two ways, and sends a decimal of a table as a number with its digits', async () => {
  const rate = { name: 'rate', type: 'decimal', scale: 3 }
  expect(wrongIn(slotOf(rate), '12,500')).toContain('two ways')
  expect(wrongIn(slotOf(rate), '12.5')).toBeUndefined()
  const service = world((a) => (a.path === `/decision_versions/${OF_PRICES}` ? { body: { _links: { self: { href: a.path } }, _fields: [], _controls: {}, ...version(OF_PRICES, PRICES, { ...VALUES, inputs: [{ name: 'n', type: 'decimal' }] }) } } : a.path === '/decision_versions' ? collectionOf('/decision_versions', [], []) : undefined))
  show(service, `/decisions/${PRICES}/try`)
  fireEvent.change(await screen.findByRole('textbox', { name: 'N' }), { target: { value: '1500.50' } })
  await side('In force')
  expect(canonicalJson(service.tried().at(-1))).toMatch(/^\{"inputs":\{"n":1500\.50?\}\}$/)
})

it('asks how the maker of a made-up record came, once, and says what the request needs besides', async () => {
  const service = world((a) => {
    if (!a.path.endsWith('/evaluate')) {
      return a.path === '/catalogue.json' ? { body: { ...CATALOGUE, operations: CATALOGUE.operations.map((one) => (one.name === 'create' ? { ...one, fields: [{ name: 'number', type: 'string', title: true, required: true }, { name: 'pin', type: 'string', required: true, writeOnly: true }] } : one)) } } : undefined
    }
    const { action, record, new: sends } = bodyOf(a) as { action: string; record?: Json; new?: Json }
    if (action === 'create') return 'number' in (sends ?? {}) ? { body: { effect: 'allow', row: 'small', fields: [], version_id: FIRST } } : refusal(400, 'invalid_body', { errors: [{ field: '/new/number', code: 'required', detail: 'field "number" is required' }] })
    const missing = ['created_kind', 'created_via'].filter((name) => !(name in (record ?? {})))
    return missing.length === 0 ? { body: { effect: 'allow', row: 'small', fields: [], version_id: FIRST } } : refusal(400, 'invalid_body', { errors: missing.map((name) => ({ field: `/record/${name}`, code: 'required', detail: 'missing' })) })
  })
  show(service, `/decisions/${RULE}/try`)
  fireEvent.click(await screen.findByRole('button', { name: 'One that I make up' }))
  fireEvent.change(await screen.findByRole('combobox', { name: 'How its maker came to the app' }), { target: { value: 'agent' } })
  await side('In force')
  expect(service.tried().at(-1)).toEqual({ action: 'approve', record: { created_kind: 'agent', created_via: 'an-assistant' } })
  // a new one: what is still open is said at its box, and no fault of a request that nobody has finished
  pick('What they do', 'create')
  const box = await screen.findByRole('textbox', { name: 'Number' })
  await waitFor(() => { expect(document.querySelector(`[id="${box.getAttribute('aria-describedby') ?? ''}"]`)?.textContent).toBe('The request needs this.') })
  expect(said().textContent).not.toContain('would not be taken')
  expect(screen.getByText(/The request needs these too, which no line reads.*: Pin\./)).toBeTruthy()
  fireEvent.change(box, { target: { value: 'INV-9' } })
  expect((await side('In force')).textContent).toContain('Allowed')
})

it('reads the rule again when another version answers, and says so; and says that a change is not in this tab', async () => {
  const SECOND = '00000099-0000-4000-8000-000000000000'
  let active = FIRST
  const service = world((a) => {
    if (a.path === `/decisions/${RULE}/evaluate`) {
      active = SECOND // (somebody puts it in force just now)
      return { body: { effect: 'deny', row: 'default', near: { row: 'small', failed: ['/rows/0/when/all/2'] }, fields: [], version_id: SECOND } }
    }
    const document = (one: Json) => ({ body: { _links: { self: { href: a.path } }, _fields: [], _controls: {}, ...one } })
    if (a.path === `/decisions/${RULE}`) return document(rule(RULE, active))
    return a.path === `/decision_versions/${SECOND}` ? document(version(SECOND, RULE, table(120))) : undefined
  })
  show(service, `/decisions/${RULE}/try?record=${BILL}&draft=1`)
  expect((await screen.findByRole('note')).textContent).toContain('Your change is not in this tab any more')
  expect(within(screen.getByRole('note')).getByRole('link', { name: 'Edit the rule' }).getAttribute('href')).toContain('/decision_versions/new?decision_id=')
  expect((await side('In force')).textContent).toMatch(/amount is 120 or less/i)
  expect(said().textContent).toContain('Somebody has put another version in force meanwhile.')
  expect(said().textContent).not.toContain('100 or less')
})

it('offers to try a changed table of values before it is saved', async () => {
  show(world(), `/decision_versions/new?decision_id=${PRICES}`)
  expect((await screen.findByRole('link', { name: 'Try it as…' })).getAttribute('href')).toContain(`/decisions/${PRICES}/try`)
})

it('offers the way from a record to whoever has the list of the rules, and asks the service nothing for it', async () => {
  const owner = world()
  show(owner, `/invoices/${BILL}`)
  expect((await screen.findByRole('link', { name: 'Try as…' })).getAttribute('href')).toBe(`/app/decisions/try?resource=invoice&record=${BILL}`)
  const quiet = () => new Promise((resolve) => { setTimeout(resolve, 100) })
  await quiet()
  expect(owner.asked.map(({ path }) => path)).toEqual(OF_A_RECORD)
  // a helper has no list of the rules, and no button
  cleanup()
  const helper = world()
  window.history.replaceState(null, '', `/app/invoices/${BILL}`)
  render(<App config={{ ...config, menus: config.menus.slice(0, 1), lists: [] }} transport={helper.transport} />)
  await screen.findByRole('heading', { level: 1 })
  await quiet()
  expect(screen.queryByRole('link', { name: 'Try as…' })).toBeNull()
  expect(helper.asked.map(({ path }) => path)).toEqual(OF_A_RECORD.slice(-1))
})

it('finds the rule of the record, tries the one that is there whatever was made up before, and says when there is nothing to try', async () => {
  const service = world()
  show(service, `/decisions/${RULE}/try?record=${BILL}`)
  fireEvent.click(await screen.findByRole('button', { name: 'One that I make up' }))
  await waitFor(() => { expect(trialOf(config.user.mark, RULE)).toContain('"made":true') })
  show(service, `/invoices/${BILL}`)
  fireEvent.click(await screen.findByRole('link', { name: 'Try as…' }))
  await screen.findByRole('heading', { level: 1, name: 'Try “Invoice” as somebody' })
  expect((await screen.findByRole('button', { name: 'One that is there' })).getAttribute('aria-pressed')).toBe('true')
  await side('In force')
  expect(service.tried().at(-1)).toEqual({ action: 'approve', record_id: BILL })

  const address = `/decisions/try?resource=invoice&record=${BILL}`
  show(world((a) => (a.path === '/decisions' ? collectionOf('/decisions', [], []) : undefined)), address)
  expect(await screen.findByText('There is no rule for these records that you may read, so there is nothing to try.')).toBeTruthy()
  show(world((a) => (a.path === `/decisions/${RULE}` ? { body: { _links: { self: { href: a.path } }, _fields: [], ...rule(RULE, FIRST), _controls: {} } } : undefined)), address)
  expect(await screen.findByText('You may not try this rule.')).toBeTruthy()
  show(world((a) => (a.path === `/decision_versions/${FIRST}` || a.path === '/decision_versions' ? problemOf(403, 'Forbidden', 'no', 'forbidden') : undefined)), address)
  expect(await screen.findByText('There is no version that you may read, so there is nothing to try.')).toBeTruthy()
})

it('shows the record as it was when the answer was given, without what only the request sets', async () => {
  let amount = '20'
  const service = world((a) => {
    if (a.path === `/invoices/${BILL}`) return { body: { _links: { self: { href: a.path } }, _controls: {}, _fields: FIELDS, id: BILL, number: 'INV-7', amount, status: 'draft', created_by: BOB } }
    if (a.path === '/catalogue.json') return { body: { ...CATALOGUE, operations: [...CATALOGUE.operations, { id: 'update_invoice', name: 'update', resource: 'invoice', path: '/invoices/{id}', op: 'update', effect: 'write', fields: FIELDS }] } }
    if (!a.path.endsWith('/evaluate')) return undefined
    const { record } = bodyOf(a) as { record?: Json }
    if (record !== undefined) return refusal(400, 'invalid_body', { errors: ['amount', 'number', 'status'].map((name) => ({ field: `/record/${name}`, code: 'required', detail: 'missing' })) })
    return { body: { effect: 'deny', row: 'default', fields: [], version_id: FIRST } }
  })
  const looked = () => screen.queryByLabelText('What the lines looked at')?.textContent
  show(service, `/decisions/${RULE}/try?record=${BILL}`)
  await waitFor(() => { expect(looked()).toBe('NumberINV-7Amount20StatusDraft') })
  amount = '900' // (somebody changes it)
  pick('What they do', 'update')
  await waitFor(() => { expect(looked()).toBe('Amount900') }) // (the number and the status are what a “Replace” sends, and no line reads them)
  fireEvent.change(screen.getByRole('combobox', { name: 'Who' }), { target: { value: 'elsewhere' } })
  expect(looked()).toBeUndefined()
})

it('keeps the answer when the question beside it does not arrive', async () => {
  const service = world((a) => {
    if (a.path.endsWith('/evaluate') && 'record' in bodyOf(a)) return Promise.reject(new TypeError('no network'))
    return undefined
  })
  show(service, `/decisions/${RULE}/try?record=${BILL}`)
  expect((await side('In force')).textContent).toContain('Refused')
  expect(said().textContent).not.toContain('could not be reached')
})

it('asks again when a third version is in force by the time the rule is read', async () => {
  const [SECOND, THIRD] = ['00000098-0000-4000-8000-000000000000', '00000099-0000-4000-8000-000000000000']
  let [answers, active] = [0, FIRST]
  const service = world((a) => {
    if (a.path === `/decisions/${RULE}/evaluate`) {
      if ('record' in bodyOf(a)) return undefined
      active = THIRD
      return refusal(422, 'not_shown', { field: '/rows/0/when/all/2', version_id: answers++ === 0 ? SECOND : THIRD })
    }
    const document = (one: Json) => ({ body: { _links: { self: { href: a.path } }, _fields: [], _controls: {}, ...one } })
    if (a.path === `/decisions/${RULE}`) return document(rule(RULE, active))
    return a.path === `/decision_versions/${THIRD}` ? document(version(THIRD, RULE, table(130))) : undefined
  })
  show(service, `/decisions/${RULE}/try?record=${BILL}`)
  expect((await side('In force')).textContent).toMatch(/This reads something that you may not see.*amount is 130 or less/i)
  expect(answers).toBe(2)
})
