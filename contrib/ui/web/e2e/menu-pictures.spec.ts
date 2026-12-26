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
  'menu-contrast-theme': async (page) => {
    await at('lee', '/payment_runs')(page)
    await page.emulateMedia({ forcedColors: 'active' })
  },
}

takeAll(PICTURES)
