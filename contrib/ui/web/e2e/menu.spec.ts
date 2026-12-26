// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The menu of an application of fifty lists (examples/erp): the keys alone, the panel of the folded menu, the search, the number of what waits, the phone and the
// colours of a contrast theme. What a violation of the policy is, fails every test here (page.ts).
import type { Page } from '@playwright/test'
import { ask, open, phoneOf, quoteOf, settled, title, vote } from './erp'
import { expect, test } from './page'

const menu = (page: Page) => page.getByRole('navigation', { name: 'Main menu' })
const button = (page: Page, name: string) => menu(page).getByRole('button', { name, exact: true })
const place = (page: Page, name: string) => menu(page).getByRole('link', { name, exact: true })
const toggle = (page: Page) => page.getByRole('main').getByRole('button', { name: 'Open or close the menu' })
const finder = (page: Page) => page.getByRole('dialog', { name: 'Go to a page' })
const content = (page: Page) => page.locator('#content')

test.use({ viewport: { width: 1440, height: 900 } })

test('the keys alone lead through a section, an entry that opens, the panel of the folded menu and the search', async ({ page, browserName }) => {
  await open(page, 'sam', '/quotes')
  const [tab, back] = browserName === 'webkit' ? ['Alt+Tab', 'Alt+Shift+Tab'] : ['Tab', 'Shift+Tab'] // (Safari reaches links with Option)
  await button(page, 'Stock').focus()
  await page.keyboard.press('Enter')
  await page.keyboard.press(tab)
  await expect(button(page, 'People')).toBeFocused() // what is folded away is passed over
  await page.keyboard.press(back)
  await page.keyboard.press('Enter')
  await page.keyboard.press(tab)
  await expect(place(page, 'Products')).toBeFocused()
  await button(page, 'Payments').focus()
  await page.keyboard.press('Space')
  await page.keyboard.press(tab)
  await expect(place(page, 'All payments')).toBeFocused()
  await page.keyboard.press(tab)
  await page.keyboard.press('Enter')
  await title(page, 'Payment runs')
  await expect(content(page)).toBeFocused()

  await toggle(page).focus()
  await page.keyboard.press('Enter')
  await expect(button(page, 'Payments')).toHaveAttribute('aria-current', 'true')
  await button(page, 'Payments').focus()
  await page.keyboard.press('Enter')
  const panel = page.getByRole('menu', { name: 'Payments' })
  await expect(panel.getByRole('menuitem')).toHaveText(['All payments', 'Payment runs', 'Credit notes'])
  await expect(panel.getByRole('menuitem', { name: 'All payments' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  await expect(button(page, 'Payments')).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(panel.getByRole('menuitem', { name: 'All payments' })).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(panel.getByRole('menuitem', { name: 'Payment runs' })).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(panel.getByRole('menuitem', { name: 'Credit notes' })).toBeFocused()
  await page.keyboard.press('Enter')
  await title(page, 'Credit notes')
  await expect(content(page)).toBeFocused()

  await page.keyboard.press('Meta+k')
  await expect(finder(page).getByRole('combobox')).toBeFocused()
  await page.keyboard.type('rates')
  await expect(finder(page).getByRole('option')).toHaveText(['FX ratesMoney › Accounting'])
  await page.keyboard.press('Enter')
  await title(page, 'FX rates')
  await expect(finder(page)).toHaveCount(0)
  await expect(content(page)).toBeFocused()
  await page.keyboard.press('Control+k')
  await expect(finder(page)).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(finder(page)).toHaveCount(0)
  await expect(content(page)).toBeFocused()
})

test('the search takes no key from a field, and a form that would lose something is asked about', async ({ page }) => {
  await open(page, 'sam', '/leads/new')
  const name = page.getByRole('main').getByLabel(/^Name/)
  await name.fill('Trần Minh Anh')
  await page.keyboard.press('Control+k')
  await expect(finder(page)).toHaveCount(0)
  await expect(name).toBeFocused()
  await menu(page).page().getByRole('button', { name: 'Search' }).click()
  await finder(page).getByRole('option', { name: 'Products' }).click()
  await expect(page.getByRole('alertdialog')).toBeVisible()
  await expect(page).toHaveURL(/\/leads\/new$/)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('alertdialog')).toHaveCount(0)
  await expect.poll(() => page.evaluate(() => document.activeElement?.closest('main') !== null && document.activeElement !== document.body)).toBe(true) // who stays goes on from the page
})

test('a folded menu that is longer than the window is scrolled to its end', async ({ page }) => {
  await page.setViewportSize({ width: 1000, height: 420 })
  await open(page, 'sam', '/quotes')
  await toggle(page).click()
  await expect(page.locator('[data-slot="sidebar"]')).toHaveAttribute('data-state', 'collapsed')
  await expect(place(page, 'Quotes')).toBeInViewport({ ratio: 1 })
  await menu(page).hover()
  await page.mouse.wheel(0, 4000)
  await expect(button(page, 'Agents')).toBeInViewport({ ratio: 1 })
  await button(page, 'Agents').click()
  await expect(page.getByRole('menuitem', { name: 'Agent tasks' })).toBeInViewport({ ratio: 1 })
})

test('the number of the approvals is of what waits for this person, and goes down with their vote', async ({ page }) => {
  const mine = [await ask(page, 'kim', 'approve_quote', await quoteOf(page, 15)), await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25))]
  // (the other tests ask for approvals too: here there are these two)
  await page.route(/\/app\/api\/approval_requests\?/, async (route) => {
    try {
      const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
      const doc = (await response.json()) as { _items: readonly { id: string }[]; _links: object }
      await route.fulfill({ response, json: { ...doc, _links: { ...doc._links, next: undefined }, _items: doc._items.filter(({ id }) => mine.some((path) => path.endsWith(id))) } })
    } catch {
      // the page that asked has gone
    }
  })
  /** The menu has read what waits. */
  const counted = () => page.waitForResponse(/\/app\/api\/approvals\?/)
  const approvals = menu(page).getByRole('link', { name: /^Approvals/ })
  const read = counted()
  await open(page, 'kim', '/quotes')
  await read
  await expect(approvals).toHaveAccessibleName('Approvals') // who asked is not waited for
  await open(page, 'lee', '/quotes')
  await expect(approvals).toHaveAccessibleName('Approvals 2 wait for you')
  await approvals.click()
  await expect(page.getByRole('list', { name: 'Waiting for you' }).getByRole('listitem')).toHaveCount(2)
  await page.getByRole('list', { name: 'Waiting for you' }).getByRole('link').first().click()
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page.getByText('You approved it.')).toBeVisible()
  await expect(approvals).toHaveAccessibleName('Approvals 1 waits for you')
  await expect(approvals).toHaveText('Approvals 1')
  for (const request of mine) await vote(page, 'lee', request, 'reject').catch(() => undefined) // (one has a vote)
  await page.goto('/app/approval_requests')
  await expect(page.getByRole('list', { name: 'Done' }).getByRole('listitem').first()).toBeVisible()
  await expect(approvals).toHaveAccessibleName('Approvals')
})

