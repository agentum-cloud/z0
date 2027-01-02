// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the browser tests of the rules and the approvals share: the people of examples/erp/web_test.go, what they do through the API as programs of theirs
// do, and the screens.
import type { Browser, Locator, Page } from '@playwright/test'
import { type Screen, choose, expect, leave, test } from './page'
import { password } from './people'

/** Every person of that app has this one. */
const PASSWORD = 'correct horse battery staple'
/** owner and bob are its owners, and owner is of its staff too; kim, lee and sam are of its staff, and sam wrote the quotes; eve shops there. */
export type Who = 'owner' | 'bob' | 'kim' | 'lee' | 'sam' | 'eve'
type Json = Readonly<Record<string, unknown>>

const mailOf = (who: Who) => `${who}@example.com`

/** Signs in, whoever was signed in before, and opens `path` of the app. */
export async function open(page: Page, who: Who, path: string): Promise<void> {
  await leave(page)
  await page.context().clearCookies()
  await page.goto(`/app${path}`)
  await password(page, { id: '', email: mailOf(who) }, PASSWORD)
  await expect(page.getByRole('main')).toBeVisible()
  await settled(page)
}

/** Nothing on the page is on its way any more. */
export const settled = (page: Page) => expect(page.getByText('Loading')).toHaveCount(0)
export const title = (page: Page, name: string | RegExp) => expect(page.getByRole('heading', { level: 1, name, exact: true })).toBeVisible()

const tokens = new Map<Who, string>()

/** Asks the API as somebody, with a login of their own. */
export async function call(page: Page, who: Who, method: string, path: string, data?: object, headers: Readonly<Record<string, string>> = {}): Promise<Json> {
  let token = tokens.get(who)
  if (token === undefined) {
    const login = await page.request.post('/auth/login', { data: { email: mailOf(who), password: PASSWORD } })
    expect(login.status(), await login.text()).toBe(200)
    token = String(((await login.json()) as Json)['access_token'])
    tokens.set(who, token)
  }
  const answer = await page.request.fetch(path, { method, headers: { Accept: 'application/json', Authorization: `Bearer ${token}`, ...headers }, ...(data === undefined ? {} : { data }) })
  const text = await answer.text()
  expect(answer.status(), `${method} ${path}: ${text}`).toBeLessThan(300)
  return (text === '' ? {} : JSON.parse(text)) as Json
}

/** The first record of a list. */
async function first(page: Page, who: Who, path: string): Promise<Json> {
  const [found] = (await call(page, who, 'GET', path))['items'] as readonly Json[]
  if (found === undefined) throw new Error(`nothing in ${path}`)
  return found
}

export const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name, exact: true })
export const toast = (page: Page, text: string) => page.getByRole('listitem').filter({ hasText: text })
/** What is different, row by row, on the page or in the question over it. */
export const change = (of: Page | Locator) => of.locator('dl[aria-label="What changes"]').last()

/** A page of somebody else, on a phone of their own. */
export async function phoneOf(browser: Browser): Promise<Page> {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, ignoreHTTPSErrors: true, locale: 'en-GB', timezoneId: 'UTC', reducedMotion: 'reduce', baseURL: test.info().project.use.baseURL ?? '' })
  return context.newPage()
}

/** Presses the yes of the question on screen, once it takes one. */
export async function yes(page: Page, name: string): Promise<void> {
  const question = page.getByRole('alertdialog')
  await expect(question.locator('[aria-disabled="true"]')).toHaveCount(0)
  await question.getByRole('button', { name, exact: true }).click()
  await expect(question).toHaveCount(0)
}

/** Asks for the approval of others where the page offers it, with why, or without a word. */
export async function askOthers(page: Page, why = ''): Promise<void> {
  await button(page, /^Ask for approval/).click()
  const asking = page.getByRole('dialog', { name: 'Ask for approval' })
  if (why !== '') await asking.getByLabel('Why you ask').fill(why)
  await expect(asking.getByRole('button', { name: 'Ask for approval' })).not.toHaveAttribute('aria-disabled', 'true') // (it waits until what would change is before whoever asks)
  await asking.getByRole('button', { name: 'Ask for approval' }).click()
}

