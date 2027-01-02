// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// The runs of the flows and the settings, in the whole app, against a service that holds one run: every way it can stand, what is said where this person may not
// see a part of it, and what a hostile text does. The way through a real app is e2e/flows.spec.ts.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'

type Json = Readonly<Record<string, unknown>>
const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [ME, KIM, FLOW, VERSION, RUN, QUOTE, REQUEST, NEXT] = [uuid(1), uuid(2), uuid(3), uuid(4), uuid(5), uuid(6), uuid(7), uuid(8)]
const [LONG_AGO, NOW, LATER] = ['2026-12-01T10:00:00Z', new Date().toISOString(), new Date(Date.now() + 86_400_000).toISOString()]

const link = (path: string, label: string, one: string) => ({ path, label, one })
const config: UIConfig = {
  ...golden,
  user: { ...golden.user, id: ME },
  menus: [
    { group: '', icon: '', system: false, links: [link('/quotes', 'Quotes', 'quote'), link('/payouts', 'Payouts', 'payout')] },
    { group: '', icon: '', system: true, links: [link('/approval_requests', 'Approvals', 'request for approval'), link('/decisions', 'Rules', 'rule'), link('/flows', 'Flows', 'flow'), link('/flow_runs', 'Flow runs', 'flow run'), link('/settings', 'Settings', 'setting'), link('/users', 'Users', 'user')] },
  ],
}

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
})
afterEach(() => {
  vi.restoreAllMocks()
  toast.dismiss()
  cleanup()
})

const op = (id: string, name: string, resource: string, path: string, more: object = {}) => ({ id, name, resource, path, ...more })
const STATUS = { name: 'status', type: 'string', options: ['open', 'approved'] }
const CATALOGUE = {
  resources: [{ name: 'quote' }, { name: 'payout' }, { name: 'decision' }, { name: 'flow', actor: true }, { name: 'setting' }, { name: 'user', actor: true }],
  operations: [
    op('list_quotes', 'list', 'quote', '/quotes'),
    op('create_quote', 'create', 'quote', '/quotes', { fields: [STATUS, { name: 'amount', type: 'int' }] }),
    op('approve_quote', 'approve', 'quote', '/quotes/{id}/approve'),
    op('get_quote', 'get', 'quote', '/quotes/{id}'),
    op('list_payouts', 'list', 'payout', '/payouts'),
    op('create_payout', 'create', 'payout', '/payouts', { fields: [{ name: 'amount', type: 'int' }] }),
    op('delete_payout', 'delete', 'payout', '/payouts/{id}'),
    op('list_decisions', 'list', 'decision', '/decisions'),
    op('list_flows', 'list', 'flow', '/flows'),
    op('list_settings', 'list', 'setting', '/settings'),
    op('list_users', 'list', 'user', '/users'),
  ],
}

const approve = { stepId: 'approve', operationId: 'approve_quote', parameters: { id: '$input.id' } }
const pay = { stepId: 'pay', operationId: 'create_payout', requestBody: { amount: '$input.amount' }, outputs: { id: '$response.body#/id' }, compensate: { operationId: 'delete_payout', parameters: { id: '$steps.pay.id' } } }
const flowOf = (...steps: object[]) => ({ trigger: { type: 'quote.submit' }, steps })
const run = (more: object = {}) => ({ id: RUN, version: 3, status: 'incident', node: 'approve', incident_code: 'not_allowed', flow_id: FLOW, flow_version_id: VERSION, record_id: QUOTE, input: { id: QUOTE, amount: 40 }, started_by: KIM, compensation_started: false, planned: false, created_at: LONG_AGO, updated_at: LONG_AGO, _controls: acts('retry', 'settle', 'compensate', 'terminate'), ...more })
const acts = (...names: string[]) => Object.fromEntries(names.map((name) => [name, { method: 'POST', href: `/flow_runs/${RUN}/${name}`, headers: { 'If-Match': '"3"' }, ...(name === 'settle' ? { type: 'application/json', fields: [{ name: 'settlement', type: 'json', required: true }] } : {}), ...(name === 'compensate' || name === 'terminate' ? { high_impact: true } : {}) }]))
let rows = 0
const step = (node: string, status: string, outcome?: object, more: object = {}) => ({ id: uuid(100 + ++rows), node, try: 1, status, outcome, sent_at: LONG_AGO, last_sent_at: LONG_AGO, created_at: LONG_AGO, updated_at: LONG_AGO, flow_run_id: RUN, ...more })
const refusedBy = (row?: string) => ({ no: { status: 403, code: 'not_allowed', ...(row === undefined ? {} : { row }) } })
const lost = { no: { code: 'outcome_unknown' } }

interface Service {
  readonly run?: Json
  readonly definition?: Json
  readonly steps?: readonly Json[]
  readonly waits?: readonly Json[]
  /** Paths that this person may not read. */
  readonly hidden?: readonly string[]
  readonly answers?: (asked: Asked) => Answer | Promise<Answer> | undefined
  readonly quote?: string
  readonly flow?: string
  readonly config?: UIConfig
  /** There are more steps than any page of them has. */
  readonly more?: boolean
  /** A path that answers once this has. */
  readonly slow?: readonly [path: string, until: Promise<void>]
}
function open(path: string, { run: aRun = run(), definition = flowOf(approve), steps = [], waits = [], hidden = [], answers, quote = 'Two tables', flow = 'Small quotes', config: aConfig = config, more = false, slow }: Service = {}) {
  window.history.replaceState(null, '', `/app${path}`)
  const NAMED = [{ name: 'name', type: 'string', title: true }]
  const { transport, asked } = serve(async (a) => {
    if (a.path === slow?.[0]) await slow[1]
    const given = answers?.(a)
    if (given !== undefined) return given
    if (hidden.some((one) => a.path === one)) return problemOf(404, 'Not Found', 'no such record', 'not_found')
    const doc = (body: object) => ({ body: { _links: { self: { href: a.path } }, _fields: [], ...body } })
    switch (a.path) {
      case '/':
        return { body: { _links: { item: CATALOGUE.operations.filter(({ name }) => name === 'list').map((one) => ({ name: one.resource, href: one.path })) } } }
      case '/catalogue.json':
        return { body: { ...CATALOGUE, operations: CATALOGUE.operations.filter(({ resource }) => [null, resource].includes(a.query.get('resource'))) } }
      case `/flow_runs/${RUN}`:
        return doc(aRun)
      case `/flows/${FLOW}`:
        return doc({ id: FLOW, version: 2, name: 'small-quotes', title: flow, active_version_id: VERSION })
      case `/flow_versions/${VERSION}`:
        return doc({ id: VERSION, version: 1, flow_id: FLOW, definition, trigger_type: 'quote.submit', created_at: LONG_AGO, created_by: KIM })
      case '/flow_runs':
        return collectionOf('/flow_runs', [], a.query.get('status') === String(aRun['status']) ? [aRun] : [])
      case '/flow_steps':
        return collectionOf('/flow_steps', [], steps, more ? `/flow_steps?after=${String(asked.length)}` : undefined)
      case '/flow_waits':
        return collectionOf('/flow_waits', [], waits)
      case '/flows':
        return collectionOf('/flows', NAMED, [{ id: FLOW, name: 'small-quotes', title: flow, trigger_type: 'quote.submit' }])
      case '/flow_versions':
        return collectionOf('/flow_versions', [], [{ id: VERSION, flow_id: FLOW, definition, trigger_type: 'quote.submit', created_at: LONG_AGO }])
      case '/quotes':
        return collectionOf('/quotes', NAMED, [{ id: QUOTE, name: quote }])
      case '/users':
        return collectionOf('/users', NAMED, [{ id: KIM, name: 'Kim' }])
      case '/decisions':
        return collectionOf('/decisions', NAMED, [{ id: uuid(9), name: 'quote' }])
      case '/payouts':
        return collectionOf('/payouts', NAMED, [])
      default:
        return problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  render(<App config={aConfig} transport={transport} />)
  return { asked, writes: () => asked.filter(({ init }) => init.method !== 'GET').map(({ path: to, init: { body } }) => ({ path: to, body: JSON.parse(typeof body === 'string' ? body : 'null') as unknown })) }
}
const PAGE = `/flow_runs/${RUN}`
const main = () => document.querySelector('[data-home]')?.textContent ?? ''
const says = (text: string | RegExp) => waitFor(() => { expect(main()).toMatch(text) })
/** The page with every name on it. */
const whole = async () => {
  await screen.findByRole('heading', { level: 1 })
  await waitFor(() => { expect(main()).not.toMatch(/Loading|…,/) })
}
const button = (name: string | RegExp) => screen.queryByRole('button', { name })
/** Presses the button that waits for all that is said before it. */
async function pressOnceReady(name: string) {
  const ready = await screen.findByRole('button', { name })
  await waitFor(() => { expect(ready.getAttribute('aria-disabled')).toBe('false') })
  fireEvent.click(ready)
}
async function agree(name: string) {
  const box = await screen.findByRole('alertdialog')
  const yes = within(box).getByRole('button', { name })
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).not.toBe('true') }, { timeout: 3000 })
  fireEvent.click(yes)
}
async function menu() {
  const more = await screen.findByRole('button', { name: 'More actions' })
  fireEvent.pointerDown(more, { button: 0, ctrlKey: false })
  return (await screen.findAllByRole('menuitem')).map((item) => item.textContent)
}

