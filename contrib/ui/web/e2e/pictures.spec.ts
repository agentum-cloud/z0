// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the screens, for a person to look at: `sh scripts/pictures.sh <folder>`. They are no test: nothing compares them.
import type { Page } from '@playwright/test'
import { type Screen, expect, field, inLargeText, make, open, restoreOf, screenOf, scrollToRow30, send, showEdit, showList, showLongActions, showOrder, test } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

const WINDOWS = [
  { width: 390, height: 844 },
  { width: 768, height: 1024 },
  { width: 1440, height: 900 },
]

const screen = (name: string) => screenOf(name).show

/** Opens the filter of a field: its panel on a desk, its part of the sheet where the list is narrow. */
const filter = (name: string) => async (page: Page) => {
  await open(page, 'alice', '/orders?status_in=paid,shipped&total_gte=20000')
  await expect(page.getByText('Rows 1 to 50. There are more.')).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
  const sheet = page.getByRole('button', { name: /^Filters/ })
  if (await sheet.isVisible()) await sheet.click()
  await page.getByRole('button', { name: new RegExp(`^${name}`) }).click()
  await page.waitForTimeout(400) // the choices are read
}

const list = async (page: Page, asked = '') => {
  await open(page, 'alice', `/orders${asked}`)
  await expect(page.getByText('Rows 1 to 50. There are more.')).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

const PICTURES = {
  list: (page: Page) => list(page),
  'list-scrolled': async (page: Page) => {
    await list(page)
    await scrollToRow30(page)
  },
  'list-large-text': async (page: Page) => {
    await list(page)
    await inLargeText(page)
  },
  'list-loading': async (page: Page) => {
    await page.route(/\/app\/api\/orders\?/, () => undefined) // the answer never comes
    await open(page, 'alice', '/orders')
    await expect(page.locator('[data-slot="skeleton"]').first()).toBeVisible()
  },
  'list-contrast-theme': async (page: Page) => {
    await page.emulateMedia({ forcedColors: 'active' })
    await list(page)
    await page.keyboard.press('Tab')
    await page.locator('a[data-row]').nth(2).focus()
  },
  'choices-contrast-theme': async (page: Page) => {
    await page.emulateMedia({ forcedColors: 'active' })
    await filter('Placed at')(page)
    await page.getByRole('button', { name: 'Last 7 days' }).click()
    await page.getByRole('button', { name: /^Placed at/ }).click()
    await page.keyboard.press('Tab')
  },
  'list-printed': async (page: Page) => {
    await list(page)
    await page.emulateMedia({ media: 'print' })
  },
  'record-printed': async (page: Page) => {
    await showOrder(page)
    await page.emulateMedia({ media: 'print' })
  },
  'record-long-actions': showLongActions,
  'filters-on': (page: Page) => list(page, '?status_in=paid,shipped&total_gte=20000&placed_at_null=false&sort=-updated_at'),
  'filter-status': filter('Status'),
  'filter-customer': filter('Customer'),
  'filter-day': filter('Placed at'),
  'filter-half-a-day': async (page: Page) => {
    await filter('Placed at')(page)
    await page.getByLabel('From').click()
    await page.keyboard.type('1709')
    await page.keyboard.press('Enter')
    await expect(page.getByRole('alert')).toBeVisible()
  },
  'nothing-found': screen('a list with nothing found'),
  'address-left-out': screen('a list at an address that does not fit it'),
  'end-of-page': async (page: Page) => {
    await list(page)
    await page.getByRole('button', { name: 'Next' }).click()
    await expect(page.getByText('Rows 51 to 100. There are more.')).toBeVisible()
    await page.getByRole('button', { name: 'Previous' }).scrollIntoViewIfNeeded()
  },
  'two-fields': screen('a list searched by one of two fields'),
  columns: screen('the columns, open'),
  record: screen('a record with its actions'),
  'record-menu': screen('the other actions of a record, open'),
  'record-lists': screen('a record with the lists it leads to'),
  'record-running': async (page: Page) => {
    await showOrder(page)
    await page.route('**/pay', () => undefined) // the answer never comes
    await page.getByRole('button', { name: 'Pay' }).click()
    await expect(page.getByRole('main').getByRole('button', { name: 'Working…' })).toBeVisible()
  },
  'record-done': async (page: Page) => {
    await showOrder(page)
    await page.getByRole('button', { name: 'Pay' }).click()
    await expect(page.getByText(/^Done: Pay/)).toBeVisible()
    await page.waitForTimeout(400)
  },
  'ask-high-impact': screen('the question before an action with a high impact, open'),
  // as it is for its first half second, which is over before a picture is taken: the button is pale by this attribute alone
  'ask-unread': async (page: Page, watch: Parameters<Screen['show']>[1]) => {
    await screen('the question before an action with a high impact, open')(page, watch)
    await page.getByRole('button', { name: /^Cancel LAN-/ }).evaluate((yes) => {
      yes.setAttribute('aria-disabled', 'true')
    })
  },
  'ask-delete': screen('the question before a delete, open'),
  'ask-delete-belongs': screen('the question before a delete of a record that others name, open'),
  'ask-erase': screen('the question before an erase, open'),
  deleted: async (page: Page, watch: Parameters<Screen['show']>[1]) => {
    await screen('a record that was deleted a moment ago')(page, watch)
    await page.waitForTimeout(400)
  },
  erased: screen('a record that was erased'),
  'trouble-changed': screen('an action on a record that somebody changed first, open'),
  'trouble-unknown': screen('an action nobody knows the end of, open'),
  'trouble-refused': screen('an action a rule refuses, open'),
  'trouble-referenced': screen('a delete that another record refuses, open'),
  'trouble-sign-in': screen('an action that asks for a new sign-in, open'),
  'trouble-another-person': screen('an action on the page of somebody who is not signed in any more, open'),
  'row-menu': screen('the actions of a row, open'),
  'row-deleted': async (page: Page) => {
    const made = [await make(page), await make(page), await make(page)]
    await open(page, 'lan', '/orders?number_contains=LAN-')
    const name = made[1]?.order.name ?? ''
    await page.getByRole('button', { name: `Actions: ${name}` }).click()
    await page.getByRole('menuitem', { name: 'Delete…' }).click()
    await page.getByRole('button', { name: `Delete ${name}` }).click()
    await expect(restoreOf(page)).toBeVisible()
    await page.waitForTimeout(400)
  },
  'form-new': screen('a new order'),
  'form-every-kind': screen('a new claim, which has every kind of field'),
  'form-every-kind-below': async (page: Page, watch: Parameters<Screen['show']>[1]) => {
    await screen('a new claim, which has every kind of field')(page, watch)
    await field(page, 'Parts').fill('{"serial": 9007199254740993}')
    await field(page, 'Photo').setInputFiles({ name: 'ảnh vỡ.png', mimeType: 'image/png', buffer: Buffer.alloc(300_000, '\x89PNG\r\n\x1a\n', 'latin1') })
    await expect(page.getByText(/^ảnh vỡ.png \(/)).toBeVisible()
    await page.evaluate(() => {
      window.scrollTo(0, 10_000)
    })
  },
  'form-faults': screen('a form with a fault at every field'),
  'form-edit': screen('an edit'),
  'form-both-changed': screen('an edit of a record that somebody changed first'),
  'form-both-changed-below': async (page: Page, watch: Parameters<Screen['show']>[1]) => {
    await screen('an edit of a record that somebody changed first')(page, watch)
    await page.getByText('Somebody else has changed this too').last().scrollIntoViewIfNeeded()
  },
  'form-lost-text': screen('an edit of a field that may not be written any more'),
  'form-secret-and-file': async (page: Page, watch: Parameters<Screen['show']>[1]) => {
    await screen('a new claim, which has every kind of field')(page, watch)
    await field(page, 'Photo').setInputFiles({ name: 'a.png', mimeType: 'image/png', buffer: Buffer.alloc(1024 * 1024 + 1) })
    await field(page, 'Pin').fill('hoa sen')
    await page.getByRole('button', { name: 'Show: Pin' }).scrollIntoViewIfNeeded()
  },
  'form-start-over': async (page: Page, watch: Parameters<Screen['show']>[1]) => {
    await screen('a form that has back what was typed')(page, watch)
    await page.getByRole('button', { name: 'Start over' }).click()
    await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
  },
  'form-unknown': screen('a form nobody knows the end of'),
  'form-signed-out': screen('a form whose session has ended'),
  'form-draft': screen('a form that has back what was typed'),
  'form-leave': screen('the question before what was typed is left, open'),
  'form-choices': screen('the choices of a record for a form, open'),
  'form-action': screen('an action that takes a value, open'),
  'form-action-again': screen('an action that has back what was typed, open'),
  'form-not-offered': screen('an edit of a record that cannot be changed'),
  'form-refused': async (page: Page, watch: Parameters<Screen['show']>[1]) => {
    watch.forgive(/403/)
    await showEdit(page)
    await field(page, 'Total').fill('7')
    await page.route('**/app/api/orders/*', (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 403, contentType: 'application/problem+json', body: '{"status":403,"title":"Forbidden","code":"forbidden","row":"needs-a-second-person"}' }) : route.continue()))
    await send(page, 'Save')
    await expect(page.getByRole('alert')).toBeVisible()
  },
  masked: screen('a list with fields the person may not see'),
  empty: screen('an empty list'),
  system: screen('a list of the system'),
  'no-access': screen('a person who may list nothing'),
  missing: screen('an address that does not exist'),
  failed: screen('a first load that failed'),
  'other-version': screen('a page written for another version'),
  // on a phone the sheet, on a desk the menu of the person
  menu: async (page: Page) => {
    await showList(page)
    const phone = (page.viewportSize()?.width ?? 0) < 768
    if (phone) await page.getByRole('button', { name: 'Open or close the menu' }).click()
    await page.getByRole('button', { name: 'System' }).click()
    if (!phone) await page.getByRole('button', { name: /phuong@example.com/ }).click()
  },
  folded: async (page: Page) => {
    await showList(page)
    await page.getByRole('main').getByRole('button', { name: 'Open or close the menu' }).click()
    await page.getByRole('main').getByRole('heading', { level: 1 }).click()
  },
}

for (const [name, show] of Object.entries(PICTURES)) {
  for (const viewport of WINDOWS) {
    if (name === 'folded' && viewport.width < 1440) continue // a phone has no folded sidebar, and on a small tablet it is folded at first
    if (name === 'columns' && viewport.width < 1440) continue // nor a list with no room for a table a choice of columns
    for (const colorScheme of ['light', 'dark'] as const) {
      test.describe(() => {
        test.use({ viewport, colorScheme, deviceScaleFactor: 2 })
        test(`${name}-${String(viewport.width)}-${colorScheme}`, async ({ page, watch }) => {
          await show(page, watch)
          await page.evaluate(() => document.fonts.ready)
          await page.screenshot({ path: `${folder}/${name}-${String(viewport.width)}-${colorScheme}.png` })
        })
      })
    }
  }
}