/** The owner asks on the page of the version, and bob, on his phone, finds the request, reads what would change and why it is asked, and approves it. */
export async function askAndApprove(owner: Page, bob: Page, name: string, reads: readonly RegExp[]): Promise<void> {
  await askOthers(owner, 'To be told here')
  await expect(owner.getByText(/It waits for approval, until/)).toBeVisible()
  await expect(owner.locator('[data-home]')).toBeFocused() // (the button is gone, and whoever uses the keyboard goes on from here)
  await expect(button(owner, /^(Put in force|Go back to this)…$/)).toHaveCount(0)

  await bob.goto('/app/approval_requests')
  await bob.getByRole('list', { name: 'Waiting for you' }).getByRole('link', { name: `Put “${name}” in force?` }).first().click()
  await title(bob, `Put “${name}” in force?`)
  await expect(bob.getByText(/^Asked by owner@example\.com/)).toBeVisible()
  await settled(bob)
  for (const words of reads) await expect(change(bob)).toContainText(words)
  await expect(bob.getByText('“To be told here”')).toBeVisible()
  const approve = button(bob, 'Approve')
  await expect.poll(async () => ((await approve.boundingBox())?.y ?? 0) > 700, { message: 'the yes is at the foot of the phone' }).toBe(true)
  await approve.click()
  await expect(bob.getByText('You approved it.')).toBeVisible()
  await expect(button(bob, 'Approve')).toHaveCount(0)
  await expect(bob.locator('[data-home]')).toBeFocused()
}

export interface Version {
  readonly rule: string
  readonly id: string
  /** The pages of both. */
  readonly rulePath: string
  readonly path: string
}

/** The owner saves a new version of the rule of a resource: the one in force with `was` replaced by `will` in its text, or with one row more or less. */
export async function newVersion(page: Page, resource: string, by: { readonly was: string; readonly will: string } | { readonly row: object } | { readonly without: string }, reason: string): Promise<Version> {
  const rule = await first(page, 'owner', `/decisions?resource=${resource}`)
  const { table } = await call(page, 'owner', 'GET', `/decision_versions/${String(rule['active_version_id'])}`)
  const rows = (table as Json)['rows'] as readonly Json[]
  const next = 'row' in by ? { ...(table as Json), rows: [...rows, by.row] } : 'without' in by ? { ...(table as Json), rows: rows.filter(({ key }) => key !== by.without) } : (JSON.parse(JSON.stringify(table).replaceAll(by.was, by.will)) as object)
  const made = await call(page, 'owner', 'POST', '/decision_versions', { decision_id: rule['id'], table: next, reason })
  const [of, id] = [String(rule['id']), String(made['id'])]
  return { rule: of, id, rulePath: `/decisions/${of}`, path: `/decision_versions/${id}` }
}

/** A row that changes nothing anybody does: no program signs in here. (One that names an id nobody has could be approved by nobody.) */
const NOBODY = { row: { key: 'auditors-read', when: { all: [{ field: '$request.action', in: ['get', 'list'] }, { field: '$request.kind', eq: 'service' }] }, then: { effect: 'allow' } } }

const in_a_day = () => new Date(Date.now() + 86_400_000).toISOString()