describe('the approvals', () => {
  it('say of each setting which part of the app it is of, and what it is for', async () => {
    const asks = [{ operation: 'patch_setting', record_id: uuid(62), input: { value: true } }, { operation: 'patch_setting', record_id: uuid(66), input: { value: true } }]
    settings('/approval_requests', (a) => (a.path === '/approval_requests' ? collectionOf('/approval_requests', [], a.query.get('status') === 'open' ? asks.map((one, i) => ({ ...ACTIVATE, id: uuid(80 + i), resource: 'setting', ...one })) : []) : a.path === '/approvals' ? collectionOf('/approvals', [], [], undefined, { create: { method: 'POST', href: '/approvals', type: 'application/json', fields: [] } }) : undefined), [...RECORDS, stored(66, 'shop.mail.host', '"x"', { redacted: true })])
    await says('Change the setting “Host” of “Shop: api”?About shop.api.host.')
    await says('Change the setting “Host” of “Shop: mail”?About shop.mail.host.')
  })
})

describe('a stopped run', () => {
  it('says the title that the row had when it refused', async () => {
    open(PAGE, { steps: [step('approve', 'failed', { no: { ...refusedBy('customer-on-hold').no, row_title: 'Khách đang bị giữ' } }, { sent_at: null })] })
    await says('Nothing was done.The rule that says so: Khách đang bị giữ')
  })

  it('says first why, by the row that refused it, and has one main button', async () => {
    open(PAGE, { steps: [step('approve', 'failed', refusedBy('customer-on-hold'), { sent_at: null })] })
    await says('Small quotes, on quote “Two tables”')
    await says('The rules did not allow “Approve” on quote “Two tables”. Nothing was done.The rule that says so: Customer on hold')
    expect(button('Try again')?.getAttribute('data-variant')).toBe('default')
    const rule = await screen.findByRole('link', { name: 'Open the rule' })
    expect(rule.getAttribute('href')).toBe(`/app/decisions/${uuid(9)}#row-customer-on-hold`)
  })

  it('shows the condition that it stopped over, as the flow has it', async () => {
    const when = { any: [{ field: '$input.amount', gt: 10 }, { field: '$input.id', eq: null }] }
    open(PAGE, { definition: flowOf({ ...approve, when }), run: run({ incident_code: 'when' }), steps: [] })
    await whole()
    await waitFor(() => { expect(document.querySelector('.border-destructive\\/40 [data-group]')?.textContent).toMatch(/^Any of these.*Amount.* > 10.*: empty$/) })
  })

  it('does not guess the row when none is named', async () => {
    open(PAGE, { steps: [step('approve', 'failed', refusedBy())] })
    await says('No line is named: none allows it, or the rule could not tell.')
  })

  it.each([
    ['a refusal of the app that has words', 'invalid_record', { no: { status: 400, code: 'invalid_record', errors: [{ field: '/status', code: 'action_refused' }] } }, 'cannot be done in the state it is in now'],
    ['a refusal that has none', 'moon_is_full', { no: { status: 422, code: 'moon_is_full' } }, '“Approve” on quote “Two tables” was refused. Nothing was done.'],
    ['a step somebody has said was not done', 'outcome_unknown', { no: { code: 'not_landed' } }, 'was not done. Somebody looked, and said so.'],
  ])('says %s, and no code', async (_, code, outcome, text) => {
    open(PAGE, { run: run({ incident_code: code }), steps: [step('approve', 'failed', outcome)] })
    await says(text)
    expect(main()).not.toMatch(/moon|action_refused|not_landed|invalid_record/)
    expect(button('Try again')).not.toBeNull()
  })

  // the node and the code as the driver writes them (internal/flow/driver)
  it.each([
    ['an undo that a rule refused', { incident_code: 'undo', node: 'pay', compensation_started: true }, [['pay', 'completed', { ok: { id: uuid(50) } }], ['undo:pay', 'failed', refusedBy('paid-out')]], /It did not come to the undo of “Create payout”, so not all of it is undone\..*The rule that says so: Paid out/],
    ['a condition after the step', { incident_code: 'end', node: 'approve' }, [['approve', 'completed', { ok: {} }]], 'the flow could not tell whether it is done'],
    ['a fault of the app after a step', { incident_code: 'driver', node: null }, [['approve', 'completed', { ok: {} }]], 'The app itself failed while it did this.'],
    ['a second reason, not the refusal of the first try', { incident_code: 'value', node: 'approve' }, [['approve', 'failed', refusedBy('mended')]], 'Something that “Approve” on quote “Two tables” needs is empty'],
    ['another condition, before the second try', { incident_code: 'when', node: 'approve' }, [['approve', 'failed', refusedBy('mended')]], 'The flow could not tell whether “Approve” on quote “Two tables” is needed'],
    ['an operation that is gone', { incident_code: 'operation_gone', node: 'approve' }, [], 'The app cannot do “Approve” on quote “Two tables” any more'],
    ['nothing to undo', { incident_code: 'nothing_to_undo', node: null }, [], 'There was nothing to undo'],
    ['a chain of flows', { incident_code: 'chain', node: null }, [], 'Flows have started one another too many times'],
    ['a step that somebody has said was done', { incident_code: 'outcome_unknown', node: 'approve' }, [['approve', 'completed', { ok: {} }]], '“Approve” on quote “Two tables” is done, and the flow has not gone on since.'],
  ] as const)('says %s', async (_, more, made, text) => {
    open(PAGE, { run: run(more), definition: flowOf(approve, pay), steps: made.map(([node, status, outcome]) => step(node, status, outcome)) })
    await says(text)
    expect(/^.*What happened/.exec(main())?.[0]).not.toContain('Mended') // (below it the first try is told as it was)
  })

  it('tells nobody to try again who may not, and says whom to ask', async () => {
    open(PAGE, { run: run({ _controls: {} }), steps: [step('approve', 'failed', refusedBy('x'))] })
    await says('You may not try it again. Ask an owner of the app.')
    expect(button('Try again')).toBeNull()
  })
})

