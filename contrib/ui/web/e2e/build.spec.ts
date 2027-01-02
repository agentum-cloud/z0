// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// An owner who writes no JSON builds a flow on its page, from a ready-made rule to runs that have ended: a wait and what follows it, and an "if" of four ways, each of which the real
// driver takes (TestALineIsChangedInABrowser).
import type { Locator, Page } from '@playwright/test'
import { chooseFor, go, looksRight, main, putInForce, readIt, tick } from './choose'
import { OWNERS, addALine, amount, begin, choose, line, lines, look, nameIt, opened, pick, press, said, save } from './lines'
import { call, expect, field, inLargeText, test } from './page'

test.describe.configure({ mode: 'serial' })
test.use({ actionTimeout: 10_000 })

const steps = (page: Page) => main(page).getByRole('list', { name: 'The steps of the flow', exact: true })
const form = (page: Page) => main(page).locator('[data-form]')
const title = (page: Page, name: string) => expect(form(page).getByRole('heading', { level: 2, name, exact: true })).toBeVisible()
/** What somebody presses and chooses, one by one. */
let presses = 0
/** Presses a button with the keyboard, once it is there and in the window. */
async function hit(button: Locator) {
  await expect(button).toBeVisible()
  await button.scrollIntoViewIfNeeded()
  await expect(button).toBeInViewport()
  await button.press('Enter')
  presses++
}
const hitForm = (page: Page, name: string | RegExp) => hit(form(page).getByRole('button', { name, exact: true }))
async function select(page: Page, label: string, value: string) {
  const box = form(page).getByRole('combobox', { name: label, exact: true })
  await expect(box.getByRole('option', { name: value, exact: true })).toBeAttached()
  await box.selectOption({ label: value })
  presses++
}
/** A new step from the menu of a plus. */
async function add(page: Page, after: string, kind: RegExp) {
  await hit(steps(page).getByRole('button', { name: after, exact: true }))
  const item = page.getByRole('menuitem', { name: kind })
  await expect(item).toBeVisible()
  await item.press('Enter')
  presses++
  await expect(page.getByRole('menu')).toHaveCount(0)
}
/** Another size of the window, and the form where it stands then: under its step on a phone. */
async function resize(page: Page, size: { width: number, height: number }) {
  await page.setViewportSize(size)
  await expect(steps(page).locator('[data-form]')).toHaveCount(size.width === 390 ? 1 : 0)
  await expect(form(page)).toHaveCount(1)
}
async function pictures(page: Page, name: string) {
  for (const dark of process.env['Z0_UI_PICTURES'] === undefined ? [] : [true, false]) {
    await page.evaluate((isDark) => { document.documentElement.classList.toggle('dark', isDark) }, dark)
    await look(page, `${name}${dark ? '-dark' : ''}`)
  }
}
/** What is chosen is on a phone and on a desk, with a picture of each, in the light and in the dark. */
async function looksAt(page: Page, name: string, at?: Locator) {
  for (const size of [{ width: 390, height: 844 }, { width: 1280, height: 900 }]) {
    await resize(page, size)
    await at?.evaluate((one) => { one.scrollIntoView({ block: 'center' }) })
    await pictures(page, name)
    await looksRight(page, true)
  }
}
/** The definition that stands on the page. */
async function written(page: Page): Promise<unknown> {
  const whole = main(page).getByRole('textbox', { name: 'The whole flow, as it is written' })
  if (await whole.count() === 0) await main(page).getByRole('button', { name: 'Exactly as it is written' }).last().press('Enter')
  return JSON.parse(await whole.inputValue())
}
async function saveFlow(page: Page) {
  const button = page.getByRole('button', { name: 'Save as a new version', exact: true })
  await expect(button).toHaveAttribute('aria-disabled', 'false')
  await hit(button)
  await expect(page).toHaveURL(/\/flow_versions\/[0-9a-f-]{36}$/)
  await expect(main(page)).toContainText('What this flow needs')
}
async function force(page: Page) {
  const put = main(page).getByRole('button', { name: 'Put in force…' })
  await expect(put).toBeEnabled()
  await put.press('Enter')
  const yes = page.getByRole('alertdialog').getByRole('button', { name: 'Put in force', exact: true })
  await expect(yes).toHaveAttribute('aria-disabled', 'false')
  await yes.press('Enter')
  await expect(main(page)).toContainText('This version is in force.')
}
/** A flow with nothing in it, and the path of its page. */
async function newFlow(page: Page, name: string, called: string): Promise<string> {
  await go(page, 'lan', '/flows')
  await main(page).getByRole('link', { name: 'New flow' }).press('Enter')
  await field(page, 'Name').fill(name)
  await expect(main(page)).not.toContainText('Active version')
  await field(page, 'Title').fill(called)
  await page.getByRole('button', { name: 'Create', exact: true }).press('Enter')
  await expect(page.getByRole('heading', { level: 1, name: called })).toBeVisible()
  return new URL(page.url()).pathname.replace('/app', '')
}
async function build(page: Page, called: string) {
  await hit(main(page).getByRole('link', { name: 'New version', exact: true }))
  await expect(page.getByRole('heading', { level: 1, name: `Edit “${called}”` })).toBeVisible()
  await expect(steps(page)).toBeVisible()
}
/** How the one run about a record has ended. */
async function ended(page: Page, record: string, status: string): Promise<Record<string, unknown>> {
  let run: Record<string, unknown> = {}
  await expect.poll(async () => {
    const [found] = (await call(page, 'GET', `/flow_runs?record_id=${record}`)).body['items'] as Record<string, unknown>[]
    run = found ?? {}
    return run['status']
  }, { timeout: 60_000 }).toBe(status)
  return run
}

