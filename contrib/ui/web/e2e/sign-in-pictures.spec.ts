// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the pages of the sign-in, for a person to look at: `sh scripts/pictures.sh <folder> identity`. They are no test: nothing compares them.
import { expect, test } from './page'
import { PAGES, type SignInPage, heading, older, person, signIn } from './people'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

const SHOTS: readonly SignInPage[] = [
  ...PAGES,
  {
    name: 'app',
    show: async (page) => {
      await signIn(page, await person(page))
      await expect(page.getByRole('row')).toHaveCount(2)
    },
  },
  {
    name: 'step-up-new-sign-in',
    show: async (page, watch) => {
      watch.forgive(/401/)
      const who = await person(page)
      await signIn(page, who)
      await older(page, who)
      await page.getByRole('row').nth(1).getByRole('link').click()
      await heading(page, 'Sign in again to go on')
    },
  },
  {
    name: 'step-up-second-factor',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await signIn(page, await person(page))
      await page.goto('/app/oauth_grants')
      await expect(page.getByRole('heading', { level: 2, name: 'Sign in again to go on' })).toBeVisible()
    },
  },
]

for (const { name, show } of SHOTS) {
  for (const viewport of [
    { width: 390, height: 844 },
    { width: 1440, height: 900 },
  ]) {
    for (const colorScheme of ['light', 'dark'] as const) {
      test.describe(() => {
        test.use({ viewport, colorScheme, deviceScaleFactor: 2 })
        test(`${name}-${String(viewport.width)}-${colorScheme}`, async ({ page, watch }) => {
          await show(page, watch)
          await page.evaluate(() => document.fonts.ready)
          await page.screenshot({ path: `${folder}/${name}-${String(viewport.width)}-${colorScheme}.png`, fullPage: true })
        })
      })
    }
  }
}
