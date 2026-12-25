// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The rules and the approvals of examples/erp, which two owners change together: one asks, the other reads what would change and says yes on a phone, and the
// first puts it in force. Every screen of it is looked at (looks.ts) and every control on it pressed.
import type { Browser, Locator, Page } from '@playwright/test'
import { SCREENS, ask, askAlike, call, newVersion, open, quoteOf, settled, showRefused, title, vote } from './erp'
import { lookAtAll } from './looks'
import { expect, pressEveryControl, test } from './page'

const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name, exact: true })
const toast = (page: Page, text: string) => page.getByRole('listitem').filter({ hasText: text })
/** What is different, row by row, on the page or in the question over it. */
const change = (of: Page | Locator) => of.locator('dl[aria-label="What changes"]').last()

/** A page of somebody else, on a phone of their own. */
async function phoneOf(browser: Browser): Promise<Page> {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, ignoreHTTPSErrors: true, locale: 'en-GB', timezoneId: 'UTC', reducedMotion: 'reduce', baseURL: test.info().project.use.baseURL ?? '' })
  return context.newPage()
}

/** Presses the yes of the question on screen, once it takes one. */
async function yes(page: Page, name: string): Promise<void> {
  const question = page.getByRole('alertdialog')
  await expect(question.locator('[aria-disabled="true"]')).toHaveCount(0)
  await question.getByRole('button', { name, exact: true }).click()
  await expect(question).toHaveCount(0)
}

/** The owner asks on the page of the version, and bob, on his phone, finds the request, reads what would change and approves it. */
async function askAndApprove(owner: Page, bob: Page, name: string, reads: readonly RegExp[]): Promise<void> {
  await button(owner, 'Ask for approval').click()
  await expect(owner.getByText(/It waits for approval, until/)).toBeVisible()
  await expect(owner.locator('[data-home]')).toBeFocused() // (the button is gone, and whoever uses the keyboard goes on from here)
  await expect(button(owner, /^(Put in force|Go back to this)…$/)).toHaveCount(0)

  await bob.goto('/app/approval_requests')
  await bob.getByRole('list', { name: 'Waiting for you' }).getByRole('link', { name: `Put “${name}” in force?` }).first().click()
  await title(bob, `Put “${name}” in force?`)
  await expect(bob.getByText(/^Asked by owner@example\.com/)).toBeVisible()
  await settled(bob)
  for (const words of reads) await expect(change(bob)).toContainText(words)
  const approve = button(bob, 'Approve')
  await expect.poll(async () => ((await approve.boundingBox())?.y ?? 0) > 700, { message: 'the yes is at the foot of the phone' }).toBe(true)
  await approve.click()
  await expect(bob.getByText('You approved it.')).toBeVisible()
  await expect(button(bob, 'Approve')).toHaveCount(0)
  await expect(bob.locator('[data-home]')).toBeFocused()
}

test('a version is put in force by two owners, and the one before it again the same way', async ({ page, browser }) => {
  test.setTimeout(120_000)
  // a small change of the rule of the contracts: from here on a contract needs one more yes
  const next = await newVersion(page, 'contract', { was: '"lt":1}', will: '"lt":2}' }, 'Two managers look at each contract')
  const bob = await phoneOf(browser)
  await open(bob, 'bob', '/approval_requests')

  await open(page, 'owner', next.rulePath)
  await title(page, 'Contract')
  await expect(page.getByRole('list', { name: 'Versions' }).getByRole('listitem').filter({ hasText: 'In force' })).toContainText('Version 1')
  await page.getByRole('link', { name: 'Version 2' }).click()
  await title(page, 'Contract, version 2')
  await expect(change(page)).toContainText(/Now.*fewer than 1.*After.*fewer than 2/)
  await askAndApprove(page, bob, 'Contract, version 2', [/Now.*fewer than 1.*After.*fewer than 2/])

  await page.reload()
  await button(page, 'Put in force…').click()
  await expect(change(page.getByRole('alertdialog'))).toContainText(/fewer than 1.*fewer than 2/)
  await yes(page, 'Put in force')
  await expect(toast(page, 'Contract, version 2 is in force')).toBeVisible()
  await expect(page.getByText('This version is in force.')).toBeVisible()
  expect((await call(page, 'owner', 'GET', `/decisions/${next.rule}`))['active_version_id']).toBe(next.id)

  // what was asked for the rule as it was is worth nothing now, and says so
  await bob.goto('/app/approval_requests')
  await expect(bob.getByRole('list', { name: 'Done' })).toContainText('It was approved, and is done.')

  await page.goto(`/app${next.rulePath}`)
  await page.getByRole('link', { name: 'Version 1', exact: true }).click()
  await title(page, 'Contract, version 1')
  await askAndApprove(page, bob, 'Contract, version 1', [/Now.*fewer than 2.*After.*fewer than 1/])
  await page.reload()
  await button(page, 'Go back to this…').click()
  await expect(page.getByRole('alertdialog')).toContainText('Go back to “Contract, version 1”?')
  await yes(page, 'Go back to this')
  await expect(page.getByText('This version is in force.')).toBeVisible()
  await bob.context().close()
})