test('what nobody approves in three days is cancelled, and never above 1,000, by the screens alone', async ({ page }) => {
  test.setTimeout(300_000)
  await page.setViewportSize({ width: 1280, height: 900 })
  await chooseFor(page, 'invoice', 'invoices')
  await tick(page, /^Everybody together/)
  await readIt(page)
  await putInForce(page)
  const ofFlow = await newFlow(page, 'late', 'Late invoices')

  presses = 0
  await build(page, 'Late invoices')
  await title(page, 'What starts it')
  await looksAt(page, 'empty')
  await select(page, 'Started by', 'Invoice')
  await hit(steps(page).getByRole('button', { name: 'Wait for a state', exact: true }))
  await title(page, 'Wait for the invoice')
  await expect(form(page)).toBeFocused()
  await expect(form(page).getByLabel('Days')).toHaveValue('3')
  await hitForm(page, 'Approved')
  await add(page, 'Add a step after “Wait for the invoice”', /^Call an action/)
  await select(page, 'What it does', 'Cancel invoice')
  await title(page, 'Cancel invoice')
  await hitForm(page, 'The time of “Wait for the invoice” ran out')
  await expect(form(page).getByRole('button', { name: 'Change the condition' })).toBeFocused()
  // somebody may cancel one by hand, and then there is nothing to cancel
  await expect(form(page).getByRole('note')).toContainText('“Cancel” does not start from Cancelled.')
  await hitForm(page, 'End the wait at Cancelled too')
  await expect(form(page).getByRole('note')).toHaveCount(0)
  // what the rule refuses the flow for certain is said at once, and granted by nobody
  await expect(form(page).getByRole('alert')).toContainText('the flow may not do this to any record')
  await expect(form(page).getByRole('group', { name: 'A refusal that is expected' }).getByRole('button', { name: 'Approved stays', exact: true })).toBeVisible()
  await looksAt(page, 'step')
  const wants = (timeout: string, more: object = {}) => ({
    trigger: { type: 'invoice.create' }, steps: [
      { stepId: 'wait_for_the_invoice', expect: ['wait_timeout'], wait: { record: { resource: 'invoice', id: '$input.id' }, until: { field: 'status', in: ['approved', 'cancelled'] }, timeout } },
      { stepId: 'cancel_invoice', when: { field: '$steps.wait_for_the_invoice.code', ne: null }, operationId: 'cancel_invoice', parameters: { id: '$input.id' }, ...more },
    ],
  })
  expect(await written(page)).toEqual(wants('72h'))
  await saveFlow(page)
  expect(presses).toBe(10)

  // the report says what is refused, leads to each step, and to the page on which the rule is changed
  await expect(main(page)).toContainText('Denied by the current rule')
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 900 })
    await looksRight(page, true)
  }
  for (const [name, id] of [[/Go to step 1/, 'wait_for_the_invoice'], [/Go to step 2/, 'cancel_invoice']] as const) {
    await main(page).getByRole('link', { name }).first().press('Enter')
    await expect(main(page).locator(`#flow-step-${id}`)).toBeFocused()
  }
  await main(page).locator('a[href="#flow-field-cancel_invoice-with-id"]').first().press('Enter')
  await expect(main(page).locator('#flow-field-cancel_invoice-with-id')).toBeFocused()
  await main(page).getByRole('link', { name: 'Edit the rule · Invoices' }).press('Enter')
  await expect(lines(page)).toBeVisible()

  // "A person decides" refuses every flow: this one is let out of it
  await choose(page, 'A person decides')
  await expect(said(page, 'A person decides').locator('[data-cell="who"]')).toContainText('Whoever is not a person')
  await press(page, 'Except a flow')
  await pick(page, 'Late invoices')
  await expect(said(page, 'A person decides').locator('[data-cell="who"]')).toContainText('Except: the flow Late invoices')

  // two lines for it: what it may, and what it may not
  const forTheFlow = async () => {
    await addALine(page)
    await press(page, 'A flow')
    await pick(page, 'Late invoices')
    await expect(opened(page).getByRole('group', { name: 'How they come to the app' })).toHaveCount(0)
  }
  await forTheFlow()
  await press(page, 'Cancel')
  await expect(opened(page)).toContainText('Whoever does this has to see the invoice.')
  await press(page, 'See')
  await expect(opened(page)).not.toContainText('has to see the invoice')
  await expect(opened(page).getByRole('button', { name: 'Needs a yes' })).toHaveCount(0)
  await expect(opened(page).getByRole('textbox', { name: 'What this line is called' })).toHaveValue('') // (what a line is for is said by who makes it)
  await nameIt(page, 'Late invoices are cancelled')
  await forTheFlow()
  await press(page, 'Refused')
  await press(page, 'Cancel')
  await amount(page, 'Amount', '1000')
  await nameIt(page, 'Never above 1,000')
  await expect(said(page, 'Never above 1,000')).toContainText('Amount > 1000')
  await expect(line(page, 'Never above 1,000')).toBeVisible()
  await save(page)
  await putInForce(page)

  // the line has a name now, so a version can say that the flow goes on after it; and for this trial the wait is a short one
  await go(page, 'lan', ofFlow)
  await build(page, 'Late invoices')
  await hit(steps(page).getByRole('button', { name: /^1 · Wait for the invoice/ }))
  await form(page).getByLabel('Days').fill('')
  await form(page).getByLabel('Seconds').fill('12')
  await hit(steps(page).getByRole('button', { name: /^2 · Cancel invoice/ }))
  await hitForm(page, 'Never above 1,000')
  await expect(form(page).getByRole('alert')).toHaveCount(0)
  expect(await written(page)).toEqual(wants('12s', { expect: [{ row: expect.any(String) as unknown }] }))
  await saveFlow(page)
  await expect(main(page)).toContainText('Allowed by the current rule')
  await expect(main(page)).not.toContainText('Denied by the current rule')
  await force(page)

  // what becomes of four invoices: left alone, changed to more than the rule lets it cancel, approved, and cancelled by hand
  const invoice = async (amountOf: string) => String((await call(page, 'POST', '/invoices', { customer: 'Florist', amount: amountOf, issued: '2026-11-01' })).body['id'])
  const [late, large, approved, byHand] = [await invoice('1000.00'), await invoice('80.00'), await invoice('90.00'), await invoice('70.00')]
  expect((await call(page, 'PATCH', `/invoices/${large}`, { amount: '5000.00' }, 1)).status).toBe(200)
  expect((await call(page, 'POST', `/invoices/${approved}/approve`, {}, 1)).status).toBe(200)
  expect((await call(page, 'POST', `/invoices/${byHand}/cancel`, {}, 1)).status).toBe(200)
  for (const [record, status] of [[late, 'cancelled'], [large, 'new'], [approved, 'approved'], [byHand, 'cancelled']] as const) {
    const { incident_code } = await ended(page, record, 'completed')
    expect([incident_code ?? null, (await call(page, 'GET', `/invoices/${record}`)).body['status']]).toEqual([null, status])
  }
  const run = await ended(page, large, 'completed')
  await go(page, 'lan', `/flow_runs/${String(run['id'])}`)
  await expect(main(page)).toContainText('Never above 1,000')
  await expect(main(page)).toContainText('The flow expected this.')
  await expect(main(page)).not.toContainText('It did not come by')
  await expect(main(page)).toContainText('which the flow expects.')
  await expect(main(page).locator('[data-mark="bad"]')).toHaveCount(0)

  await go(page, 'lan', `/invoices/${large}`)
  await main(page).getByText('Why didn’t a run start?', { exact: true }).press('Enter')
  await main(page).getByRole('combobox', { name: 'Choose a flow' }).selectOption({ label: 'Late invoices' })
  await expect(main(page).getByRole('combobox', { name: 'Flow version' })).toContainText('Version 2 · In force')
  const empty = 'No skipped starts to show for the last seven days.'
  await expect(main(page)).toContainText(empty)
  await main(page).getByRole('link', { name: 'Open this version' }).press('Enter')
  await main(page).getByRole('combobox', { name: /Choose invoice/i }).press('Enter')
  await page.getByRole('option').first().click()
  await expect(main(page)).toContainText(empty)
})

