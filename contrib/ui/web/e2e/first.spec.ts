// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The first minutes with what `z0 init` makes, over http://localhost as docker compose serves it: TestTheFirstMinutesInABrowser of cmd/z0. The page is
// watched (page.ts), so a violation of the policy and an error of the console fail it.
import type { Page } from '@playwright/test'
import { call, expect, field, send, test } from './page'
import { accept, fill, reset } from './people'

const owner = process.env['Z0_E2E_OWNER'] ?? ''
const inbox = process.env['Z0_E2E_INBOX'] ?? ''
const PASSWORD = 'a horse of battery staples'

/** What a mail to `to` says that matches `what`: the inbox is read until it is there. */
async function mailed(page: Page, to: string, what: RegExp): Promise<string> {
  let found = ''
  await expect
    .poll(
      async () => {
        const list = (await (await page.request.get(`${inbox}/api/v1/search?query=${encodeURIComponent(`to:"${to}"`)}`)).json()) as { messages: { ID: string }[] }
        for (const { ID } of list.messages) {
          const mail = (await (await page.request.get(`${inbox}/api/v1/message/${ID}`)).json()) as { Text: string }
          found ||= what.exec(mail.Text)?.[0] ?? ''
        }
        return found
      },
      { timeout: 30_000 },
    )
    .not.toBe('')
  return found
}

async function signIn(page: Page, email: string): Promise<void> {
  await fill([page.getByLabel('Email'), email], [page.getByLabel('Password', { exact: true }), PASSWORD])
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
}

const menu = (page: Page) => page.getByRole('navigation', { name: 'Main menu' })
const main = (page: Page) => page.getByRole('main')

/** The first invoice of somebody, by the button of the empty list that they come to when they have signed in. */
async function firstInvoice(page: Page, number: string): Promise<void> {
  await expect(page).toHaveURL(/\/app\/invoices$/)
  await expect(main(page)).toContainText('Create your first invoice, and it shows up here.')
  await main(page).getByRole('link', { name: 'New invoice' }).last().click()
  await fill([field(page, 'Number'), number], [field(page, 'Amount'), '150.00'])
  await field(page, 'Issued').fill('2026-01-15')
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: number })).toBeVisible()
}

test('the owner signs in by the code of the inbox, approves an invoice and invites somebody, who may not', async ({ page, browser, watch }) => {
  await page.goto('/forgot')
  await expect(page).toHaveTitle(/Shop/)
  await fill([page.getByLabel('Email'), owner])
  await page.getByRole('button', { name: 'Send the code' }).click()
  await reset(page, await mailed(page, owner, /\b\d{8}\b/), PASSWORD)
  await signIn(page, owner)
  await firstInvoice(page, 'A-1')
  await page.getByRole('button', { name: 'Approve' }).click()
  await expect(page.getByRole('main').getByText('Approved', { exact: false }).first()).toBeVisible()

  const bob = `bob.${owner}`
  await menu(page).getByRole('list', { name: 'People' }).getByRole('link', { name: 'Users' }).click()
  await expect(main(page).getByRole('link', { name: owner })).toBeVisible()
  await menu(page).getByRole('list', { name: 'People' }).getByRole('link', { name: 'Invitations' }).click()
  await expect(main(page)).toContainText('Create your first invitation, and it shows up here.')
  await main(page).getByRole('link', { name: 'New invitation' }).last().click()
  await fill([field(page, 'Email'), bob])
  await send(page, 'Create')
  const link = await mailed(page, bob, /http:\/\/localhost:\d+\/invitation\?\S+/)

  const other = await (await browser.newContext()).newPage()
  await other.goto(link)
  await accept(other, PASSWORD)
  await signIn(other, bob)
  await firstInvoice(other, 'B-1')
  await expect(menu(other).getByRole('link')).toHaveText(['Invoices'])
  await expect(other.getByRole('button', { name: 'Approve' })).toHaveCount(0)
  await other.goto('/app/invoices')
  await expect(other.getByText('B-1')).toBeVisible()
  await expect(other.getByText('A-1')).toHaveCount(0)
  const { body } = await call(other, 'GET', '/invoices')
  const [mine] = body['items'] as { id: string }[]
  const refused = await call(other, 'POST', `/invoices/${mine?.id ?? ''}/approve`, {}, 1)
  expect([refused.status, refused.body['row']]).toEqual([403, 'only-an-owner-approves'])
  watch.forgive(/403/)
})
