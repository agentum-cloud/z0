// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// An owner who writes no JSON has a flow wait and then act: from a ready-made rule, by what the screens offer, to a version in force (TestALineIsChangedInABrowser).
import type { Locator, Page } from '@playwright/test'
import { chooseFor, go, looksRight, main, putInForce, readIt, tick } from './choose'
import { OWNERS, addALine, answer, begin, box, choose, dialog, line, lines, look, press, putIn, save, soFar, take } from './lines'
import { call, expect, field, test } from './page'

test.describe.configure({ mode: 'serial' })
test.use({ actionTimeout: 10_000 })

const waits = (page: Page) => page.getByRole('dialog', { name: 'Wait for a change' })
/** A button that is pressed or not, in the box of the flow. */
async function turnTo(page: Page, name: string, on = true) {
  const button = waits(page).getByRole('group', { name: 'Wait until' }).getByRole('button', { name, exact: true })
  await button.press('Enter')
  await expect(button).toHaveAttribute('aria-pressed', String(on))
}
/** What is there on a phone and on a desk, with a picture of each, of `at` where the box scrolls. */
async function looksAt(page: Page, name: string, at?: Locator) {
  for (const size of [{ width: 390, height: 844 }, { width: 1280, height: 900 }]) {
    await page.setViewportSize(size)
    await at?.evaluate((one) => { one.scrollIntoView({ block: 'center' }) })
    await look(page, name) // (the picture first, for axe scrolls)
    await looksRight(page, true)
  }
}

