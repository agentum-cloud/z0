// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the pages of the sign-in, for a person to look at: `sh scripts/pictures.sh <folder> identity`. They are no test: nothing compares them.
import { expect, test } from './page'
import { PAGES, type SignInPage, ask, authenticator, heading, makePasskey, older, person, showAccount, showStoppedRun, signIn } from './people'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

const SHOTS: readonly SignInPage[] = [
  ...PAGES,
  {
    name: 'passkey-remove-the-only-one',
    show: async (page) => {
      await authenticator(page)
      await signIn(page, await person(page))
      await makePasskey(page, 'My phone')
      await page.getByRole('link', { name: 'Remove My phone' }).click()
      await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
      await expect(page.getByText('It is your only second factor.')).toBeVisible()
    },
  },
  {
    name: 'passkey-waiting',
    show: async (page) => {
      await authenticator(page, false)
      await signIn(page, await person(page))
      await page.goto('/account/passkey')
      await page.getByRole('button', { name: 'Make the passkey' }).click()
      await expect(page.getByRole('status')).toContainText('Waiting for your device')
    },
  },
  {
    name: 'account-lost-device',
    show: async (page) => {
      await signIn(page, await person(page))
      await page.goto('/account')
      await page.getByText('I lost a device').click()
    },
  },
  {
    name: 'recovery-codes-of-a-passkey',
    show: async (page) => {
      await authenticator(page)
      await signIn(page, await person(page))
      await page.goto('/account/passkey')
      await page.getByRole('button', { name: 'Make the passkey' }).click()
      await heading(page, 'Keep your recovery codes')
    },
  },
  {
    name: 'account-with-a-passkey-and-codes',
    show: async (page) => {
      await authenticator(page)
      await signIn(page, await person(page))
      await makePasskey(page, 'My phone')
      await page.goto('/account')
      await expect(page.getByText('10 left.')).toBeVisible()
    },
  },
  {
    name: 'app',
    show: async (page) => {
      await signIn(page, await person(page))
      await expect(page.getByRole('row')).toHaveCount(2)
    },
  },
  {
    name: 'app-your-account',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      if ((page.viewportSize()?.width ?? 0) < 768) await page.getByRole('button', { name: 'Open or close the menu' }).click()
      await page.getByRole('button', { name: who.email }).click()
      await expect(page.getByRole('menuitem', { name: 'Your account' })).toBeVisible()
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
  {
    name: 'record-user',
    show: async (page) => {
      await showAccount(page)
    },
  },
  {
    name: 'record-user-actions',
    show: async (page) => {
      await showAccount(page)
      await page.getByRole('button', { name: 'More actions' }).click()
    },
  },
  {
    name: 'record-user-disable',
    show: async (page) => {
      await showAccount(page)
      await ask(page, 'Disable')
    },
  },
  {
    name: 'record-user-lost',
    show: async (page, watch) => {
      watch.forgive(/./)
      await showAccount(page)
      await page.route('**/reset_factors', async (route) => {
        await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
        await route.abort('connectionreset')
      })
      await (await ask(page, 'Reset factors')).getByRole('button').nth(1).click()
      await expect(page.getByText('We do not know whether it was done')).toBeVisible()
    },
  },
  { name: 'record-run', show: showStoppedRun },
]

for (const { name, show } of SHOTS) {
  for (const viewport of [
    { width: 320, height: 640 },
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
