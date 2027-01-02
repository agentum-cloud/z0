// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What every browser test shares: a page that is watched (a violation of the policy, an error of the console or of a script fails the test,
// wherever it came from), the people who sign in, the screens, and the measures of a screen.
import { randomUUID } from 'node:crypto'
import { type Locator, type Page, test as base, expect } from '@playwright/test'

/**
 * The testers of examples/orders/webui_test.go: alice wrote every record the app begins with, carol reads two fields of an order and has no customer, dave may
 * list nothing. lan owns what a test makes to change it (`make`), and nobody else reads it: the lists of the others hold what they held.
 */
export type Who = 'alice' | 'carol' | 'dave' | 'lan'

interface Watch {
  /** A line of the console this test causes on purpose: a browser says there that an answer was a 404. A violation of the policy or an error of a script is never forgiven. */
  readonly forgive: (line: RegExp) => void
}

/** WebKit says that it does not know this key of the viewport and goes on without it (on Linux in the console); Chromium on a phone needs it. */
const UNKNOWN_KEY = 'Viewport argument key "interactive-widget" not recognized and ignored.'

export const test = base.extend<{ watch: Watch }>({
  watch: [
    async ({ page }, use) => {
      // What has just come into sight hears the keyboard a moment later (24 ms were seen in WebKit), and nobody answers what they see in a tenth of a second.
      const press = page.keyboard.press.bind(page.keyboard)
      page.keyboard.press = async (...key) => {
        await page.waitForTimeout(100)
        await press(...key)
      }
      const seen: string[] = []
      const forgiven: RegExp[] = []
      page.on('console', (message) => {
        if (message.type() === 'error' && message.text() !== UNKNOWN_KEY) seen.push(`console: ${message.text()}`)
      })
      page.on('pageerror', (error) => {
        seen.push(`script: ${error.message}`)
      })
      await page.exposeFunction('z0Violation', (text: string) => {
        seen.push(`policy: ${text}`)
      })
      await page.addInitScript(() => {
        document.addEventListener('securitypolicyviolation', (event) => {
          ;(window as unknown as { z0Violation: (text: string) => void }).z0Violation(`${event.effectiveDirective} blocked ${event.blockedURI}`)
        })
      })
      await use({ forgive: (line) => forgiven.push(line) })
      expect(seen.filter((line) => !(line.startsWith('console: ') && forgiven.some((pattern) => pattern.test(line))))).toEqual([])
      // a request may still be on its way through a route of the test, whose end is no fault of the page
      await page.unrouteAll({ behavior: 'ignoreErrors' })
    },
    { auto: true },
  ],
})

export { expect }

/**
 * Leaves the page, before its session is taken away: what it still reads ends with it, and nothing is asked with no session. It may be on its way to
 * another page (a session that ended leads to the login), which would cross the next one.
 */
export const leave = (page: Page) =>
  expect(async () => {
    await page.goto('about:blank')
  }).toPass({ timeout: 10_000 })

/** Signs in as `who` through the login of the app and opens `path` of the app. */
export async function open(page: Page, who: Who, path: string): Promise<void> {
  await page.goto(`/login?as=${who}&return=${encodeURIComponent(`/app${path}`)}`)
}

/** A record of lan's that a test has made. */
export interface Made {
  readonly name: string
  /** Its path, in the app and in the API. */
  readonly path: string
}

/** Asks the API as the page does, with the session of the page; these headers are the browser's to write. */
export async function call(page: Page, method: string, path: string, data?: object, version?: number): Promise<{ readonly status: number; readonly body: Record<string, unknown> }> {
  const answer = await page.request.fetch(`/app/api${path}`, {
    method,
    headers: { 'sec-fetch-site': 'same-origin', ...(method === 'PATCH' ? { 'content-type': 'application/merge-patch+json' } : {}), ...(version === undefined ? {} : { 'If-Match': `"${String(version)}"` }) },
    ...(data === undefined ? {} : { data }),
  })
  const text = await answer.text()
  return { status: answer.status(), body: (text === '' ? {} : JSON.parse(text)) as Record<string, unknown> }
}

/** Signs in as lan and makes a customer of hers with one order, which is new; nobody else has them. */
export async function make(page: Page): Promise<{ readonly order: Made; readonly customer: Made }> {
  await page.request.get('/login?as=lan')
  const mark = randomUUID().slice(0, 8).toUpperCase()
  const one = async (path: string, data: object, name: string): Promise<Made & { readonly id: string }> => {
    const { status, body } = await call(page, 'POST', path, data)
    expect(status).toBe(201)
    return { name, path: `${path}/${String(body['id'])}`, id: String(body['id']) }
  }
  const customer = await one('/customers', { name: `Đại lý Hoa Sen ${mark}`, email: 'hoasen@example.com' }, `Đại lý Hoa Sen ${mark}`)
  const order = await one('/orders', { number: `LAN-${mark}`, customer_id: customer.id, total: 48_200, placed_at: '2026-12-01T09:30:00Z', contact: 'hoasen@example.com' }, `LAN-${mark}`)
  return { order, customer }
}

/** What the service holds of a record now, whoever changed it: its status, how often it was written, and whether it is deleted; undefined when it is erased. */
export async function truth(page: Page, { path }: Made): Promise<{ readonly status: unknown; readonly version: number; readonly deleted: boolean } | undefined> {
  const { body } = await call(page, 'GET', `${path.replace(/\/[^/]+$/, '')}?include_deleted=true&id_in=${path.replace(/^.*\//, '')}`)
  const [found] = body['items'] as Record<string, unknown>[]
  return found === undefined ? undefined : { status: found['status'], version: Number(found['version']), deleted: 'deleted_at' in found }
}

/** Runs an action of a record beside the page, as another tab would. */
export async function act(page: Page, record: Made, method: string, path: string, data?: object): Promise<void> {
  const now = await truth(page, record)
  expect((await call(page, method, record.path + path, data, now?.version)).status).toBeLessThan(300)
}

