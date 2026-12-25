// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the rules and the approvals, for a person to look at: `sh scripts/pictures.sh <folder> erp`. They are no test: nothing compares them.
import type { Page } from '@playwright/test'
import { SCREENS, ask, call, newVersion, open, quoteOf, settled, vote } from './erp'
import { type Screen, expect, test } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

const screen = (name: string): Screen['show'] => {
  const found = SCREENS.find((one) => one.name === name)
  if (found === undefined) throw new Error(`no screen is called ${name}`)
  return found.show
}

/** Another owner is asked to let small discounts through without a vote. */
const smallDiscounts = (page: Page) => newVersion(page, 'quote', { was: '10}', will: '15}' }, 'Allow small discounts without a vote')
const asked = async (page: Page) => {
  const version = await smallDiscounts(page)
  return { version, request: await ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id }) }
}

/** The rule of a resource as the application ships it. */
async function ruleOf(page: Page, resource: string): Promise<void> {
  const { items } = await call(page, 'owner', 'GET', `/decisions?resource=${resource}`)
  await open(page, 'owner', `/decisions/${String((items as readonly { id: string }[])[0]?.id)}`)
  await expect(page.getByRole('heading', { name: 'Allowed when' })).toBeVisible()
}

const PICTURES: Readonly<Record<string, Screen['show']>> = {
  approvals: screen('the approvals'), // (first: each of the others leaves a request there)
  rules: async (page) => {
    await open(page, 'owner', '/decisions')
    await expect(page.getByRole('list', { name: 'Who may do what' })).toBeVisible()
  },
  rule: async (page) => {
    await open(page, 'owner', (await smallDiscounts(page)).rulePath)
    await expect(page.getByRole('heading', { name: 'Allowed when' })).toBeVisible()
  },
  'rule-version': async (page) => {
    await open(page, 'owner', (await smallDiscounts(page)).path)
    await expect(page.getByRole('button', { name: /^Ask for approval/ })).toBeVisible()
  },
  'rule-version-asked': async (page) => {
    await open(page, 'owner', (await asked(page)).version.path)
    await expect(page.getByRole('link', { name: 'Open the request' })).toBeVisible()
  },
  'rule-version-approved': async (page) => {
    const { version, request } = await asked(page)
    await vote(page, 'bob', request, 'approve')
    await open(page, 'owner', version.path)
    await expect(page.getByRole('button', { name: 'Put in force…' })).toBeVisible()
  },
  'rule-put-in-force': async (page) => {
    const { version, request } = await asked(page)
    await vote(page, 'bob', request, 'approve')
    await open(page, 'owner', version.path)
    await page.getByRole('button', { name: 'Put in force…' }).click()
    await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
  },
  'approval-rule': async (page) => {
    await open(page, 'bob', (await asked(page)).request)
    await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible()
  },
  'approval-exact': async (page) => {
    await open(page, 'bob', (await asked(page)).request)
    await page.getByRole('button', { name: /^Exactly/ }).first().click()
  },
  'approval-alike': screen('a request for a change that reads alike'),
  'approval-new-line': async (page, watch) => {
    await screen('a request to put a version in force')(page, watch)
    await page.getByRole('button', { name: 'Exactly as it is written' }).click()
  },
  'approval-values': async (page) => {
    await open(page, 'lee', await ask(page, 'kim', 'patch_quote', await quoteOf(page, 25), { discount_pct: 20, subject: 'Thirty tables for the hotel' }))
    await page.getByRole('button', { name: /^Exactly/ }).click()
  },
  'approval-record': async (page) => {
    await open(page, 'lee', await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25)))
    await expect(page.getByText('It sets “Status” to “Approved”.')).toBeVisible()
  },
  'approval-unseen': screen('a request that names somebody who may not be seen'),
  'rule-vendor-bill': (page) => ruleOf(page, 'vendor_bill'),
  'rule-payment-run': (page) => ruleOf(page, 'payment_run'),
  'rule-outbound-message': (page) => ruleOf(page, 'outbound_message'),
  'approval-reject': screen('the question why a request is rejected, open'),
  'approval-own': screen('a request of one’s own'),
  'approval-author': async (page) => {
    await open(page, 'sam', await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25)))
    await expect(page.getByText(/^You made or changed this quote/)).toBeVisible()
  },
  'record-waits': async (page) => {
    await open(page, 'kim', `/quotes/${await quoteOf(page, 15)}`)
    await expect(page.getByRole('button', { name: /^Ask for approval/ })).toBeVisible()
  },
  refused: screen('a refusal that leads to its rule, open'),
  menu: async (page) => {
    await open(page, 'owner', '/approval_requests')
    if ((page.viewportSize()?.width ?? 0) <= 768) await page.getByRole('main').getByRole('button', { name: 'Open or close the menu' }).click()
    await page.getByRole('link', { name: 'Flow runs' }).scrollIntoViewIfNeeded()
  },
}

for (const [name, show] of Object.entries(PICTURES)) {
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
          await page.screenshot({ path: `${folder}/${name}-${String(width)}-${colorScheme}.png` })
        })
      })
    }
  }
}
