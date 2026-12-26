// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the rules and the approvals, and of what the application says in Go of its menu, its lists and its records, for a person to look at: `sh scripts/pictures.sh <folder> erp`. They are no test: nothing compares them.
import type { Page } from '@playwright/test'
import { DECLARED, SCREENS, ask, call, newVersion, open, quoteOf, vote } from './erp'
import { type Screen, expect } from './page'
import { takeAll } from './take'

const screen = (name: string): Screen['show'] => {
  const found = [...SCREENS, ...DECLARED].find((one) => one.name === name)
  if (found === undefined) throw new Error(`no screen is called ${name}`)
  return found.show
}

/** Another owner is asked to let small discounts through without a vote. */
const smallDiscounts = (page: Page) => newVersion(page, 'quote', { was: '10}', will: '15}' }, 'Allow small discounts without a vote')
const asked = async (page: Page) => {
  const version = await smallDiscounts(page)
  return { version, request: await ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id }) }
}

/** The rule of a resource as the application ships it. */
async function ruleOf(page: Page, resource: string): Promise<void> {
  const { items } = await call(page, 'owner', 'GET', `/decisions?resource=${resource}`)
  await open(page, 'owner', `/decisions/${String((items as readonly { id: string }[])[0]?.id)}`)
  await expect(page.getByRole('heading', { name: 'Allowed when' })).toBeVisible()
}

/** Something in the lists: contracts, bills and leads of a company that has been at work, made once whatever browser comes first. */
async function atWork(page: Page): Promise<void> {
  const make = async (path: string, data: object) => String((await call(page, 'sam', 'POST', path, data))['id'])
  const made = async () => ((await call(page, 'sam', 'GET', '/products?sku=P-9'))['items'] as readonly unknown[]).length > 0
  if (await made()) return
  const first = await make('/customers', { code: 'C-101', name: 'Khách sạn Hoa Sen', email: 'mua@hoasen.example', tier: 'vip', payment_terms: 45 }).catch(() => undefined)
  if (first === undefined) return expect.poll(made, { timeout: 30_000 }).toBe(true) // another browser is making them
  const second = await make('/customers', { code: 'C-102', name: 'Nguyễn & Sons Furniture', tier: 'gold' })
  const contracts: readonly (readonly [string, string, string, string, boolean])[] = [
    ['Tables and chairs for the new wing', first, '184000.00', '2027-12-01T00:00:00Z', false],
    ['Maintenance of the lobby furniture', first, '12500.00', '2027-03-31T00:00:00Z', true],
    ['Reseller agreement for the north', second, '60000.00', '2028-06-30T00:00:00Z', true],
  ]
  for (const [subject, customer_id, value, ends_at, non_standard] of contracts) await make('/contracts', { subject, customer_id, value, ends_at, non_standard })
  for (const [name, company_size, budget_k] of [['Trần Minh Anh', 40, 25], ['Olga Petrova', 320, 90], ['Lê Quốc Bảo', 8, 5]] as const) await make('/leads', { name, email: `${name.split(' ')[0]?.normalize('NFD').replace(/\P{ASCII}/gu, '').toLowerCase() ?? ''}@example.com`, company_size, budget_k })
  for (const [subject, customer_id, customer_tier] of [['Two chairs arrived broken', first, 'vip'], ['Invoice for August is missing', second, 'gold']] as const) await make('/tickets', { subject, customer_id, customer_tier })
  for (const [customer_id, due_at] of [[first, '2027-01-31T00:00:00Z'], [second, '2027-02-14T00:00:00Z']] as const) await make('/invoices', { customer_id, due_at })
  for (const [sku, name, on_hand] of [['P-7', 'Walnut chair', 140], ['P-8', 'Lobby sofa, three seats', 12]] as const) {
    const product_id = await make('/products', { sku, name, price: '320.00' })
    await make('/stock_levels', { product_id, reorder_point: 20, reorder_qty: 50 })
    await make('/stock_moves', { product_id, qty: on_hand })
  }
  const ends_at = new Date(Date.now() + 30 * 86_400_000).toISOString()
  for (const team of ['finance', 'warehouse']) await make('/access_requests', { team, user_id: (await call(page, 'sam', 'GET', `/customers/${first}`))['created_by'], ends_at, reason: 'The year-end close' })
  await make('/products', { sku: 'P-9', name: 'Reading lamp', price: '85.00' })
}