test('what nobody approves in three days is cancelled, and never above 1,000, by the screens alone', async ({ page }) => {
  test.setTimeout(240_000)
  await page.setViewportSize({ width: 1280, height: 900 })
  await chooseFor(page, 'invoice', 'invoices')
  await tick(page, /^Everybody together/)
  await readIt(page)
  await putInForce(page)
  const invoice = async (customer: string) => String((await call(page, 'POST', '/invoices', { customer, amount: '80.00', issued: '2026-11-01' })).body['id'])
  await invoice('Florist')
  expect((await call(page, 'POST', `/invoices/${await invoice('Bakery')}/cancel`, {}, 1)).status).toBe(200)

  // a flow has no version when it is made, and is asked for none
  await go(page, 'lan', '/flows')
  await main(page).getByRole('link', { name: 'New flow' }).press('Enter')
  await field(page, 'Name').fill('late')
  await expect(main(page)).not.toContainText('Active version')
  await field(page, 'Title').fill('Late invoices')
  await page.getByRole('button', { name: 'Create', exact: true }).press('Enter')
  await expect(page.getByRole('heading', { level: 1, name: 'Late invoices' })).toBeVisible()
  const ofFlow = new URL(page.url()).pathname.replace('/app', '')

  const definition = main(page).locator('textarea').first()
  /** From the page of the flow to a version of it; `refusal` is the line that may end a run. */
  async function newVersion(refusal: string | undefined, pictures: boolean) {
    await main(page).getByRole('link', { name: 'New version' }).press('Enter')
    await expect(page.getByRole('heading', { level: 1, name: 'New version of a flow' })).toBeVisible()
    await expect(page.getByRole('combobox', { name: /^Flow/ })).toHaveText('Late invoices')
    const build = page.getByRole('button', { name: 'Build a flow with a wait' })
    const [button, text] = [await build.boundingBox(), await definition.boundingBox()]
    expect(button !== null && text !== null && button.y + button.height <= text.y).toBe(true)
    if (pictures) await looksAt(page, 'timed-form')
    await build.press('Enter')
    const of = waits(page)
    await expect(of.getByLabel('New record').getByRole('option', { name: 'Invoice' })).toBeAttached()
    await expect(of.getByLabel('New record').getByRole('option', { name: /^Flow/ })).toHaveCount(0)
    await of.getByLabel('New record').selectOption({ label: 'Invoice' })
    await of.getByRole('button', { name: 'Wait for a state', exact: true }).press('Enter')
    await expect(of.getByLabel('Days')).toHaveValue('3')
    await turnTo(page, 'Approved')
    await of.getByRole('button', { name: 'On timeout', exact: true }).press('Enter')
    await of.getByLabel('Action on the same record').selectOption({ label: 'Cancel' })
    // somebody may cancel one by hand, and then there is nothing to cancel
    await expect(of.getByRole('note')).toContainText('“Cancel” does not start from Cancelled.')
    if (pictures) await looksAt(page, 'timed-left')
    await of.getByRole('button', { name: 'End the wait at Cancelled too' }).press('Enter')
    await expect(of.getByRole('note')).toHaveCount(0)
    const row = of.getByLabel('Which refusal can end the run normally?')
    await expect(row.getByRole('option', { name: 'Approved stays', exact: true })).toBeAttached()
    if (refusal !== undefined) {
      await row.selectOption({ label: refusal })
      await looksAt(page, 'timed-refusal')
    }
    if (pictures) {
      await of.getByRole('button', { name: /^2/ }).press('Enter')
      await looksAt(page, 'timed-states')
      await of.getByRole('button', { name: /^3/ }).press('Enter')
      const record = of.getByRole('combobox', { name: 'Try with a record' })
      await record.press('Enter')
      await page.getByRole('option', { name: 'Bakery' }).click()
      await expect(of).toContainText('The state matches now')
      await record.press('Enter')
      await page.getByRole('option', { name: 'Florist' }).click()
      await expect(of).toContainText('Current state: New. If the wait expires after 3 days')
    }
    await of.getByRole('button', { name: 'Use these steps' }).press('Enter')
    await expect(of).toHaveCount(0)
    expect(JSON.parse(await definition.inputValue())).toMatchObject({
      trigger: { type: 'invoice.create' }, steps: [
        { expect: ['wait_timeout'], wait: { record: { resource: 'invoice', id: '$input.id' }, until: { field: 'status', in: ['approved', 'cancelled'] }, timeout: '72h' } },
        { when: { field: '$steps.waiting.code', ne: null }, operationId: 'cancel_invoice', parameters: { id: '$input.id' } },
      ],
    })
    await page.getByRole('button', { name: 'Create', exact: true }).press('Enter')
    await expect(page).toHaveURL(/\/flow_versions\/[0-9a-f-]{36}$/)
    await expect(main(page)).toContainText('What this flow needs')
  }
  await newVersion(undefined, true)

  // the report says what is refused, leads to each step, and to the page on which the rule is changed
  await expect(main(page)).toContainText('Denied by the current rule')
  for (const [name, id] of [[/Go to step 1/, 'waiting'], [/Go to step 2/, 'on_timeout']] as const) {
    await main(page).getByRole('link', { name }).first().press('Enter')
    await expect(main(page).locator(`#flow-step-${id}`)).toBeFocused()
  }
  await looksAt(page, 'timed-report')
  await main(page).getByRole('link', { name: 'Edit the rule · Invoices' }).press('Enter')
  await expect(lines(page)).toBeVisible()

  // "A person decides" refuses every flow: this one is let out of it
  const person = await choose(page, 'A person decides')
  await person.getByRole('button', { name: 'Add a condition' }).press('Enter')
  await box(page).getByRole('textbox', { name: 'Find what it may read' }).fill('who it is')
  await box(page).getByRole('button', { name: /^Who it is/ }).press('Enter')
  await box(page).getByRole('combobox', { name: 'How it is compared' }).selectOption({ label: 'is not …' })
  await box(page).getByRole('combobox', { name: 'From the list' }).selectOption({ label: 'Flows' })
  await box(page).getByRole('combobox', { name: 'The value', exact: true }).press('ArrowDown')
  await take(page, 'Late invoices')
  await expect(box(page)).toContainText('the one who asks is not the flow Late invoices')
  await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
  await expect(box(page)).toHaveCount(0)

  // two lines for it: what it may, and what it may not
  const forTheFlow = async () => {
    await addALine(page)
    await answer(page, 'Who is it for?', 'A flow, by name')
    await expect(soFar(page)).toContainText('It is still to be said')
    await dialog(page).getByRole('combobox', { name: 'Which flow' }).press('ArrowDown')
    await take(page, 'Late invoices')
    await expect(dialog(page)).not.toContainText('How they come to the app')
    await expect(dialog(page).getByRole('group', { name: 'How they come to the app' })).toHaveCount(0)
  }
  await forTheFlow()
  await press(page, 'Cancel')
  await expect(soFar(page)).toContainText('The flow Late invoices asks to read or cancel an invoice')
  await expect(dialog(page)).toContainText('Up to how much?')
  await looksAt(page, 'ask-flow', dialog(page).getByRole('combobox', { name: 'Which flow' }))
  await expect(dialog(page).getByRole('textbox', { name: 'What this line is called' })).toHaveAttribute('placeholder', /^The flow Late invoices: /)
  await putIn(page, 'Late invoices are cancelled')
  await forTheFlow()
  await answer(page, 'May they?', 'They may not')
  await press(page, 'Cancel')
  await dialog(page).getByRole('textbox', { name: 'Amount above' }).fill('1000')
  await expect(soFar(page)).toContainText('The flow Late invoices asks to cancel an invoice whose amount is above 1000')
  await putIn(page, 'Never above 1,000')
  await expect(line(page, 'Never above 1,000')).toContainText('above 1000')
  await save(page)
  await putInForce(page)

  // the line has a name now, so a version can say that it may end a run
  await go(page, 'lan', ofFlow)
  await newVersion('Never above 1,000', false)
  await expect(main(page)).toContainText('Allowed by the current rule')
  await expect(main(page)).not.toContainText('Denied by the current rule')
  const put = main(page).getByRole('button', { name: 'Put in force…' })
  await expect(put).toBeEnabled()
  await put.press('Enter')
  const yes = page.getByRole('alertdialog').getByRole('button', { name: 'Put in force', exact: true })
  await expect(yes).toHaveAttribute('aria-disabled', 'false')
  await yes.press('Enter')
  await expect(main(page)).toContainText('This version is in force.')
})

