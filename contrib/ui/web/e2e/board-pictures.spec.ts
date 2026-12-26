// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the page of examples/ui-page, for a person to look at: `sh scripts/pictures.sh <folder> ui-page`. They are no test: nothing compares them.
import type { Page } from '@playwright/test'
import { BOARD, card, showBoard } from './board'
import { expect, test } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''
const WINDOWS = [
  { width: 390, height: 844 },
  { width: 768, height: 1024 },
  { width: 1440, height: 900 },
]
type Show = (page: Page, watch: Parameters<(typeof BOARD)[number]['show']>[1]) => Promise<void>
const screen = (name: string): Show => BOARD.find((one) => one.name === name)?.show ?? (() => Promise.reject(new Error(`no screen is called ${name}`)))

const PICTURES: Readonly<Record<string, Show>> = {
  board: screen('the board'),
  loading: screen('the board while it is read'),
  empty: screen('the board with no bike in the shop'),
  failed: screen('the board that cannot be read'),
  refused: screen('a move a rule refuses, open'),
  'moved-first': screen('a move of a card that somebody moved first, open'),
  'not-theirs': screen('a page that is not theirs'),
  'no-screen': screen('a page the bundle has no screen for'),
  menu: async (page) => {
    await showBoard(page)
    await card(page, 'R-1041').getByRole('button', { name: 'Actions: R-1041' }).click()
    await expect(page.getByRole('menu')).toBeVisible()
  },
}

for (const [name, show] of Object.entries(PICTURES)) {
  for (const viewport of WINDOWS) {
    for (const colorScheme of ['light', 'dark'] as const) {
      test.describe(() => {
        test.use({ viewport, colorScheme })
        test(`${name} ${String(viewport.width)} ${colorScheme}`, async ({ page, watch }) => {
          watch.forgive(/./)
          await show(page, watch)
          await page.waitForTimeout(400)
          await page.screenshot({ path: `${folder}/${name}-${String(viewport.width)}-${colorScheme}.png`, fullPage: name === 'board' }) // (what lies over a page is as large as the window, and no larger)
        })
      })
    }
  }
}

// the one of docs/ui.md: `sh scripts/pictures.sh <folder> readme`
test.describe(() => {
  test.use({ viewport: { width: 1200, height: 660 }, deviceScaleFactor: 2 })
  test('readme: the board', async ({ page }) => {
    await showBoard(page)
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme })
      await expect(page.locator('html')).toHaveClass(colorScheme)
      await page.waitForLoadState('networkidle')
      await page.screenshot({ path: `${folder}/board-${colorScheme}.png`, animations: 'disabled' })
    }
  })
})
