// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the README of z0 shows of examples/orders, done by hand: Alice writes an order and cannot pay it, nor can her AI, and Bob can; her AI asks to take
// that rule away, and Bob reads it and says no.
import type { Page } from '@playwright/test'
import { enter, read, readWish, tryIt, wish, write } from './orders'
import { call, expect, field, pick, send, test } from './page'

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
    expect(sent).toMatchObject({ status: 403, body: { decision: 'orders', row: 'four-eyes' } })
  }

  await page.getByRole('button', { name: "Alice's AI" }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Who are you?' })).toBeVisible()

  await read(page, 'Bob Keller', order)
  await expect(page.getByRole('link', { name: 'Edit' })).toHaveCount(0)
  await expect(page.getByRole('main').getByRole('button')).toHaveText(['Toggle Sidebar', 'Pay'])
  await button(page, 'Pay').click()
  await expect(page.locator('dd').getByText('Paid')).toBeVisible()
})

test('Alice’s AI asks to take a rule away; Bob reads who asks and which line goes, rejects it, and the rule holds', async ({ page, watch }) => {
  watch.forgive(/403/)
  const order = await write(page)
  const asked = await wish(page, 'Alice pays her orders herself')
  expect(await tryIt(page, asked)).toMatchObject({ status: 403, body: { row: 'a-person-confirms' } })

  await enter(page, "Alice's AI", '/approval_requests')
  await expect(button(page, /Approve/)).toHaveCount(0)

  await enter(page, 'Bob Keller')
  await page.getByRole('link', { name: /^Approvals/ }).click()
  await page.getByRole('list', { name: 'Waiting for you' }).getByRole('link').first().click()
  const main = page.getByRole('main')
  await expect(page.getByRole('heading', { level: 1, name: /^Put “Order, version \d+” in force\?$/ })).toBeVisible()
  await expect(main).toContainText('Asked by “alice”, through the agent “alice-agent”, ')
  await expect(main).toContainText('What changes: 1 line')
  await expect(main).toContainText(/Four eyes\s*taken away/)
  await expect(button(page, 'Approve')).toBeVisible()
  await button(page, 'Reject…').click()
  await page.getByRole('dialog').getByRole('textbox').fill('Two people look at every payment.')
  await button(page, 'Reject').click()
  await expect(main).toContainText('You rejected it.')

  expect(await tryIt(page, asked)).toMatchObject({ status: 403, body: { row: 'a-person-confirms' } })
  await read(page, 'Alice Nguyen', order)
  await expect(button(page, 'Pay')).toHaveCount(0)
})

test('what Alice’s AI has asked for is read whole before anybody can approve it', async ({ page }) => {
  await readWish(page, await wish(page, 'Alice pays her orders herself'))
  await expect(page.getByText('Nobody has voted yet.')).toBeVisible()
})
