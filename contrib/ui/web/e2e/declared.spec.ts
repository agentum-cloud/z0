// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What an application says of its screens in Go (examples/erp/z0/app/screens.go): the groups of the menu, the columns of a list, the groups of a record and of
// its form, and a resource the menu does not have. Each screen of it is looked at (looks.ts) and every control on it pressed.
import type { Page } from '@playwright/test'
import { DECLARED, call, open, quoteOf, settled, title } from './erp'
import { lookAtAll } from './looks'
import { expect, field, onPhone, pressEveryControl, send, test } from './page'

const menu = (page: Page) => page.getByRole('navigation', { name: 'Main menu' })
const group = (page: Page, name: string) => menu(page).getByRole('button', { name, exact: true })
const place = (page: Page, name: string) => menu(page).getByRole('link', { name, exact: true })
const toggle = (page: Page) => page.getByRole('main').getByRole('button', { name: 'Open or close the menu' })

test.use({ viewport: { width: 1440, height: 900 } })

test('the groups of the menu open and close, with the mouse and with the keyboard, and are the next time as they were left', async ({ page }) => {
  await open(page, 'sam', '/contracts')
  await title(page, 'Contracts')
  await expect(menu(page).getByRole('button')).toHaveText(['Sales', 'Contracts', 'Shop', 'Lead routing', 'Money', 'Payments', 'Accounting', 'Purchasing', 'Stock', 'People', 'Access', 'Payroll', 'Support', 'Agents']) // ("Connections" is of what sam may not list)
  for (const section of ['Sales', 'Money', 'Purchasing', 'Stock', 'People', 'Support']) await expect(group(page, section)).toHaveAttribute('aria-expanded', 'true')
  await expect(group(page, 'Contracts')).toHaveAttribute('aria-expanded', 'true') // the page is in it
  await expect(place(page, 'All contracts')).toHaveAttribute('aria-current', 'page')
  await expect(place(page, 'Payment runs')).toHaveCount(0)

  await group(page, 'Payments').click()
  await place(page, 'Payment runs').click()
  await title(page, 'Payment runs')
  await group(page, 'Purchasing').focus()
  await page.keyboard.press('Enter')
  await expect(place(page, 'Vendor bills')).toHaveCount(0)
  await page.keyboard.press('Space')
  await expect(place(page, 'Vendor bills')).toBeVisible()
  await page.keyboard.press('Enter')
  await expect(place(page, 'Vendor bills')).toHaveCount(0)
  await expect(group(page, 'Purchasing')).toBeFocused()

  await page.goto('/app/products')
  await title(page, 'Products')
  await expect(group(page, 'Payments')).toHaveAttribute('aria-expanded', 'true')
  await expect(group(page, 'Purchasing')).toHaveAttribute('aria-expanded', 'false')
  await expect(group(page, 'Contracts')).toHaveAttribute('aria-expanded', 'false') // nobody opened it: the page was in it
})

test('the entry of the page is in sight in a menu longer than the window, and the system stays at the foot', async ({ page }) => {
  await open(page, 'sam', '/notifications')
  await expect(place(page, 'Notifications')).toBeInViewport({ ratio: 1 })
  await expect(page.getByRole('button', { name: 'Search' })).toBeInViewport({ ratio: 1 })
  await expect(menu(page).getByRole('button', { name: /^System/ })).toHaveCount(0) // (it is for whoever may read the rules)
  await open(page, 'owner', '/decisions')
  await expect(group(page, 'System')).toBeInViewport({ ratio: 1 })
})

test('on a phone the groups are in the sheet, open there and stay open for the next time', async ({ page }) => {
  await open(page, 'sam', '/contracts')
  await onPhone(page)
  await toggle(page).click()
  await group(page, 'Sales').click()
  await group(page, 'Accounting').click()
  await place(page, 'FX rates').click()
  await title(page, 'FX rates')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await toggle(page).click()
  await expect(place(page, 'FX rates')).toHaveAttribute('aria-current', 'page')
  await expect(group(page, 'Sales')).toHaveAttribute('aria-expanded', 'false')
  await page.reload()
  await toggle(page).click()
  await expect(place(page, 'FX rates')).toBeVisible()
})

test('a list has the columns that were said, in their order, and the person’s own choice until they ask for those again', async ({ page }) => {
  const [customer] = (await call(page, 'sam', 'GET', '/customers?code=C-100'))['items'] as readonly { id: string }[]
  await call(page, 'sam', 'POST', '/contracts', { customer_id: customer?.id, subject: 'Tables for a year', value: '12000.00', ends_at: '2027-12-01T00:00:00Z' })
  await open(page, 'sam', '/contracts')
  await settled(page)
  const heads = page.getByRole('columnheader')
  const said = ['Subject', 'Customer', 'Value', 'Ends at', 'Status', 'Renewal']
  await expect(heads).toHaveText(said)
  await page.getByRole('button', { name: 'Columns' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Renewal' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Created' }).click()
  await page.keyboard.press('Escape')
  await expect(heads).toHaveText(['Subject', 'Customer', 'Value', 'Ends at', 'Status', 'Created'])
  await page.getByRole('button', { name: 'Columns' }).click()
  await page.getByRole('menuitem', { name: 'Back to the default' }).click()
  await expect(heads).toHaveText(said)
})

test('a form has the groups of its record, and a fault in the last of them takes the focus there', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 500 })
  await open(page, 'sam', '/contracts/new')
  await title(page, 'New contract')
  await expect(page.getByRole('heading', { level: 2 })).toHaveText(['Agreement', 'Term'])
  await field(page, 'Subject').fill('Tables for two years')
  const customer = page.getByRole('combobox', { name: /^Customer/ })
  await customer.click()
  await page.getByRole('option', { name: 'Bến Thành Trading' }).click()
  // The modal picker restores focus as it closes. Finish that step before typing in the next field.
  await expect(customer).toBeFocused()
  await expect(customer).toHaveText('Bến Thành Trading')
  const value = field(page, 'Value')
  await value.fill('24000')
  await expect(value).toHaveValue('24000')
  await send(page, 'Create')
  const ends = field(page, 'Ends at')
  await expect(ends).toBeFocused()
  await expect(ends).toBeInViewport()
  await expect(page.getByRole('region', { name: 'Term' })).toContainText('Fill this in.')
  await ends.fill('2028-12-01T12:00')
  await send(page, 'Create')
  await title(page, 'Tables for two years')
  await expect(page.getByRole('heading', { level: 2 })).toHaveText(['Agreement', 'Term', 'Lists of this record', 'About this record'])
})

test('what the menu does not have is reached from the record it is a part of', async ({ page }) => {
  await open(page, 'sam', `/quotes/${await quoteOf(page, 5)}`)
  await expect(place(page, 'Quote lines')).toHaveCount(0)
  await page.getByRole('main').getByRole('link', { name: 'Quote lines' }).click()
  await title(page, 'Quote lines')
  await expect(place(page, 'Quotes')).toHaveAttribute('aria-current', 'true') // where they came from
  await expect(page.getByRole('link', { name: 'Oak table' }).first()).toBeVisible()
})

lookAtAll(DECLARED)

for (const screen of DECLARED) {
  test(`no control is dead on ${screen.name}`, async ({ page, watch }) => {
    test.setTimeout(240_000)
    await pressEveryControl(page, watch, screen)
  })
}