test('the app supplies other states and actions, nothing chosen is dropped unasked, and the preview stops without the state', async ({ page }) => {
  await begin(page, 'estate', [OWNERS])
  const estate = await call(page, 'POST', '/estates', { street: 'Rue Verte', city: 'Paris', kind: 'flat', price: '100.00' })
  expect(estate.status, JSON.stringify(estate.body)).toBe(201)
  await go(page, 'lan', '/flow_versions/new')
  const typed = main(page).locator('textarea').first()
  await typed.fill('{"steps":[]}')
  await expect(page.getByRole('button', { name: 'Build a flow with a wait' })).toHaveCount(0)
  await typed.clear()
  const writes: string[] = []
  page.on('request', req => { if (req.method() !== 'GET') writes.push(req.url()) })
  await page.getByRole('button', { name: 'Build a flow with a wait' }).press('Enter')
  const of = waits(page)
  await of.getByLabel('New record').selectOption('estate')
  await of.getByRole('button', { name: 'Wait for a state', exact: true }).press('Enter')
  await expect(of.getByRole('group', { name: 'Wait until' }).getByRole('button')).toHaveText(['Offered', 'Reserved', 'Sold'])
  await turnTo(page, 'Sold')
  await of.getByLabel('Days').fill('91')
  await expect(of).toContainText('Not more than 90 days.')
  await expect(of.getByRole('button', { name: 'Use these steps' })).toBeDisabled()
  await of.getByLabel('Days').fill('')
  await of.getByLabel('Seconds').fill('20')
  await of.getByRole('button', { name: 'On timeout', exact: true }).press('Enter')
  await of.getByLabel('Action on the same record').selectOption('reserve_estate')
  await expect(of.getByRole('note')).toContainText('“Reserve” does not start from Draft or Reserved.')
  // (a new one is a draft: a wait for that would be over at once)
  await expect(of.getByRole('note').getByRole('button')).toHaveText(['End the wait at Reserved too'])
  await page.route('**/estates/' + String(estate.body['id']), async route => {
    const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
    expect(response.status()).toBe(200)
    const data = await response.json() as Record<string, unknown>
    delete data['stage']
    await route.fulfill({ response, json: data })
  })
  await of.getByRole('combobox', { name: 'Try with a record' }).press('Enter')
  await page.getByRole('option', { name: 'Rue Verte' }).click()
  await expect(of).toContainText('The preview stops here')
  await page.keyboard.press('Escape')
  const question = page.getByRole('alertdialog')
  await expect(question).toContainText('Leave what you have changed here?')
  await question.getByRole('button', { name: 'Keep editing' }).press('Enter')
  await expect(question).toHaveCount(0)
  await of.getByRole('button', { name: 'Use these steps' }).press('Enter')
  await expect(of).toHaveCount(0)
  expect(await typed.inputValue()).toContain('"timeout": "20s"')
  await page.getByRole('button', { name: 'Edit the wait and action' }).press('Enter')
  await of.getByLabel('New record').selectOption({ label: 'Choose…' })
  await of.getByRole('button', { name: 'Discard changes' }).press('Enter')
  expect(await typed.inputValue()).toContain('"timeout": "20s"')
  expect(writes).toEqual([])
})
