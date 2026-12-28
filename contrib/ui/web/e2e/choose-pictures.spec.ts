// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the first rules of an app, for a person to look at: `sh scripts/pictures.sh <folder> choose`. They are no test: nothing compares them.
import type { Page } from '@playwright/test'
import { addMember, choice, chooseFor, go, heading, main, openTo, readIt, tick } from './choose'
import { expect, test } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''

/** The page as it is, on a phone and on a desk, light and dark, whole. */
async function take(page: Page, name: string, whole = true): Promise<void> {
  for (const [width, height] of [[390, 844], [1440, 900]] as const) {
    await page.setViewportSize({ width, height })
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await expect(page.locator('html')).toHaveClass(colorScheme)
      await page.waitForLoadState('networkidle')
      await page.evaluate(() => document.fonts.ready)
      await page.screenshot({ path: `${folder}/${name}-${String(width)}-${colorScheme}.png`, fullPage: whole })
    }
  }
}

test('the first rules', async ({ page, watch }) => {
  test.setTimeout(300_000)
  watch.forgive(/./)
  await go(page, 'bob', '/invoices')
  await expect(heading(page, 'Invoices are not open yet', 2)).toBeVisible()
  await take(page, 'closed-helper')
  await go(page, 'lan', '/invoices')
  await expect(heading(page, 'Invoices are not open yet', 2)).toBeVisible()
  await take(page, 'closed-owner')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: 'Open or close the menu' }).click()
  await expect(page.getByRole('navigation', { name: 'Main menu' })).toBeVisible()
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme })
    await page.screenshot({ path: `${folder}/menu-390-${colorScheme}.png` })
  }
  await go(page, 'lan', '/decisions')
  await expect(heading(page, '7 things are not open yet', 2)).toBeVisible()
  await take(page, 'rules')
  await chooseFor(page, 'invoice', 'invoices')
  await take(page, 'choose')
  await choice(page, 'Each their own').click()
  await take(page, 'choose-steps')
  await choice(page, 'Everybody together').click()
  await tick(page, /^Somebody who did not write it/)
  await take(page, 'choose-together')
  await choice(page, 'None fits: have an AI write it').click()
  await take(page, 'choose-ai')
  await choice(page, 'Each their own').click()
  await readIt(page)
  await take(page, 'version')
  await main(page).getByRole('button', { name: 'Put in force…' }).click()
  await expect(page.getByRole('alertdialog').getByRole('button', { name: 'Put in force' })).toHaveAttribute('aria-disabled', 'false')
  await take(page, 'version-question', false)
  await page.getByRole('alertdialog').getByRole('button', { name: 'Put in force' }).click()
  await expect(main(page).getByText('This version is in force.')).toBeVisible()
  await take(page, 'version-in-force')
  await main(page).getByRole('link', { name: 'Go to Invoices' }).click()
  await expect(main(page).getByRole('link', { name: 'New invoice' }).last()).toBeVisible()
  await take(page, 'open')
  await chooseFor(page, 'deed', 'deeds')
  await choice(page, 'Each their own').click()
  await expect(main(page).getByRole('note').first()).toBeVisible()
  await take(page, 'choose-whole')
  await readIt(page)
  await expect(main(page).getByRole('note').first()).toBeVisible()
  await take(page, 'version-whole')
  await chooseFor(page, 'deed_line', 'deed lines')
  await choice(page, 'Each their own').click()
  await take(page, 'choose-part')
  await readIt(page)
  await take(page, 'version-part')
  await openTo(page, 'member', 'members', 'Owners only')
  await addMember(page, 'Dave', 'manager')
  await chooseFor(page, 'product', 'products')
  await choice(page, 'Everybody reads, owners write').click()
  await tick(page, 'The owners, and the people in a list')
  await main(page).getByLabel('The list').selectOption({ label: 'Members' })
  await main(page).getByLabel('Who of them').selectOption({ label: 'Position: Manager' })
  await take(page, 'choose-list')
  await readIt(page)
  await expect(main(page).getByRole('note')).toBeVisible()
  await take(page, 'version-list')
  await openTo(page, 'product', 'products', 'Everybody together')
  await go(page, 'lan', '/decisions')
  await main(page).getByRole('link', { name: 'Products', exact: true }).click()
  await expect(main(page).getByText(/^“Everybody together”, one of the ready-made rules/)).toBeVisible()
  await take(page, 'rule')
  await main(page).getByRole('link', { name: 'Choose another rule' }).click()
  await expect(main(page).getByText(/^There is a rule in force already/)).toBeVisible()
  await choice(page, 'Owners only').click()
  await take(page, 'choose-another')
  await readIt(page)
  await take(page, 'version-another')
})
