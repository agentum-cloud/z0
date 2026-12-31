// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The owner of a new app opens it: she is told that nobody may use her invoices, chooses who may, reads what that says, puts it in force and makes one. The steps
// stand on each other, so this is one way through one shop, in the window that the Go test names.
import { AxeBuilder } from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { addMember, choice, chooseFor, go, heading, main, openTo, putInForce, readIt, tick } from './choose'
import { call, expect, field, geometry, send, test } from './page'

const [width = 1440, height = 900] = (process.env['Z0_E2E_WINDOW'] ?? '').split('x').map(Number)
test.use({ viewport: { width, height } })
test.describe.configure({ mode: 'serial' })

/** What only somebody who knows how it is built would understand. */
const INSIDE = /\b(polic(y|ies)|decisions?|deny|denied|rows?|scopes?|undefined|null)\b/i

/** Nothing that axe finds, nothing over anything or out of the window, and no word of the inside; `names` are of what z0 has rules of itself, on the page that lists them. */
async function looksRight(page: Page, names = false): Promise<void> {
  // (an open box is what there is to be read and reached, and the page behind it was looked at before: as looks.ts has it)
  const box = page.getByRole('dialog')
  const axe = new AxeBuilder({ page })
  const { violations } = await ((await box.count()) === 0 ? axe : axe.include('[role="dialog"]').disableRules(['region', 'landmark-one-main', 'page-has-heading-one'])).analyze()
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((node) => node.html).join(' | ')}`)).toEqual([])
  await expect.poll(() => geometry(page)).toEqual([])
  // (the words for an AI lead to the page of the documents that is called policy.md)
  if (!names) expect((await main(page).innerText()).replace(/https:\S+\/docs\/\S+/g, '')).not.toMatch(INSIDE)
}

const menu = async (page: Page) => {
  if (width < 768) await page.getByRole('button', { name: 'Open or close the menu' }).click()
  return page.getByRole('navigation', { name: 'Main menu' })
}

test('the owner opens her invoices with a rule she has read, and a helper sees what is his', async ({ page, browser, watch }) => {
  test.setTimeout(180_000)
  watch.forgive(/403/)
  await go(page, 'lan', '')
  await expect(heading(page, 'Deed lines are not open yet', 2)).toBeVisible() // (the first there is)
  await go(page, 'lan', '/invoices')
  await expect(heading(page, 'Invoices are not open yet', 2)).toBeVisible()
  await expect(main(page)).toContainText('Nobody may use them yet, not even you. Choose who may do what.')
  await looksRight(page)

  // a helper with the link: whom to wait for, and nothing to press; his menu names nothing
  const other = await (await browser.newContext({ viewport: { width, height }, locale: 'en-GB', reducedMotion: 'reduce', ignoreHTTPSErrors: true })).newPage()
  await go(other, 'bob', '/invoices')
  await expect(heading(other, 'Invoices are not open yet', 2)).toBeVisible()
  await expect(main(other)).toContainText('An owner of Shop has to choose who may use them.')
  await expect(other.locator('[data-list] :is(a, button)')).toHaveCount(0)
  expect(await other.locator('#z0-ui').textContent()).not.toMatch(/invoice|member|product|shift|deed/)
  await looksRight(other)

  const places = await menu(page)
  await expect(places.getByRole('link', { name: 'Invoices not open yet' })).toBeVisible()
  await expect(places.getByRole('link', { name: 'Shifts not open yet' })).toBeVisible()
  if (width < 768) await page.getByRole('button', { name: 'Close the menu' }).click()

  // nothing is ticked, and nothing goes on without a choice; the keys alone make it
  await main(page).getByRole('link', { name: 'Choose who may use them' }).click()
  await expect(heading(page, 'Who may use invoices?')).toBeVisible()
  await expect(main(page).getByRole('radio')).toHaveCount(6)
  await expect(main(page).getByRole('radio', { checked: true })).toHaveCount(0)
  await looksRight(page)
  await main(page).getByRole('button', { name: 'Next: read the rule' }).click()
  await expect(main(page).getByRole('alert')).toHaveText('Choose one of them first.')
  await choice(page, 'Owners only').focus()
  await page.keyboard.press('Space')
  await expect(choice(page, 'Owners only')).toBeChecked()
  await page.keyboard.press('ArrowDown', { delay: 60 }) // (as a hand does: the group checks what it moves to only while the key is held)
  await expect(choice(page, 'Each their own')).toBeChecked()
  await expect(main(page).getByRole('radiogroup', { name: 'Who is “everybody”?' }).getByRole('radio', { name: 'Whoever signs in' })).toBeChecked()
  await expect(main(page).getByRole('radiogroup', { name: 'Who may do what an owner may?' }).getByRole('radio', { name: 'The owners of the app' })).toBeChecked()
  await expect(main(page)).toContainText('Only an owner may approve.')
  await expect(main(page).getByRole('radiogroup', { name: 'Once approved, may it still be changed?' }).getByRole('radio', { name: 'No, by nobody' })).toBeChecked()
  await looksRight(page)

  // what was saved is read, in sentences, and nothing has changed
  const version = await readIt(page)
  await expect(heading(page, 'Invoices, version 1')).toBeVisible()
  await expect(main(page)).toContainText('“Each their own”, one of the ready-made rules')
  await expect(main(page)).not.toContainText('through a program')
  await expect(main(page)).toContainText(/an owner of the app asks to do anything with an invoice/i)
  await expect(main(page)).toContainText(/a person or an AI asks to read, create, change, delete or restore an invoice that they made/i)
  await expect(main(page)).toContainText(/somebody asks to change or delete an invoice whose status was Approved/i)
  await looksRight(page)
  expect((await call(page, 'GET', '/invoices')).status).toBe(403)

  await putInForce(page)
  const [rule] = (await call(page, 'GET', '/decisions?resource=invoice')).body['items'] as { active_version_id: string }[]
  expect(rule?.active_version_id).toBe(version)

  // one row more, for one helper: the page says in three lines whom it touches, and the draft goes again
  const bob = ((await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]).find(({ name }) => name === 'Bob')?.id
  const { table, decision_id } = (await call(page, 'GET', `/decision_versions/${version}`)).body as { table: { rows: object[] }; decision_id: string }
  const small = { key: 'small', when: { all: [{ field: '$actor.id', eq: bob }, { field: '$request.action', in: ['get', 'list', 'approve'] }, { field: 'amount', lte: 100 }] }, then: { effect: 'allow' } }
  const draft = `/decision_versions/${String((await call(page, 'POST', '/decision_versions', { decision_id, table: { ...table, rows: [...table.rows, small] } })).body['id'])}`
  await go(page, 'lan', draft)
  await expect(page.locator('section', { has: heading(page, 'Who this change could affect', 2) }).getByRole('paragraph')).toHaveText([
    /^Each answer is for one action\./,
    'Bob in person, not an owner: approve. Before: never. Now: maybe. The same for read through a program, not an owner.',
    'Bob in person or through an AI, not an owner: read. Maybe, before and now, on other conditions.',
    'Nobody else who signs in is touched.',
  ])
  await looksRight(page)
  expect((await call(page, 'DELETE', draft, undefined, 1)).status).toBe(204)
  await go(page, 'lan', `/decision_versions/${version}`)
  await main(page).getByRole('link', { name: 'Go to Invoices' }).click()
  await main(page).getByRole('link', { name: 'New invoice' }).last().click()
  await field(page, 'Customer').fill('Florist')
  await field(page, 'Amount').fill('80')
  await send(page, 'Create')
  await expect(heading(page, 'Florist')).toBeVisible()
  await page.getByRole('button', { name: 'Approve' }).click()
  await expect(main(page).getByText('Approved').first()).toBeVisible()
  await expect(main(page).getByRole('link', { name: 'Edit' })).toHaveCount(0)

  await other.reload()
  await main(other).getByRole('link', { name: 'New invoice' }).last().click()
  await field(other, 'Customer').fill('Bakery')
  await field(other, 'Amount').fill('20')
  await send(other, 'Create')
  await expect(heading(other, 'Bakery')).toBeVisible()
  await expect(main(other).getByRole('note')).toContainText('The rules do not let you approve this invoice now. If you need it, ask whoever runs the app.')
  await go(other, 'bob', '/invoices')
  await expect(main(other)).toContainText('Bakery')
  await expect(main(other)).not.toContainText('Florist')

  // the rules say what is still closed, a line for each
  await go(page, 'lan', '/decisions')
  await expect(main(page).getByRole('list', { name: '6 things are not open yet' }).getByRole('link')).toHaveText(['Deeds', 'Deed lines', 'Deed marks', 'Members', 'Products', 'Shifts'])
  await expect(main(page).getByRole('list', { name: 'Who may do what' }).getByRole('link', { name: 'Invoices', exact: true })).toBeVisible()
  await looksRight(page, true)
  await other.context().close()
})

for (const [where, size] of [['a desk', { width: 1280, height: 800 }], ['200 % zoom', { width: 640, height: 400 }]] as const) {
  test(`the owner changes a number of a rule where she reads it, by the keyboard alone, at ${where}`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize(size)
    await go(page, 'lan', '/decisions')
    await expect(main(page)).toBeVisible()
    type Rule = { readonly id: string; readonly version: number; readonly active_version_id: string }
    const read = async () => ((await call(page, 'GET', '/decisions?resource=invoice')).body['items'] as Rule[])[0] as Rule
    const activate = async (to: string) => {
      const { id, version } = await read()
      expect((await call(page, 'POST', `/decisions/${id}/activate`, { active_version_id: to }, version)).status).toBe(200)
    }
    const { id: rule, active_version_id: original } = await read()
    const bob = ((await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]).find(({ name }) => name === 'Bob')?.id
    const { table } = (await call(page, 'GET', `/decision_versions/${original}`)).body as { table: { rows: object[] } }
    const small = { key: 'small', when: { all: [{ field: '$actor.id', eq: bob }, { field: '$request.action', eq: 'approve' }, { field: 'amount', lte: 100 }] }, then: { effect: 'allow' } }
    const begun = String((await call(page, 'POST', '/decision_versions', { decision_id: rule, table: { ...table, rows: [...table.rows, small] } })).body['id'])
    await activate(begun)

    await go(page, 'lan', `/decisions/${rule}`)
    await expect(main(page)).toContainText(/Bob asks to approve an invoice whose amount is 100 or less/)
    await main(page).getByRole('link', { name: 'Edit the rule' }).press('Enter')
    await main(page).getByRole('navigation', { name: 'The lines' }).getByRole('link', { name: /^Small/ }).press('Enter')
    const line = main(page).getByRole('region', { name: 'Small' })
    await expect(line).toBeFocused()
    await looksRight(page)
    for (const next of [line.getByRole('textbox', { name: 'What this line is called' }), line.getByRole('button', { name: 'Change Bob' }), line.getByRole('button', { name: 'Change 100, the amount' })]) {
      await page.keyboard.press('Tab')
      await expect(next).toBeFocused()
    }
    // Esc leaves it as it was, and Enter takes it
    const box = page.getByRole('textbox', { name: 'Instead of 100' })
    await page.keyboard.press('Enter')
    await expect(box).toBeFocused()
    await looksRight(page)
    await page.keyboard.type('300')
    await page.keyboard.press('Escape')
    await expect(line.getByRole('button', { name: 'Change 100, the amount' })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(box).toHaveValue('100')
    await page.keyboard.type('200')
    await page.keyboard.press('Enter')
    await expect(line.getByRole('button', { name: 'Change 200, the amount' })).toBeFocused()
    await expect(main(page)).toContainText('1 line changed, not saved')

    await main(page).getByRole('button', { name: 'Check', exact: true }).press('Enter')
    await expect(main(page)).toContainText('It can be saved. Read what it changes after that.')
    await looksRight(page)
    await page.reload()
    await expect(main(page)).toContainText('What you typed is here again')
    await main(page).getByRole('textbox', { name: 'What did you change, and why?' }).focus()
    await page.keyboard.type('Bob may approve more')
    await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
    await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
    const saved = new URL(page.url()).pathname.replace(/^.*\//, '')
    await expect(main(page)).toContainText('Not in force')
    await expect(main(page)).toContainText('“Bob may approve more”')
    await expect(main(page)).toContainText(/Now.*is 100 or less.*After.*is 200 or less/)
    await expect(page.locator('section', { has: heading(page, 'Who this change could affect', 2) })).toContainText('Bob in person')
    await looksRight(page)
    const asks = main(page).getByRole('button', { name: 'Put in force…' })
    await expect(asks).toBeEnabled()
    await asks.press('Enter')
    const yes = page.getByRole('alertdialog').getByRole('button', { name: 'Put in force', exact: true })
    await expect(yes).toHaveAttribute('aria-disabled', 'false')
    await yes.press('Enter')
    await expect(main(page)).toContainText('This version is in force.')
    expect((await read()).active_version_id).toBe(saved)

    // (the shop goes on with the rule that it had)
    await activate(original)
    for (const made of [saved, begun]) expect((await call(page, 'DELETE', `/decision_versions/${made}`, undefined, 1)).status).toBe(204)
  })
}

for (const [where, size] of [['a desk', { width: 1280, height: 800 }], ['200 % zoom', { width: 640, height: 400 }]] as const) {
  test(`a changed rule is tried as Bob before it is saved, by the keyboard alone, at ${where}, and then Bob does what was told`, async ({ page, browser, watch }) => {
    test.setTimeout(150_000)
    watch.forgive(/40[03]|422/) // (what the page is told is missing, and what Bob is refused)
    await page.setViewportSize(size)
    await go(page, 'lan', '/decisions')
    await expect(main(page)).toBeVisible()
    type Rule = { readonly id: string; readonly version: number; readonly active_version_id: string }
    const read = async () => ((await call(page, 'GET', '/decisions?resource=invoice')).body['items'] as Rule[])[0] as Rule
    const activate = async (to: string) => {
      const { id, version } = await read()
      expect((await call(page, 'POST', `/decisions/${id}/activate`, { active_version_id: to }, version)).status).toBe(200)
    }
    const { id: rule, active_version_id: original } = await read()
    const bob = ((await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]).find(({ name }) => name === 'Bob')?.id
    const { table } = (await call(page, 'GET', `/decision_versions/${original}`)).body as { table: { rows: { key: string }[] } }
    const small = { key: 'small', title: 'Small invoices', when: { all: [{ field: '$actor.id', eq: bob }, { field: '$request.action', in: ['approve', 'get'] }, { field: 'amount', lte: 100 }] }, then: { effect: 'allow' } }
    const begun = String((await call(page, 'POST', '/decision_versions', { decision_id: rule, table: { ...table, rows: [...table.rows, small] } })).body['id'])
    await activate(begun)
    const customer = `Tailor ${where}`
    const invoice = (await call(page, 'POST', '/invoices', { customer, amount: '150.00' })).body as { id: string; version: number }

    // she makes 100 to 200 and saves nothing
    await go(page, 'lan', `/decision_versions/new?decision_id=${rule}#row-small`)
    const line = main(page).getByRole('region', { name: 'Small invoices' })
    await line.getByRole('button', { name: 'Change 100, the amount' }).press('Enter')
    await expect(page.getByRole('textbox', { name: 'Instead of 100' })).toBeFocused()
    await page.keyboard.type('200')
    await page.keyboard.press('Enter')
    await expect(main(page)).toContainText('1 line changed, not saved')
    await main(page).getByRole('link', { name: 'Try it as…' }).press('Enter')
    await expect(heading(page, 'Try “Invoices” as somebody')).toBeVisible()

    // Bob, by a letter of his name, and the invoice of 150
    await main(page).getByRole('combobox', { name: 'Who', exact: true }).selectOption({ label: 'Somebody of the list “Accounts”' })
    const whoever = main(page).getByRole('combobox', { name: 'Their name' })
    await whoever.focus()
    await page.keyboard.press('B')
    await expect(page.getByRole('option', { name: 'Bob' })).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByRole('listbox')).toHaveAttribute('aria-busy', 'false')
    await page.keyboard.press('Enter')
    await expect(whoever).toHaveText('Bob')
    await main(page).getByRole('combobox', { name: 'What they do' }).selectOption({ label: 'Approve' })
    await main(page).getByRole('combobox', { name: 'The record' }).selectOption({ label: `${customer} · made by you` })
    const answer = main(page).getByRole('region', { name: 'What the rules say' })
    const owner = main(page).getByRole('group', { name: 'Suppose that Bob is an owner of the app?' })
    await expect(owner).toBeVisible()
    await expect(owner.getByRole('button', { pressed: true })).toHaveCount(0) // the app does not know it, and does not say
    await expect(answer).not.toContainText(/Allowed|Refused/)
    await owner.getByRole('button', { name: 'No' }).press('Enter')
    const wrote = main(page).getByRole('group', { name: 'Suppose that Bob made or changed this record?' })
    if ((await wrote.count()) > 0) await wrote.getByRole('button', { name: 'No' }).press('Enter')
    const [now, changed] = [answer.getByRole('region', { name: 'In force' }), answer.getByRole('region', { name: 'Your change' })]
    await expect(now).toContainText('Refused')
    await expect(now).toContainText(/The line that comes nearest: Small invoices.*amount is 100 or less/i)
    await expect(changed).toContainText('Allowed')
    await expect(changed).toContainText('By the line Small invoices')
    await looksRight(page)

    // what was looked at stands under the record, as far as she sees it
    await expect(main(page).getByLabel('What the lines looked at')).toHaveText(/Amount\s*150\.00/)

    // of the next person nothing is supposed that was supposed of Bob
    const dave = ((await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]).find(({ name }) => name === 'Dave')
    expect(dave).toBeDefined()
    await owner.getByRole('button', { name: 'Yes' }).press('Enter')
    await expect(now).toContainText('Allowed')
    await main(page).getByRole('combobox', { name: 'Who', exact: true }).selectOption({ label: 'Somebody who is on no list, by their id' })
    await main(page).getByRole('textbox', { name: 'Their id' }).fill(dave?.id ?? '')
    const next = main(page).getByRole('group', { name: 'Suppose that Dave is an owner of the app?' })
    await expect(next).toBeVisible()
    await expect(next.getByRole('button', { pressed: true })).toHaveCount(0)
    await expect(answer).not.toContainText(/Allowed|Refused/)
    await looksRight(page)
    await main(page).getByRole('textbox', { name: 'Their id' }).fill(bob ?? '')
    await owner.getByRole('button', { name: 'No' }).press('Enter')
    if ((await wrote.count()) > 0) await wrote.getByRole('button', { name: 'No' }).press('Enter')
    await expect(changed).toContainText('Allowed')

    // a record that she makes up: only what the lines read is asked for
    await main(page).getByRole('button', { name: 'One that I make up' }).press('Enter')
    const amount = main(page).getByRole('textbox', { name: 'Amount' })
    await amount.fill('90')
    await main(page).getByRole('combobox', { name: 'Status' }).selectOption({ label: 'New' })
    const maker = main(page).getByRole('combobox', { name: 'Who made it' })
    if ((await maker.count()) > 0) await maker.selectOption({ label: 'Somebody else' })
    if ((await wrote.count()) > 0) await wrote.getByRole('button', { name: 'No' }).press('Enter')
    await expect(now).toContainText('Allowed')
    await looksRight(page)
    await main(page).getByRole('checkbox', { name: 'It has none: Amount' }).press('Space')
    await expect(changed).toContainText('It cannot be told')
    await main(page).getByRole('button', { name: 'One that is there' }).press('Enter')
    if ((await wrote.count()) > 0) await wrote.getByRole('button', { name: 'No' }).press('Enter')
    await expect(changed).toContainText('Allowed')

    // another one who asks: the old answer is gone at once
    await main(page).getByRole('button', { name: 'Through an AI' }).press('Enter')
    await expect(changed.getByText('Allowed', { exact: true })).toHaveCount(0)
    await main(page).getByRole('button', { name: 'In person' }).press('Enter')
    await expect(changed).toContainText('Allowed')

    // back to the line, with the change as it was; saved and put in force, Bob gets what was told
    await main(page).getByRole('link', { name: 'Back' }).press('Enter')
    await expect(line.getByRole('button', { name: 'Change 200, the amount' })).toBeVisible()
    const other = await (await browser.newContext({ viewport: size, locale: 'en-GB', reducedMotion: 'reduce', ignoreHTTPSErrors: true })).newPage()
    await go(other, 'bob', '/invoices')
    await expect(main(other)).toBeVisible()
    expect((await call(other, 'POST', `/invoices/${invoice.id}/approve`, {}, invoice.version)).status).not.toBe(200)
    await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
    await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
    const saved = new URL(page.url()).pathname.replace(/^.*\//, '')
    await expect(main(page).getByRole('link', { name: 'Try it as…' })).toBeVisible()
    await activate(saved)
    expect((await call(other, 'POST', `/invoices/${invoice.id}/approve`, {}, invoice.version)).status).toBe(200)

    // and from the record itself: it is approved by now, and no step begins there
    await go(page, 'lan', `/invoices/${invoice.id}`)
    await main(page).getByRole('link', { name: 'Try as…' }).press('Enter')
    await expect(main(page).getByRole('combobox', { name: 'The record' })).toHaveValue(invoice.id)
    await expect(answer).toContainText('Status is Approved, and this step begins from: New.')
    await expect(answer.getByText('Not possible now', { exact: true })).toBeVisible()
    await expect(answer.getByText('Allowed', { exact: true })).toHaveCount(0)
    await looksRight(page)

    await other.context().close()
    await activate(original)
    for (const made of [saved, begun]) expect((await call(page, 'DELETE', `/decision_versions/${made}`, undefined, 1)).status).toBe(204)
  })
}