test('two changes to one invoice explain both skipped starts on the record and version', async ({ page }) => {
  const flow = await newFlow(page, 'changes', 'Invoice changes')
  const id = flow.replace(/^.*\//, '')
  await begin(page, 'invoice', [OWNERS, { key: 'small', when: { all: [{ field: '$actor.id', eq: id }, { field: '$request.action', in: ['get', 'list'] }, { field: 'amount', lt: 100 }] }, then: { effect: 'allow' } }])
  const definition = { trigger: { type: 'invoice.patch' }, steps: [{ stepId: 'pause', delay: '1h' }] }
  const saved = await call(page, 'POST', '/flow_versions', { flow_id: id, definition })
  expect(saved.status, JSON.stringify(saved.body)).toBe(201)
  const version = String(saved.body['id'])
  const flowRevision = Number((await call(page, 'GET', flow)).body['version'])
  expect((await call(page, 'POST', `${flow}/activate`, { active_version_id: version }, flowRevision)).status).toBe(200)
  const made = await call(page, 'POST', '/invoices', { customer: 'Bookbinders', amount: '10.00', issued: '2026-11-01' })
  expect(made.status).toBe(201)
  const record = String(made.body['id'])
  const path = `/invoices/${record}`
  expect((await call(page, 'POST', '/flow_runs', { flow_version_id: version, record_id: record })).status).toBe(201)
  for (const [revision, price, reason] of [[1, '20.00', 'live_run'], [2, '120.00', 'unread']] as const) {
    expect((await call(page, 'PATCH', path, { amount: price }, revision)).status).toBe(200)
    await expect.poll(async () => (await call(page, 'POST', `/flow_versions/${version}/skips`, { record_id: record })).body['items'], { timeout: 60_000 }).toContainEqual(expect.objectContaining({ reason }))
  }
  const both = async () => {
    await expect(main(page)).toContainText('Another run of this flow was still active for this record.')
    await expect(main(page)).toContainText('The flow could not read this record.')
  }
  await go(page, 'lan', path)
  await main(page).getByText('Why didn’t a run start?', { exact: true }).press('Enter')
  await main(page).getByRole('combobox', { name: 'Choose a flow' }).selectOption({ label: 'Invoice changes' })
  await both()
  await main(page).getByRole('link', { name: 'Open this version' }).press('Enter')
  await main(page).getByRole('combobox', { name: /Choose invoice/i }).press('Enter')
  await page.getByRole('option', { name: /Bookbinders/ }).click()
  await both()
})

test('an “if” of four ways is built, opened again as it was, and the driver takes each of them, or stops where it cannot be told', async ({ page }) => {
  test.setTimeout(300_000)
  await page.setViewportSize({ width: 1280, height: 900 })
  const ofFlow = await newFlow(page, 'by-price', 'By price')
  const id = ofFlow.replace(/^.*\//, '')
  await begin(page, 'estate', [OWNERS, { key: 'flow', when: { all: [{ field: '$actor.id', eq: id }, { field: '$request.action', in: ['get', 'list', 'patch'] }] }, then: { effect: 'allow' } }])
  await go(page, 'lan', ofFlow)
  await build(page, 'By price')
  await select(page, 'Started by', 'Estate')

  /** The condition of a way, in the box. */
  const asks = async (name: string, way: string, value: string, put: string) => {
    const box = page.getByRole('dialog', { name: 'When this way is taken' })
    await expect(box).toBeVisible()
    await box.getByRole('combobox', { name: 'What is compared' }).selectOption({ label: name })
    await box.getByRole('combobox', { name: 'How it is compared' }).selectOption({ label: way })
    await box.getByRole('textbox', { name: 'The value' }).fill(value)
    await box.getByRole('button', { name: put, exact: true }).press('Enter')
    await expect(box).toHaveCount(0)
  }
  /** What the way does: it says its number in the floor of the estate. */
  const does = async (floor: string, name: string) => {
    await hitForm(page, 'Call an action')
    await select(page, 'What it does', 'Change estate')
    await form(page).getByRole('combobox', { name: 'Add a field…' }).selectOption({ label: 'Floor' })
    await form(page).getByRole('textbox', { name: 'Floor' }).fill(floor)
    const called = form(page).getByRole('textbox', { name: 'What the step is called' })
    await called.fill(name)
    await called.press('Enter')
    await title(page, name)
  }
  await add(page, 'Add a step at the beginning', /^If, else/)
  await asks('Estate · Asking price', 'is above …', '1000', 'Add the “if”')
  await title(page, 'Step')
  await does('1', 'Dear')
  await hit(steps(page).getByRole('button', { name: 'Add an “else if”', exact: true }))
  await asks('Estate · Rooms', 'is above …', '5', 'Add an “else if”')
  await does('2', 'Large')
  await hit(steps(page).getByRole('button', { name: 'Add an “else if”', exact: true }))
  await asks('Estate · Built in', 'is below …', '1900', 'Add an “else if”')
  await does('3', 'Old')
  await hit(steps(page).getByRole('button', { name: /^4 · / }))
  await does('4', 'The rest')
  await looksAt(page, 'arms', steps(page).getByRole('region', { name: 'Else if, way 2' }))
  const [price, rooms, built] = [{ field: '$input.price', gt: 1000 }, { field: '$input.rooms', gt: 5 }, { field: '$input.built_in', lt: 1900 }]
  const way = (stepId: string, floor: number, when: unknown) => ({ stepId, when, operationId: 'patch_estate', parameters: { id: '$input.id' }, requestBody: { floor } })
  const definition = { trigger: { type: 'estate.create' }, steps: [way('dear', 1, price), way('large', 2, { all: [{ not: price }, rooms] }), way('old', 3, { all: [{ not: price }, { not: rooms }, built] }), way('the_rest', 4, { all: [{ not: price }, { not: rooms }, { not: built }] })] }
  expect(await written(page)).toEqual(definition)

  // the order is changed by a press and back, and nothing else with it
  await hit(steps(page).getByRole('button', { name: 'Move down: If', exact: true }))
  await expect(steps(page).getByRole('region', { name: 'If, way 1' })).toContainText('Rooms > 5')
  await expect(steps(page).getByRole('button', { name: 'Move down: Else if', exact: true }).first()).toBeFocused()
  await hit(page.getByRole('button', { name: 'Undo', exact: true }))
  await expect(steps(page).getByRole('region', { name: 'If, way 1' })).toContainText('Asking price > 1000')
  expect(await written(page)).toEqual(definition)
  await main(page).getByRole('button', { name: 'Check', exact: true }).press('Enter')
  await expect(main(page)).toContainText('It can be saved.')
  await saveFlow(page)
  await force(page)

  // opened again it is an “if” of four ways
  await main(page).getByRole('link', { name: 'Go on from this one' }).or(page.getByRole('link', { name: 'Flows', exact: true }).first()).first().waitFor()
  await go(page, 'lan', ofFlow)
  await build(page, 'By price')
  await expect(steps(page).getByRole('group', { name: 'If, else' }).getByRole('region')).toHaveCount(4)
  expect(await written(page)).toEqual(definition)
  await expect(main(page)).toContainText('Nothing changed yet')

  const estate = async (more: object) => {
    const made = await call(page, 'POST', '/estates', { street: 'Rue Verte', city: 'Paris', kind: 'flat', price: '100.00', rooms: 2, built_in: 1990, ...more })
    expect(made.status, JSON.stringify(made.body)).toBe(201)
    return String(made.body['id'])
  }
  for (const [more, floor] of [[{ price: '1000.01', rooms: null }, 1], [{ rooms: 6, built_in: null }, 2], [{ built_in: 1899 }, 3], [{}, 4]] as const) {
    const one = await estate(more)
    await ended(page, one, 'completed')
    expect((await call(page, 'GET', `/estates/${one}`)).body['floor'], JSON.stringify(more)).toBe(floor)
  }
  // how many rooms it has is not said, and it is not dear: the run stops at the second way, and takes no other
  const untold = await estate({ rooms: null })
  const stopped = await ended(page, untold, 'incident')
  expect([stopped['incident_code'], stopped['node']]).toEqual(['when', 'large'])
  expect((await call(page, 'GET', `/estates/${untold}`)).body['floor'] ?? null).toBeNull()
})

test('a value is taken from what is there, a pasted fault leads to its step and its field, and what is not known is kept', async ({ page }) => {
  test.setTimeout(300_000)
  await page.setViewportSize({ width: 1280, height: 900 })
  const writes: string[] = []
  const ofFlow = await newFlow(page, 'pasted', 'Pasted')
  await build(page, 'Pasted')
  page.on('request', (req) => { if (req.method() !== 'GET') writes.push(new URL(req.url()).pathname) })
  await select(page, 'Started by', 'Invoice')
  await add(page, 'Add a step at the beginning', /^Call an action/)
  await select(page, 'What it does', 'Create product')
  const values = page.getByRole('dialog', { name: 'Take it from…: Name' })
  for (const size of [{ width: 390, height: 844 }, { width: 1280, height: 900 }]) {
    await resize(page, size)
    await form(page).getByRole('button', { name: 'Take it from…: Name' }).press('Enter')
    await expect(values.getByPlaceholder('Find a field or a step')).toBeFocused()
    await values.evaluate((one) => Promise.all(one.getAnimations().map(({ finished }) => finished)))
    await pictures(page, 'value')
    if (size.width === 390) await page.keyboard.press('Escape')
  }
  // (a name is a text: no amount, no day and no long note is offered for it)
  await expect(values.getByRole('option')).toHaveText([/^Customer/, /^Status/, /^Maker/, /^Last writer/, /^Kind of maker/, /^Maker’s agent/])
  await values.getByPlaceholder('Find a field or a step').fill('cust')
  await expect(values.getByRole('option')).toHaveCount(1)
  await page.keyboard.press('Enter')
  await expect(values).toHaveCount(0)
  await expect(form(page)).toContainText('As the invoice was when the run began')

  // a later step, another way of the “if”, what no clock gives, and a step of a kind that the page has no form for
  const product = (stepId: string, more: object, name: unknown = 'x') => ({ stepId, operationId: 'create_product', ...more, requestBody: { name } })
  const big = { field: '$input.amount', gt: 1000 }
  const paste = async (definition: object) => {
    const whole = main(page).getByRole('textbox', { name: 'The whole flow, as it is written' })
    if (await whole.count() === 0) await main(page).getByRole('button', { name: 'Exactly as it is written' }).last().press('Enter')
    await whole.fill(JSON.stringify(definition, null, 2))
    await main(page).getByRole('button', { name: 'Change', exact: true }).last().press('Enter')
    await expect(whole).toHaveValue(JSON.stringify(definition, null, 2))
  }
  const keeps = { outputs: { called: '$response.body#/name' } }
  await paste({ trigger: { type: 'invoice.create' }, steps: [product('first', { when: big, ...keeps }), product('second', { when: { not: big } }, '$steps.first.called'), product('third', {}, '$steps.fourth.called'), product('fourth', keeps)] })
  const button = page.getByRole('button', { name: 'Save as a new version', exact: true })
  await expect(button).toHaveAttribute('aria-disabled', 'true')
  await main(page).getByRole('button', { name: 'Check', exact: true }).press('Enter')
  const answer = main(page).getByRole('alert').filter({ hasText: 'It cannot be saved as it is.' })
  await expect(answer).toContainText('SecondThis reads “First”, which is in another way of the “if”')
  await expect(answer).toContainText('ThirdThis reads “Fourth”, which is done later')
  await looksAt(page, 'fault')
  await answer.getByRole('link', { name: 'Third' }).press('Enter')
  await title(page, 'Third')
  await expect(form(page).getByRole('button', { name: /^Name/ }).or(form(page).getByRole('button', { name: 'Take it from…: Name' }))).toBeFocused()

  await paste({ trigger: { schedule: { cron: '30 8 * * 1,4', tz: 'Europe/Paris' } }, steps: [product('first', {}, '$input.customer'), { stepId: 'all', each: { operationId: 'list_invoices', parameters: { amount_gt: 1.5 } }, steps: [{ stepId: 'one', operationId: 'approve_invoice', parameters: { id: '$item.id' } }] }] })
  await hit(steps(page).getByRole('button', { name: /What starts it/ }))
  await expect(form(page).getByRole('button', { name: 'Thursday' })).toHaveAttribute('aria-pressed', 'true')
  await expect(form(page).getByLabel('At', { exact: true })).toHaveValue('08:30')
  await hit(steps(page).getByRole('button', { name: /^1 · First/ }))
  await expect(form(page)).toContainText('$input.customer is read here, but no record starts this flow.')
  await hit(steps(page).getByRole('button', { name: /^2 · All/ }))
  await expect(form(page)).toContainText('The page has no form for this step.')
  await looksAt(page, 'unknown')
  // the rest of the flow is changed all the same, and that step keeps every byte
  await hit(steps(page).getByRole('button', { name: /^1 · First/ }))
  await form(page).getByRole('button', { name: 'Take it from…: Name' }).press('Enter')
  await page.getByRole('option', { name: 'Type a value' }).click()
  await form(page).getByRole('textbox', { name: 'Name', exact: true }).fill('$5 off')
  expect(await written(page)).toMatchObject({ steps: [{ requestBody: { name: { literal: '$5 off' } } }, { stepId: 'all', each: { parameters: { amount_gt: 1.5 } } }] })
  await expect(page.getByRole('button', { name: 'Save as a new version', exact: true })).toHaveAttribute('aria-disabled', 'false')

  // what was changed is there again after the page was away, and nothing was written meanwhile
  page.once('dialog', (dialog) => void dialog.accept())
  await page.reload()
  await expect(main(page).getByRole('note')).toContainText('What you typed is here again')
  await expect(steps(page)).toContainText('All')
  expect(writes.filter((path) => !path.endsWith('/batch'))).toEqual([])
  await go(page, 'lan', ofFlow)
})

test('it is reached and read in letters of twice the size', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 })
  await go(page, 'lan', '/flows')
  await main(page).getByRole('link', { name: 'By price' }).press('Enter')
  await build(page, 'By price')
  await inLargeText(page)
  // (the form stands under its step then)
  await hit(steps(page).getByRole('button', { name: /^3 · Old/ }))
  await expect(steps(page).locator('[data-form]')).toHaveCount(1)
  await title(page, 'Old')
  await looksRight(page, true)
})