/** A page of sam's, once there is something on it. */
const at = (path: string) => async (page: Page) => {
  await atWork(page)
  await open(page, 'sam', path)
}
/** The page of the first record of a list, or its form. */
const recordOf = (list: string, edit = '') => async (page: Page) => {
  await atWork(page)
  const { items } = await call(page, 'sam', 'GET', list)
  await open(page, 'sam', `${list.split('?', 1)[0] ?? ''}/${String((items as readonly { id: string }[])[0]?.id)}${edit}`)
}
/** The menu: beside the page on a desk, in its sheet on a phone. */
const inMenu = (path: string, presses: readonly string[] = []) => async (page: Page) => {
  await atWork(page)
  await open(page, 'sam', path)
  if ((page.viewportSize()?.width ?? 0) <= 768) await page.getByRole('main').getByRole('button', { name: 'Open or close the menu' }).click()
  for (const name of presses) await page.getByRole('navigation', { name: 'Main menu' }).getByRole('button', { name, exact: true }).click()
}

const PICTURES: Readonly<Record<string, Screen['show']>> = {
  'declared-menu': inMenu('/contracts'),
  'declared-menu-closed': inMenu('/contracts', ['Sell']),
  'declared-menu-money': inMenu('/invoices'),
  'declared-menu-two-open': inMenu('/products', ['Money', 'System']),
  'declared-folded': async (page) => {
    await at('/contracts')(page)
    if ((page.viewportSize()?.width ?? 0) > 768) await page.getByRole('main').getByRole('button', { name: 'Open or close the menu' }).click()
  },
  'declared-list-contracts': at('/contracts'),
  'declared-list-customers': at('/customers'),
  'declared-list-leads': at('/leads'),
  'declared-list-tickets': at('/tickets'),
  'declared-list-invoices': at('/invoices'),
  'declared-list-stock': at('/stock_levels'),
  'declared-list-vendor-bills': at('/vendor_bills'),
  'declared-list-access': async (page, watch) => {
    watch.forgive(/403/) // (the staff may not list the users, whose names the list asks for)
    await at('/access_requests')(page)
  },
  'declared-hidden-lines': async (page) => {
    await open(page, 'sam', `/quotes/${await quoteOf(page, 5)}`)
    await page.getByRole('main').getByRole('link', { name: 'Quote lines' }).click()
    await expect(page.getByRole('link', { name: 'Oak table' }).first()).toBeVisible()
  },
  'declared-columns': async (page) => {
    await at('/contracts')(page)
    const columns = page.getByRole('button', { name: 'Columns' })
    if (!(await columns.isVisible())) return
    await columns.click()
    await page.getByRole('menuitemcheckbox', { name: 'Renewal' }).click()
  },
  'declared-record-contract': recordOf('/contracts?limit=1'),
  'declared-record-lead': recordOf('/leads?limit=1'),
  'declared-record-ticket': recordOf('/tickets?limit=1'),
  'declared-form-contract': at('/contracts/new'),
  'declared-form-lead': at('/leads/new'),
  'declared-form-edit': recordOf('/contracts?limit=1', '/edit'),
  'declared-form-employee': at('/employees/new'),
  'declared-form-fault': async (page) => {
    await at('/contracts/new')(page)
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(page.getByRole('region', { name: 'Term' })).toContainText('Fill this in.')
  },
  'declared-form-sheet-of-lines': at('/vendor_bill_lines/new'),
  approvals: screen('the approvals'), // (first: each of the others leaves a request there)
  rules: async (page) => {
    await open(page, 'owner', '/decisions')
    await expect(page.getByRole('list', { name: 'Who may do what' })).toBeVisible()
  },
  rule: async (page) => {
    await open(page, 'owner', (await smallDiscounts(page)).rulePath)
    await expect(page.getByRole('heading', { name: 'Allowed when' })).toBeVisible()
  },
  'rule-version': async (page) => {
    await open(page, 'owner', (await smallDiscounts(page)).path)
    await expect(page.getByRole('button', { name: /^Ask for approval/ })).toBeVisible()
  },
  'rule-version-asked': async (page) => {
    await open(page, 'owner', (await asked(page)).version.path)
    await expect(page.getByRole('link', { name: 'Open the request' })).toBeVisible()
  },
  'rule-version-approved': async (page) => {
    const { version, request } = await asked(page)
    await vote(page, 'bob', request, 'approve')
    await open(page, 'owner', version.path)
    await expect(page.getByRole('button', { name: 'Put in force…' })).toBeVisible()
  },
  'rule-put-in-force': async (page) => {
    const { version, request } = await asked(page)
    await vote(page, 'bob', request, 'approve')
    await open(page, 'owner', version.path)
    await page.getByRole('button', { name: 'Put in force…' }).click()
    await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
  },
  'approval-rule': async (page) => {
    await open(page, 'bob', (await asked(page)).request)
    await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible()
  },
  'approval-exact': async (page) => {
    await open(page, 'bob', (await asked(page)).request)
    await page.getByRole('button', { name: /^Exactly/ }).first().click()
  },
  'approval-alike': screen('a request for a change that reads alike'),
  'approval-new-line': async (page, watch) => {
    await screen('a request to put a version in force')(page, watch)
    await page.getByRole('button', { name: 'Exactly as it is written' }).click()
  },
  'approval-values': async (page) => {
    await open(page, 'lee', await ask(page, 'kim', 'patch_quote', await quoteOf(page, 25), { discount_pct: 20, subject: 'Thirty tables for the hotel' }))
    await page.getByRole('button', { name: /^Exactly/ }).click()
  },
  'approval-amount': async (page) => {
    const customers = (await call(page, 'sam', 'GET', '/customers?limit=1'))['items'] as readonly { id: string }[]
    const { id } = await call(page, 'sam', 'POST', '/contracts', { customer_id: customers[0]?.id, subject: 'Tables for the new wing', value: '125000.00', ends_at: '2027-12-01T00:00:00Z' })
    await open(page, 'lee', await ask(page, 'kim', 'patch_contract', String(id), { value: '1250000.00' }))
    await page.getByRole('button', { name: /^Exactly/ }).click()
  },
  'approval-record': async (page) => {
    await open(page, 'lee', await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25)))
    await expect(page.getByText('It sets “Status” to “Approved”.')).toBeVisible()
  },
  'approval-unseen': screen('a request that names somebody who may not be seen'),
  'rule-vendor-bill': (page) => ruleOf(page, 'vendor_bill'),
  'rule-payment-run': (page) => ruleOf(page, 'payment_run'),
  'rule-outbound-message': (page) => ruleOf(page, 'outbound_message'),
  'approval-reject': screen('the question why a request is rejected, open'),
  'approval-own': screen('a request of one’s own'),
  'approval-author': async (page) => {
    await open(page, 'sam', await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25)))
    await expect(page.getByText(/^You made or changed this quote/)).toBeVisible()
  },
  'record-waits': async (page) => {
    await open(page, 'kim', `/quotes/${await quoteOf(page, 15)}`)
    await expect(page.getByRole('button', { name: /^Ask for approval/ })).toBeVisible()
  },
  refused: screen('a refusal that leads to its rule, open'),
  menu: async (page) => {
    await open(page, 'owner', '/approval_requests')
    if ((page.viewportSize()?.width ?? 0) <= 768) await page.getByRole('main').getByRole('button', { name: 'Open or close the menu' }).click()
    await page.getByRole('link', { name: 'Flow runs' }).scrollIntoViewIfNeeded()
  },
}

takeAll(PICTURES)
