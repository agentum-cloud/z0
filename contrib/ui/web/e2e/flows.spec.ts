// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The flows of examples/erp and their runs, for the person who has to get a stopped one going again, and its settings. Every screen of it is looked at
// (looks.ts) and every control on it pressed.
import type { Page } from '@playwright/test'
import { ask, askAndApprove, button, call, change, newVersion, open, phoneOf, settled, title, toast, vote, yes } from './erp'
import { FLOW_SCREENS, giveAddress, largerCompanies, loseTheAnswer, runOn, stoppedOrder, stoppedQuote } from './flows'
import { lookAtAll } from './looks'
import { call as sessionCall, choose, expect, onPhone, pressEveryControl, test } from './page'

const id = (path: string) => path.replace(/^.*\//, '')
const main = (page: Page) => page.getByRole('main')
/** The state of the run on screen, which the page reads again by itself while something of it is on its way. */
const state = (page: Page, word: string) => expect(main(page).locator('[data-slot="badge"]').first()).toHaveText(word, { timeout: 30_000 })

test('a run that a rule has stopped says why, leads to the row, and goes on once the rule is another one', async ({ page }) => {
  test.setTimeout(120_000)
  const { run, quote } = await stoppedQuote(page, { subject: 'Lights for the new shop', heldBack: true })
  await open(page, 'owner', '/flow_runs')
  await expect(page.getByRole('heading', { level: 2 }).first()).toHaveText('Stopped')
  const line = page.getByRole('list', { name: 'Stopped' }).getByRole('listitem').filter({ hasText: 'Lights for the new shop' })
  await expect(line).toContainText('“Approve quote” was refused: New customers wait')
  await line.getByRole('link').click()
  await title(page, 'Approve small discounts, on quote “Lights for the new shop”')
  await expect(main(page)).toContainText('The rules did not allow “Approve” on quote “Lights for the new shop”. Nothing was done.')
  await expect(main(page)).toContainText('The rule that says so: New customers wait')
  await expect(button(page, 'Try again')).toHaveAttribute('data-variant', 'default')

  // (the page passes over a second press at one place within 300 ms, and this one stands where the line of the list was: lib/second-press.ts)
  await page.waitForTimeout(350)
  await page.getByRole('link', { name: 'Open the rule' }).click()
  await title(page, 'Quotes')
  await expect(page.locator('#row-new-customers-wait')).toBeInViewport()
  await expect(page.locator('#row-new-customers-wait')).toHaveClass(/bg-accent/)

  // the owner writes the rule anew without that line, and the other owner says yes
  const next = await newVersion(page, 'quote', { without: 'new-customers-wait' }, 'New customers need not wait any more')
  await vote(page, 'bob', await ask(page, 'owner', 'activate_decision', next.rule, { active_version_id: next.id }), 'approve')
  await page.goto(`/app${next.path}`)
  await expect(change(page)).toContainText('New customers waittaken away')
  await button(page, 'Put in force…').click()
  await yes(page, 'Put in force')
  await expect(page.getByText('This version is in force.')).toBeVisible()

  await page.goto(`/app${run}`)
  await button(page, 'Try again').click()
  await expect(toast(page, 'It is tried again')).toBeVisible()
  await state(page, 'Done')
  await expect(button(page, 'Try again')).toHaveCount(0)
  await expect(page.getByRole('list', { name: 'What happened' })).toContainText(/Refused, .*New customers wait.*Done, /)
  expect((await call(page, 'sam', 'GET', quote))['status']).toBe('approved')
})

test('a step of which nobody knows whether it was done is never tried again, and goes on once somebody has looked and says that it was', async ({ page, context }) => {
  const { run, quote } = await stoppedQuote(page)
  await loseTheAnswer(page, run)
  await open(page, 'owner', run)
  const looks = async (of: Page) => {
    await expect(main(of)).toContainText('Nobody knows whether “Approve” on quote “Two lamps for the hall” was done')
    await expect(button(of, 'It was done…')).toBeVisible()
    await expect(of.getByRole('button', { name: /Try again/ })).toHaveCount(0)
    await expect(of.getByRole('link', { name: 'Look at quote “Two lamps for the hall”' })).toHaveAttribute('href', `/app${quote}`)
  }
  await looks(page)
  await page.reload()
  await looks(page)
  const second = await context.newPage()
  await second.goto(`/app${run}`)
  await looks(second)

  await button(page, 'It was done…').click()
  const question = page.getByRole('alertdialog')
  await expect(question).toContainText('Was it done?')
  await expect(question).toContainText('What: “Approve” on quote “Two lamps for the hall”.')
  const sent = page.waitForRequest((request) => request.url().endsWith('/settle'))
  await yes(page, 'It was done')
  expect(JSON.parse((await sent).postData() ?? '')).toEqual({ settlement: { node: 'approve', landed: true } })
  await state(page, 'Done')
  await expect(page.getByRole('list', { name: 'What happened' })).toContainText(/You said that it was done, /)
  expect((await call(page, 'sam', 'GET', quote))['status']).toBe('submitted') // (nothing was sent: whoever looked is believed)

  // the other tab still shows the run as it was: what is pressed there is of nothing any more, and asks to be read again
  await button(second, 'It was not done…').click()
  const late = second.getByRole('alertdialog')
  await expect(late.locator('[aria-disabled="true"]')).toHaveCount(0)
  await late.getByRole('button', { name: 'It was not done', exact: true }).click()
  await expect(late).toContainText('has changed since you last saw it')
  await expect(late.getByRole('button', { name: /Try again/ })).toHaveCount(0)
  await late.getByRole('button', { name: 'Show it as it is now' }).click()
  await state(second, 'Done')
  await second.close()
})

test('a step that was not done is sent once more, and only once, also when the answer to that word was lost', async ({ page, watch }) => {
  watch.forgive(/ERR_FAILED|access control|Failed to load|due to|Load failed/i)
  const { run, quote, customer } = await stoppedQuote(page)
  await giveAddress(page, customer)
  await loseTheAnswer(page, run)
  const before = Number((await call(page, 'sam', 'GET', quote))['version'])
  await open(page, 'owner', run)
  // the app does it, and its answer is lost on the way
  await page.route('**/settle', async (route) => {
    await route.fetch()
    await route.abort()
  }, { times: 1 })
  await button(page, 'It was not done…').click()
  const question = page.getByRole('alertdialog')
  await expect(question).toContainText('You can then try again, which does it once more.')
  await expect(question.locator('[aria-disabled="true"]')).toHaveCount(0)
  await question.getByRole('button', { name: 'It was not done', exact: true }).click()
  await expect(question).toContainText('We do not know whether it was done')
  await expect(question.getByRole('button', { name: /Try again/ })).toHaveCount(0)
  await yes(page, 'Send it once more')
  await expect(main(page)).toContainText('“Approve” on quote “Two lamps for the hall” was not done. Somebody looked, and said so.')
  await expect(page.getByRole('list', { name: 'What happened' })).toContainText('You looked, and said that it was not done')
  await button(page, 'Try again').click()
  await state(page, 'Done')
  const now = await call(page, 'sam', 'GET', quote)
  expect([now['status'], now['version']]).toEqual(['approved', before + 1])
  const steps = (await call(page, 'owner', 'GET', `/flow_steps?flow_run_id=${id(run)}`))['items'] as readonly { try: number; sends: number }[]
  expect(steps.map((step) => [step.try, step.sends]).toSorted()).toEqual([[1, 1], [2, 1]])
})

test('nobody can say what became of a step while it may still arrive', async ({ page }) => {
  const { run } = await stoppedQuote(page)
  await loseTheAnswer(page, run, true)
  await open(page, 'owner', run)
  await expect(main(page)).toContainText(/You can say it from .* on\. Until then it may still arrive\./)
  await expect(page.getByRole('button', { name: /It was/ })).toHaveCount(0)
})

test('undo names what it undoes, the last first, before the yes, and does it', async ({ page }) => {
  const run = await stoppedOrder(page)
  await open(page, 'owner', run)
  await expect(main(page)).toContainText('The rules did not allow “Create payment intent”. Nothing was done.')
  await choose(page, 'Undo what was done…')
  const question = page.getByRole('alertdialog')
  await expect(question).toContainText(/This is undone, the last step first:1\. “Create reservation”, for 2 sales order lines, by “Delete reservation”2\. “Cancel” on sales order [\da-f]{8}The flow does not go on afterwards\./)
  await yes(page, 'Undo what was done')
  await state(page, 'Undone')
  const order = String((await call(page, 'owner', 'GET', run))['record_id'])
  expect((await call(page, 'sam', 'GET', `/reservations?sales_order_id=${order}`))['items']).toEqual([])
  expect((await call(page, 'sam', 'GET', `/sales_orders/${order}`))['status']).toBe('cancelled')
})

test('to end a run says what stays done, and leaves it', async ({ page }) => {
  const run = await stoppedOrder(page)
  await open(page, 'owner', run)
  await choose(page, 'End the run…')
  await expect(page.getByRole('alertdialog')).toContainText('This stays done: “Create reservation”, for 2 sales order lines.')
  await yes(page, 'End the run')
  await state(page, 'Ended by hand')
  await expect(button(page, 'Try again')).toHaveCount(0)
})

test('a version of a flow is put in force by two people, and the one before it again', async ({ page, browser }) => {
  test.setTimeout(120_000)
  const next = await largerCompanies(page)
  const name = async (of: Page) => (await main(of).getByRole('heading', { level: 1 }).textContent()) ?? ''
  const bob = await phoneOf(browser)
  await open(bob, 'bob', '/approval_requests')
  await open(page, 'owner', next.path)
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 844 })
    await button(page, 'Check again').press('Enter')
    await expect(page.getByRole('heading', { name: 'What this flow needs' })).toBeVisible()
    await expect(main(page)).toContainText('the rules stay in force')
  }
  await expect(change(page)).toContainText(/Enterprise.*Now.*the company size of the lead is above 50.*After.*above 100/)
  const before = (await sessionCall(page, 'GET', next.flow)).body
  const refused = await sessionCall(page, 'POST', `${next.flow}/activate`, { active_version_id: next.id }, Number(before['version']))
  expect(refused.status).toBe(403)
  expect((await sessionCall(page, 'GET', next.flow)).body['active_version_id']).toBe(before['active_version_id'])
  await askAndApprove(page, bob, await name(page), [/Enterprise.*Now.*the company size of the lead is above 50.*After.*above 100/, /B2b.*50 or less.*100 or less/])
  await page.reload()
  await button(page, 'Put in force…').click()
  await expect(change(page.getByRole('alertdialog'))).toContainText(/above 50.*above 100/)
  await expect(page.getByRole('alertdialog')).toContainText('From then on each new run follows it.')
  await yes(page, 'Put in force')
  await expect(page.getByText('This version is in force.')).toBeVisible()
  expect((await call(page, 'owner', 'GET', next.flow))['active_version_id']).toBe(next.id)

  await page.goto(`/app${next.flow}`)
  await page.getByRole('link', { name: 'Version 1', exact: true }).click()
  await title(page, 'Sort a new lead, version 1')
  await askAndApprove(page, bob, 'Sort a new lead, version 1', [/above 100.*above 50/])
  await page.reload()
  await button(page, 'Go back to this…').click()
  await yes(page, 'Go back to this')
  await expect(page.getByText('This version is in force.')).toBeVisible()
  await bob.context().close()
})

