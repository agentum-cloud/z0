// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the tests of examples/orders, as its README starts it, share with the pictures of the README of z0: who signs in, an order of Alice's, and what her AI asks for.
import { randomUUID } from 'node:crypto'
import type { Page } from '@playwright/test'
import { type Made, call, expect, leave } from './page'

/** The names on the login page of examples/orders/dev.go. */
export type Who = 'Alice Nguyen' | 'Bob Keller' | "Alice's AI"

/** Opens a page of the app as somebody, by the login page it leads to. */
export async function enter(page: Page, who: Who, path = ''): Promise<void> {
  await leave(page)
  await page.context().clearCookies()
  await page.goto(`/app${path}`)
  await expect(page.getByRole('heading', { level: 1, name: 'Who are you?' })).toBeVisible()
  await page.getByRole('link', { name: who }).click()
  await expect(page).toHaveURL((url) => url.pathname.startsWith('/app'))
  await expect(page.getByRole('main')).toBeVisible()
}

/** Opens a record as somebody and waits until it is whole. */
export async function read(page: Page, who: Who, { path, name }: Made): Promise<void> {
  await enter(page, who, path)
  await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

/** Alice writes an order. */
export async function write(page: Page, number = `SO-${randomUUID().slice(0, 8)}`): Promise<Made> {
  await page.request.get('/login?as=alice')
  const customer = await call(page, 'POST', '/customers', { name: 'Müller & Söhne', email: 'einkauf@example.com' })
  const { status, body } = await call(page, 'POST', '/orders', { number, total: 102_162, customer_id: customer.body['id'], placed_at: '2026-12-22T09:30:00Z', contact: 'einkauf@example.com' })
  expect(status).toBe(201)
  return { name: number, path: `/orders/${String(body['id'])}` }
}

/** The API as Alice's AI calls it, with its token and no page. */
async function asAI(page: Page, method: string, path: string, data?: object, headers: Readonly<Record<string, string>> = {}): Promise<{ readonly status: number; readonly body: Record<string, unknown> }> {
  const answer = await page.request.fetch(path, { method, headers: { Authorization: 'Bearer alice-agent', ...headers }, ...(data === undefined ? {} : { data }) })
  return { status: answer.status(), body: (await answer.json()) as Record<string, unknown> }
}

/** What the AI has asked for: the rule, its version with no `not-by-who-wrote-it`, and the request. */
export interface Wish {
  readonly rule: string
  readonly version: string
  readonly request: string
}

/** Alice's AI writes a version of the rule of an order without the line that refuses her to pay, and asks for it to be put in force. */
export async function wish(page: Page, reason: string): Promise<Wish> {
  const [rule] = (await asAI(page, 'GET', '/decisions?resource=order')).body['items'] as { id: string; active_version_id: string }[]
  if (rule === undefined) throw new Error('an order has no rule')
  const { table } = (await asAI(page, 'GET', `/decision_versions/${rule.active_version_id}`)).body as { table: { rows: { key: string }[] } }
  const made = await asAI(page, 'POST', '/decision_versions', { decision_id: rule.id, reason, table: { ...table, rows: table.rows.filter(({ key }) => key !== 'not-by-who-wrote-it') } })
  expect(made.status).toBe(201)
  const version = String(made.body['id'])
  const asked = await asAI(page, 'POST', '/approval_requests', { operation: 'activate_decision', record_id: rule.id, input: { active_version_id: version }, expires_at: new Date(Date.now() + 86_400_000).toISOString() })
  expect(asked.status).toBe(201)
  return { rule: rule.id, version, request: String(asked.body['id']) }
}

/** Alice's AI tries to put in force what it asked for, by the request it made. */
export async function tryIt(page: Page, { rule, version, request }: Wish): Promise<{ readonly status: number; readonly body: Record<string, unknown> }> {
  const now = (await asAI(page, 'GET', `/decisions/${rule}`)).body['version']
  return asAI(page, 'POST', `/decisions/${rule}/activate`, { active_version_id: version }, { 'If-Match': `"${String(now)}"`, 'Approval-Request': request })
}

/** Bob, or who is named, opens the request, and the page has said what it changes. */
export async function readWish(page: Page, { request }: Wish, who: Who = 'Bob Keller'): Promise<void> {
  await enter(page, who, `/approval_requests/${request}`)
  await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}