test('on a phone the number goes down with a vote that was given while the menu was closed', async ({ browser }) => {
  const page = await phoneOf(browser)
  const request = await ask(page, 'kim', 'approve_quote', await quoteOf(page, 25))
  await page.route(/\/app\/api\/approval_requests\?/, async (route) => {
    try {
      const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
      const doc = (await response.json()) as { _items: readonly { id: string }[]; _links: object }
      await route.fulfill({ response, json: { ...doc, _links: { ...doc._links, next: undefined }, _items: doc._items.filter(({ id }) => request.endsWith(id)) } })
    } catch {
      // the page that asked has gone
    }
  })
  await open(page, 'lee', request)
  const approvals = menu(page).getByRole('link', { name: /^Approvals/ })
  await toggle(page).click()
  await expect(approvals).toHaveAccessibleName('Approvals 1 waits for you')
  await page.getByRole('button', { name: 'Close the menu' }).click()
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page.getByText('You approved it.')).toBeVisible()
  await toggle(page).click()
  await expect(approvals).toHaveAccessibleName('Approvals')
  await page.context().close()
})

test('on a phone Back closes the menu before it leaves the page, a cross closes it, and each row is as high as a finger', async ({ browser }) => {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, ignoreHTTPSErrors: true, locale: 'en-GB', timezoneId: 'UTC', reducedMotion: 'reduce', baseURL: test.info().project.use.baseURL ?? '' })
  const page = await context.newPage()
  await open(page, 'sam', '/quotes')
  await page.getByRole('main').getByRole('link', { name: 'One table' }).tap()
  await title(page, 'One table')
  const sheet = page.locator('[data-mobile="true"]')
  await toggle(page).tap()
  await expect(sheet).toBeVisible()
  await page.goBack()
  await expect(sheet).toHaveCount(0)
  await title(page, 'One table')
  await expect(toggle(page)).toBeFocused()

  await toggle(page).tap()
  await button(page, 'Accounting').tap()
  const rows = sheet.locator('nav').getByRole('link').or(sheet.locator('nav').getByRole('button'))
  await expect(place(page, 'FX rates')).toBeVisible()
  const low = await rows.evaluateAll((all) => all.map((e) => [e.textContent, Math.round(e.getBoundingClientRect().height)] as const).filter(([, height]) => height < 44))
  expect(low).toEqual([])
  expect(await sheet.getByRole('button', { name: 'Close the menu' }).evaluate((e) => Math.min(e.getBoundingClientRect().width, e.getBoundingClientRect().height))).toBeGreaterThanOrEqual(44)
  await sheet.getByRole('button', { name: 'Close the menu' }).tap()
  await expect(sheet).toHaveCount(0)

  // Back closes the search with the menu under it, and leaves the page after that
  await toggle(page).tap()
  await sheet.getByRole('button', { name: 'Search' }).tap()
  await expect(finder(page)).toBeVisible()
  await page.goBack()
  await expect(finder(page)).toHaveCount(0)
  await expect(sheet).toHaveCount(0)
  await title(page, 'One table')
  // and the page loaded again with the menu open has no step that does nothing
  await toggle(page).tap()
  await expect(sheet).toBeVisible()
  await page.reload()
  await title(page, 'One table')
  await expect.poll(() => page.evaluate(() => (window.history.state as { over?: boolean } | null)?.over ?? false)).toBe(false)

  // a page of the menu takes the place of the menu in the history, one of the search too
  await toggle(page).tap()
  await place(page, 'Products').tap()
  await title(page, 'Products')
  await page.goBack()
  await title(page, 'One table')
  await expect(sheet).toHaveCount(0)
  await toggle(page).tap()
  await sheet.getByRole('button', { name: 'Search' }).tap()
  await finder(page).getByRole('option', { name: 'Customers' }).tap()
  await title(page, 'Customers')
  await expect(sheet).toHaveCount(0)
  await page.goBack()
  await title(page, 'One table')
  await page.goBack()
  await title(page, 'Quotes')
  await settled(page)
  await context.close()
})