test('a change that reads alike has its exact list open, and a yes', async ({ page }) => {
  await open(page, 'bob', await askAlike(page))
  const list = change(page).getByRole('button', { name: 'Exactly: 3 values change' })
  await expect(list).toHaveAttribute('aria-expanded', 'true')
  await expect(change(page).getByRole('listitem').filter({ hasText: 'when.all[1].not' })).toContainText('nothing → {"field": "discount_pct", "lte": 10}')
  await button(page, 'Approve').click()
  await expect(page.getByText('You approved it.')).toBeVisible()
  await list.click() // (whoever has read it puts it away)
  await expect(change(page).getByRole('listitem')).toHaveCount(0)
})

test('a request about a record that has changed since has no yes, and says why', async ({ page }) => {
  const version = await newVersion(page, 'customer', { row: { key: 'nobody', when: { field: '$actor.id', eq: '00000000-0000-4000-8000-000000000000' }, then: { effect: 'deny' } } }, 'For nobody')
  const request = await ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id })
  const now = await call(page, 'owner', 'GET', `/decisions/${version.rule}`)
  await call(page, 'owner', 'PATCH', `/decisions/${version.rule}`, { description: 'Changed after somebody was asked' }, { 'If-Match': `"${String(now['version'])}"` })
  await open(page, 'bob', request)
  await expect(page.getByText('The record has changed since this was asked for, so an approval would count for nothing. It has to be asked for again.')).toBeVisible()
  await expect(button(page, 'Approve')).toHaveCount(0)
  await open(page, 'owner', version.path)
  await expect(page.getByText(/^You asked for this before, and the record has changed since/)).toBeVisible()
})

test('a person of the staff asks for the approval of a quote, and who wrote it is not offered to ask and is told that their yes may not count', async ({ page }) => {
  const quote = await quoteOf(page, 15)
  await open(page, 'sam', `/quotes/${quote}`)
  await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
  await expect(page.getByText(/needs the approval of others/)).toHaveCount(0) // (four eyes: no approval of others would let its writer do it)
  await open(page, 'kim', `/quotes/${quote}`)
  await expect(button(page, 'Reject')).toHaveAttribute('data-variant', 'outline') // (what waits is the one thing to press)
  await button(page, 'Ask for approval').click()
  await page.getByRole('link', { name: 'Open the request' }).click()
  await title(page, 'Approve quote “Two tables for the hall”?')
  const request = new URL(page.url()).pathname.replace(/^\/app/, '')
  await expect(page.getByText('You asked for this, so somebody else has to approve it.')).toBeVisible()
  await open(page, 'sam', request)
  await expect(page.locator('[data-over]').filter({ has: button(page, 'Approve') })).toContainText('You made or changed this quote')
  await open(page, 'lee', request)
  await button(page, 'Reject…').click()
  const reason = page.getByRole('dialog').getByLabel(/^Reason/)
  await expect(reason).toBeFocused()
  await reason.fill('Fifteen is too much')
  await button(page, 'Reject').click()
  await expect(page.getByText('You rejected it.')).toBeVisible()
  await expect(page.getByText('“Fifteen is too much”')).toBeVisible()
})

test('who votes in a second tab is told that they have voted', async ({ page, watch }) => {
  watch.forgive(/422/)
  const version = await newVersion(page, 'vendor', { row: { key: 'programs-read', when: { all: [{ field: '$request.action', eq: 'get' }, { field: '$request.kind', eq: 'service' }] }, then: { effect: 'allow' } } }, 'The programs read the vendors')
  const request = await ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id })
  await open(page, 'bob', request)
  await vote(page, 'bob', request, 'approve') // (in the other tab)
  await button(page, 'Approve').click()
  await expect(page.getByRole('alertdialog')).toContainText('Not done: Approve “Vendor, version 2”')
  await expect(page.getByRole('alertdialog')).toContainText('You have voted on this already.')
})

test('a refusal leads to the row that made it', async ({ page, watch }) => {
  watch.forgive(/403/)
  await showRefused(page)
  await expect(page.getByRole('alertdialog')).toContainText(/Not done: Delete Product, version \d+/) // (its number, and not the reason it was made for)
  await expect(page.getByRole('alertdialog')).toContainText('The rule that says so: Staff writes')
  await page.getByRole('link', { name: 'Read the rule' }).click()
  await title(page, 'Product')
  await expect(page.locator('#row-staff-writes')).toBeInViewport()
  await expect(page.locator('#row-staff-writes')).toHaveClass(/bg-accent/)
})

lookAtAll(SCREENS)

for (const screen of SCREENS) {
  test(`no control is dead on ${screen.name}`, async ({ page, watch }) => {
    test.setTimeout(240_000)
    await pressEveryControl(page, watch, screen)
  })
}
