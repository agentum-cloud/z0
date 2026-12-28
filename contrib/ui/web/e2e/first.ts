// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What `z0 init` makes, on its first day: the steps that the tests of it (first.spec.ts) and its pictures (first-pictures.spec.ts) share, over http://localhost as
// docker compose serves it.
import { createHash, randomUUID } from 'node:crypto'
import type { Page } from '@playwright/test'
import { choice, heading, main, putInForce, readIt } from './choose'
import { call, expect, field, send } from './page'
import { accept, fill, reset } from './people'

export const owner = process.env['Z0_E2E_OWNER'] ?? ''
const inbox = process.env['Z0_E2E_INBOX'] ?? ''
export const PASSWORD = 'a horse of battery staples'

/** What a mail to `to` says that matches `what`: the inbox is read until it is there. */
export async function mailed(page: Page, to: string, what: RegExp): Promise<string> {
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

export const menu = (page: Page) => page.getByRole('navigation', { name: 'Main menu' })
export { main }

/** The first invoice of somebody, by the button of the empty list that they come to when they have signed in; the amount is typed as the page writes one. */
export async function firstInvoice(page: Page, customer: string, amount = '1,250.50'): Promise<void> {
  await expect(page).toHaveURL(/\/app\/invoices$/)
  await expect(main(page)).toContainText('Records show up here once they are made.')
  await main(page).getByRole('link', { name: 'New invoice' }).last().click()
  await fill([field(page, 'Customer'), customer], [field(page, 'Amount'), amount])
  await field(page, 'Date').fill('2026-01-15')
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: customer })).toBeVisible()
}

/** The owner's first way in: by the code of the inbox, which lets them choose a password. */
export async function firstSignIn(page: Page): Promise<void> {
  await page.goto('/forgot')
  await expect(page).toHaveTitle(/Shop/)
  await fill([page.getByLabel('Email'), owner])
  await page.getByRole('button', { name: 'Send the code' }).click()
  await reset(page, await mailed(page, owner, /\b\d{8}\b/), PASSWORD)
  await expect(page.getByLabel('Email')).toHaveValue(owner)
  await signIn(page, owner)
}

/** The owner's first choice: the app opens on the invoices, which nobody may use yet, and she picks "Each their own", reads it and puts it in force. */
export async function chooseFirst(page: Page): Promise<void> {
  await expect(heading(page, 'Invoices are not open yet', 2)).toBeVisible()
  await main(page).getByRole('link', { name: 'Choose who may use them' }).click()
  await choice(page, 'Each their own').click()
  await readIt(page)
  await putInForce(page)
  await main(page).getByRole('link', { name: 'Go to Invoices' }).click()
}

/** The owner invites somebody on the page, and gives the link in the mail. */
export async function inviteByPage(page: Page, email: string): Promise<string> {
  await page.goto('/app/invitations/new')
  await fill([field(page, 'Email'), email])
  await send(page, 'Send the invitation')
  await expect(toast(page)).toContainText(`${email} is invited. The mail is on its way.`)
  return mailed(page, email, /http:\/\/localhost:\d+\/invitation\?\S+/)
}

/** Somebody whom the owner invited comes in, in a browser of their own. */
export async function comeIn(page: Page, link: string, email: string): Promise<void> {
  await page.goto(link)
  await accept(page, PASSWORD)
  await signIn(page, email)
}

export const toast = (page: Page) => page.locator('[data-sonner-toast][data-front="true"]')

/** What a message lies over: the texts and the controls of the page that are where it is, and not under the bar at the foot. */
export const underToast = (page: Page) =>
  page.evaluate(() => {
    const said = document.querySelector('[data-sonner-toast][data-front="true"]')?.getBoundingClientRect()
    if (said === undefined) return ['no message']
    const bar = document.querySelector('[data-over="true"]')
    return [...document.querySelectorAll('main :is(h1, h2, p, dt, dd, a, button, input, textarea), [role="menuitem"], [data-mobile] :is(a, button)')].flatMap((one) => {
      const { left, right, top, bottom, width } = one.getBoundingClientRect()
      const meets = width > 0 && left < said.right && right > said.left && top < said.bottom && bottom > said.top
      const floor = bar?.getBoundingClientRect().top ?? window.innerHeight
      const isUnderBar = bar !== null && !bar.contains(one) && bottom > floor // (what goes by under the bar is under it, and not under the message)
      if (!meets || isUnderBar) return []
      const over = document.elementsFromPoint((Math.max(left, said.left) + Math.min(right, said.right)) / 2, (Math.max(top, said.top) + Math.min(bottom, said.bottom)) / 2)
      const [at, mine] = [over.findIndex((e) => e.closest('[data-sonner-toast]') !== null), over.findIndex((e) => one.contains(e))]
      return at >= 0 && (mine < 0 || at < mine) ? [one.textContent.trim().slice(0, 40)] : []
    })
  })

interface Rule {
  readonly id: string
  readonly version: number
  readonly active_version_id: string
}

/** The rule of the invoice, and a version of it that lets people approve what is theirs and not over a hundred: a program saves it with the sign-in of the owner. */
export async function smallOnes(page: Page): Promise<{ readonly rule: string; readonly version: string }> {
  const [rule] = (await call(page, 'GET', '/decisions?resource=invoice')).body['items'] as Rule[]
  if (rule === undefined) throw new Error('the invoice has no rule')
  const { table } = (await call(page, 'GET', `/decision_versions/${rule.active_version_id}`)).body as { table: { rows: { key: string; when: { all: object[] } }[] } }
  const kept = table.rows.map((row) => (row.key === 'only-an-owner' ? { ...row, when: { all: [...row.when.all, { field: 'amount', gt: 100 }] } } : row))
  const small = { key: 'small-ones', then: { effect: 'allow' }, when: { all: [{ field: '$request.action', eq: 'approve' }, { field: 'amount', lte: 100 }, { field: 'created_by', eq: { ref: '$actor.id' } }] } }
  const rows = [...kept, small]
  const made = await call(page, 'POST', '/decision_versions', { decision_id: rule.id, table: { ...table, rows }, reason: 'Bob approves what is not over a hundred' })
  expect(made.status).toBe(201)
  return { rule: rule.id, version: String(made.body['id']) }
}

/** What the client of an AI may ask for, including the optional try of a rule. */
export const DRAFTS =
  'decisions:list decisions:read decisions:create decisions:evaluate decision_versions:list decision_versions:read decision_versions:create flows:list flows:read flows:create flow_versions:list flow_versions:read flow_versions:create offline_access'

/** The address that an AI on this machine opens in the browser of the person. */
export function asks(client: string): string {
  const challenge = createHash('sha256').update(randomUUID()).digest('base64url')
  return `/authorize?${new URLSearchParams({ response_type: 'code', client_id: client, redirect_uri: 'http://localhost:51234/callback', state: 's', code_challenge: challenge, code_challenge_method: 'S256' }).toString()}`
}