test('a setting is changed within its bounds and put back, one the deployment has set is only read, and one that needs a new start says so', async ({ page }) => {
  await open(page, 'owner', '/settings')
  const of = (name: string) => main(page).locator('div[id^="z0."]').filter({ has: page.getByRole('heading', { level: 3, name, exact: true }) })
  const wait = of('How long a flow waits for a record')
  await expect(wait).toContainText('7 days')
  await expect(wait).not.toContainText('unless changed')
  await wait.getByRole('button', { name: 'Change…: ' }).click()
  const form = page.getByRole('dialog')
  await expect(form.getByLabel('Days')).toBeFocused()
  await expect(form.getByLabel('Days')).toHaveValue('7')
  await form.getByLabel('Days').fill('100')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form).toContainText('Not more than 90 days.')
  await form.getByLabel('Days').fill('14')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form).toHaveCount(0)
  await expect(wait).toContainText('14 daysunless changed: 7 days')
  expect((await call(page, 'owner', 'GET', '/settings?key=z0.flow.wait_timeout'))['items']).toMatchObject([{ value: '1209600000' }])
  await wait.getByRole('button', { name: 'Back to the default…' }).click()
  await expect(page.getByRole('alertdialog')).toContainText('Then this is in force: 7 days.')
  await yes(page, 'Back to the default')
  await expect(wait).not.toContainText('14 days')
  await expect(wait).toContainText('7 days')

  const pinned = of('How long a list a flow goes through')
  await expect(pinned).toContainText('Set by the deployment')
  await expect(pinned).toContainText('It cannot be changed here')
  await expect(pinned.getByRole('button')).toHaveCount(0)
  await expect(of('How deep a rule follows a chain')).toContainText('A change counts once the app is started again.')
})