describe('what this person may not see', () => {
  const refused = [step('approve', 'failed', refusedBy('x'))]
  it.each([
    ['its flow', [`/flows/${FLOW}`], 'A flow you may not see, on quote “Two tables”'],
    ['its record', ['/quotes'], 'Small quotes, on quote that you may not see'],
    ['its steps', ['/flow_steps'], 'You may not see the steps of this run.'],
    ['the version it follows', [`/flow_versions/${VERSION}`], 'You may not read the version of the flow that this run follows'],
  ])('is said of %s', async (_, hidden, text) => {
    open(PAGE, { steps: refused, hidden })
    await says(text)
    expect(main()).not.toContain(QUOTE.slice(0, 8))
  })

  it.each([
    ['its steps', { hidden: ['/flow_steps'] }],
    ['what came of the step', { steps: [step('approve', 'failed')] }],
    ['when it was sent', { steps: [step('approve', 'active', undefined, { sent_at: undefined, last_sent_at: undefined })] }],
    ['the row of the step', { steps: [step('first', 'completed', { ok: {} })] }],
  ])('leaves no “Try again” and no undo where nobody can know whether a step was done: %s', async (_, service) => {
    open(PAGE, { run: run({ incident_code: 'outcome_unknown' }), definition: flowOf({ ...approve, stepId: 'first' }, approve), ...service })
    await says(/You may not see what became of .*It may have been done, so it is not tried again from here\./)
    await whole()
    expect(screen.queryAllByRole('button', { name: /Try again|It was/ })).toEqual([])
    if (button('More actions') !== null) expect(await menu()).toEqual(['End the run…'])
  })

  it.each([
    ['it does not tell whether it is being undone', { run: run({ planned: undefined }), steps: [step('approve', 'failed', refusedBy('x'))] }, 'You may not see whether this run goes forward or is being undone'],
    ['the steps may not be read, and one may be open: an operation that is gone', { run: run({ incident_code: 'operation_gone' }), hidden: ['/flow_steps'] }, 'You may not see the steps of this run, so it is not tried again from here.'],
    ['the steps may not be read, and one may be open: a value', { run: run({ incident_code: 'value' }), hidden: ['/flow_steps'] }, 'You may not see the steps of this run, so it is not tried again from here.'],
    ['the steps may not be read, and the page does not know the code', { run: run({ incident_code: 'moon' }), hidden: ['/flow_steps'] }, 'You may not see the steps of this run, so it is not tried again from here.'],
  ])('leaves no “Try again” where %s', async (_, service, text) => {
    open(PAGE, service)
    await says(text)
    await whole()
    expect(button('Try again')).toBeNull()
  })

  it('knows by the code alone that a run is being undone', async () => {
    open(PAGE, { run: run({ incident_code: 'undo', node: 'pay', planned: undefined, compensation_started: undefined }), definition: flowOf(pay), steps: [step('pay', 'completed', { ok: { id: uuid(50) } }), step('undo:pay', 'failed', refusedBy('x'))] })
    await waitFor(() => { expect(button('Undo what was done…')).not.toBeNull() })
    expect(button('Try again')).toBeNull()
  })

  it('leaves the page at “Loading” for no version that does not tell what it says', async () => {
    open(PAGE, { steps: refused, answers: (a) => (a.path === `/flow_versions/${VERSION}` ? { body: { _links: { self: { href: a.path } }, _fields: [], id: VERSION, version: 1, flow_id: FLOW, trigger_type: 'quote.submit' } } : undefined) })
    await says('You may not read the version of the flow that this run follows')
    expect(main()).not.toContain('Loading')
    expect(button('More actions')).toBeNull()
  })

  const each = { stepId: 'all', each: { operationId: 'list_quotes' }, steps: [{ ...pay, stepId: 'one' }, { ...pay, stepId: 'two' }] }
  const [first, items] = [step('first', 'completed', { ok: {} }), step('all:items', 'completed', { ok: { items: [{ id: QUOTE }, { id: QUOTE }] } })]
  const inner = ['all:0:one', 'all:0:two', 'all:1:one'].map((node) => step(node, 'completed', { ok: {} }))
  const [listed, stopped] = [flowOf({ ...approve, stepId: 'first' }, each, approve), step('all:1:two', 'failed', refusedBy('x'))]
  it.each([
    ['a step before the one it stopped at', { definition: flowOf(pay, approve), steps: refused }, false],
    ['the step it stopped at', { definition: flowOf(pay, approve), steps: [step('pay', 'completed', { ok: {} })] }, false],
    ['a step of a record of a list', { definition: listed, run: run({ node: 'all:1:two' }), steps: [first, items, inner[0] ?? {}, inner[2] ?? {}, stopped] }, false],
    ['a list', { definition: listed, steps: [first, ...inner, step('all:1:two', 'completed', { ok: {} }), step('all', 'completed', { ok: {} }), ...refused] }, false],
    ['none, in a list', { definition: listed, run: run({ node: 'all:1:two' }), steps: [first, items, ...inner, stopped] }, true],
    ['none, behind a list that was not needed', { definition: listed, steps: [first, step('all', 'skipped'), ...refused] }, true],
    ['none, at a step that has no row yet', { definition: flowOf(pay, approve), run: run({ incident_code: 'when' }), steps: [step('pay', 'completed', { ok: {} })] }, true],
    ['none, at a list that was refused', { definition: listed, run: run({ node: 'all' }), steps: [first, step('all:items', 'failed', refusedBy('x'))] }, true],
  ])('offers to undo and to end where no step is left out, and not otherwise: %s', async (_, service, may) => {
    open(PAGE, service)
    await whole()
    if (may) expect(await menu()).toContain('End the run…')
    else {
      await says('does not offer to end it')
      expect(button('More actions')).toBeNull()
    }
  })

  it('names whoever began the flow that started it, and calls nothing an agent that may be another program', async () => {
    open(PAGE, { run: run({ started_by: FLOW, started_via: [KIM] }), steps: refused })
    await says(/by the flow Small quotes, begun by Kim · /)
    cleanup()
    open(PAGE, { run: run({ started_via: [uuid(70)] }), steps: refused })
    await says(/by Kim, through a program · /)
  })

  it('is not said where there is nothing', async () => {
    open(PAGE, { run: run({ flow_id: null, record_id: null, input: null, due_at: LONG_AGO, started_by: null, _controls: { patch: { method: 'PATCH', href: PAGE, type: 'application/merge-patch+json' } } }), steps: refused })
    await says('It names no flow')
    await says(/A flow you may not see, .*2026/)
    expect(main()).toContain('by the clock')
  })

  it('is not said to be nothing where the run does not tell it', async () => {
    open(PAGE, { run: run({ flow_id: undefined, flow_version_id: undefined, started_by: undefined }), steps: refused })
    await says('You may not read its flow')
    expect(main()).not.toMatch(/names no|by itself/)
  })

  it.each([
    ['which step a row is of', [step('pay', 'completed', { ok: {} }, { node: undefined })]],
    ['the records of a list', [step('pay:items', 'completed')]],
  ])('takes undo and end away where the steps do not tell %s', async (_, more) => {
    open(PAGE, { steps: [...refused, ...more] })
    await says('does not offer it')
    await says('does not offer to end it')
    expect(button('More actions')).toBeNull()
  })

  it('fails the page when nobody could say, for a lost connection is no answer', async () => {
    open(PAGE, { answers: (a) => (a.path === '/flow_steps' ? problemOf(503, 'Service Unavailable', 'later', 'unavailable') : undefined) })
    expect(await screen.findByRole('button', { name: 'Try again' })).toBeTruthy()
    expect(main()).toBe('')
  })

  it('takes away what cannot be named: what would be undone, or would stay', async () => {
    open(PAGE, { steps: refused, hidden: ['/flow_steps'] })
    await says('does not offer it')
    await says('does not offer to end it')
    expect(button('More actions')).toBeNull()
  })
})

