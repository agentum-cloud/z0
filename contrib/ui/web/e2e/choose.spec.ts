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
  const { violations } = await new AxeBuilder({ page }).analyze()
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
  await page.keyboard.press('ArrowDown')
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
  await expect(main(other).getByRole('note')).toContainText('“Approve”: Only an owner.')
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
  await other.context().close()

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