test('on a phone the one thing to do next is at the foot, over nothing', async ({ page }) => {
  await onPhone(page)
  const { run, quote, customer } = await stoppedQuote(page)
  await giveAddress(page, customer)
  await open(page, 'owner', run)
  await settled(page)
  const again = button(page, 'Try again')
  await expect.poll(async () => ((await again.boundingBox())?.y ?? 0) > 700).toBe(true)
  await again.click()
  await runOn(page, id(quote), 'completed')
  await state(page, 'Done')
})

lookAtAll(FLOW_SCREENS)

for (const screen of FLOW_SCREENS) {
  const { parts = 1 } = screen
  for (let part = 0; part < parts; part++) {
    test(`no control is dead on ${screen.name}${parts === 1 ? '' : `, part ${String(part + 1)} of ${String(parts)}`}`, async ({ page, watch }) => {
      test.setTimeout(240_000)
      await pressEveryControl(page, watch, screen, part)
    })
  }
}

test('numeric draft checks read both operands and rename only step references', async ({ page }) => {
  await open(page, 'owner', '/flow_versions/new')
  const editor = main(page).locator('textarea').first()
  const price = '$steps.ask.price'
  const body = { tag: { literal: price }, description: 'text ' + price + ' here', data: { literal: { [price]: 'kept' } }, amount: { ref: price } }
  const definition = JSON.stringify({
    trigger: { type: 'order.create' },
    steps: [
      { stepId: 'ask', operationId: 'get_offer', outputs: { price: '$response.body#/unit' } },
      { stepId: 'use', operationId: 'create_note', when: { field: price, gte: { ref: '$input.min' } }, requestBody: body },
    ],
  })
  await editor.fill(definition)
  await page.getByText('Check draft expressions', { exact: true }).click({ timeout: 5000 })
  for (const read of ['when/field → ' + price, 'when/gte/ref → $input.min', 'requestBody/amount/ref → ' + price]) {
    await expect(main(page)).toContainText('/steps/1/' + read)
  }
  await page.getByText('/steps/1/when', { exact: true }).click()
  await page.getByLabel(price, { exact: true }).fill('5')
  await page.getByLabel('$input.min', { exact: true }).fill('null')
  await page.getByRole('button', { name: 'Try condition' }).click()
  await expect(main(page)).toContainText('Unknown.')
  await page.getByLabel('New step ID').fill('use')
  await expect(page.getByRole('button', { name: 'Rename in draft' })).toHaveCount(0)
  await page.getByLabel('New step ID').fill('lookup')
  await page.getByRole('button', { name: 'Rename in draft' }).click()
  await expect(editor).toHaveValue(definition.replace('"ask"', '"lookup"').replace('"field":"$steps.ask.', '"field":"$steps.lookup.').replace('"ref":"$steps.ask.', '"ref":"$steps.lookup.'))
  await expect(main(page)).not.toContainText('Unknown.')
  await page.getByRole('button', { name: 'Undo step rename' }).click()
  await expect(editor).toHaveValue(definition)
})