/** The bar of the entry with this name, and the ground of the menu, as colours of the screen. */
const barOf = (page: Page) =>
  menu(page)
    .locator('[aria-current]')
    .evaluate((e) => {
      const bar = getComputedStyle(e.closest('li') ?? e, '::before')
      const paint = document.createElement('canvas').getContext('2d', { willReadFrequently: true })
      const rgb = (colour: string) => {
        if (paint === null) throw new Error('no canvas')
        paint.fillStyle = colour
        paint.fillRect(0, 0, 1, 1)
        return [...paint.getImageData(0, 0, 1, 1).data.slice(0, 3)]
      }
      const light = (colour: string) => rgb(colour).map((c) => (c / 255 <= 0.04045 ? c / 255 / 12.92 : ((c / 255 + 0.055) / 1.055) ** 2.4)).reduce((sum, c, i) => sum + c * ([0.2126, 0.7152, 0.0722][i] ?? 0), 0)
      const [a, b] = [light(bar.borderLeftColor), light(getComputedStyle(document.querySelector('[data-slot="sidebar-inner"]') ?? e).backgroundColor)]
      return { width: bar.borderLeftWidth, contrast: (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05), weight: getComputedStyle(e).fontWeight }
    })

test('the entry of the page is told by a bar and its weight, light, dark and in the colours of a contrast theme', async ({ page, browserName }) => {
  await open(page, 'sam', '/quotes')
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme })
    await expect(page.locator('html')).toHaveClass(colorScheme)
    const bar = await barOf(page)
    expect([bar.width, bar.weight]).toEqual(['3px', '600'])
    expect(bar.contrast).toBeGreaterThanOrEqual(3)
  }
  if (browserName === 'webkit') return // (it has no contrast themes)
  await page.emulateMedia({ colorScheme: 'light', forcedColors: 'active' })
  expect(await page.evaluate(() => matchMedia('(forced-colors: active)').matches)).toBe(true)
  const forced = await barOf(page)
  expect(forced.width).toBe('3px')
  expect(forced.contrast).toBeGreaterThanOrEqual(3)
  const outlined = () => menu(page).locator('a, button').evaluateAll((all) => all.filter((e) => getComputedStyle(e).outlineStyle !== 'none').map((e) => e.textContent))
  expect(await outlined()).toEqual([])
  await button(page, 'Stock').focus()
  await page.keyboard.press('Tab')
  expect(await outlined()).toEqual(['Products']) // the focus, and nothing else
})
