// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the first day with what `z0 init` makes, for a person to look at: Z0_UI_PICTURES=<folder> with TestTheFirstMinutesInABrowser of cmd/z0. They are no
// test: nothing compares them.
import type { Page } from '@playwright/test'
import { choice, heading, putInForce, readIt } from './choose'
import { comeIn, firstInvoice, firstSignIn, inviteByPage, main, menu, owner, smallOnes, toast } from './first'
import { call, expect, test } from './page'
import { fill } from './people'
import { field } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

/** The page as it is, on a phone and on a desk, light and dark. `then` opens what a page of another size has closed. */
async function take(page: Page, name: string, then: (page: Page, phone: boolean) => Promise<void> = () => Promise.resolve(), whole = false): Promise<void> {
  for (const [width, height] of [[390, 844], [1440, 900]] as const) {
    await page.setViewportSize({ width, height })
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      if (!(await page.getByRole('dialog').or(page.getByRole('alertdialog')).or(page.locator('[data-sonner-toast]')).first().isVisible())) await page.reload()
      await page.waitForLoadState('networkidle')
      await then(page, width < 768)
      await page.evaluate(() => document.fonts.ready)
      await page.screenshot({ path: `${folder}/${name}-${String(width)}-${colorScheme}.png`, fullPage: whole })
    }
  }
}

/** The menu of the page, with the group of the system open. */
const withSystem = async (page: Page, phone: boolean) => {
  if (phone && !(await menu(page).isVisible())) await page.getByRole('button', { name: 'Open or close the menu' }).click()
  const system = menu(page).getByRole('button', { name: /^System/ })
  if ((await system.count()) > 0 && (await system.getAttribute('aria-expanded')) === 'false') await system.click()
}

test('the first day', async ({ page, browser, watch }) => {
  test.setTimeout(600_000)
  watch.forgive(/./)
  await firstSignIn(page)
  await expect(heading(page, 'Invoices are not open yet', 2)).toBeVisible()
  await take(page, 'invoices-closed')
  await take(page, 'menu-owner-closed', withSystem)
  await page.goto('/app/decisions/new?resource=invoice')
  await expect(choice(page, 'Each their own')).toBeVisible()
  await take(page, 'invoices-choose', async () => choice(page, 'Each their own').click(), true)
  await readIt(page)
  await take(page, 'invoices-read', undefined, true)
  await putInForce(page)
  await page.goto('/app/invoices/new')
  await take(page, 'invoice-new', async () => fill([field(page, 'Customer'), 'Florist'], [field(page, 'Amount'), '1,250']).then(() => field(page, 'Customer').focus()))
  await page.goto('/app/invoices')
  await page.waitForURL(/invoices/)
  await firstInvoice(page, 'Florist')
  await page.getByRole('button', { name: 'Approve' }).click()
  await expect(main(page).getByRole('list', { name: 'What happened' }).getByRole('listitem')).toHaveCount(2)
  await take(page, 'invoice-approved-owner', undefined, true)
  const bob = `bob.${owner}`
  await page.setViewportSize({ width: 390, height: 844 })
  const link = await inviteByPage(page, bob)
  await take(page, 'invitation-made')
  await page.goto('/app/invitations/new')
  await take(page, 'invitation-new')
  await page.goto('/app/users')
  await take(page, 'users-one-to-come')

  const other = await (await browser.newContext({ viewport: { width: 390, height: 844 }, locale: 'en-GB', reducedMotion: 'reduce' })).newPage()
  await comeIn(other, link, bob)
  await firstInvoice(other, 'Bakery', '80.00')
  await expect(toast(other)).toBeVisible()
  await other.screenshot({ path: `${folder}/message-390-light.png` })
  await other.getByRole('button', { name: 'More actions' }).click()
  await other.screenshot({ path: `${folder}/message-under-menu-390-light.png` })
  await other.keyboard.press('Escape')
  await take(other, 'invoice-helper')
  await take(other, 'menu-helper', withSystem)
  const [mine] = (await call(other, 'GET', '/invoices')).body['items'] as { id: string }[]
  await other.goto(`/app/invoices/${mine?.id ?? ''}/edit`)
  await take(other, 'invoice-edit-helper')

  const { rule, version } = await smallOnes(page)
  await page.goto('/app/invoices')
  await take(page, 'menu-owner-rule-waits', withSystem)
  await page.goto('/app/decisions')
  await take(page, 'rules')
  await page.goto(`/app/decisions/${rule}`)
  await take(page, 'rule-waits', undefined, true)
  await page.goto(`/app/decision_versions/${version}`)
  await take(page, 'rule-version', undefined, true)
  await take(page, 'rule-question', async () => {
    if ((await page.getByRole('alertdialog').count()) === 0) await main(page).getByRole('button', { name: 'Put in force…' }).click()
    await expect(page.getByRole('alertdialog').getByRole('button', { name: 'Put in force' })).toHaveAttribute('aria-disabled', 'false')
  })
  await page.goto('/app/audits')
  await take(page, 'trail')
  await page.goto('/app/invoices')
  await take(page, 'search-none', async () => {
    if ((await page.getByRole('combobox').count()) > 0) return
    await page.keyboard.press('ControlOrMeta+k')
    await page.getByRole('combobox').fill('florist')
  })
})
