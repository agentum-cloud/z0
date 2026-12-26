// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the menu of examples/erp, for a person to look at: `sh scripts/pictures.sh <folder> menu`. They are no test: nothing compares them.
import type { Page } from '@playwright/test'
import { type Who, ask, open, quoteOf } from './erp'
import { type Screen, expect } from './page'
import { takeAll } from './take'

const menu = (page: Page) => page.getByRole('navigation', { name: 'Main menu' })
const toggle = (page: Page) => page.getByRole('main').getByRole('button', { name: 'Open or close the menu' })
const isDesk = (page: Page) => (page.viewportSize()?.width ?? 0) >= 768

/** The menu at a page, unfolded on a tablet and in its sheet on a phone, with these of its buttons pressed. */
const at = (who: Who, path: string, ...presses: readonly string[]) => async (page: Page) => {
  await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25)).catch(() => undefined) // (something waits)
  await open(page, who, path)
  if ((page.viewportSize()?.width ?? 0) < 944) await toggle(page).click()
  for (const name of presses) await menu(page).getByRole('button', { name, exact: true }).click()
  await page.mouse.move(900, 700)
  await page.locator('[data-sidebar="content"]').evaluate((e) => { e.scrollTop = 0 })
  if (who === 'lee') await expect(menu(page).getByRole('link', { name: /^Approvals \d/ })).toBeVisible()
}
const folded = (path: string, press?: string) => async (page: Page) => {
  await open(page, 'lee', path)
  if (!isDesk(page)) return
  if ((page.viewportSize()?.width ?? 0) >= 944) await toggle(page).click()
  if (press !== undefined) await menu(page).getByRole('button', { name: press, exact: true }).click()
}

const PICTURES: Readonly<Record<string, Screen['show']>> = {
  'menu': at('lee', '/payment_runs'),
  'menu-as-the-mock-up': at('lee', '/payment_runs', 'People', 'Stock', 'Purchasing'),
  'menu-parent-closed': at('lee', '/payment_runs', 'Payments'),
  'menu-system': at('owner', '/decisions'),
  'menu-folded': folded('/quotes'),
  'menu-panel': folded('/payment_runs', 'Payments'),
  'menu-search': async (page) => {
    await open(page, 'lee', '/quotes')
    await page.keyboard.press('Control+k')
    await page.keyboard.type('pay')
    await expect(page.getByRole('option').first()).toBeVisible()
  },
  'tones': async (page) => {
    await open(page, 'lee', '/quotes')
  },
  // two groups of which one is closed, and two lists that are in none, as in a program that has just got a new resource
  'menu-in-no-group': async (page) => {
    await page.route('**/app/customers', async (route) => {
      const headers = { ...route.request().headers(), 'sec-fetch-site': 'none', 'sec-fetch-mode': 'navigate', 'sec-fetch-dest': 'document' }
      const response = await route.fetch({ headers })
      const link = (label: string) => ({ path: `/${label.toLowerCase()}`, label, one: label })
      const menus = [{ group: 'Sell', icon: '', system: false, links: [link('Quotes'), link('Customers')] }, { group: 'Buy', icon: '', system: false, links: [link('Vendors'), link('Receipts')] }, { group: '', icon: '', system: false, links: [link('Tickets'), link('Workspaces')] }]
      await route.fulfill({ response, body: (await response.text()).replace(/"menus":\[.*?\],"icons"/, () => `"menus":${JSON.stringify(menus)},"icons"`) })
    })
    await open(page, 'lee', '/quotes')
    await page.goto('/app/customers')
    if ((page.viewportSize()?.width ?? 0) < 944) await toggle(page).click()
    await menu(page).getByRole('button', { name: 'Buy', exact: true }).click()
    await page.mouse.move(900, 700)
  },
  'menu-contrast-theme': async (page) => {
    await at('lee', '/payment_runs')(page)
    await page.emulateMedia({ forcedColors: 'active' })
  },
}

takeAll(PICTURES)