test('FormulaPending keeps Check and Save off until the JSON is taken or left', async ({ page }) => {
  await newFlow(page, 'computed', 'Computed')
  await build(page, 'Computed')
  await written(page)
  const box = main(page).getByRole('textbox', { name: 'The whole flow, as it is written' })
  const button = (name: string) => main(page).getByRole('button', { name, exact: true }).last()
  const check = button('Check')
  const saveAs = button('Save as a new version')
  const text = '{"steps":[{"stepId":"price","compute":{"gross":9007199254740993,"memo":null}}]}'
  await box.fill(text)
  await hit(button('Change'))
  await expect(steps(page)).toContainText('gross')
  await expect(saveAs).toHaveAttribute('aria-disabled', 'false')
  const writes: string[] = []
  page.on('request', req => { if (req.method() === 'POST') writes.push(req.url()) })
  const changed = text.replace('gross', 'total')
  await box.fill(changed)
  for (const control of [check, saveAs]) {
    await expect(control).toHaveAttribute('aria-disabled', 'true')
    await hit(control)
    await expect(box).toHaveValue(changed)
  }
  await box.fill(text.slice(0, -1))
  await hit(button('Change'))
  await expect(box).toHaveAttribute('aria-invalid', 'true')
  for (const control of [check, saveAs]) {
    await expect(control).toHaveAttribute('aria-disabled', 'true')
    await hit(control)
    await expect(box).toHaveAttribute('aria-invalid', 'true')
  }
  expect(writes).toEqual([])
  await hit(button('Leave it'))
  await expect(box).toHaveValue(text)
  await box.fill(changed)
  await hit(button('Change'))
  await box.fill('{')
  await hit(button('Undo'))
  await expect(box).toHaveValue(text)
  await expect(saveAs).toHaveAttribute('aria-disabled', 'false')
  await hit(check)
  await expect(main(page)).toContainText('It can be saved.')
  await saveFlow(page)
  await hit(main(page).getByRole('link', { name: 'Go on from this one' }))
  await written(page)
  await expect(box).toHaveValue(/9007199254740993/)
})