test('numeric draft checks agree on null operands, negation and the nine pairs in each group', async ({ page }) => {
  test.setTimeout(100_000)
  const n = '$input.n'
  const b = '$input.b'
  const self = { field: b, eq: { ref: b } }
  const terms = [{ field: n, ne: null }, { field: n, eq: null }, { field: n, ne: { ref: b } }]
  for (const flow of [true, false]) {
    const checks: unknown[] = [terms[0], terms[2], self, { not: self }]
    if (flow) {
      for (const key of ['all', 'any']) for (const x of terms) for (const y of terms) checks.push({ [key]: [x, y] })
      for (const not of terms) checks.push({ not })
    }
    const path = flow ? '/flow_versions/new' : '/decision_versions/new'
    await open(page, 'owner', path)
    const doc = flow ? {
      trigger: { type: 'order.create' },
      steps: checks.map((when, i) => ({ stepId: 'test' + String(i), delay: '1m', when })),
    } : {
      inputs: [{ name: 'n', value: 5 }, { name: 'b', value: null }],
      rows: checks.map((when, i) => ({ key: 'test' + String(i), when, then: { effect: 'deny' } })),
    }
    const editor = main(page).locator('textarea').first()
    await editor.fill(JSON.stringify(doc))
    await page.getByText('Check draft expressions', { exact: true }).click({ timeout: 5000 })
    const outcomes = flow ? 'TUUUTFUFFFUFUTTTTFUTUUFTU' : 'TUUU'
    for (let i = 0; i < outcomes.length; i++) {
      const want = outcomes[i]
      const heading = page.getByText((flow ? '/steps/' : '/rows/') + String(i) + '/when', { exact: true })
      await heading.click()
      const panel = heading.locator('..')
      for (const key of [n, b]) {
        const input = panel.getByLabel(key, { exact: true })
        if (await input.count()) await input.fill(key === b ? 'null' : '5')
      }
      await panel.getByRole('button', { name: 'Try condition' }).click()
      await expect(panel.getByRole('status')).toContainText(want === 'U' ? 'Unknown.' : want === 'T' ? 'True on' : 'False on')
    }
    await editor.fill('')
  }
})