test('a table of values is tried on an amount, a day and a text, and its change before it is saved', async ({ page, watch }) => {
  watch.forgive(/40[03]/)
  await go(page, 'lan', '/decisions')
  await expect(main(page)).toBeVisible()
  const inputs = [{ name: 'amount', type: 'decimal' }, { name: 'day', type: 'date' }]
  const outputs = [{ name: 'level', values: ['high', 'low'] }]
  const rows = [
    { key: 'any', when: { field: '$input.amount', gte: 0 }, then: { level: 'low' } },
    { key: 'large', title: 'Large sums', when: { all: [{ field: '$input.amount', gt: 1500.25 }, { field: '$input.day', gte: '2027-01-01' }] }, then: { level: 'high' } },
  ]
  const decision = String((await call(page, 'POST', '/decisions', { name: `level-${String(Date.now())}` })).body['id'])
  const saved = await call(page, 'POST', '/decision_versions', { decision_id: decision, table: { hit: 'PRIORITY', inputs, outputs, rows } })
  expect(saved.status, JSON.stringify(saved.body)).toBe(201)
  const version = String(saved.body['id'])
  expect((await call(page, 'POST', `/decisions/${decision}/activate`, { active_version_id: version }, 1)).status).toBe(200)

  await go(page, 'lan', `/decisions/${decision}/try`)
  await main(page).getByRole('textbox', { name: 'Amount' }).fill('1500.50')
  await main(page).getByLabel('Day', { exact: true }).fill('2027-01-02')
  const now = main(page).getByRole('region', { name: 'In force' })
  await expect(now).toContainText(/Level\s*high/i)
  await expect(now).toContainText('By the line Large sums')
  await looksRight(page)
  await main(page).getByRole('textbox', { name: 'Amount' }).fill('1500.25')
  await expect(now).toContainText(/Level\s*low/i)

  // and where it is changed
  await go(page, 'lan', `/decision_versions/new?decision_id=${decision}`)
  await main(page).getByRole('link', { name: 'Try it as…' }).press('Enter')
  await expect(now).toContainText(/Level\s*low/i) // (what was typed is here again)
})

