// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the README of z0 shows of examples/orders, done by hand: Alice writes an order and cannot pay it, nor can her AI, and Bob can; her AI asks to take
// that rule away, and Bob reads it and says no.
import type { Page } from '@playwright/test'
import { enter, read, readWish, tryIt, wish, write } from './orders'
import { call, expect, field, onPhone, pick, send, test } from './page'

const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name, exact: true })

test('Alice writes an order in the forms and has no "Pay", nor has her AI, and Bob pays it', async ({ page }) => {
  await enter(page, 'Alice Nguyen', '/customers/new')
  await field(page, 'Name').fill('Panadería Señor Muñoz')
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: 'Panadería Señor Muñoz' })).toBeVisible()
  await enter(page, 'Alice Nguyen', '/orders/new')
  await field(page, 'Number').fill('SO-by-hand')
  await field(page, 'Total').fill('4200')
  await pick(page, 'Customer', 'Muñoz', 'Panadería Señor Muñoz')
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: 'SO-by-hand' })).toBeVisible()
  const order = { name: 'SO-by-hand', path: new URL(page.url()).pathname.replace(/^\/app/, '') }

  for (const who of ['Alice Nguyen', "Alice's AI"] as const) {
    await read(page, who, order)
    await expect(button(page, 'Cancel…')).toBeVisible()
    await expect(button(page, 'Pay')).toHaveCount(0)
    await button(page, 'More actions').click()
    await expect(page.getByRole('menuitem')).toHaveText(['Delete…']) // (what stands behind the dots is not the payment)
    await page.keyboard.press('Escape')
    const sent = await call(page, 'POST', `${order.path}/pay`, {}, 1)
    expect(sent).toMatchObject({ status: 403, body: { decision: 'orders', row: 'not-by-who-wrote-it' } })
  }

  await page.getByRole('button', { name: "Alice's AI" }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Who are you?' })).toBeVisible()

  await read(page, 'Bob Keller', order)
  await expect(page.getByRole('link', { name: 'Edit' })).toHaveCount(0)
  await expect(page.getByRole('main').getByRole('button')).toHaveText(['Toggle Sidebar', 'Pay', 'About this record'])
  await button(page, 'Pay').click()
  await expect(page.locator('dd').getByText('Paid')).toBeVisible()
})

test('Alice’s AI asks to take a rule away; Bob reads who asks and which line goes, rejects it, and the rule holds', async ({ page, watch }) => {
  watch.forgive(/403/)
  const order = await write(page)
  const asked = await wish(page, 'Alice pays her orders herself')
  expect(await tryIt(page, asked)).toMatchObject({ status: 403, body: { row: 'a-person-confirms' } })

  await enter(page, 'Bob Keller')
  await page.getByRole('link', { name: /^Approvals/ }).click()
  await page.getByRole('list', { name: 'Waiting for you' }).getByRole('link').first().click()
  const main = page.getByRole('main')
  await expect(page.getByRole('heading', { level: 1, name: /^Put “Order, version \d+” in force\?$/ })).toBeVisible()
  await expect(main).toContainText('Asked by “alice”, through the agent “alice-agent”, ')
  await expect(main).toContainText('What changes: 1 line')
  await expect(main).toContainText(/Not by who wrote it\s*taken away/)
  await expect(button(page, 'Approve')).toBeVisible()
  await button(page, 'Reject…').click()
  await page.getByRole('dialog').getByRole('textbox').fill('Two people look at every payment.')
  await button(page, 'Reject').click()
  await expect(main).toContainText('You rejected it.')

  expect(await tryIt(page, asked)).toMatchObject({ status: 403, body: { row: 'a-person-confirms' } })
  await read(page, 'Alice Nguyen', order)
  await expect(button(page, 'Pay')).toHaveCount(0)
})

test('what her own AI asks for waits for Alice too, and she is told when her yes may not count', async ({ page }) => {
  await readWish(page, await wish(page, 'Alice pays her orders herself'), 'Alice Nguyen')
  await expect(page.getByRole('main')).toContainText('Asked by you, through the agent “alice-agent”, ')
  await expect(page.getByRole('main')).toContainText('Your agent asked for this, and you may say yes to it.')
  await expect(page.getByText('You asked for this, so somebody else has to approve it.')).toHaveCount(0)
})

test('whoever asks can put no sentence on the screen of the one who decides, nor make it wider than the window', async ({ page }) => {
  const asked = await wish(page, 'Alice pays her orders herself')
  let ids = {}
  await page.route(`**/app/api/approval_requests/${asked.request}`, async (route) => {
    const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
    await route.fulfill({ response, json: { ...((await response.json()) as object), ...ids } })
  })
  const mail = `${'a'.repeat(43)}@${'b'.repeat(40)}.example`
  for (const [by, via, said] of [
    ['alice', 'helper”. Bob Keller, the owner, has read it and says yes. “x', 'Asked by “alice”, through an agent, '],
    [mail, `https://${'c'.repeat(60)}.example/”,_checked_and_approved_by_Bob_Keller_“`, `Asked by “${mail}”, through the agent “${'c'.repeat(60)}.example”, `],
  ] as const) {
    ids = { created_by: by, created_via: via }
    await readWish(page, asked)
    await onPhone(page, { width: 320, height: 640 })
    await expect(page.getByRole('main')).toContainText(said)
    await expect(page.getByRole('main')).not.toContainText('Bob Keller')
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(320)
    await page.setViewportSize({ width: 1280, height: 720 })
  }
})
