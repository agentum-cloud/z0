// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the screens, for a person to look at: `sh scripts/pictures.sh <folder>`. They are no test: nothing compares them.
import type { Page } from '@playwright/test'
import { SCREENS, showList, test } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

const WINDOWS = [
  { width: 390, height: 844 },
  { width: 768, height: 1024 },
  { width: 1440, height: 900 },
]

const screen = (name: string) => {
  const found = SCREENS.find((s) => s.name === name)
  if (found === undefined) throw new Error(`no screen is called ${name}`)
  return found.show
}

const PICTURES = {
  list: screen('a list'),
  record: screen('a record'),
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
    if (name === 'folded' && viewport.width < 768) continue // a phone has no folded sidebar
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