test('the people in a list stand for everybody, where only an owner may write the list', async ({ page, browser, watch }) => {
  test.setTimeout(180_000)
  watch.forgive(/403/)
  await openTo(page, 'member', 'members', 'Owners only')
  await addMember(page, 'Bob', 'helper')
  await addMember(page, 'Dave', 'manager')

  await chooseFor(page, 'product', 'products')
  await choice(page, 'Everybody together').click()
  await tick(page, 'Only the people in a list')
  await expect(main(page).getByLabel('The list')).toBeVisible()
  await expect(main(page)).toContainText('Whoever may write this list lets people in. By its rule that is an owner, and an AI that works for one: it may add somebody without asking you.')
  await expect(main(page)).toContainText('“Shifts” cannot be chosen: it is not open yet.')
  await main(page).getByRole('button', { name: 'Next: read the rule' }).click()
  await expect(main(page).getByRole('alert')).toHaveText('Choose a list first.')
  await main(page).getByLabel('The list').selectOption({ label: 'Members' })
  await main(page).getByLabel('Who of them').selectOption({ label: 'Position: Manager' })
  await looksRight(page)
  await readIt(page)
  await expect(main(page)).toContainText(/a person or an AI, who is one of the members whose position is Manager, asks to read, create or change a product/i)
  await expect(main(page).getByRole('note')).toContainText('The people in “Members” are let in by this version. Only an owner may write that list now, and an AI that works for one.')
  await looksRight(page)
  await putInForce(page)
  await expect(main(page).getByRole('note')).toHaveCount(0)

  const other = await (await browser.newContext({ ignoreHTTPSErrors: true })).newPage()
  for (const [who, status] of [['dave', 201], ['bob', 403]] as const) {
    await other.goto(`/login?as=${who}&return=/app`)
    expect((await call(other, 'POST', '/products', { name: `Of ${who}` })).status).toBe(status)
  }
  // the other way round: a rule of the list that lets others write it says whom that lets in, before it is in force
  await go(page, 'lan', '/decisions')
  await main(page).getByRole('link', { name: 'Members', exact: true }).click()
  await main(page).getByRole('link', { name: 'Choose another rule' }).click()
  await expect(main(page)).toContainText('There is a rule in force already. What you choose here is a whole new one')
  await choice(page, 'Everybody together').click()
  await readIt(page)
  await expect(main(page).getByRole('note')).toContainText('The rule of “Products” lets in the people of this list. By this version people who are no owners may write it: they could let themselves in there.')
  await looksRight(page)

  // and where such a rule is in force, the list is not offered
  await putInForce(page)
  await addMember(other, 'Dave', 'helper')
  await other.context().close()
  await chooseFor(page, 'shift', 'shifts')
  await choice(page, 'Each their own').click()
  await tick(page, 'Only the people in a list')
  await expect(main(page)).toContainText('“Members” cannot be chosen: people who are no owners may write it, so they could let themselves in.')
  await expect(main(page)).toContainText('There is no list to choose here.')
  await expect(main(page).getByLabel('The list')).toHaveCount(0)

  // none fits: the words for an AI, which are copied, and nothing is saved
  await choice(page, 'None fits: have an AI write it').click()
  await expect(main(page)).toContainText('In the app “Shop” (https://127.0.0.1:')
  await expect(main(page)).toContainText('Do not put it in force: I read it in the app and do that myself.')
  await expect(main(page)).toContainText('/docs/mcp.md#an-ai-that-operates-an-application')
  await expect(main(page).getByRole('button', { name: 'Next: read the rule' })).toHaveCount(0)
  await looksRight(page)
})