test('work out a fee by keyboard and find the failed cell on the run', async ({ page }) => {
  const flow = await newFlow(page, 'fees', 'Fees')
  await build(page, 'Fees')
  await hit(steps(page).getByRole('button', { name: 'Work out a value', exact: true }))
  await title(page, 'Compute')
  const name = form(page).getByRole('textbox', { name: 'Cell name' })
  await name.focus()
  await name.selectText()
  await page.keyboard.type('total')
  await name.press('Enter')
  await hitForm(page, 'Edit formula for total')
  const dialog = page.getByRole('dialog')
  const formula = dialog.getByRole('textbox', { name: 'Formula', exact: true })
  const apply = dialog.getByRole('button', { name: 'Apply to draft' })
  await expect(formula).toBeFocused()
  await expect(dialog.getByRole('button', { name: /total/i })).toHaveCount(0)
  await page.keyboard.type('round(abs(-2.355), 2)')
  await expect(dialog.getByRole('status')).toHaveText('2.36')
  await pictures(page, 'formula-box')
  await page.setViewportSize({ width: 390, height: 844 })
  await pictures(page, 'formula-box')
  await expect(formula).toHaveValue('round(abs(-2.355), 2)')
  await expect(formula).toBeInViewport({ ratio: 1 })
  await expect(dialog.getByRole('status')).toBeInViewport({ ratio: 1 })
  await looksRight(page, true)
  await expect(apply).toBeEnabled()
  await hit(apply)
  await expect(form(page).getByLabel('Sample result for total')).toHaveText('2.36')
  await add(page, 'Add a step after “Compute”', /^Work out a value/)
  await hitForm(page, 'Edit formula for result')
  await hit(dialog.getByRole('button', { name: /total/i }))
  await expect(formula).toHaveValue('[Total]')
  await formula.press('End')
  await page.keyboard.type(' ÷ 0')
  await expect(dialog.getByRole('status')).toHaveText('Not known yet')
  await dialog.getByRole('textbox', { name: /total/i }).focus()
  await page.keyboard.type('2.36')
  await expect(dialog.getByRole('status')).toHaveText('Cannot calculate this value.')
  await expect(formula).toBeInViewport({ ratio: 1 })
  await expect(dialog.getByRole('status')).toBeInViewport({ ratio: 1 })
  await pictures(page, 'formula-box-result')
  await page.setViewportSize({ width: 1280, height: 900 })
  await expect(dialog.getByRole('status')).toHaveText('Cannot calculate this value.')
  await pictures(page, 'formula-box-result')
  await inLargeText(page)
  await pictures(page, 'formula-box-large-text')
  await looksRight(page, true)
  await expect(apply).toBeEnabled()
  await hit(apply)
  await looksRight(page, true)
  await saveFlow(page)
  const hitPreview = (label: string) => hit(main(page).getByRole('button', { name: label, exact: true }))
  await hitPreview('Try this flow')
  await hitPreview('Preview')
  await expect(main(page).locator('[id^="preview-"] [data-note]').filter({ hasText: 'total' })).toContainText('2.36')
  await expect(main(page).getByText('Could not work out “result”.', { exact: true })).toBeVisible()
  await hitPreview('Close preview')
  await force(page)
  const run = await call(page, 'POST', '/flow_runs', { flow_id: flow.split('/').at(-1) })
  expect(run.status).toBe(201)
  const path = '/flow_runs/' + String(run.body['id'])
  await expect.poll(async () => (await call(page, 'GET', path)).body['status']).toBe('incident')
  await go(page, 'lan', path)
  await expect(main(page).getByText('Could not work out “result”.', { exact: true })).toBeVisible()
  await pictures(page, 'run-stopped')
})