/** Opens a record of lan's and waits until it is whole. */
export async function showMade(page: Page, { path, name }: Made): Promise<void> {
  await open(page, 'lan', path)
  await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

/** Makes an order and opens it. */
export async function showOrder(page: Page): Promise<Made> {
  const { order } = await make(page)
  await showMade(page, order)
  return order
}

/** A field of the form on screen, by the beginning of its label (which says "optional" after it, where it is). */
export const field = (page: Page, label: string) => page.getByRole('main').or(page.getByRole('dialog')).last().getByLabel(new RegExp(`^${label}( ?optional)?$`))

/** The button that sends a form, once it takes a press. */
export async function send(page: Page, name: string): Promise<void> {
  await page.getByRole('button', { name, exact: true }).click()
}

/** Chooses the record a field names, by a part of its name. */
export async function pick(page: Page, label: string, part: string, name: string | RegExp): Promise<void> {
  await page.getByRole('combobox', { name: new RegExp(`^${label}`) }).click()
  const box = page.getByPlaceholder('Type a part of the name')
  await expect(async () => {
    await box.fill(part) // (WebKit moves the focus a moment after a panel has opened, and what a test types at that moment goes nowhere: people.ts, fill)
    await expect(box).toHaveValue(part, { timeout: 500 })
  }).toPass({ timeout: 10_000 })
  await expect(page.getByRole('listbox')).toHaveAttribute('aria-busy', 'false') // (the choices of before stand there until those of the text come, and what is pressed would move away)
  await page.getByRole('option', { name }).click()
  await expect(box).toHaveCount(0)
}

/** Opens a page with a form, as lan, and waits until it has put the focus: in the first field, but on a phone. */
async function showForm(page: Page, path: string): Promise<void> {
  await open(page, 'lan', path)
  await expect(field(page, 'Number')).toBeVisible()
  if ((page.viewportSize()?.width ?? 0) >= 768) await expect(field(page, 'Number')).toBeFocused()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

/** Opens the form of a new order for lan, who has a customer. */
export async function showNew(page: Page): Promise<{ readonly order: Made; readonly customer: Made }> {
  const made = await make(page)
  await showForm(page, '/orders/new')
  return made
}

/** Opens the edit of an order of lan's. */
export async function showEdit(page: Page): Promise<Made> {
  const { order } = await make(page)
  await showForm(page, `${order.path}/edit`)
  return order
}

/** Makes an order that was shipped. */
export async function shipped(page: Page): Promise<Made> {
  const { order } = await make(page)
  await act(page, order, 'POST', '/pay')
  await act(page, order, 'POST', '/ship')
  return order
}

/** Opens the menu of the other actions of the record on screen and takes one. */
export async function choose(page: Page, action: string): Promise<void> {
  await page.getByRole('button', { name: 'More actions' }).click()
  await page.getByRole('menuitem', { name: action }).click()
}

/** The button "Restore" of the toast that says what was deleted; the record on screen has one too. */
export const restoreOf = (page: Page) => page.getByRole('listitem').getByRole('button', { name: 'Restore' })

/** Somebody else signs in from another tab, by a login that ends on no page of the app: the session of the browser is theirs, and nothing else says so. */
export async function signInElsewhere(page: Page, who: Who): Promise<void> {
  const cookies = await page.context().cookies()
  await page.context().addCookies(cookies.map((cookie) => (cookie.name === '__Host-z0_session' ? { ...cookie, value: who } : cookie)))
}

/** Makes the window a phone's, and waits until the page has seen it: the sidebar of a desk is gone. */
export async function onPhone(page: Page, size = { width: 390, height: 844 }): Promise<void> {
  await page.setViewportSize(size)
  await expect(page.locator('[data-slot="sidebar-container"]')).toHaveCount(0)
}

/** Opens an order whose two actions have the names a whole sentence long that an application may give them; none of them is ever pressed. */
export async function showLongActions(page: Page): Promise<void> {
  const { order } = await make(page)
  await page.route(`**/app/api${order.path}`, async (route) => {
    const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
    const doc = (await response.json()) as { _controls: Record<string, object> }
    const { pay = {}, cancel = {}, ...others } = doc._controls
    await route.fulfill({ response, json: { ...doc, _controls: { release_to_the_warehouse: pay, hold_until_the_customer_has_paid: cancel, ...others } } })
  })
  await showMade(page, order)
  await expect(page.getByRole('button', { name: 'Release to the warehouse' })).toBeVisible()
}

/** The text as large as a person may set it for their device: twice its size. */
export const inLargeText = (page: Page) =>
  page.evaluate(() => {
    document.documentElement.style.fontSize = '200%'
  })

/** The 30th row of a list, near the top of the window: what a person sees who has scrolled a screen or two. */
export async function scrollToRow30(page: Page): Promise<void> {
  await names(page).nth(29).evaluate((link) => {
    window.scrollTo(0, window.scrollY + link.getBoundingClientRect().top - 200)
  })
  await expect(names(page).nth(29)).toBeInViewport()
}

const NOWHERE = '/orders/00000000-0000-4000-8000-000000000000'

/** The part of a page with a form that no other screen has. */
const FORM = 'main article'

export interface Screen {
  readonly name: string
  /** The part of the page whose controls are pressed, where the others are those of another screen. */
  readonly part?: string
  /** In how many tests its controls are pressed, where one would take minutes. */
  readonly parts?: number
  /** Opens the screen and waits until it is whole. */
  readonly show: (page: Page, watch: Watch) => Promise<void>
}

const heading = (page: Page, name: string) => expect(page.getByRole('heading', { level: 1, name })).toBeVisible()

/** The answer of the API to the first read of the orders, in place of the app's. */
const answer = (page: Page, how: 'fails' | 'is cut') =>
  page.route(/\/app\/api\/orders(\?|$)/, (route) =>
    how === 'is cut' ? route.abort() : route.fulfill({ status: 503, contentType: 'application/problem+json', body: JSON.stringify({ code: 'unavailable', status: 503, title: 'Service Unavailable', detail: 'The database is starting.' }) }),
  )

/** The name of each record of a list, which is its link, in a table and on a phone. */
const names = (page: Page) => page.locator('a[data-row]')

export async function showList(page: Page): Promise<void> {
  await open(page, 'alice', '/orders')
  await expect(names(page)).toHaveCount(50)
  await expect(page.getByText('Loading')).toHaveCount(0) // the names of the customers have come
}

/** The list of the orders at an address that asks something, once its answer has come. */
export async function showAsked(page: Page, asked: string): Promise<void> {
  await open(page, 'alice', `/orders?${asked}`)
  await expect(page.getByRole('main').getByText(/^(\d+ rows?|Rows? \d.*)$/)).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

/** The list of the orders on a phone. */
export async function showPhoneList(page: Page, asked = ''): Promise<void> {
  await showAsked(page, asked)
  await onPhone(page)
  await expect(page.getByRole('list', { name: 'Records of Orders' })).toBeVisible()
}

/** Opens the panel of a filter that stands in the toolbar. */
const showFilter = async (page: Page, name: string) => {
  await showList(page)
  await page.getByRole('button', { name, exact: true }).click()
  await expect(page.getByRole('dialog', { name })).toBeVisible()
}

export async function showRecord(page: Page): Promise<void> {
  await showList(page)
  await names(page).first().click()
  await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

/** The answer of an action, in place of the app's: the problem a rule, a lost commit or another person makes of it. */
const refuse = (page: Page, problem: { readonly status: number } & Record<string, unknown>) =>
  page.route('**/app/api/orders/*/pay', (route) => route.fulfill({ status: problem.status, contentType: 'application/problem+json', body: JSON.stringify({ title: '', ...problem }) }))

/** Waits for the dialog of the actions, until the menu it was asked from has gone, and until its yes takes a press. */
const question = async (page: Page) => {
  await expect(page.getByRole('alertdialog')).toBeVisible()
  await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
  await expect(page.locator('[role="menu"]')).toHaveCount(0)
}

export const SCREENS: readonly Screen[] = [
  { name: 'a list', show: showList },
  { name: 'a record', show: showRecord },
  {
    name: 'a record with its actions',
    show: async (page) => {
      await showOrder(page)
      await expect(page.getByRole('button', { name: 'Pay' })).toBeVisible()
    },
  },
  {
    name: 'the other actions of a record, open',
    show: async (page) => {
      await showOrder(page)
      await page.getByRole('button', { name: 'More actions' }).click()
      await expect(page.getByRole('menu')).toBeVisible()
    },
  },
  {
    name: 'the question before an action with a high impact, open',
    show: async (page) => {
      await showOrder(page)
      await page.getByRole('button', { name: 'Cancel…' }).click()
      await question(page)
    },
  },
  {
    name: 'the question before a delete, open',
    show: async (page) => {
      await showOrder(page)
      await choose(page, 'Delete…')
      await question(page)
    },
  },
  {
    name: 'a record that was deleted a moment ago',
    show: async (page) => {
      const order = await showOrder(page)
      await choose(page, 'Delete…')
      await page.getByRole('button', { name: `Delete ${order.name}` }).click()
      await expect(restoreOf(page)).toBeVisible()
    },
  },
  {
    name: 'the question before a delete of a record that others name, open',
    show: async (page) => {
      const { customer } = await make(page)
      await showMade(page, customer)
      await choose(page, 'Delete…')
      await question(page)
    },
  },
  {
    name: 'the question before an erase, open',
    show: async (page) => {
      const { order } = await make(page)
      await act(page, order, 'DELETE', '')
      await showMade(page, order)
      await choose(page, 'Erase…')
      await question(page)
    },
  },
  {
    name: 'an action on a record that somebody changed first, open',
    show: async (page, watch) => {
      watch.forgive(/412/)
      const order = await showOrder(page)
      await act(page, order, 'PATCH', '', { total: 51_900, contact: null, phone: '+84912345678' })
      await page.getByRole('button', { name: 'Pay' }).click()
      await question(page)
    },
  },
  {
    name: 'an action nobody knows the end of, open',
    show: async (page, watch) => {
      watch.forgive(/503/)
      await showOrder(page)
      await refuse(page, { status: 503, code: 'outcome_unknown' })
      await page.getByRole('button', { name: 'Pay' }).click()
      await question(page)
    },
  },
  {
    name: 'an action a rule refuses, open',
    show: async (page, watch) => {
      watch.forgive(/403/)
      await showOrder(page)
      await refuse(page, { status: 403, code: 'forbidden', decision: 'orders', row: 'needs-a-second-person' })
      await page.getByRole('button', { name: 'Pay' }).click()
      await question(page)
    },
  },
  {
    name: 'an action that asks for a new sign-in, open',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await showOrder(page)
      await refuse(page, { status: 401, code: 'insufficient_user_authentication', max_age: 300 })
      await page.getByRole('button', { name: 'Pay' }).click()
      await question(page)
    },
  },
  {
    name: 'an action on the page of somebody who is not signed in any more, open',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await showRecord(page)
      await choose(page, 'Delete…')
      await signInElsewhere(page, 'carol') // who may read this order, so the way out leads to a page
      await page.getByRole('button', { name: /^Delete SO-/ }).click()
      await expect(page.getByRole('alertdialog')).toContainText('Somebody else has signed in')
    },
  },
  {
    name: 'a delete that another record refuses, open',
    show: async (page, watch) => {
      watch.forgive(/409/)
      const { customer } = await make(page)
      await showMade(page, customer)
      await choose(page, 'Delete…')
      await page.getByRole('button', { name: /^Delete Đại lý/ }).click()
      await expect(page.getByRole('alertdialog')).toContainText('Other records still name this one')
    },
  },
  {
    name: 'a record with the lists it leads to',
    show: async (page) => {
      const { customer } = await make(page)
      await showMade(page, customer)
      await expect(page.getByRole('heading', { name: 'Lists of this record' })).toBeVisible()
    },
  },
  {
    name: 'a record that was erased',
    show: async (page) => {
      const { order } = await make(page)
      await act(page, order, 'DELETE', '')
      await showMade(page, order)
      await choose(page, 'Erase…')
      await page.getByRole('button', { name: `Erase ${order.name}` }).click()
      await heading(page, 'This record is not here any more')
    },
  },
  {
    name: 'the actions of a row, open',
    show: async (page) => {
      const { order } = await make(page)
      await open(page, 'lan', `/orders?number_contains=${order.name}`)
      await page.getByRole('button', { name: `Actions: ${order.name}` }).click()
      await expect(page.getByRole('menu')).toBeVisible()
    },
  },
  {
    name: 'a record on a phone',
    show: async (page) => {
      await showOrder(page)
      await onPhone(page)
      await expect(page.getByRole('button', { name: 'Pay' })).toBeInViewport()
    },
  },
  {
    name: 'a question on a phone, open',
    show: async (page) => {
      await showOrder(page)
      await onPhone(page)
      await page.getByRole('button', { name: 'Cancel…' }).click()
      await question(page)
    },
  },
  {
    name: 'a new order',
    show: async (page) => {
      await showNew(page)
    },
  },
  {
    name: 'a new claim, which has every kind of field',
    part: FORM,
    show: async (page) => {
      await showForm(page, '/claims/new')
    },
  },
  {
    name: 'a form with a fault at every field',
    part: 'main [data-slot="field-group"]', // (its button finds the same faults again)
    show: async (page) => {
      await open(page, 'lan', '/claims/new')
      for (const [label, text] of [['Parcels', '0'], ['Amount claimed', '1,5'], ['Parts', '{"a": 1,']] as const) await field(page, label).fill(text)
      await send(page, 'Create')
      for (const label of ['Number', 'Shop']) {
        await expect(field(page, label)).toHaveValue('') // (nothing of another form is in it)
        await expect(field(page, label)).toHaveAccessibleDescription(/Fill this in\.$/)
      }
      await expect(field(page, 'Number')).toBeFocused()
    },
  },
  {
    name: 'an edit',
    part: FORM,
    show: async (page) => {
      await showEdit(page)
    },
  },
  {
    name: 'an edit of a record that somebody changed first',
    part: FORM,
    show: async (page, watch) => {
      watch.forgive(/412/)
      const order = await showEdit(page)
      await field(page, 'Total').fill('50000')
      await field(page, 'Note').fill('Leave it at the gate.')
      await act(page, order, 'PATCH', '', { total: 51_900, contact: null, note: 'Ring twice. '.repeat(20) })
      await send(page, 'Save')
      await expect(page.getByRole('alert')).toContainText('has changed since you last saw it')
    },
  },
  {
    name: 'an edit of a field that may not be written any more',
    part: FORM,
    show: async (page, watch) => {
      watch.forgive(/412/)
      const order = await showEdit(page)
      await field(page, 'Total').fill('50000')
      await field(page, 'Website').fill('https://example.com/mine')
      await field(page, 'Note').fill('Leave it at the gate.\nThe bell is broken.')
      await act(page, order, 'PATCH', '', { total: 51_900 })
      // (the table of the browser tests lets lan write every field, so the document says that she may not)
      await page.route(`**/app/api${order.path}`, async (route) => {
        if (route.request().method() !== 'GET') return route.continue()
        const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
        const doc = (await response.json()) as { _controls: { patch: object } }
        return route.fulfill({ response, json: { ...doc, _controls: { ...doc._controls, patch: { ...doc._controls.patch, writable: ['number', 'total', 'phone'] } } } })
      })
      await send(page, 'Save')
      await expect(page.getByRole('alert')).toContainText('has changed since you last saw it')
    },
  },
  {
    name: 'an edit of a record that cannot be changed',
    part: 'main',
    show: async (page) => {
      const order = await shipped(page)
      await open(page, 'lan', `${order.path}/edit`)
      // (the table of the browser tests lets lan edit what is paid, so the document is given with no control)
      await expect(field(page, 'Number')).toBeVisible()
      await page.route(`**/app/api${order.path}`, async (route) => {
        const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
        await route.fulfill({ response, json: { ...((await response.json()) as object), _controls: {} } })
      }, { times: 1 })
      await page.reload()
      await heading(page, `${order.name} cannot be changed now`)
    },
  },
  {
    name: 'a form nobody knows the end of',
    part: FORM,
    show: async (page, watch) => {
      watch.forgive(/503/)
      const { customer } = await showNew(page)
      await field(page, 'Number').fill(`LAN-${randomUUID().slice(0, 8)}`)
      await pick(page, 'Customer', customer.name.slice(-8), customer.name)
      await page.route('**/app/api/orders', (route) => (route.request().method() === 'POST' ? route.fulfill({ status: 503, contentType: 'application/problem+json', body: '{"status":503,"code":"outcome_unknown","title":""}' }) : route.continue()))
      await send(page, 'Create')
      await expect(page.getByRole('alert')).toContainText('We do not know whether it was done')
    },
  },
  {
    name: 'a form whose session has ended',
    part: FORM,
    show: async (page, watch) => {
      watch.forgive(/401/)
      await showEdit(page)
      await field(page, 'Total').fill('7')
      await page.context().clearCookies({ name: '__Host-z0_session' })
      await send(page, 'Save')
      await expect(page.getByRole('link', { name: 'Sign in' })).toBeVisible()
    },
  },
  {
    name: 'a form that has back what was typed',
    part: FORM,
    show: async (page) => {
      await showNew(page)
      await field(page, 'Number').fill('LAN-again')
      page.once('dialog', (dialog) => void dialog.accept())
      await page.reload()
      await expect(page.getByRole('note')).toContainText('What you typed is here again')
    },
  },
  {
    name: 'the question before what was typed is left, open',
    show: async (page) => {
      await showNew(page)
      await field(page, 'Number').fill('LAN-lost')
      await page.getByRole('button', { name: 'Cancel' }).click()
      await question(page)
    },
  },
  {
    name: 'the choices of a record for a form, open',
    show: async (page) => {
      await open(page, 'alice', '/orders/new')
      await page.getByRole('combobox', { name: /^Customer/ }).click()
      await expect(page.getByRole('option')).toHaveCount(12)
    },
  },
  {
    name: 'an action that takes a value, open',
    show: async (page) => {
      await showMade(page, await shipped(page))
      await page.getByRole('button', { name: 'Return…' }).click()
      await expect(page.getByRole('dialog')).toBeVisible()
      await expect(page.locator('[role="dialog"] [aria-disabled="true"]')).toHaveCount(0)
    },
  },
  {
    name: 'an action that has back what was typed, open',
    show: async (page) => {
      await showMade(page, await shipped(page))
      await page.getByRole('button', { name: 'Return…' }).click()
      await field(page, 'Return reason').fill('Too small.')
      page.once('dialog', (dialog) => void dialog.accept())
      await page.reload()
      await expect(page.getByRole('dialog')).toContainText('What you typed is here again')
      await expect(page.locator('[role="dialog"] [aria-disabled="true"]')).toHaveCount(0)
    },
  },
  {
    name: 'a new order on a phone',
    part: FORM,
    show: async (page) => {
      await showNew(page)
      await onPhone(page)
      await expect(page.getByRole('button', { name: 'Create', exact: true })).toBeInViewport()
    },
  },
  {
    name: 'a list with fields the person may not see',
    show: async (page) => {
      await open(page, 'carol', '/orders')
      await expect(names(page)).toHaveCount(50)
    },
  },
  {
    name: 'an empty list',
    show: async (page) => {
      // (the table of the customers lets everybody make one, so the document is given as of a table that does not)
      await page.route(/\/app\/api\/customers\?/, async (route) => {
        const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
        const doc = (await response.json()) as { _controls: object }
        await route.fulfill({ response, json: { ...doc, _controls: { ...doc._controls, create: undefined } } })
      })
      await open(page, 'carol', '/customers')
      await expect(page.getByRole('heading', { name: 'Nothing here yet' })).toBeVisible()
      await expect(page.getByRole('main')).toContainText('What is added shows up here.')
      await expect(page.getByRole('link', { name: /^New/ })).toHaveCount(0)
    },
  },
  {
    name: 'an empty list whose button this person is refused', // (the API offers a create to who lacks its scope: the page promises nothing)
    show: async (page) => {
      await open(page, 'carol', '/customers')
      await expect(page.getByRole('main')).toContainText('Records show up here once they are made.')
      await expect(page.getByRole('main').getByRole('link', { name: 'New customer' })).toHaveCount(2)
    },
  },
  {
    name: 'an empty list that a person may add to',
    show: async (page) => {
      await open(page, 'alice', '/claims') // (the claims of the tests are lan's)
      await expect(page.getByRole('main')).toContainText('Records show up here once they are made.')
      await expect(page.getByRole('main').getByRole('link', { name: 'New claim' })).toHaveCount(2)
    },
  },
  {
    name: 'a list of the system',
    show: async (page) => {
      await open(page, 'alice', '/decisions')
      await expect(page.getByRole('list', { name: 'Who may do what' }).getByRole('link', { name: 'Orders', exact: true })).toBeVisible()
    },
  },
  {
    name: 'a record with a value of JSON',
    show: async (page) => {
      await page.request.get('/login?as=lan')
      const { status, body } = await call(page, 'POST', '/claims', { number: `C-${randomUUID().slice(0, 8)}`, reason: 'damaged', amount: '12.50', shop: 'Huế', parts: { box: { torn: true, serials: [7, 8] } } })
      expect(status).toBe(201)
      await open(page, 'lan', `/claims/${String(body['id'])}`)
      await expect(page.locator('dd pre').first()).toBeVisible()
      await expect(page.getByText('Loading')).toHaveCount(0)
    },
  },
  {
    name: 'the group of the system, open',
    show: async (page) => {
      await showList(page)
      await page.getByRole('navigation', { name: 'Main menu' }).getByRole('button', { name: 'System' }).click()
      await expect(page.getByRole('link', { name: 'Rules' })).toBeVisible()
    },
  },
  {
    name: 'a person who may list nothing',
    show: async (page) => {
      await open(page, 'dave', '')
      await heading(page, 'Nothing is shared with you yet')
    },
  },
  {
    name: 'an address that does not exist',
    show: async (page) => {
      await open(page, 'alice', '/orders/new/one')
      await heading(page, 'This page does not exist')
    },
  },
  {
    name: 'a record that is not there',
    show: async (page, watch) => {
      watch.forgive(/404/)
      await open(page, 'alice', NOWHERE)
      await expect(page.getByRole('link', { name: 'Go to the first page' })).toBeVisible()
    },
  },
  {
    name: 'a list the person may not read',
    show: async (page, watch) => {
      watch.forgive(/403/)
      await open(page, 'carol', '/products')
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'a first load that failed',
    show: async (page, watch) => {
      watch.forgive(/503/)
      await answer(page, 'fails')
      await open(page, 'alice', '/orders')
      await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
    },
  },
  {
    name: 'a service that cannot be reached',
    show: async (page, watch) => {
      watch.forgive(/failed|could not|cannot|blocked|error/i) // each browser has its own words for a request that was cut
      await answer(page, 'is cut')
      await open(page, 'alice', '/orders')
      await expect(page.getByRole('heading', { name: 'The service could not be reached' })).toBeVisible()
    },
  },
  { name: 'a list with filters on', show: (page) => showAsked(page, 'number_contains=SO-2026-01&status_in=paid,shipped&total_gte=20000&placed_at_null=false&sort=-updated_at') },
  { name: 'a list at an address that does not fit it', show: (page) => showAsked(page, 'colour=%3Cimg%20src%3Dx%3E&status_in=lost&total_gte=1e9&sort=number') },
  {
    name: 'a list with nothing found',
    show: async (page) => {
      await open(page, 'alice', '/orders?number_contains=nothing')
      await expect(page.getByRole('heading', { name: 'Nothing matches these filters' })).toBeVisible()
    },
  },
  { name: 'the filter of a status, open', show: (page) => showFilter(page, 'Status') },
  {
    name: 'the filter of a customer, open',
    show: async (page) => {
      await showFilter(page, 'Customer')
      await expect(page.getByRole('option')).toHaveCount(12)
    },
  },
  { name: 'the filter of a day, open', show: (page) => showFilter(page, 'Placed at') },
  { name: 'the fields to filter by, open', show: (page) => showFilter(page, 'Add filter') },
  {
    name: 'the filter of a number, open',
    show: async (page) => {
      await showFilter(page, 'Add filter')
      await page.getByRole('option', { name: 'Total' }).click()
      await expect(page.getByLabel('From')).toBeFocused()
    },
  },
  {
    name: 'the columns, open',
    show: async (page) => {
      await showList(page)
      await page.getByRole('button', { name: 'Columns' }).click()
      await expect(page.getByRole('menu')).toBeVisible()
    },
  },
  {
    name: 'a list searched by one of two fields',
    show: async (page) => {
      await open(page, 'alice', '/products?sku_contains=NW')
      await expect(names(page)).toHaveCount(8)
    },
  },
  { name: 'a list on a phone', show: (page) => showPhoneList(page) },
  {
    name: 'the filters of a phone, open',
    show: async (page) => {
      await showPhoneList(page, 'status_in=paid')
      await page.getByRole('button', { name: /^Filters/ }).click()
      await page.getByRole('dialog').getByRole('button', { name: /^Status/ }).click()
      await expect(page.getByRole('option', { name: 'Paid' })).toBeVisible()
    },
  },
  {
    name: 'the choices of a filter after the session has ended, open',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await showList(page)
      await page.context().clearCookies()
      await page.getByRole('button', { name: 'Customer', exact: true }).click()
      await expect(page.getByRole('alert')).toContainText('Your session has ended')
    },
  },
  {
    name: 'a page written for another version',
    show: async (page) => {
      await open(page, 'dave', '') // signs in: a page reached by the redirect of the login would not meet the route below
      await page.route('**/app/orders', async (route) => {
        // asked for again as the browser asks for a page: these headers are the browser's to write, so a route does not see them
        const headers = { ...route.request().headers(), 'sec-fetch-site': 'none', 'sec-fetch-mode': 'navigate', 'sec-fetch-dest': 'document' }
        const response = await route.fetch({ headers })
        const body = await response.text().catch(() => undefined)
        if (body === undefined) return // a control was pressed and the page left again before this answer was read: nobody waits for it
        await route.fulfill({ response, body: body.replace('"version":1,', '"version":7,') }).catch(() => undefined)
      })
      await page.goto('/app/orders')
      await heading(page, 'This page cannot start')
    },
  },
  {
    name: 'the menu of a phone, open',
    show: async (page) => {
      await showList(page)
      await onPhone(page)
      await page.getByRole('button', { name: 'Open or close the menu' }).click()
      await expect(page.getByRole('dialog')).toBeVisible()
    },
  },
  {
    name: 'the search of the pages, open',
    show: async (page) => {
      await showList(page)
      await page.keyboard.press('Control+k')
      await expect(page.getByRole('dialog', { name: 'Go to a page' }).getByRole('option').first()).toBeVisible()
    },
  },
  {
    name: 'the panel of the folded menu, open',
    show: async (page) => {
      await showList(page)
      await page.getByRole('main').getByRole('button', { name: 'Open or close the menu' }).click()
      await page.getByRole('navigation', { name: 'Main menu' }).getByRole('button', { name: 'System' }).click()
      await expect(page.getByRole('menuitem', { name: 'Rules' })).toBeVisible()
    },
  },
  {
    name: 'the menu of the person, open',
    show: async (page) => {
      await showList(page)
      await page.getByRole('button', { name: /phuong@example.com/ }).click()
      await expect(page.getByRole('menu')).toBeVisible()
    },
  },
]

/** The screen of this name. */
export function screenOf(name: string): Screen {
  const found = SCREENS.find((s) => s.name === name)
  if (found === undefined) throw new Error(`no screen is called ${name}`)
  return found
}

/** The controls of a screen, but for the inputs Radix hides behind its own. The links of the rows of a list are data, each the same as the others; any other control in a row (a week of the calendar is one) is taken from the first. */
const CONTROLS =':is(a[href], button, input, select, textarea, [role^="menuitem"], [role="option"]):not([aria-hidden="true"], [data-row], tbody tr:not(:first-child) *, ul[aria-label^="Records of"] > li:not(:first-child) *)'

/** What lies over a screen and keeps the focus: then it is the screen. */
const PANEL =':is([role="menu"], [role="dialog"], [role="alertdialog"])'

/** What a person would see of the page, and where it is: without the tooltip a hover opened, whose going away is no answer to a click. */
const seen = (page: Page) =>
  page
    .evaluate(() => {
      const body = document.body.cloneNode(true) as HTMLElement
      for (const tip of body.querySelectorAll('[data-radix-popper-content-wrapper]:has([role="tooltip"])')) tip.remove()
      for (const e of body.querySelectorAll('*')) {
        for (const name of ['aria-describedby', 'data-radix-popper-side', 'data-radix-popper-align']) e.removeAttribute(name)
        if (e.getAttribute('data-state')?.endsWith('-open') === true) e.setAttribute('data-state', 'closed')
      }
      const typed = [...document.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>('input, select, textarea')].map((e) => e.value) // (which is not in the markup)
      const led = document.activeElement?.matches('#content, input, select, textarea') === true ? document.activeElement.id : '' // (a click on a button that does nothing puts the focus on the button)
      return [location.href, document.documentElement.className, led, ...typed, body.innerHTML].join('\n')
    })
    .catch(() => 'on its way to another page')

/** Uses each control of a screen, on a screen opened anew for each: it changes the page, asks for something or leads to a page that exists. With `parts` of the screen, every so many of them from `part` on. */
export async function pressEveryControl(page: Page, watch: Watch, screen: Screen, part = 0): Promise<void> {
  watch.forgive(/./) // the screens that fail on purpose; the policy and the scripts are still watched
  let asked = 0
  page.on('request', () => asked++)
  const refused: string[] = []
  page.on('response', (r) => {
    if (r.request().isNavigationRequest() && r.status() >= 400) refused.push(`${String(r.status())} ${r.url()}`)
  })
  const desk = page.viewportSize() ?? { width: 1280, height: 720 }
  const show = async () => {
    await page.unrouteAll({ behavior: 'ignoreErrors' }) // the click before may have a request on its way through a route
    // and what was typed would be there again: this page keeps no draft
    await page
      .evaluate(() => {
        sessionStorage.clear()
        Storage.prototype.setItem = () => undefined
      })
      .catch(() => undefined) // (the first page has no storage, and one on its way to another has no script)
    await leave(page)
    await page.context().clearCookies()
    await page.setViewportSize(desk) // the screens of a phone leave the window small
    await screen.show(page, watch)
    return page.locator(PANEL).or(page.locator(screen.part ?? 'body')).last().locator(CONTROLS).filter({ visible: true })
  }
  const count = await (await show()).count()
  expect(count).toBeGreaterThan(0)
  for (let i = part; i < count; i += screen.parts ?? 1) {
    const control = (await show()).nth(i)
    const { name, link, typed, skip, here, outside } = await control.evaluate((e) => ({
      name: `${e.getAttribute('role') ?? e.tagName} "${(e.getAttribute('aria-label') ?? (e as HTMLElement).innerText).trim()}"`,
      link: e.tagName === 'A',
      // an input is used by typing in it, a select and a file by choosing
      typed: e.tagName === 'INPUT' ? ({ date: '2026-08-01', 'datetime-local': '2026-08-01T10:30', file: 'file' }[(e as HTMLInputElement).type] ?? 'SO-7') : e.tagName === 'TEXTAREA' ? 'SO-7' : e.tagName === 'SELECT' ? 'select' : undefined,
      skip: e.getAttribute('href') === '#content',
      outside: e.getAttribute('target') === '_blank' ? (e.getAttribute('href') ?? '') : undefined,
      // the link to the page one is on leads nowhere, rightly, and one of a few that is chosen is chosen
      here: e.hasAttribute('aria-current') || (/^(menuitem)?radio$/.test(e.getAttribute('role') ?? '') && e.getAttribute('aria-checked') === 'true') || (e.textContent === 'Keep mine' && e.getAttribute('aria-pressed') === 'true'),
    }))
    if (here) continue
    if (outside !== undefined) { // (the documentation, in a tab of its own: no test asks another site for it)
      expect(outside, name).toMatch(/^https:\/\/github\.com\/agentum-cloud\/z0\/blob\/main\/docs\//)
      continue
    }
    await (skip ? control.focus() : control.hover())
    await page.waitForTimeout(300)
    const [before, requests] = [await seen(page), asked]
    refused.length = 0
    if (skip) await page.keyboard.press('Enter')
    else if (typed === undefined) await control.click()
    else if (typed === 'file') await control.setInputFiles({ name: 'a.png', mimeType: 'image/png', buffer: Buffer.from('x') })
    else if (typed === 'select') await control.selectOption({ index: 1 })
    else await control.fill(typed)
    await expect.poll(async () => asked > requests || (await seen(page)) !== before, { message: `${name} does something` }).toBe(true)
    if (!link || skip) continue
    await page.waitForLoadState('networkidle')
    await expect(page.getByRole('heading', { name: /^(This page does not exist|Nothing was found here|Not Found)$/ }), `${name} leads to a page`).toHaveCount(0)
    expect(refused, `${name} leads to a page`).toEqual([])
  }
}

/**
 * What is wrong with the way a screen lies: the page scrolls sideways; two controls lie over each other; a control gives less than 24 by 24 CSS
 * pixels to a finger (WCAG 2.2, 2.5.8), or something lies over it; the text of a button is cut. With a sheet or a menu open, only it is measured:
 * what is behind it cannot be reached.
 */
export function geometry(page: Page): Promise<string[]> {
  return page.evaluate((panel) => {
    const faults: string[] = []
    const root = document.documentElement
    if (root.scrollWidth > root.clientWidth) {
      const wide = [...document.querySelectorAll('body *')].filter((e) => e.getBoundingClientRect().right > root.clientWidth + 1).slice(0, 3)
      faults.push(`the page is ${String(root.scrollWidth)}px wide in a window of ${String(root.clientWidth)}px: ${wide.map((e) => `${e.tagName}.${e.className}`).join(' | ')}`)
    }
    const scope = [...document.querySelectorAll(panel)].at(-1) ?? document.body // (of a box over another the upper one)
    const controls = [...scope.querySelectorAll<HTMLElement>(':is(a[href], button, input, select, textarea, [role^="menuitem"], [role="option"]):not([aria-hidden="true"])')].filter((e) => e.checkVisibility() && e.getBoundingClientRect().width > 1)
    // (a box that is there to be read alone has none: then it stands in the window, where it may scroll, and none of its words is cut. The page stays where it is, for the box goes with it)
    if (controls.length === 0) {
      const [of, text] = [scope.getBoundingClientRect(), (scope as HTMLElement).innerText.trim()]
      if (scope === document.body || text === '') faults.push('no control was found: nothing was measured')
      else if (of.left < 0 || of.top < 0 || of.right > window.innerWidth || of.bottom > window.innerHeight || scope.scrollWidth > scope.clientWidth + 1) faults.push(`the box "${text.slice(0, 40)}" does not stand in the window`)
      return faults
    }
    const OVER = '[data-over="true"], [data-sonner-toaster]'
    const name = (e: HTMLElement) => `"${(e.getAttribute('aria-label') ?? e.innerText).trim().slice(0, 40)}"`

    // (an option may be scrolled out of its list, and then lies under what is below the list without being there)
    // (nor is a link of a menu longer than the window, which scrolls: only what its scrolling part shows of it counts)
    const shown = (e: HTMLElement) => {
      const r = e.getBoundingClientRect()
      const box = { left: r.left, right: r.right, top: r.top, bottom: r.bottom }
      for (let up = e.parentElement; up !== null && up !== document.body; up = up.parentElement) {
        if (!/auto|scroll/.test(getComputedStyle(up).overflowY)) continue
        const over = up.getBoundingClientRect()
        box.top = Math.max(box.top, over.top)
        box.bottom = Math.min(box.bottom, over.bottom)
        // (what goes by under the foot of a question is as if it were scrolled out, as at any edge: it is measured below, in the middle of the window)
        for (const foot of up.querySelectorAll('[data-slot="alert-dialog-footer"]')) if (!foot.contains(e) && getComputedStyle(foot).position === 'sticky') box.bottom = Math.min(box.bottom, foot.getBoundingClientRect().top)
      }
      return box
    }
    const boxes = controls.filter((e) => !e.matches('[role="option"]')).map((e) => ({ e, r: shown(e) }))
    for (const [i, a] of boxes.entries()) {
      for (const b of boxes.slice(i + 1)) {
        if (a.e.contains(b.e) || b.e.contains(a.e)) continue
        // the actions of a phone and a toast stay in their place while the page goes by under them: what is under them now is measured below, in the middle of the window
        if ((a.e.closest(OVER) === null) !== (b.e.closest(OVER) === null)) continue
        const across = Math.min(a.r.right, b.r.right) - Math.max(a.r.left, b.r.left)
        const down = Math.min(a.r.bottom, b.r.bottom) - Math.max(a.r.top, b.r.top)
        if (across > 1 && down > 1) faults.push(`${name(a.e)} and ${name(b.e)} lie over each other`)
      }
    }

    for (const e of controls) {
      // the edge of the sidebar, 16 pixels wide, does again what the button of the menu does, which is as large as it should be (2.5.8, "Equivalent")
      if (e.matches('[data-sidebar="rail"]')) continue
      e.scrollIntoView({ block: 'center', inline: 'nearest' })
      const r = e.getBoundingClientRect()
      const [x, y] = [(r.left + r.right) / 2, (r.top + r.bottom) / 2]
      if (x < 12 || x > window.innerWidth - 12) continue // a column of the table that is scrolled out of sight
      // the four corners of 24 by 24 pixels around the middle belong to the control (a link of a row covers its row)
      const own = [-11.5, 11.5].flatMap((dx) => [-11.5, 11.5].map((dy) => document.elementFromPoint(x + dx, y + dy))).every((at) => at !== null && (e === at || e.contains(at)))
      if (!own) faults.push(`${name(e)} (${String(Math.round(r.width))} by ${String(Math.round(r.height))}) does not have 24 by 24 pixels of its own`)
      const cut = e.matches('[data-slot="button"], [data-sidebar="menu-button"], [data-sidebar="menu-sub-button"], [role^="menuitem"]')
      if (cut && [e, ...e.querySelectorAll('*')].some((part) => getComputedStyle(part).overflowX !== 'visible' && part.scrollWidth > part.clientWidth + 1)) faults.push(`the text of ${name(e)} is cut`)
    }
    window.scrollTo(0, 0)
    return faults
  }, PANEL)
}

/**
 * Types a text in a box and sees that it stays there. Twice, on a slow machine alone, a box was empty a moment after it was filled, and why is not known: so what
 * happened to it is told where that comes again. Call `tellsOfTyping` before the page is opened.
 */
export async function typeAndKeep(box: Locator, text: string) {
  await box.fill(text)
  await box.page().waitForTimeout(300) // (a wait for the text would be content with a text that goes again)
  const held = await box.inputValue()
  if (held !== text) throw new Error(`the box lost what was typed in it, and holds ${String(held.length)} letters: ${JSON.stringify(await box.page().evaluate(() => (window as unknown as { told?: unknown[] }).told?.slice(-40)))}`)
}
/** Keeps what happens to the boxes of a page: what has the focus, what is typed, what a script sets, and which come and go. */
export const tellsOfTyping = (page: Page) =>
  page.addInitScript(() => {
    const told: unknown[] = []
    ;(window as unknown as { told: unknown[] }).told = told
    const numbers = new WeakMap<Element, number>()
    let last = 0
    const say = (what: string, of: EventTarget | null) => {
      if (!(of instanceof Element)) return
      if (!numbers.has(of)) numbers.set(of, ++last)
      told.push([Math.round(performance.now()), what, `${of.tagName}${String(numbers.get(of))}`])
    }
    for (const kind of ['focusin', 'focusout', 'beforeinput', 'input']) addEventListener(kind, (event) => { say(kind, event.target) }, true)
    const value = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')
    if (value !== undefined) Object.defineProperty(HTMLTextAreaElement.prototype, 'value', { ...value, set(text: string) { say(`set to ${String(text.length)}`, this as Element); value.set?.call(this, text) } })
    new MutationObserver((all) => {
      for (const { addedNodes, removedNodes } of all) {
        for (const [what, nodes] of [['came', addedNodes], ['went', removedNodes]] as const) {
          for (const node of nodes) if (node instanceof Element) for (const box of [node, ...node.querySelectorAll('textarea')]) if (box.matches('textarea')) say(what, box)
        }
      }
    }).observe(document, { childList: true, subtree: true })
  })