test('the lines of a deed are asked about, and are kept once the deed is approved', async ({ page, browser, watch }) => {
  test.setTimeout(180_000)
  watch.forgive(/403/)
  await chooseFor(page, 'deed', 'deeds')
  await choice(page, 'Everybody together').click()
  await expect(main(page).getByRole('note').filter({ hasText: '“Deed lines” have a rule of their own, which is still to be chosen.' })).toBeVisible()
  await expect(main(page).getByRole('radiogroup', { name: 'Once 2nd look, may it still be changed?' })).toBeVisible()
  await looksRight(page)
  await readIt(page)
  await putInForce(page)

  await chooseFor(page, 'deed_line', 'deed lines')
  await choice(page, 'Everybody together').click()
  await expect(main(page).getByRole('radiogroup', { name: /^Once its deed is approved, .* may it still be changed\?$/ }).getByRole('radio', { name: 'No, by nobody' })).toBeChecked()
  await expect(main(page)).toContainText('It is still possible to send (with “Sent on”).') // (and not to grant, which sets no state)
  await looksRight(page)
  await readIt(page)
  await expect(main(page)).toContainText('The deed is decided')
  await looksRight(page)
  await putInForce(page)

  const other = await (await browser.newContext({ ignoreHTTPSErrors: true })).newPage()
  await other.goto('/login?as=bob&return=/app')
  const deed = String((await call(other, 'POST', '/deeds', { name: 'Lease' })).body['id'])
  const line = await call(other, 'POST', '/deed_lines', { deed_id: deed, amount: '900.00' })
  expect(line.status).toBe(201)
  const { version } = (await call(page, 'GET', `/deeds/${deed}`)).body
  expect((await call(page, 'POST', `/deeds/${deed}/approve`, {}, Number(version))).status).toBe(200)
  expect((await call(other, 'POST', '/deed_lines', { deed_id: deed, amount: '5000.00' })).body['row']).toBe('the-deed-is-decided')
  expect((await call(page, 'POST', `/deed_lines/${String(line.body['id'])}/grant`, { credit: '500.00' }, 1)).body['row']).toBe('the-deed-is-decided')
  await other.context().close()

  await chooseFor(page, 'deed', 'deeds')
  await choice(page, 'Owners only').click()
  await expect(main(page).getByRole('note').filter({ hasText: '“Deed lines” have a rule of their own. By it nobody changes them once their deed is approved' }).filter({ hasText: 'It is still possible to send (with “Sent on”).' })).toBeVisible()
})

