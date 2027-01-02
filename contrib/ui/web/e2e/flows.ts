// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the browser tests of the flows, their runs and the settings share: runs of examples/erp that stop, each made anew by the people whose records they are
// about, and the screens. Why each stops is in examples/erp/web_test.go (flowsThatStop).
import type { Page } from '@playwright/test'
import { type Who, ask, call, open, settled } from './erp'
import { type Screen, expect } from './page'

type Json = Readonly<Record<string, unknown>>
const itemsOf = async (page: Page, who: Who, path: string) => (await call(page, who, 'GET', path))['items'] as readonly Json[]

const etag = (of: Json) => ({ 'If-Match': `"${String(of['version'])}"` })
async function act(page: Page, who: Who, path: string, action: string, body: object = {}): Promise<Json> {
  return call(page, who, 'POST', `${path}/${action}`, body, etag(await call(page, who, 'GET', path)))
}

/** The run that a flow has made of a record, once it stands so. */
export async function runOn(page: Page, record: string, status = 'incident'): Promise<string> {
  let found: Json | undefined
  await expect
    .poll(async () => {
      ;[found] = await itemsOf(page, 'owner', `/flow_runs?record_id=${record}`)
      return found?.['status']
    }, { message: `the run on ${record} is ${status}`, timeout: 30_000 })
    .toBe(status)
  return `/flow_runs/${String(found?.['id'])}`
}

let made = 0
const code = () => `T-${String(process.pid)}-${String(++made)}`

/** A small quote that the flow approves by itself, but for its customer: one with no address, or the one that a rule holds back. */
export async function stoppedQuote(page: Page, { subject = 'Two lamps for the hall', heldBack = false }: { subject?: string; heldBack?: boolean } = {}): Promise<{ readonly run: string; readonly quote: string; readonly customer: string }> {
  const customer = heldBack ? (await itemsOf(page, 'kim', '/customers?code=C-300'))[0] : await call(page, 'kim', 'POST', '/customers', { code: code(), name: 'Hòa Phát Furniture' })
  const quote = await call(page, 'sam', 'POST', '/quotes', { customer_id: customer?.['id'], subject, discount_pct: 5 })
  const [product] = await itemsOf(page, 'sam', '/products')
  await call(page, 'sam', 'POST', '/quote_lines', { quote_id: quote['id'], product_id: product?.['id'], qty: 1 })
  await act(page, 'sam', `/quotes/${String(quote['id'])}`, 'submit')
  return { run: await runOn(page, String(quote['id'])), quote: `/quotes/${String(quote['id'])}`, customer: `/customers/${String(customer?.['id'])}` }
}

/** The customer gets an address, so the flow may approve the quote now. */
export async function giveAddress(page: Page, customer: string): Promise<void> {
  await call(page, 'kim', 'PATCH', customer, { email: 'orders@hoaphat.example' }, etag(await call(page, 'kim', 'GET', customer)))
}

/** The answer of the step that a run stopped at is lost, a day ago or just now. */
export async function loseTheAnswer(page: Page, run: string, now = false): Promise<void> {
  const answer = await page.request.post(`/test/lost/${run.replace(/^.*\//, '')}${now ? '?now=1' : ''}`)
  expect(answer.status(), await answer.text()).toBe(204)
}

/** An order that holds its stock and takes no payment, so there is something to undo. */
export async function stoppedOrder(page: Page): Promise<string> {
  const [customer] = await itemsOf(page, 'kim', '/customers?code=C-100')
  const [product] = await itemsOf(page, 'eve', '/products')
  const order = await call(page, 'eve', 'POST', '/sales_orders', { customer_id: customer?.['id'] })
  for (const qty of [2, 1]) await call(page, 'eve', 'POST', '/sales_order_lines', { sales_order_id: order['id'], product_id: product?.['id'], qty })
  await act(page, 'eve', `/sales_orders/${String(order['id'])}`, 'place')
  return runOn(page, String(order['id']))
}

interface FlowVersion {
  readonly flow: string
  readonly id: string
  readonly path: string
}
/** The owner saves a new version of a flow: the one in force with `was` replaced by `will` in its text. */
async function newFlowVersion(page: Page, name: string, was: string, will: string): Promise<FlowVersion> {
  const [flow] = await itemsOf(page, 'owner', `/flows?name=${name}`)
  const { definition } = await call(page, 'owner', 'GET', `/flow_versions/${String(flow?.['active_version_id'])}`)
  const next = JSON.stringify(definition).replaceAll(was, will)
  expect(next).not.toBe(JSON.stringify(definition))
  const { id } = await call(page, 'owner', 'POST', '/flow_versions', { flow_id: flow?.['id'], definition: JSON.parse(next) as object })
  return { flow: `/flows/${String(flow?.['id'])}`, id: String(id), path: `/flow_versions/${String(id)}` }
}
/** From which size a company is a large one, which two steps of the flow ask. */
export const largerCompanies = (page: Page) => newFlowVersion(page, 'support-lead-intake', ':50}', ':100}')
/** How long a payroll waits for its approval: the screens are of this one, and nobody puts it in force. */
const shorterWait = (page: Page) => newFlowVersion(page, 'payroll-run', '168h', '72h')
const askForFlow = (page: Page, { flow, id }: FlowVersion) => ask(page, 'owner', 'activate_flow', flow.replace(/^.*\//, ''), { active_version_id: id })

const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name })
const ready = async (page: Page) => {
  await settled(page)
  await expect(page.getByRole('list', { name: 'What happened' })).toBeVisible()
  await page.waitForLoadState('networkidle') // (the names of what it is about have come)
}
async function openRun(page: Page, run: string): Promise<void> {
  await open(page, 'owner', run)
  await ready(page)
}