describe('a step of which nobody knows', () => {
  const unknown = { run: run({ incident_code: 'outcome_unknown' }), steps: [step('approve', 'failed', lost)] }

  it('is never tried again: it is looked at, and then said', async () => {
    const { writes } = open(PAGE, unknown)
    await says('Nobody knows whether “Approve” on quote “Two tables” was done')
    expect(screen.queryAllByRole('button', { name: /Try again/ })).toEqual([])
    expect(screen.getByRole('link', { name: 'Look at quote “Two tables”' }).getAttribute('href')).toBe(`/app/quotes/${QUOTE}`)
    expect(await menu()).toEqual(['End the run…'])
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
    fireEvent.click(await screen.findByRole('button', { name: 'It was done…' }))
    expect((await screen.findByRole('alertdialog')).textContent).toContain('What: “Approve” on quote “Two tables”.')
    await agree('It was done')
    await waitFor(() => { expect(writes()).toEqual([{ path: `${PAGE}/settle`, body: { settlement: { node: 'approve', landed: true } } }]) })
  })

  it('is one that is still active too, whatever the run says of why it stopped', async () => {
    open(PAGE, { run: run({ node: null, incident_code: 'driver' }), steps: [step('approve', 'active')] })
    await says('Nobody knows whether “Approve” on quote “Two tables” was done')
    expect(screen.queryAllByRole('button', { name: /Try again/ })).toEqual([])
  })

  it('is said by nobody who may not see what it is about', async () => {
    open(PAGE, { ...unknown, hidden: ['/quotes'] })
    await says('You may not see what this is about, so you cannot say whether it was done.')
    expect(screen.queryAllByRole('button', { name: /It was/ })).toEqual([])
  })

  it('is said by nobody who may not look at the list of what it makes', async () => {
    const config_ = { ...config, menus: config.menus.map((group) => ({ ...group, links: group.links.filter(({ path }) => path !== '/payouts') })) }
    open(PAGE, { config: config_, run: run({ incident_code: 'outcome_unknown', node: 'pay' }), definition: flowOf(pay), steps: [step('pay', 'failed', lost)] })
    await says('You may not see what this is about, so you cannot say whether it was done.')
    expect(screen.queryAllByRole('button', { name: /It was/ })).toEqual([])
    expect(screen.queryByRole('link', { name: /^Look at/ })).toBeNull()
  })

  it('waits for the name of what it is about, and says nothing of it before', async () => {
    let answer: () => void = () => undefined
    const later = new Promise<void>((resolve) => { answer = resolve })
    open(PAGE, { ...unknown, steps: [step('approve', 'failed', lost), step('approve', 'completed', { ok: {} }, { node: 'first' })], definition: flowOf({ ...approve, stepId: 'first' }, approve), waits: [], slow: ['/quotes', later] })
    await says('Nobody knows whether')
    expect(main()).not.toContain('You may not see')
    expect(screen.queryAllByRole('button', { name: /It was|More actions/ })).toEqual([])
    answer()
    expect(await screen.findByRole('button', { name: 'It was done…' })).toBeTruthy()
  })

  it('names whoever has said it, and that an agent did it for them', async () => {
    open(PAGE, { ...unknown, steps: [step('approve', 'failed', { no: { code: 'not_landed' } }, { settled_by: KIM, settled_via: uuid(70), settled_kind: 'agent', settled_at: LONG_AGO })] })
    await says(/Kim, through an agent, looked, and said that it was not done/)
    cleanup()
    open(PAGE, { ...unknown, steps: [step('approve', 'failed', { no: { code: 'not_landed' } }, { settled_by: KIM, settled_via: uuid(70), settled_kind: 'person', settled_at: LONG_AGO })] })
    await says(/Kim, through a program, looked, and said that it was not done/)
  })

  it('has “Try again” when the flow does not go on by itself after somebody has said that it was done', async () => {
    const [steps, wait] = [[step('approve', 'failed', lost)], setTimeout]
    vi.spyOn(globalThis, 'setTimeout').mockImplementation(((done: () => void, ms?: number) => wait(done, ms === 15_000 ? 1000 : ms)) as typeof setTimeout)
    open(PAGE, { ...unknown, steps, answers: (a) => {
      if (a.path !== `${PAGE}/settle`) return undefined
      steps.splice(0, 1, step('approve', 'completed', { ok: {} }, { settled_by: KIM, settled_at: NOW }))
      return { body: { _links: { self: { href: PAGE } }, _fields: [], ...run({ incident_code: 'outcome_unknown', version: 4, settlement: { node: 'approve', landed: true } }) } }
    } })
    fireEvent.click(await screen.findByRole('button', { name: 'It was done…' }))
    await agree('It was done')
    await says('The flow goes on by itself in a moment.')
    await waitFor(() => { expect(main()).toContain('is done, and the flow has not gone on since.') }, { timeout: 5000 })
    expect(button('Try again')).not.toBeNull()
  })

  it('ends in the run as it is by then, and what the answer still had of the stop is not taken for something that is shown once', async () => {
    let settled = false
    const goes = (more: object) => ({ body: { _links: { self: { href: PAGE } }, _fields: [], ...run(more) } })
    const { asked } = open(PAGE, { ...unknown, answers: (a) => {
      if (a.path === `${PAGE}/settle`) {
        settled = true
        return goes({ incident_code: 'outcome_unknown', version: 4, settlement: { node: 'approve', landed: true } })
      }
      return a.path === PAGE && settled ? goes({ status: 'completed', version: 6, node: undefined, incident_code: undefined, _controls: {} }) : undefined
    } })
    fireEvent.click(await screen.findByRole('button', { name: 'It was done…' }))
    const before = asked.length
    await agree('It was done')
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
    expect(asked.slice(before).map(({ path }) => path)).toContain(`${PAGE}/settle`)
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('may still arrive for a minute after it was sent', async () => {
    open(PAGE, { ...unknown, steps: [step('approve', 'failed', lost, { last_sent_at: NOW })] })
    await says(/You can say it from .* on\. Until then it may still arrive\./)
    expect(screen.queryAllByRole('button', { name: /It was/ })).toEqual([])
  })

  it('was not done, or the run is over, when a later step needs what it made and the app cannot find that', async () => {
    const steps = [step('pay', 'failed', lost)]
    open(PAGE, { run: run({ node: 'pay' }), steps, definition: flowOf(pay, { stepId: 'tell', operationId: 'delete_payout', parameters: { id: '$steps.pay.id' } }) })
    await says('What it made is needed by a later step')
    await waitFor(() => { expect(screen.queryAllByRole('button', { name: /It was/ }).map((one) => one.textContent)).toEqual(['It was not done…']) })
    expect(screen.getByRole('link', { name: 'Look at the payouts' }).getAttribute('href')).toBe('/app/payouts')
  })

  it('has, when the answer to that word is lost, a button that sends the same again and is not called “Try again”', async () => {
    let first = true
    const { asked } = open(PAGE, { ...unknown, answers: (a) => { if (a.init.method === 'GET' || !first) return undefined; first = false; throw new Error('cut') } })
    fireEvent.click(await screen.findByRole('button', { name: 'It was not done…' }))
    await agree('It was not done')
    await screen.findByText('We do not know whether it was done')
    expect(screen.queryAllByRole('button', { name: /Try again/ })).toEqual([])
    await agree('Send it once more')
    await waitFor(() => { expect(asked.filter(({ init }) => init.method !== 'GET')).toHaveLength(2) })
    const keys = asked.filter(({ init }) => init.method !== 'GET').map(({ init }) => new Headers(init.headers).get('Idempotency-Key'))
    expect(keys[0]).toBe(keys[1])
  })
})

describe('to undo a run, or to end it', () => {
  const paid = step('pay', 'completed', { ok: { id: uuid(50) } })
  it('names what is undone and what stays before the yes', async () => {
    const { writes } = open(PAGE, { definition: flowOf({ ...approve, stepId: 'first' }, pay, approve), steps: [step('first', 'completed', { ok: {} }), paid, step('approve', 'failed', refusedBy('x'))] })
    await says('Two tables')
    expect(await menu()).toEqual(['Undo what was done…', 'End the run…'])
    fireEvent.click(screen.getByRole('menuitem', { name: 'Undo what was done…' }))
    const { textContent } = await screen.findByRole('alertdialog')
    expect(textContent).toContain('1. “Create payout”, by “Delete payout”')
    expect(textContent).toContain('This stays done: “Approve” on quote “Two tables”.')
    await agree('Undo what was done')
    await waitFor(() => { expect(writes().map(({ path }) => path)).toEqual([`${PAGE}/compensate`]) })
  })

  it('goes on undoing where it has begun, and never forward', async () => {
    open(PAGE, { run: run({ compensation_started: true, incident_code: 'undo', node: 'pay' }), definition: flowOf(pay), steps: [paid, step('undo:pay', 'failed', { no: { status: 403, code: 'not_allowed', row: 'x' } })] })
    await says('the undo of')
    await waitFor(() => { expect(button('Undo what was done…')?.getAttribute('data-variant')).toBe('default') })
    expect(button('Try again')).toBeNull()
  })
})

describe('a run that did more than the page reads', () => {
  it('has the newest of it, and offers neither to undo nor to end what it cannot name whole', async () => {
    const { asked } = open(PAGE, { definition: flowOf(pay, approve), steps: [step('approve', 'failed', refusedBy('customer-on-hold'))], more: true })
    await says('It has done more than is shown here')
    await says('What became of this one is not shown')
    expect(main()).toContain('The rule that says so: Customer on hold')
    expect(button('Try again')).not.toBeNull()
    expect(button('More actions')).toBeNull()
    expect(asked.find(({ path }) => path === '/flow_steps')?.query.get('sort')).toBe('-created_at')
  })
})

describe('a run that waits', () => {
  it('says that it waits once, and for what', async () => {
    const wait = { id: uuid(300), flow_run_id: RUN, node: 'approve', status: 'waiting', resource: 'quote', record_id: QUOTE, deadline: '2027-01-01T10:00:00Z', created_at: LONG_AGO, updated_at: LONG_AGO }
    open(PAGE, { run: run({ status: 'running', _controls: {} }), waits: [wait] })
    await whole()
    const about = screen.getByRole('heading', { level: 1 }).parentElement?.querySelector('p')?.textContent ?? ''
    expect(about).toMatch(/^Waits for quote “Two tables”, until .+ at the latest$/)
    expect(about.match(/waits/gi)).toHaveLength(1)
  })
})

describe('the runs', () => {
  it('have the stopped ones first, each with its flow, its record, why and since', async () => {
    open('/flow_runs', { steps: [step('approve', 'failed', refusedBy('customer-on-hold'))] })
    const list = await screen.findByRole('list', { name: 'Stopped' })
    await waitFor(() => { expect(list.textContent).toMatch(/^Small quotesquote “Two tables”“Approve quote” was refused: Customer on hold1 Dec 2026|^Small quotesquote “Two tables”“Approve quote” was refused: Customer on holdDec 1, 2026/) })
    expect(within(list).getByRole('link').getAttribute('href')).toBe(`/app${PAGE}`)
  })
})

describe('a hostile text', () => {
  const EVIL = '<img src=x onerror=alert(1)><a href="javascript:alert(1)">pay</a>'
  it('is text in the name of a flow, a record, a step, a row and an answer, and no address', async () => {
    const odd = { stepId: EVIL, operationId: 'javascript:alert(1)', parameters: { id: 'javascript:alert(1)' }, outputs: { [EVIL]: '$response.body#/note' } }
    open(PAGE, { flow: EVIL, quote: EVIL, run: run({ node: EVIL, incident_code: EVIL }), definition: flowOf(odd, approve), steps: [step(EVIL, 'failed', { no: { status: 403, code: 'not_allowed', row: EVIL } }), step('approve', 'completed', { ok: { [EVIL]: EVIL } })] })
    await says(EVIL)
    await whole()
    expect(document.querySelector('[data-home] img')).toBeNull()
    for (const one of document.querySelectorAll('a')) expect(one.getAttribute('href') ?? '').not.toMatch(/javascript/i)
  })
})

const ACTIVATE = { id: REQUEST, version: 1, operation: 'activate_flow', resource: 'flow', record_id: FLOW, record_version: 2, input: { active_version_id: NEXT }, authors: [KIM], expires_at: LATER, status: 'open', created_at: NOW, created_by: KIM }
describe('a request to put a version of a flow in force', () => {
  const asks = (next: object | undefined, more: { readonly first?: object | undefined; readonly active?: undefined } = {}) => {
    const first = 'first' in more ? more.first : flowOf(approve)
    return open(`/approval_requests/${REQUEST}`, {
      answers: (a) => {
        if (a.path === `/flows/${FLOW}` && 'active' in more) return { body: { _links: { self: { href: a.path } }, _fields: [], id: FLOW, version: 2, name: 'small-quotes', title: 'Small quotes' } }
        const version = { id: NEXT, version: 1, flow_id: FLOW, definition: next, created_at: NOW, created_by: KIM }
        if (a.path === `/approval_requests/${REQUEST}`) return { body: { _links: { self: { href: a.path } }, _fields: [], ...ACTIVATE } }
        if (a.path === `/flow_versions/${NEXT}`) return { body: { _links: { self: { href: a.path } }, _fields: [], ...version } }
        if (a.path === '/flow_versions') return collectionOf('/flow_versions', [], [version, { id: VERSION, flow_id: FLOW, definition: first, created_at: LONG_AGO, created_by: KIM }])
        if (a.path === '/approvals') return collectionOf('/approvals', [], [], undefined, { create: { method: 'POST', href: '/approvals', type: 'application/json', fields: [] } })
        return undefined
      },
    })
  }

  it('shows what changes, step by step, and then has a yes', async () => {
    asks(flowOf({ ...approve, when: { field: '$input.amount', lte: 10 } }, pay))
    await says('Put “Small quotes, version 2” in force?')
    await says(/ApprovechangedNowApprove quoteAfterApprove quoteOnly whenQuote · Amount ≤ 10IdQuoteExactly: 1 value changesPaynewNowThere is no such step\.AfterCreate payoutIt is the last step\./)
    expect(button('Approve')).not.toBeNull()
  })

  it('has a yes for what it has no words for as well: the exact list stands open under it', async () => {
    asks(flowOf({ ...approve, sing: 'loud' }))
    await says(/Exactly: 1 value changes.*sing: nothing → "loud"/)
    expect(button('Approve')).not.toBeNull()
  })

  it('has the exact list open for a change that reads the same', async () => {
    const when = { field: '$input.amount', gt: 1 }
    asks(flowOf({ ...approve, when: { all: [when] } }), { first: flowOf({ ...approve, when: { any: [when] } }) })
    await says(/Exactly: 2 values change.*when\.any: \[.*\] → nothing.*when\.all: nothing → \[/)
    expect(button('Approve')).not.toBeNull()
  })

  it.each([
    ['the new version does not tell what it says', { next: undefined }, 'You may not read all of what this is about', 'You may not read what this version says.'],
    ['the version in force does not tell what it says', { next: flowOf(approve, pay), first: undefined }, 'You may not read the version that is in force, so what would change cannot be shown', 'You may not read the version that is in force.'],
    ['the flow does not tell which version is in force', { next: flowOf(approve, pay), active: undefined }, 'You may not see all of what this is about, so what would change cannot be shown', 'You may not see all of this, so what is in force cannot be said here.'],
  ])('has no yes and draws no difference where %s', async (_, { next, ...more }, why, instead) => {
    asks(next, more)
    await says(why)
    await says(instead)
    expect(button('Approve')).toBeNull()
    expect(main()).not.toMatch(/taken away|There is no such step|new/i)
  })
})

describe('why a run did not start', () => {
  const version = `/flow_versions/${VERSION}`
  const href = `${version}/skips`
  const record = `/quotes/${QUOTE}`
  it.each([true, false])('offers only flows started by this resource, including a date, present %s', async (present) => {
    const { asked } = open(record, {
      config: { ...config, lists: [{ ...link('/quotes', 'Quotes', 'quote'), resource: 'quote' }] },
      answers: ({ path }) => {
        if (path === record) return { body: { _links: { self: { href: record } }, _fields: [], id: QUOTE, name: 'Two tables', version: 1 } }
        if (path === '/flows') return collectionOf('/flows', [], [
          { id: uuid(9), title: 'Other', trigger_type: 'payout.create' },
          ...(present ? [{ id: FLOW, title: 'Due today', trigger_type: 'at:quote' }] : []),
        ])
        return undefined
      },
    })
    await whole()
    await waitFor(() => { expect(asked.some((a) => a.path === '/flows')).toBe(true) })
    if (!present) {
      expect(screen.queryByText('Why didn’t a run start?')).toBeNull()
      return
    }
    fireEvent.click(await screen.findByText('Why didn’t a run start?'))
    const choice = await screen.findByRole('combobox', { name: 'Choose a flow' })
    expect(choice.textContent).toContain('Due today')
    expect(choice.textContent).not.toContain('Other')
  })

  it.each([version, record])('asks about the chosen record and version from %s', async (path) => {
    const { writes } = open(path, {
      config: { ...config, lists: [{ ...link('/quotes', 'Quotes', 'quote'), resource: 'quote' }] },
      answers: ({ path: here }) => {
        if (here === '/flow_versions') return collectionOf(here, [], [VERSION, NEXT, uuid(9)].map((id) => ({ id, flow_id: FLOW, definition: flowOf(approve), created_at: LONG_AGO })))
        if (here === href) return { body: { items: [{ at: LATER, reason: 'not_matched' }, { at: NOW, reason: 'unread' }, { at: LONG_AGO, reason: 'live_run' }] } }
        const doc = (body: object) => ({ body: { _links: { self: { href: here } }, _fields: [], ...body } })
        if (here === record) return doc({ id: QUOTE, name: 'Two tables', version: 1 })
        if (here === version) return doc({ id: VERSION, flow_id: FLOW, definition: flowOf(approve), created_at: LONG_AGO, _controls: { skips: { method: 'POST', href } } })
        return undefined
      },
    })
    if (path === record) fireEvent.click(await screen.findByText('Why didn’t a run start?'))
    if (path === record) {
      fireEvent.change(await screen.findByRole('combobox', { name: 'Choose a flow' }), { target: { value: FLOW } })
      const versions = await screen.findByRole('combobox', { name: 'Flow version' })
      expect(within(versions).getAllByRole('option').map((o) => o.textContent)).toEqual(['Version 3 · In force', 'Version 2', 'Version 1'])
    } else {
      fireEvent.click(await screen.findByRole('combobox', { name: 'Choose quote' }))
      fireEvent.click(await screen.findByRole('option'))
    }
    await says('Its conditions were not met at that time.')
    await says('The flow could not read this record.')
    await says('Another run of this flow was still active for this record.')
    expect(writes()).toEqual([{ path: href, body: { record_id: QUOTE } }])
  })
})

describe('expected outcomes', () => {
  it('explains an expired wait once when its wait row is also visible', async () => {
    const wait = { id: uuid(300), flow_run_id: RUN, node: 'approve', try: 1, status: 'timed_out', resource: 'quote', record_id: QUOTE, deadline: NOW, created_at: LONG_AGO, updated_at: NOW }
    open(PAGE, { definition: flowOf({ ...approve, expect: ['wait_timeout'] }), run: run({ status: 'completed', node: null, incident_code: null }), steps: [step('approve', 'failed', { no: { code: 'wait_timeout' } })], waits: [wait] })
    await says('The wait expired')
    expect(main()).not.toContain('It did not come by')
  })

  it.each([
    ['the matched row', { code: 'not_allowed', row: 'held', expected: true }, [{ row: 'held' }], 'done'],
    ['an unexpected row', { code: 'not_allowed', row: 'other' }, [{ row: 'held' }], 'bad'],
    ['a timeout', { code: 'wait_timeout' }, ['wait_timeout'], 'done'],
    ['a different code', { code: 'action_refused' }, ['unique_conflict'], 'bad'],
  ] as const)('marks %s from the recorded result', async (_, no, listed, mark) => {
    open(PAGE, { definition: flowOf({ ...approve, expect: listed }), run: run({ status: 'completed', node: null, incident_code: null }), steps: [step('approve', 'failed', { no })] })
    await waitFor(() => { expect(document.querySelector('[data-mark]')?.getAttribute('data-mark')).toBe(mark) })
    if (no.code === 'wait_timeout') expect(main()).toContain('The wait expired')
  })
})

describe('what a version of a flow needs', () => {
  const path = `/flow_versions/${NEXT}`
  const href = `${path}/requirements`
  const activate = `/flows/${FLOW}/activate`
  const review = (reply?: () => Answer | Promise<Answer>, definition = flowOf(approve, pay)) => open(path, {
    answers: ({ path: here }) => {
      const doc = (body: object) => ({ body: { _links: { self: { href: here } }, _fields: [], ...body } })
      if (here === path) return doc({ id: NEXT, version: 1, flow_id: FLOW, definition, created_at: NOW, _controls: reply === undefined ? {} : { requirements: { method: 'POST', href } } })
      if (here === `/flows/${FLOW}`) return doc({ id: FLOW, version: 2, title: 'Small quotes', active_version_id: VERSION, _controls: { activate: { method: 'POST', href: activate, headers: { 'If-Match': '"2"' } } } })
      if (here === href) return reply?.()
      return undefined
    },
  })

  it('links to the words of the note about a wait', async () => {
    const sources = [{ step_id: 'hold', field: '/definition/steps/0/wait/record/id' }]
    const definition = flowOf({ stepId: 'hold', wait: { record: { resource: 'quote', id: '$input.id' }, until: { field: 'status', eq: 'approved' } } })
    review(() => ({ body: { requirements: [{ verdict: 'denied', sources }] } }), definition)
    const fieldLink = await screen.findByRole('link', { name: 'Which one' })
    expect(fieldLink.getAttribute('href')).toBe('#flow-field-hold-which')
    expect(fieldLink.classList.contains('min-w-6')).toBe(true)
  })

  it('uses both precise sources and never guesses a link from the phase', async () => {
    const sources = [{ step_id: 'pay', field: '/definition/steps/1/requestBody/amount' }, { step_id: 'approve', field: '/definition/steps/0/parameters/id' }]
    review(() => ({ body: { requirements: [{ phase: 'step', operation: 'get', resource: 'quote', verdict: 'denied', sources }, { phase: 'step', operation: 'approve', resource: 'quote', verdict: 'denied' }] } }))
    await says('Denied by the current rule')
    const links = screen.getAllByRole('link', { name: /Go to step/ })
    expect(links.map((anchor) => anchor.title)).toEqual(sources.map((source) => source.field))
    expect(links.map((anchor) => anchor.getAttribute('href'))).toEqual(['#flow-step-pay', '#flow-step-approve'])
    expect(screen.getAllByRole('link').map((anchor) => anchor.getAttribute('href')).filter((to) => to?.startsWith('#flow-field'))).toEqual(['#flow-field-pay-body-amount', '#flow-field-approve-with-id'])
  })

  it('links the same field to each writer, including a child and its undo', async () => {
    const nested = { stepId: 'each', each: { operationId: 'list_quotes' }, steps: [{ ...pay, stepId: 'second' }] }
    const sources = [
      { step_id: 'pay', field: '/definition/steps/0/requestBody/amount' },
      { step_id: 'second', field: '/definition/steps/1/steps/0/requestBody/amount' },
      { step_id: 'second', field: '/definition/steps/1/steps/0/compensate/parameters/id' },
    ]
    review(() => ({ body: { requirements: [{ verdict: 'denied', sources }] } }), flowOf(pay, nested))
    await says('Denied by the current rule')
    for (const target of ['pay-body-amount', 'second-body-amount', 'second-undo-with-id']) {
      expect(document.querySelector(`a[href="#flow-field-${target}"]`)).not.toBeNull()
      expect(document.getElementById(`flow-field-${target}`)?.tabIndex).toBe(-1)
    }
  })

  it('explains the phase, each verdict, an unfamiliar answer and the next time', async () => {
    review(() => ({ body: { next: LATER, requirements: ['allowed', 'denied', 'unknown', 'perhaps'].map((verdict) => ({ phase: 'before', operation: 'get', resource: 'quote', fields: [verdict], verdict, reason: 'Check the record.' })) } }))
    await says(/Next time if activated now at/)
    expect(main()).toMatch(/Allowed by the current rule.*Before the run.*allowed/)
    expect(main()).toMatch(/Denied by the current rule.*denied/)
    expect(main()).toMatch(/Needs review.*unknown.*Needs review.*perhaps/)
    expect(main()).not.toContain(VERSION)
  })

  it('says why in words of its own for each code, and for one it does not know that it cannot be told', async () => {
    const row = (operation: string, more: object) => ({ phase: 'run', operation, resource: 'quote', fields: [], verdict: 'denied', ...more })
    review(() => ({ body: { requirements: [row('list', { reason: 'every_record' }), row('patch', { reason: 'field_changes', field: 'due_at' }), row('approve', { reason: 'field_from', field: 'status', from: ['draft', 'sent'] }), row('delete', { reason: 'refused' }), row('get', { reason: 'each_record' }), row('create', { reason: 'a_new_one' })] } }))
    await says(/Denied by the current rule/)
    for (const words of ['The current rule allows this operation on every record.', 'The rule allows this step when “Due at” changes.', 'The rule allows this step when “Status” changes from Draft or Sent.', 'The current rule refuses this operation.', 'Check conditions, membership and field limits for each record.', 'Needs review']) expect(main()).toContain(words)
    expect(main()).not.toMatch(/a_new_one|every_record/)
  })

  it.each([true, false])('says when the report is unavailable, control offered %s', async (offered) => {
    const { asked } = review(offered ? () => problemOf(403, 'Forbidden', 'no') : undefined)
    await says('Needs review')
    expect(asked.filter((a) => a.path === href)).toHaveLength(offered ? 1 : 0)
    expect(main()).not.toContain('Allowed by the current rule')
  })

  it('keeps the question open for a fresh review when a late read returns a different rule', async () => {
    let checks = 0
    let resolve: () => void = () => undefined
    const promise = new Promise<void>((done) => { resolve = done })
    const { writes } = review(() => {
      const answer = { body: { requirements: [{ phase: 'step', operation: 'create', resource: 'payout', verdict: ++checks === 1 ? 'allowed' : 'denied', fields: [], reason: 'Check the record.' }] } }
      return checks === 2 ? promise.then(() => answer) : answer
    })
    await says('Allowed by the current rule')
    await pressOnceReady('Put in force…')
    await agree('Put in force')
    expect(screen.getByRole('alertdialog')).toBeTruthy()
    await act(async () => { resolve(); await promise })
    await waitFor(() => { expect(screen.getByRole('alertdialog').textContent).toContain('The review changed') })
    expect(within(screen.getByRole('alertdialog')).queryByRole('button', { name: 'Put in force' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Review again' }))
    await says('Denied by the current rule')
    expect(writes().some((a) => a.path === activate)).toBe(false)
  })
})

const setting = (key: string, more: object) => ({ [key]: { schema: { type: 'integer', minimum: 60_000, maximum: 7_776_000_000, 'x-z0-unit': 'ms' }, default: 604_800_000, live: true, redacted: false, description: `About ${key}.`, ...more } })
const PORT = { schema: { type: 'integer' }, default: 25 }
const SETTINGS = { ...setting('shop.mail.host', { redacted: true, default: undefined, schema: { type: 'string' } }), ...setting('shop.mail.in.port', PORT), ...setting('shop.mail.out.port', PORT), ...setting('shop.api.wait', {}), ...setting('shop.api.host', { redacted: true, default: undefined, schema: { type: 'string' } }), ...setting('shop.api.fixed', { pinned: true }), ...setting('shop.api.later', { live: false }), ...setting('shop.api.old', {}), ...setting('z0.data.keep_for', { default: 0, description: 'read as z0.data.keep_for@<resource>' }) }
const stored = (n: number, key: string, value: string, more: object = {}) => ({ id: uuid(n), version: 1, key, value, status: 'active', redacted: false, _controls: { patch: { method: 'PATCH', href: `/settings/${uuid(n)}`, type: 'application/merge-patch+json' }, delete: { method: 'DELETE', href: `/settings/${uuid(n)}` } }, ...more })
const SECRET = 'db-7.internal.example'
const RECORDS = [stored(61, 'shop.api.wait', '1209600000'), stored(62, 'shop.api.host', JSON.stringify(SECRET), { redacted: true }), stored(63, 'shop.api.old', '999', { status: 'out_of_bounds' }), stored(64, 'shop.gone.key', JSON.stringify(SECRET), { redacted: true }), stored(65, 'z0.data.keep_for@quote', '2592000000')]
const settings = (path = '/settings', more: (asked: Asked) => Answer | undefined = () => undefined, records: readonly Json[] = RECORDS) =>
  open(path, {
    answers: (a) => {
      const own = more(a)
      if (own !== undefined) return own
      if (a.path === '/openapi.json') return { body: { 'x-z0-settings': SETTINGS } }
      if (a.path === '/settings' && a.init.method === 'GET') return collectionOf('/settings', [{ name: 'key', type: 'string' }], records, undefined, { create: { method: 'POST', href: '/settings', type: 'application/json' } })
      const one = records.find(({ id }) => a.path === `/settings/${String(id)}`)
      return one === undefined || a.init.method !== 'GET' ? undefined : { body: { _links: { self: { href: a.path } }, _fields: [{ name: 'key', type: 'string' }, { name: 'value', type: 'string' }], ...one } }
    },
  })
const of = (key: string) => document.getElementById(key)?.textContent ?? ''

describe('the settings', () => {
  it('say what is in force in words, and the default only where it is another', async () => {
    settings()
    await screen.findByRole('heading', { level: 2, name: 'Shop: api' })
    expect(of('shop.api.wait')).toContain('14 daysunless changed: 7 days')
    expect(of('shop.api.later')).toContain('7 days')
    expect(of('shop.api.later')).not.toContain('unless changed')
    expect(of('shop.api.later')).toContain('A change counts once the app is started again.')
    expect(of('shop.api.old')).toContain('7 daysThe changed value does not count')
    expect(of('z0.data.keep_for')).toContain('Never, unless a kind of record says otherwise below')
    expect(of('z0.data.keep_for@quote')).toMatch(/^Delete old records: Quote.*30 days/)
    expect(main()).not.toMatch(/\d{6,}/)
  })

  it('never draw what is sealed, and say of a pinned one that it is read alone', async () => {
    settings()
    await screen.findByRole('heading', { level: 2, name: 'Shop: api' })
    expect(of('shop.api.host')).toContain('Not shown')
    expect(document.body.textContent).not.toContain(SECRET)
    expect(of('shop.api.fixed')).toContain('Set by the deployment')
    expect(within(document.getElementById('shop.api.fixed') ?? document.body).queryAllByRole('button')).toEqual([])
    fireEvent.click(within(document.getElementById('shop.api.host') ?? document.body).getByRole('button', { name: 'Change…: Host' }))
    await screen.findByRole('dialog')
    expect(document.body.innerHTML).not.toContain(SECRET)
  })

  it('are changed in the units a person thinks in, and refuse here what is out of their bounds', async () => {
    const { writes } = settings('/settings', (a) => (a.init.method === 'PATCH' ? { body: { _links: { self: { href: a.path } }, ...RECORDS[0], version: 2 } } : undefined))
    fireEvent.click(await screen.findByRole('button', { name: 'Change…: Wait' }))
    const form = await screen.findByRole('dialog')
    const days = within(form).getByLabelText<HTMLInputElement>('Days')
    expect(days.value).toBe('14')
    expect([days, within(form).getByLabelText<HTMLInputElement>('Hours')].map(({ required }) => required)).toEqual([true, false]) // (one of them is enough)
    const save = within(form).getByRole('button', { name: 'Save' })
    await waitFor(() => { expect(save.getAttribute('aria-disabled')).not.toBe('true') }, { timeout: 3000 })
    fireEvent.change(days, { target: { value: '100' } })
    fireEvent.click(save)
    await within(form).findByText('Not more than 90 days.')
    fireEvent.change(days, { target: { value: 'many' } })
    fireEvent.blur(days)
    await within(form).findByText('Write whole numbers, such as 14 days.')
    fireEvent.change(days, { target: { value: '30' } })
    fireEvent.change(within(form).getByLabelText('Hours'), { target: { value: '12' } })
    fireEvent.click(save)
    await waitFor(() => { expect(writes()).toEqual([{ path: `/settings/${uuid(61)}`, body: { value: '2635200000' } }]) })
  })

  it('make the record of one that nobody has changed, for one kind of record where each has its own', async () => {
    const { writes } = settings('/settings', (a) => (a.init.method === 'POST' ? { status: 201, body: { _links: { self: { href: '/settings/x' } } } } : undefined))
    fireEvent.click(await screen.findByRole('button', { name: 'Set for one kind…: Delete old records' }))
    const form = await screen.findByRole('dialog')
    expect(within(form).getByLabelText<HTMLSelectElement>('For which kind of record').options.length).toBeGreaterThan(3)
    fireEvent.change(within(form).getByLabelText('For which kind of record'), { target: { value: 'payout' } })
    fireEvent.change(within(form).getByLabelText('Days'), { target: { value: '10' } })
    const save = within(form).getByRole('button', { name: 'Save' })
    await waitFor(() => { expect(save.getAttribute('aria-disabled')).not.toBe('true') }, { timeout: 3000 })
    fireEvent.click(save)
    await waitFor(() => { expect(writes()).toEqual([{ path: '/settings', body: { key: 'z0.data.keep_for@payout', value: '864000000' } }]) })
  })

  it('say that a change needs a second person, without the button that asks', async () => {
    settings('/settings', (a) => (a.init.method === 'PATCH' ? { status: 403, body: { status: 403, title: 'Forbidden', code: 'forbidden', decision: 'setting', row: 'needs-approval', approvable: true } } : undefined))
    fireEvent.click(await screen.findByRole('button', { name: 'Change…: Wait' }))
    const form = await screen.findByRole('dialog')
    const save = within(form).getByRole('button', { name: 'Save' })
    await waitFor(() => { expect(save.getAttribute('aria-disabled')).not.toBe('true') }, { timeout: 3000 })
    fireEvent.click(save)
    expect((await within(form).findByRole('alert')).textContent).toContain('A second person has to approve this first.')
  })

  it.each([
    ['one in words', RECORDS[0], 'delete_setting', {}, 'Back to the default: “Wait” of “Shop: api”?', 'About shop.api.wait.Now14 daysAfter7 days'],
    ['a change in words', RECORDS[0], 'patch_setting', { value: '2592000000' }, 'Change the setting “Wait” of “Shop: api”?', 'About shop.api.wait.Now14 daysAfter30 days'],
    ['one that nobody has changed, in words', undefined, 'create_setting', { key: 'shop.api.later', value: '2592000000', redacted: true, status: 'inactive' }, 'Change the setting “Later” of “Shop: api”?', 'About shop.api.later.Now7 daysAfter30 days'],
    ['a sealed one by nothing', RECORDS[1], 'patch_setting', { value: true }, 'Change the setting “Host” of “Shop: api”?', 'About shop.api.host.a new value, not shown'],
    ['one of another part of the app with the same name', stored(66, 'shop.mail.host', '"x"', { redacted: true }), 'patch_setting', { value: true }, 'Change the setting “Host” of “Shop: mail”?', 'About shop.mail.host.a new value, not shown'],
    ['one that reads as another does, by its whole key', stored(67, 'shop.mail.in.port', '7'), 'patch_setting', { value: '8' }, 'Change the setting “Port” of “Shop: mail” (shop.mail.in.port)?', 'Now7After8'],
  ])('are approved as they read: %s', async (_, record, operation, input, question, text) => {
    settings(`/approval_requests/${REQUEST}`, (a) => {
      if (a.path === `/approval_requests/${REQUEST}`) return { body: { _links: { self: { href: a.path } }, _fields: [], ...ACTIVATE, operation, resource: 'setting', record_id: record?.['id'], record_version: 1, input } }
      return a.path === '/approvals' ? collectionOf('/approvals', [], [], undefined, { create: { method: 'POST', href: '/approvals', type: 'application/json', fields: [] } }) : undefined
    }, record === undefined ? RECORDS : [...RECORDS, record])
    await screen.findByRole('heading', { level: 1, name: question })
    await says(text)
    await waitFor(() => { expect(button('Approve')).not.toBeNull() })
    expect(document.body.textContent).not.toMatch(new RegExp(`${SECRET}|1209600000`))
  })

  it.each([
    ['a part that the page has no word for', { value: '2592000000', note: 'and this' }],
    ['the key of another setting', { value: '2592000000', key: 'shop.api.old' }],
  ])('are approved by nobody when the request has %s', async (_, input) => {
    settings(`/approval_requests/${REQUEST}`, (a) => {
      if (a.path === `/approval_requests/${REQUEST}`) return { body: { _links: { self: { href: a.path } }, _fields: [], ...ACTIVATE, operation: 'patch_setting', resource: 'setting', record_id: RECORDS[0]?.['id'], record_version: 1, input } }
      return a.path === '/approvals' ? collectionOf('/approvals', [], [], undefined, { create: { method: 'POST', href: '/approvals', type: 'application/json', fields: [] } }) : undefined
    })
    await screen.findByRole('heading', { level: 1, name: /Change the setting/ })
    await whole()
    expect(button('Approve')).toBeNull()
  })
})

it('names the failed cell of a calculation in the reason for stopping', async () => {
  open(PAGE, { definition: flowOf({ stepId: 'fee', compute: { total: { '/': [10, 0] }, other: 2 } }), run: run({ node: 'fee', incident_code: 'value' }), steps: [step('fee', 'failed', { no: { code: 'value', cell: 'total' } })] })
  await whole()
  await says('Could not work out “total”.')
})

it.each(['too_large', 'value'])('names the calculation that stopped with %s in the heading and history', async code => {
  open(PAGE, { definition: flowOf({ stepId: 'work_out', compute: { total: 1 } }, { stepId: 'big', compute: { fee: 2 } }), run: run({ node: 'big', incident_code: code }), steps: [step('work_out', 'completed'), step('big', 'failed', { no: { code } })] })
  await whole()
  if (code === 'too_large') expect(main()).toContain('64 KiB')
  expect(main()).toContain('at “Big”')
  expect(screen.getByText('Work out')).toBeTruthy()
  expect(screen.getByText('Big')).toBeTruthy()
  expect(main()).not.toContain('Refused,')
})

it.each([['too_large', 'The results of “Big” together exceed 64 KiB'], ['value', 'Something “Big” needs is missing']])('explains %s beside the stopped run in the list', async (code, brief) => {
  open('/flow_runs', { definition: flowOf({ stepId: 'big', compute: { total: 2 } }), run: run({ node: 'big', incident_code: code }), steps: [step('big', 'failed', { no: { code } })] })
  const list = await screen.findByRole('list', { name: 'Stopped' })
  await within(list).findByText(brief)
})

it('PreviewLateReply drops an earlier sample and a result after the control disappears', async () => {
  const path = `/flow_versions/${NEXT}`
  const href = `${path}/preview`
  let enabled = true
  let release: () => void = () => undefined
  const delayed = new Promise<void>((done) => { release = done })
  const reply = (amount: number) => ({ body: { version_id: NEXT, at: NOW, effects_sent: 0, trigger: 'assumed', complete: false, steps: [{ step_id: 'pay', status: 'would_call', operationId: 'create_payout', parameters: {}, requestBody: { amount }, sources: [{ field: '/definition/steps/0/requestBody/amount', reads: ['$input.amount'] }] }] } })
  const { asked } = open(path, { answers: ({ path: here, init }) => {
    if (here === path) return { body: { _links: { self: { href: path } }, id: NEXT, version: 1, flow_id: FLOW, definition: flowOf(pay), created_at: NOW, _controls: enabled ? { preview: { method: 'POST', href, type: 'application/json' } } : {} } }
    if (here === href) return typeof init.body === 'string' && init.body.includes('111') ? delayed.then(() => reply(111)) : reply(222)
    return undefined
  } })
  fireEvent.click(await screen.findByRole('button', { name: 'Try this flow' }))
  fireEvent.click(screen.getByRole('button', { name: 'My own sample' }))
  expect.soft(button('My own sample')?.getAttribute('data-variant')).toBe('default')
  expect.soft(button('Existing record')?.getAttribute('data-variant')).toBe('outline')
  const sample = screen.getByRole('textbox', { name: 'Sample record' })
  const change = (amount: number) => fireEvent.change(sample, { target: { value: JSON.stringify({ amount }) } })
  change(111)
  fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
  await waitFor(() => { expect(asked.some((a) => a.path === href)).toBe(true) })
  change(222)
  expect(asked.find((a) => a.path === href)?.init.signal?.aborted).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
  await says('222')
  await act(async () => { release(); await delayed })
  expect.soft(screen.queryByRole('link', { name: 'Create payout' })?.getAttribute('href')).toBe('#flow-step-pay')
  expect(main()).not.toContain('111')
  expect(main()).toContain('$input.amount')
  change(333)
  expect(main()).not.toContain('222')
  fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
  await says('222')
  enabled = false
  fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
  await waitFor(() => { expect(button('Try this flow')).toBeNull() })
  expect(main()).not.toContain('333')
  expect(main()).not.toContain('222')
})

it.each([
  [{ deadline: '2001-01-01T00:00:00Z', on_timeout: 'wait_timeout' }, 'The deadline has already passed.', 'continues with the code wait_timeout.'],
  [{ default_timeout: true, on_timeout: 'incident' }, "The app's default timeout applies.", 'A timeout would stop the run.'],
] as const)('Preview explains the wait %j', async (wait, deadline, result) => {
  const path = `/flow_versions/${NEXT}`
  const href = `${path}/preview`
  open(path, { answers: ({ path: here }) => {
    if (here === path) return { body: { _links: { self: { href: path } }, id: NEXT, version: 1, flow_id: FLOW, definition: flowOf({ stepId: 'hold', wait: { record: { resource: 'quote', id: '$input.id' }, until: { field: 'status', eq: 'approved' } } }), created_at: NOW, _controls: { preview: { method: 'POST', href, type: 'application/json' } } } }
    if (here === href) return { body: { version_id: NEXT, at: NOW, effects_sent: 0, trigger: 'assumed', complete: false, steps: [{ step_id: 'hold', status: 'waiting', code: 'future_unknown', wait }] } }
    return undefined
  } })
  fireEvent.click(await screen.findByRole('button', { name: 'Try this flow' }))
  const id = screen.getByRole('textbox', { name: 'Record ID' })
  fireEvent.change(id, { target: { value: QUOTE } })
  expect.soft(id.closest('form')).not.toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
  await says('Would wait here')
  expect.soft(main()).toContain(deadline)
  expect.soft(main()).toContain(result)
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  fireEvent(document, new Event('visibilitychange'))
  expect(main()).toContain('Would wait here')
})

const fee = { stepId: 'fee', compute: { total: { '+': [40, 7] }, zero: 0, empty: null, flag: false, memo: '' } }
const computed = { total: 47, zero: 0, empty: null, flag: false, memo: '' }

function expectCells(scope: HTMLElement) {
  for (const [name, value] of Object.entries(computed)) {
    const cell = within(scope).getByText(name, { selector: 'dt bdi' }).closest('dt')
    expect(cell?.nextElementSibling?.textContent).toBe(JSON.stringify(value))
  }
}

it('Preview draws the result of each cell and names the failed cell', async () => {
  const path = `/flow_versions/${NEXT}`
  const href = `${path}/preview`
  const definition = { steps: [fee, { stepId: 'ratio', compute: { net: { '/': [1, 0] } } }] }
  open(path, { answers: ({ path: here }) => {
    if (here === path) return { body: { _links: { self: { href: path } }, id: NEXT, version: 1, flow_id: FLOW, definition, created_at: NOW, _controls: { preview: { method: 'POST', href, type: 'application/json' } } } }
    if (here === href) return { body: { version_id: NEXT, at: NOW, effects_sent: 0, trigger: 'assumed', complete: false, steps: [
      { step_id: 'fee', status: 'computed', outputs: computed },
      { step_id: 'ratio', status: 'blocked', code: 'value', field: '/definition/steps/1/compute/net' },
    ] } }
    return undefined
  } })
  fireEvent.click(await screen.findByRole('button', { name: 'Try this flow' }))
  fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
  await says('Could not work out “net”.')
  const result = screen.getByRole('link', { name: 'Fee' }).closest('li')
  if (!result) throw new Error('Missing fee result')
  expectCells(result)
  expect(screen.getByRole('link', { name: 'Ratio' }).getAttribute('href')).toBe('#flow-step-ratio')
  expect(document.getElementById('flow-field-fee-cell-total')).not.toBeNull()
})

it('a run draws the same cells as the preview', async () => {
  open(PAGE, { definition: flowOf(fee), run: run({ status: 'completed', node: 'fee', incident_code: '' }), steps: [step('fee', 'completed', { ok: computed })] })
  await whole()
  expectCells(screen.getByRole('main'))
})