const question = (page: Page) => page.getByRole('alertdialog')
async function confirmVersion(page: Page, label = 'Put in force') {
  const open = main(page).getByRole('button', { name: `${label}…` })
  await expect(open).toBeEnabled()
  await open.press('Enter')
  await press(page, label)
}

/** Presses the yes of a question, which takes no press until it can have been read. */
async function press(page: Page, label: string) {
  const yes = question(page).getByRole('button', { name: label, exact: true })
  await expect(yes).toHaveAttribute('aria-disabled', 'false')
  await yes.press('Enter')
}

async function record(page: Page, path: string) {
  const answer = await call(page, 'GET', path)
  expect(answer.status).toBe(200)
  return answer.body
}

const active = async (page: Page, path: string) => (await record(page, path))['active_version_id'] ?? null
const here = (page: Page) => new URL(page.url()).pathname.slice('/app'.length)
const last = (path: string) => path.replace(/^.*\//, '')

test.describe('Invoices due', () => {
  const url = process.env['Z0_REVIEW_URL']
  if (url !== undefined) test.use({ baseURL: url })

  test('one owner sets up the daily check by hand, goes back after a refusal and retries a lost answer', async ({ page, watch }) => {
    test.setTimeout(180_000)
    watch.forgive(/412|connection|network|lost|failed to load/i)
    await chooseFor(page, 'invoice', 'invoices')
    await tick(page, /^Owners only/)
    const original = await readIt(page)
    const parent = await record(page, `/decision_versions/${original}`)
    const rule = `/decisions/${String(parent['decision_id'])}`
    await main(page).getByRole('button', { name: 'Put in force…' }).click()
    await question(page).getByRole('button', { name: 'Cancel' }).press('Enter')
    await expect(question(page)).toHaveCount(0)
    expect(await active(page, rule)).toBeNull()
    await putInForce(page)
    expect(await active(page, rule)).toBe(original)

    await page.goto('/app/flows')
    await main(page).getByRole('link', { name: 'New flow' }).press('Enter')
    await field(page, 'Name').fill('daily-invoices')
    await field(page, 'Title').fill('Daily invoices')
    await send(page, 'Create')
    await expect(page).toHaveURL(/\/flows\/[0-9a-f-]{36}$/)
    const flow = here(page)
    await main(page).getByRole('link', { name: 'New version' }).press('Enter')
    await main(page).getByRole('combobox').click()
    await page.getByRole('option', { name: /daily/i }).click()
    await field(page, 'Definition').fill(JSON.stringify({
      trigger: { schedule: { cron: '0 9 * * *', tz: 'Asia/Ho_Chi_Minh' } },
      steps: [{
        stepId: 'due', each: { operationId: 'list_invoices', parameters: { status: 'sent', due_at_lte: { now: '72h' } } },
        steps: [{ stepId: 'late', operationId: 'overdue_invoice', parameters: { id: '$item.id' } }],
      }],
    }))
    await send(page, 'Create')
    await expect(page).toHaveURL(/\/flow_versions\/[0-9a-f-]{36}$/)
    const draft = here(page)
    await expect(main(page)).toContainText('Denied by the current rule')
    await expect(main(page)).toContainText('Next time if activated now')
    await main(page).getByRole('link', { name: 'Invoices, version 1' }).first().press('Enter')
    await page.goto('/app/decision_versions/new') // (a line is new, so the whole table is given)
    await main(page).getByRole('combobox').click()
    await page.getByRole('option', { name: /invoices/i }).click()
    const table = parent['table'] as { rows: { key: string; when: object }[] }
    // Keep the limits on payment and on finished records. The daily check
    // alone may mark an invoice overdue without a person at the keyboard.
    const rows = table.rows.map((row) => row.key === 'a-person-decides'
      ? { ...row, when: { all: [row.when, { field: '$actor.id', ne: last(flow) }] } }
      : row)
    await field(page, 'Table').fill(JSON.stringify({ ...table, rows: [...rows, {
      key: 'daily', when: { all: [{ field: '$actor.id', eq: last(flow) }, { field: '$request.action', in: ['list', 'get', 'overdue'] }] }, then: { effect: 'allow' },
    }] }))
    await send(page, 'Create')
    await expect(page).toHaveURL(/\/decision_versions\/[0-9a-f-]{36}$/)
    const replacement = here(page)
    await confirmVersion(page)
    await expect(main(page)).toContainText('This version is in force.')
    expect(await active(page, rule)).toBe(last(replacement))
    expect(await active(page, flow)).toBeNull()

    // An edit in a different tab invalidates this press at the server.
    await page.goto(`/app${draft}`)
    await expect(main(page)).toContainText('Allowed by the current rule')
    await expect(main(page)).not.toContainText('Denied by the current rule')
    const before = await record(page, flow)
    expect((await call(page, 'PATCH', flow, { description: 'Check after breakfast' }, Number(before['version']))).status).toBe(200)
    await confirmVersion(page)
    await expect(question(page)).toContainText('changed since you last saw it')
    await question(page).getByRole('button', { name: 'Close' }).press('Enter')
    await expect(main(page)).toContainText('Not in force')
    await expect(main(page)).toContainText('the rules stay in force')
    expect(await active(page, flow)).toBeNull()
    expect(await active(page, rule)).toBe(last(replacement))
    await main(page).getByRole('link', { name: 'Invoices, version 2' }).first().press('Enter')
    await expect(page).toHaveURL(new RegExp(`${replacement}$`))
    await page.goto(`/app/decision_versions/${original}`)
    await confirmVersion(page, 'Go back to this')
    await expect(main(page)).toContainText('This version is in force.')
    expect(await active(page, rule)).toBe(original)
    await page.goto(`/app${replacement}`)
    await confirmVersion(page)
    await expect(main(page)).toContainText('This version is in force.')

    await page.goto(`/app${draft}`)
    await expect(main(page)).toContainText('Allowed by the current rule')
    const keys: string[] = []
    await page.route('**/flows/*/activate', async (route) => {
      const headers = route.request().headers()
      keys.push(headers['idempotency-key'] ?? '')
      const response = await route.fetch({ headers: { ...headers, 'sec-fetch-site': 'same-origin' } })
      expect(response.ok()).toBe(true)
      if (keys.length === 1) await route.abort('connectionreset')
      else await route.fulfill({ response })
    })
    await confirmVersion(page)
    await expect(question(page)).toContainText('We do not know whether it was done')
    expect(await active(page, flow)).toBe(last(draft))
    await press(page, 'Try again')
    await expect.poll(() => keys.length).toBe(2)
    await expect(question(page)).toHaveCount(0)
    await expect(main(page)).toContainText('This version is in force.')
    expect(keys[0]).toBeTruthy()
    expect(keys[1]).toBe(keys[0])
    expect((await record(page, flow))['version']).toBe(Number(before['version']) + 2)
    expect(await active(page, rule)).toBe(last(replacement))
  })

  test('two assistants of one owner draft on one base and cannot vote the late version into force', async ({ page }) => {
    test.setTimeout(90_000)
    await go(page, 'lan', '/decisions')
    const [rule] = (await record(page, '/decisions?resource=invoice'))['items'] as { id: string; active_version_id: string }[]
    const path = `/decisions/${String(rule?.id)}`
    const drafts: string[] = []
    for (const [who, name] of [['lan-ai', 'read'], ['lan-other', 'own']] as const) {
      await go(page, who, '/decisions')
      expect(await active(page, path)).toBe(rule?.active_version_id)
      const saved = await call(page, 'POST', '/decision_versions', { decision_id: rule?.id, table: { template: { name } } })
      expect(saved.status).toBe(201)
      drafts.push(String(saved.body['id']))
    }
    await go(page, 'lan', `/decision_versions/${String(drafts[1])}`)
    const ask = await call(page, 'POST', '/approval_requests', { operation: 'activate_decision', record_id: rule?.id, input: { active_version_id: drafts[1] }, expires_at: new Date(Date.now() + 3600_000).toISOString() })
    expect(ask.status).toBe(201)
    const other = await page.context().newPage()
    for (const who of ['lan-ai', 'lan-other'] as const) {
      await go(other, who, '/decisions')
      const vote = await call(other, 'POST', '/approvals', { approval_request_id: ask.body['id'], verdict: 'approve' })
      expect(vote.status).toBe(403)
    }
    expect((await record(page, '/approvals'))['items']).toEqual([])
    await go(other, 'lan', `/decision_versions/${String(drafts[0])}`)
    await page.reload()
    await main(page).getByRole('button', { name: 'Put in force…' }).click()
    const yes = question(page).getByRole('button', { name: 'Put in force', exact: true })
    await expect(yes).toHaveAttribute('aria-disabled', 'false')
    await confirmVersion(other)
    await expect(main(other)).toContainText('This version is in force.')
    await yes.press('Enter')
    await expect(question(page)).toContainText('The review changed')
    await question(page).getByRole('button', { name: 'Review again' }).press('Enter')
    await expect(main(page)).toContainText('Not in force')
    expect(await active(page, path)).toBe(drafts[0])
    await other.close()
  })
})
