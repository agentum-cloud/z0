// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What every browser test shares: a page that is watched (a violation of the policy, an error of the console or of a script fails the test,
// wherever it came from), the people who sign in, the screens, and the measures of a screen.
import { type Page, test as base, expect } from '@playwright/test'

/** The people of examples/orders/webui_test.go: alice owns every record, carol reads two fields of an order and has no customer, dave may list nothing. */
export type Who = 'alice' | 'carol' | 'dave'

interface Watch {
  /** A line of the console this test causes on purpose: a browser says there that an answer was a 404. A violation of the policy or an error of a script is never forgiven. */
  readonly forgive: (line: RegExp) => void
}

export const test = base.extend<{ watch: Watch }>({
  watch: [
    async ({ page }, use) => {
      const seen: string[] = []
      const forgiven: RegExp[] = []
      page.on('console', (message) => {
        if (message.type() === 'error') seen.push(`console: ${message.text()}`)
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
    },
    { auto: true },
  ],
})

export { expect }

/** Signs in as `who` through the login of the test and opens `path` of the app. */
export async function open(page: Page, who: Who, path: string): Promise<void> {
  await page.goto(`/login?as=${who}&return=${encodeURIComponent(`/app${path}`)}`)
}

/** Makes the window a phone's, and waits until the page has seen it: the sidebar of a desk is gone. */
export async function onPhone(page: Page, size = { width: 390, height: 844 }): Promise<void> {
  await page.setViewportSize(size)
  await expect(page.locator('[data-slot="sidebar-container"]')).toHaveCount(0)
}

const NOWHERE = '/orders/00000000-0000-4000-8000-000000000000'

export interface Screen {
  readonly name: string
  /** Opens the screen and waits until it is whole. */
  readonly show: (page: Page, watch: Watch) => Promise<void>
}

const heading = (page: Page, name: string) => expect(page.getByRole('heading', { level: 1, name })).toBeVisible()

/** The answer of the API to the first read of the orders, in place of the app's. */
const answer = (page: Page, how: 'fails' | 'is cut') =>
  page.route('**/app/api/orders', (route) =>
    how === 'is cut' ? route.abort() : route.fulfill({ status: 503, contentType: 'application/problem+json', body: JSON.stringify({ code: 'unavailable', status: 503, title: 'Service Unavailable', detail: 'The database is starting.' }) }),
  )

export async function showList(page: Page): Promise<void> {
  await open(page, 'alice', '/orders')
  await expect(page.getByRole('row')).toHaveCount(51)
  await expect(page.getByRole('cell', { name: 'Loading' })).toHaveCount(0) // the names of the customers have come
}

export async function showRecord(page: Page): Promise<void> {
  await showList(page)
  await page.getByRole('row').nth(1).getByRole('link').click()
  await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

export const SCREENS: readonly Screen[] = [
  { name: 'a list', show: showList },
  { name: 'a record', show: showRecord },
  {
    name: 'a list with fields the person may not see',
    show: async (page) => {
      await open(page, 'carol', '/orders')
      await expect(page.getByRole('columnheader')).toHaveText(['Number', 'Status', 'Updated'])
    },
  },
  {
    name: 'an empty list',
    show: async (page) => {
      await open(page, 'carol', '/customers')
      await expect(page.getByRole('heading', { name: 'Nothing here yet' })).toBeVisible()
    },
  },
  {
    name: 'a list of the system',
    show: async (page) => {
      await open(page, 'alice', '/decisions')
      await expect(page.getByRole('table')).toBeVisible()
    },
  },
  {
    name: 'a record with a value of JSON',
    show: async (page) => {
      await open(page, 'alice', '/decision_versions')
      await page.getByRole('row').nth(1).getByRole('link').click()
      await expect(page.locator('dd pre').first()).toBeVisible()
      await expect(page.getByText('Loading')).toHaveCount(0)
    },
  },
  {
    name: 'the group of the system, open',
    show: async (page) => {
      await showList(page)
      await page.getByRole('navigation', { name: 'Main menu' }).getByRole('button', { name: 'System' }).click()
      await expect(page.getByRole('link', { name: 'Decisions' })).toBeVisible()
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
      await open(page, 'alice', '/orders/new')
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
  {
    name: 'a next page after the session has ended',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await showList(page)
      await page.context().clearCookies()
      await page.getByRole('button', { name: 'Load more' }).click()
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
        await route.fulfill({ response, body: (await response.text()).replace('"version":1,', '"version":7,') })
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
    name: 'the menu of the person, open',
    show: async (page) => {
      await showList(page)
      await page.getByRole('button', { name: /phuong@example.com/ }).click()
      await expect(page.getByRole('menu')).toBeVisible()
    },
  },
]

/** The controls of a screen. The links of the rows of a table are data, each the same as the others; any other control in a row is taken from the first. */
export const CONTROLS = ':is(a[href], button, input, select, textarea, [role^="menuitem"]):not(td a[href], tbody tr:not(:first-child) *)'

/**
 * What is wrong with the way a screen lies: the page scrolls sideways; two controls lie over each other; a control gives less than 24 by 24 CSS
 * pixels to a finger (WCAG 2.2, 2.5.8), or something lies over it; the text of a button is cut. With a sheet or a menu open, only it is measured:
 * what is behind it cannot be reached.
 */
export function geometry(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const faults: string[] = []
    const root = document.documentElement
    if (root.scrollWidth > root.clientWidth) {
      const wide = [...document.querySelectorAll('body *')].filter((e) => e.getBoundingClientRect().right > root.clientWidth + 1).slice(0, 3)
      faults.push(`the page is ${String(root.scrollWidth)}px wide in a window of ${String(root.clientWidth)}px: ${wide.map((e) => `${e.tagName}.${e.className}`).join(' | ')}`)
    }
    const scope = document.querySelector('[role="menu"], [role="dialog"]') ?? document.body
    const controls = [...scope.querySelectorAll<HTMLElement>('a[href], button, [role^="menuitem"]')].filter((e) => e.checkVisibility() && e.getBoundingClientRect().width > 1)
    if (controls.length === 0) faults.push('no control was found: nothing was measured')
    const name = (e: HTMLElement) => `"${(e.getAttribute('aria-label') ?? e.innerText).trim().slice(0, 40)}"`

    const boxes = controls.map((e) => ({ e, r: e.getBoundingClientRect() }))
    for (const [i, a] of boxes.entries()) {
      for (const b of boxes.slice(i + 1)) {
        if (a.e.contains(b.e) || b.e.contains(a.e)) continue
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
  })
}