/** Asks for the approval of a change, as the page does, and gives the path of the request. */
export async function ask(page: Page, who: Who, operation: string, record: string, input: object = {}): Promise<string> {
  const made = await call(page, who, 'POST', '/approval_requests', { operation, record_id: record, input, expires_at: in_a_day() })
  return `/approval_requests/${String(made['id'])}`
}
const askFor = (page: Page, version: Version) => ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id })
export const vote = (page: Page, who: Who, request: string, verdict: 'approve' | 'reject') => call(page, who, 'POST', '/approvals', { approval_request_id: request.replace(/^.*\//, ''), verdict })

/** A new quote of a discount that waits for others, which sam writes: each test has its own, for what one does to a quote another would find done. */
export async function quoteOf(page: Page, discount: number): Promise<string> {
  const [customer, product] = [await first(page, 'sam', '/customers'), await first(page, 'sam', '/products')]
  const quote = await call(page, 'sam', 'POST', '/quotes', { customer_id: customer['id'], subject: discount > 20 ? 'Forty tables for the hotel' : 'Two tables for the hall', discount_pct: discount })
  const path = `/quotes/${String(quote['id'])}`
  await call(page, 'sam', 'POST', '/quote_lines', { quote_id: quote['id'], product_id: product['id'], qty: 2 })
  const { version } = await call(page, 'sam', 'GET', path) // (the line has moved it)
  await call(page, 'sam', 'POST', `${path}/submit`, undefined, { 'If-Match': `"${String(version)}"` })
  return String(quote['id'])
}

/** The rule whose versions the screens are of. The way of two people has another, which it changes. */
const RULE = 'product'

/** Each screen of the rules and the approvals, opened anew with what it needs made for it. */
export const SCREENS: readonly Screen[] = [
  {
    name: 'the rules',
    // (each link of the list is as the others)
    part: 'main li:first-child',
    show: async (page) => {
      await open(page, 'owner', '/decisions')
      await expect(page.getByRole('list', { name: 'Who may do what' })).toBeVisible()
    },
  },
  {
    name: 'a rule',
    part: 'main',
    show: async (page) => {
      const { rulePath } = await newVersion(page, RULE, NOBODY, 'The auditors read the products')
      await open(page, 'owner', rulePath)
      await expect(page.getByRole('table', { name: 'The lines' })).toBeVisible()
    },
  },
  {
    name: 'a version that needs the approval of others',
    part: 'main',
    show: async (page) => {
      await open(page, 'owner', (await newVersion(page, RULE, NOBODY, 'The auditors read the products')).path)
      await expect(page.getByRole('button', { name: 'Ask for approval' })).toBeVisible()
    },
  },
  {
    name: 'a version whose approval was asked for',
    part: 'main',
    show: async (page) => {
      const version = await newVersion(page, RULE, NOBODY, 'The auditors read the products')
      await askFor(page, version)
      await open(page, 'owner', version.path)
      await expect(page.getByRole('link', { name: 'Open the request' })).toBeVisible()
    },
  },
  {
    name: 'a version that others have approved',
    part: 'main',
    show: async (page) => {
      await showApproved(page)
    },
  },
  {
    name: 'the question before a version is put in force, open',
    show: async (page) => {
      await showApproved(page)
      await page.route('**/app/api/decisions/*/activate', (route) => route.abort()) // (the yes is pressed too, and what the others were asked would be of a rule that has changed)
      await page.getByRole('button', { name: 'Put in force…' }).click()
      await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
      await expect(page.getByRole('alertdialog').getByText('Auditors read', { exact: true })).toBeVisible()
    },
  },
  {
    name: 'the approvals',
    part: 'main li:first-child',
    show: async (page) => {
      const version = await newVersion(page, RULE, NOBODY, 'The auditors read the products')
      await askFor(page, version)
      await ask(page, 'bob', 'activate_decision', version.rule, { active_version_id: version.id })
      await vote(page, 'bob', await askFor(page, version), 'reject')
      await open(page, 'bob', '/approval_requests')
      await expect(page.getByRole('list', { name: 'Waiting for you' }).getByRole('link').first()).toBeVisible()
    },
  },
  {
    name: 'a request to put a version in force',
    part: 'main',
    show: async (page) => {
      await open(page, 'bob', await askFor(page, await newVersion(page, RULE, NOBODY, 'The auditors read the products')))
      await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible()
      await expect(page.getByText('Auditors read', { exact: true })).toBeVisible()
      await expect(page.getByRole('button', { name: 'Approve' })).toHaveAttribute('aria-disabled', 'false')
    },
  },
  {
    name: 'a request that names somebody whose name is not found',
    part: 'main',
    show: async (page) => {
      await open(page, 'bob', await askFor(page, await newVersion(page, RULE, { row: { key: 'one-customer', when: { all: [{ field: '$request.action', eq: 'get' }, { field: '$actor.id', eq: '1a2b3c4d-0000-4000-8000-000000000000' }] }, then: { effect: 'allow' } } }, 'For one customer')))
      await expect(page.getByText(/^One of these has a name that cannot be found/)).toBeVisible()
      await expect(page.getByRole('button', { name: 'Approve' })).toHaveAttribute('aria-disabled', 'false')
    },
  },
  {
    name: 'a request for a change that reads alike',
    part: 'main',
    show: async (page) => {
      await open(page, 'bob', await askAlike(page))
      await expect(page.getByText('when.all[1].gt')).toBeVisible()
      await expect(page.getByRole('button', { name: 'Approve' })).toHaveAttribute('aria-disabled', 'false') // (all that is said before the yes has come)
    },
  },
  {
    name: 'the question why a request is rejected, open',
    show: async (page) => {
      await open(page, 'bob', await askFor(page, await newVersion(page, RULE, NOBODY, 'The auditors read the products')))
      await page.getByRole('button', { name: 'Reject…' }).click()
      await expect(page.locator('[role="dialog"] [aria-disabled="true"]')).toHaveCount(0)
    },
  },
  {
    name: 'a request of one’s own',
    part: 'main',
    show: async (page) => {
      await open(page, 'owner', await askFor(page, await newVersion(page, RULE, NOBODY, 'The auditors read the products')))
      await expect(page.getByRole('button', { name: 'Take the request back…' })).toBeVisible()
    },
  },
  {
    name: 'a record with an action that needs the approval of others',
    part: 'main',
    show: async (page) => {
      await open(page, 'kim', `/quotes/${await quoteOf(page, 25)}`)
      await expect(page.getByText('“Approve” needs the approval of others first')).toBeVisible()
    },
  },
  {
    name: 'a request about a record',
    part: 'main',
    show: async (page) => {
      await open(page, 'lee', await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25)))
      await expect(page.getByText('It sets “Status” to “Approved”.')).toBeVisible()
      await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible()
    },
  },
  {
    name: 'a refusal that leads to its rule, open',
    show: async (page, watch) => {
      watch.forgive(/403/)
      await showRefused(page)
    },
  },
]

/** The path of a new contract of sam's: each look has its own, for "Submit" takes its other actions away. */
async function contractOf(page: Page): Promise<string> {
  const customer = await first(page, 'sam', '/customers')
  const { id } = await call(page, 'sam', 'POST', '/contracts', { customer_id: customer['id'], subject: 'Tables for the year', value: '12000.00', ends_at: '2027-12-01T00:00:00Z' })
  return `/contracts/${String(id)}`
}

/** The screens on which the application has said what stands where. */
export const DECLARED: readonly Screen[] = [
  {
    name: 'a menu with every group open',
    part: 'nav [data-sidebar="menu-sub"]', // (each group is as the last)
    show: async (page) => {
      await open(page, 'sam', '/approval_requests')
      const groups = page.getByRole('navigation', { name: 'Main menu' }).getByRole('button', { expanded: false })
      await expect(groups.first()).toBeVisible() // (a count waits for nothing, and before the menu is drawn there is none)
      for (let left = await groups.count(); left > 0; left--) await groups.first().click()
      await expect(groups).toHaveCount(0)
    },
  },
  {
    name: 'a list with the columns that were said',
    part: 'main',
    show: async (page) => {
      await contractOf(page)
      await open(page, 'sam', '/contracts?status_in=draft') // (one that another test has submitted offers less)
      await expect(page.getByRole('link', { name: 'Tables for the year' }).first()).toBeVisible()
      await settled(page)
    },
  },
  {
    name: 'a record in groups',
    part: 'main',
    show: async (page) => {
      await open(page, 'sam', await contractOf(page))
      await expect(page.getByRole('heading', { name: 'Agreement' })).toBeVisible()
    },
  },
  {
    name: 'a form in groups',
    part: 'main',
    show: async (page) => {
      await open(page, 'sam', '/leads/new')
      await expect(page.getByRole('heading', { name: 'What they told us' })).toBeVisible()
      await expect(page.getByRole('heading', { name: 'Follow-up' })).toHaveCount(0) // (nothing of it is asked of a new one)
    },
  },
]

/** A version whose words are those of the one in force, for a comparison is written the other way round, and the request to put it in force. */
export async function askAlike(page: Page): Promise<string> {
  const version = await newVersion(page, 'quote', { was: '{"field":"discount_pct","gt":10}', will: '{"not":{"field":"discount_pct","lte":10}}' }, 'The same, written in another way')
  return askFor(page, version)
}

/** The version that bob has approved, with the button that puts it in force. */
async function showApproved(page: Page): Promise<void> {
  const version = await newVersion(page, RULE, NOBODY, 'The auditors read the products')
  await vote(page, 'bob', await askFor(page, version), 'approve')
  await open(page, 'owner', version.path)
  await expect(page.getByRole('button', { name: 'Put in force…' })).toBeVisible()
}

/** The owner is refused by a row of the rule of the products, as it is when the rule was changed after the page was read. */
export async function showRefused(page: Page): Promise<void> {
  await open(page, 'owner', (await newVersion(page, RULE, NOBODY, 'The auditors read the products')).path)
  await page.route('**/app/api/decision_versions/*', (route) => (route.request().method() === 'DELETE' ? route.fulfill({ status: 403, contentType: 'application/problem+json', body: '{"status":403,"title":"Forbidden","code":"forbidden","decision":"product","row":"staff-writes"}' }) : route.continue()))
  await choose(page, 'Delete…')
  const question = page.getByRole('alertdialog')
  await expect(question.locator('[aria-disabled="true"]')).toHaveCount(0)
  await question.getByRole('button', { name: /^Delete/ }).click()
  await expect(page.getByRole('link', { name: 'Read the rule' })).toBeVisible()
}