test('numeric draft can be saved and read back from both version forms', async ({ page }) => {
  for (const flow of [false, true]) {
    const base = flow ? '/flow_versions' : '/decision_versions'
    const name = 'sample-' + String(Date.now())
    const parent = await call(page, 'owner', 'POST', flow ? '/flows' : '/decisions', { name, title: name })
    const when = { field: '$input.discount_pct', ne: null }
    const doc = flow ? {
      trigger: { type: 'quote.create' },
      steps: [{ stepId: 'pause', delay: '1m', when }],
    } : {
      hit: 'FIRST', inputs: [{ name: 'discount_pct', type: 'int' }],
      outputs: [{ name: 'score', type: 'int' }], default: { score: 0 },
      rows: [{ key: 'present', when, then: { score: 1 } }],
    }
    await open(page, 'owner', base + '/new')
    await page.getByRole('combobox', { name: flow ? 'Flow' : 'Decision' }).click()
    const option = page.getByRole('option', { name, exact: true })
    const more = page.getByRole('option', { name: 'Load more' })
    await option.or(more).first().waitFor()
    while (!(await option.count())) {
      await more.click()
      await option.or(more).first().waitFor()
    }
    const search = page.getByRole('dialog').getByRole('combobox')
    await search.fill(name)
    await expect(page.getByRole('option').filter({ hasNotText: 'Load more' })).toHaveCount(1)
    await expect(option).toBeVisible()
    await option.click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByRole('combobox', { name: flow ? 'Flow' : 'Decision' })).toHaveText(name)
    await main(page).locator('textarea').first().fill(JSON.stringify(doc))
    await page.getByText('Check draft expressions', { exact: true }).click({ timeout: 5000 })
    await page.getByText(flow ? '/steps/0/when' : '/rows/0/when', { exact: true }).click()
    await page.getByLabel('$input.discount_pct', { exact: true }).fill('5')
    await page.getByRole('button', { name: 'Try condition' }).click()
    await expect(main(page)).toContainText('True on this sample.')
    const sent = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith(base), { timeout: 8000 })
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    const response = await sent
    expect(response.status(), await response.text()).toBe(201)
    const { id: version } = await response.json() as { id: string }
    const path = base + '/' + version
    await expect(page).toHaveURL(new RegExp(path + '$'))
    await page.reload()
    await settled(page)
    const stored = await call(page, 'owner', 'GET', path)
    expect(stored[flow ? 'flow_id' : 'decision_id']).toBe(parent['id'])
    expect(stored[flow ? 'definition' : 'table']).toMatchObject(doc)
  }
})