/** Each screen of the flows, the runs and the settings, opened anew with what it needs made for it. */
export const FLOW_SCREENS: readonly Screen[] = [
  {
    name: 'the flows',
    part: 'main li:first-child',
    show: async (page) => {
      await open(page, 'owner', '/flows')
      await expect(page.getByRole('link', { name: 'From the order to the invoice' })).toBeVisible()
    },
  },
  {
    name: 'a flow',
    part: 'main',
    show: async (page) => {
      const [flow] = await itemsOf(page, 'owner', '/flows?name=people-access')
      await open(page, 'owner', `/flows/${String(flow?.['id'])}`)
      await expect(page.getByRole('list', { name: 'Steps', exact: true })).toBeVisible()
      await page.waitForLoadState('networkidle')
    },
  },
  {
    name: 'a version of a flow',
    part: 'main',
    show: async (page) => {
      await open(page, 'owner', (await shorterWait(page)).path)
      await expect(button(page, 'Ask for approval')).toBeVisible()
    },
  },
  {
    name: 'a flow preview with a sample',
    part: 'main [aria-live="polite"] ol',
    show: async (page) => {
      const [flow] = await itemsOf(page, 'owner', '/flows?name=support-lead-intake') // (the one in force: another test may have put a new one there)
      await open(page, 'owner', `/flow_versions/${String(flow?.['active_version_id'])}`)
      await button(page, 'Try this flow').click()
      await button(page, 'My own sample').click()
      await page.getByRole('textbox', { name: 'Sample record' }).fill('{"email_domain":"sample.example"}')
      await button(page, /^Preview$/).click()
      await expect(page.locator('#preview-free')).toContainText('sample.example')
    },
  },
  {
    name: 'a request to put a version of a flow in force',
    part: 'main',
    show: async (page) => {
      await open(page, 'bob', await askForFlow(page, await shorterWait(page)))
      await expect(button(page, 'Approve')).toBeVisible()
    },
  },
  {
    name: 'the runs',
    part: 'main li:first-child',
    show: async (page) => {
      await stoppedQuote(page)
      await open(page, 'owner', '/flow_runs')
      await expect(page.getByRole('list', { name: 'Stopped' })).toBeVisible()
      await page.waitForLoadState('networkidle')
    },
  },
  {
    name: 'a run that a rule stopped',
    part: 'main',
    show: async (page) => {
      await openRun(page, (await stoppedQuote(page)).run)
      await expect(button(page, 'Try again')).toBeVisible()
      await expect(page.getByRole('link', { name: 'Open the rule' })).toBeVisible()
    },
  },
  {
    name: 'a run of which nobody knows whether a step was done',
    part: 'main',
    show: async (page) => {
      const { run } = await stoppedQuote(page)
      await loseTheAnswer(page, run)
      await openRun(page, run)
      await expect(button(page, 'It was done…')).toBeVisible()
    },
  },
  {
    name: 'the question whether a step was done, open',
    show: async (page) => {
      const { run } = await stoppedQuote(page)
      await loseTheAnswer(page, run)
      await openRun(page, run)
      await button(page, 'It was done…').click()
      await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
    },
  },
  {
    name: 'the question before a run is undone, open',
    show: async (page) => {
      await openRun(page, await stoppedOrder(page))
      await button(page, 'More actions').click()
      await page.getByRole('menuitem', { name: 'Undo what was done…' }).click()
      await expect(page.getByRole('alertdialog')).toBeVisible()
      await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
    },
  },
  {
    name: 'a run over a list',
    part: 'main',
    show: async (page) => {
      await openRun(page, await stoppedOrder(page))
    },
  },
  {
    name: 'the settings',
    part: 'main',
    parts: 4, // (an application with every module has more than fifty of them)
    show: async (page) => {
      await open(page, 'owner', '/settings')
      await expect(page.getByRole('heading', { name: 'How long a flow waits for a record' })).toBeVisible()
    },
  },
  {
    name: 'the form of a setting, open',
    show: async (page) => {
      await open(page, 'owner', '/settings')
      await button(page, 'Change…: How long a flow waits for a record').click()
      await expect(page.locator('[role="dialog"] [aria-disabled="true"]')).toHaveCount(0)
    },
  },
]
