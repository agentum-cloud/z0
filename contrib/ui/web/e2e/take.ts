// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Takes the pictures of the screens of examples/erp, on a phone, a tablet and a desk, light and dark. They are no test: nothing compares them.
import { settled } from './erp'
import { type Screen, test } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

/** One whose name ends in `-whole` is of the whole page, and the others are of what a person sees first. */
export function takeAll(pictures: Readonly<Record<string, Screen['show']>>): void {
  for (const [name, show] of Object.entries(pictures)) {
    for (const [width, height] of [
      [390, 844],
      [768, 1024],
      [1440, 900],
    ] as const) {
      for (const colorScheme of ['light', 'dark'] as const) {
        test.describe(() => {
          test.use({ viewport: { width, height }, colorScheme, deviceScaleFactor: 2 })
          test(`${name}-${String(width)}-${colorScheme}`, async ({ page, watch }) => {
            await show(page, watch)
            await settled(page)
            await page.waitForLoadState('networkidle') // the names of the people have come
            await page.evaluate(() => document.fonts.ready)
            await page.screenshot({ path: `${folder}/${name}-${String(width)}-${colorScheme}.png`, fullPage: name.endsWith('-whole') })
          })
        })
      }
    }
  }
}
