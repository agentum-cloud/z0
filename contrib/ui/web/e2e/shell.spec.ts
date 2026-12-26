// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Every link and button of the shell is used, by the mouse and by the keyboard, and does what it says. The last tests find the controls of each screen by
// themselves, so one that is drawn and does nothing fails though no test names it.
import type { Page } from '@playwright/test'
import { SCREENS, expect, onPhone, open, pressEveryControl, showList, showRecord, test } from './page'

const menu = (page: Page) => page.getByRole('navigation', { name: 'Main menu' })
const toggle = (page: Page) => page.getByRole('main').getByRole('button', { name: 'Open or close the menu' })
const system = (page: Page) => menu(page).getByRole('button', { name: 'System' })
const person = (page: Page) => page.getByRole('button', { name: /phuong@example.com/ })
const sidebarWidth = (page: Page) => page.locator('[data-slot="sidebar-container"]').evaluate((e) => e.getBoundingClientRect().width)
const title = (page: Page, name: string) => expect(page.getByRole('heading', { level: 1, name, exact: true })).toBeVisible()

test('every place of the menu opens its list, and the name of the app leads to the first', async ({ page }) => {
  await open(page, 'alice', '')
  await title(page, 'Claims') // the first page leads on to the first list
  for (const place of ['Orders', 'Products', 'Customers']) {
    await menu(page).getByRole('link', { name: place }).click()
    await title(page, place)
    await expect(page).toHaveURL(new RegExp(`/app/${place.toLowerCase()}$`))
    await expect(menu(page).getByRole('link', { name: place })).toHaveAttribute('aria-current', 'page')
    await expect(page).toHaveTitle(`${place} · Northwind Orders`)
    await expect(page.locator('#content')).toBeFocused()
  }
  await menu(page).getByRole('link', { name: 'Orders' }).click()
  await page.getByRole('link', { name: 'Northwind Orders' }).click()
  await title(page, 'Claims')
  await page.goBack()
  await title(page, 'Orders')
})

test('a row opens its record wherever it is clicked, and the trail leads back to the list', async ({ page }) => {
  await showList(page)
  const row = page.getByRole('row').nth(3)
  const number = await row.getByRole('link').innerText()
  await row.getByRole('cell').nth(2).click({ force: true }) // what is under the pointer there is the link of the row, which is the point
  await title(page, number)
  const trail = page.getByRole('navigation', { name: 'Where you are' })
  await expect(trail).toContainText(number)
  await trail.getByRole('link', { name: 'Orders' }).click()
  await title(page, 'Orders')
})

test('the name of a customer on an order opens the customer', async ({ page }) => {
  await showRecord(page)
  const customer = page.locator('dd').getByRole('link')
  const name = await customer.innerText()
  await customer.click()
  await title(page, name)
})

test('the sidebar folds to its icons and back by its button and by its edge, and stays as it was left', async ({ page }) => {
  await showList(page)
  expect(await sidebarWidth(page)).toBe(256)
  await toggle(page).click()
  await expect.poll(() => sidebarWidth(page)).toBe(48)
  await page.reload()
  await expect.poll(() => sidebarWidth(page)).toBe(48)
  await menu(page).getByRole('link', { name: 'Products' }).hover()
  await expect(page.locator('[data-slot="tooltip-content"]')).toHaveText('Products') // (for the eye alone: the link has the name)
  await expect(menu(page).getByRole('link', { name: 'Products' })).toHaveAccessibleDescription('')
  await page.locator('[data-sidebar="rail"]').click()
  await expect.poll(() => sidebarWidth(page)).toBe(256)
})

test('the group of the system is closed at first, opens by its button and by an address in it, and is absent for who may list none', async ({ page }) => {
  await showList(page)
  await expect(system(page)).toHaveAttribute('aria-expanded', 'false')
  await expect(menu(page).getByRole('link', { name: 'Rules' })).toHaveCount(0)
  await system(page).click()
  await menu(page).getByRole('link', { name: 'Themes' }).press('Enter') // (a click at once, near where the button was, is the second press of a double one)
  await title(page, 'Themes')
  await system(page).click()
  await expect(menu(page).getByRole('link', { name: 'Themes' })).toHaveCount(0)

  await open(page, 'alice', '/decisions')
  await expect(system(page)).toHaveAttribute('aria-expanded', 'true')
  await expect(menu(page).getByRole('link', { name: 'Rules' })).toHaveAttribute('aria-current', 'page')

  await toggle(page).click() // folded to its icons, the button of the group opens a panel beside it
  await expect(menu(page).getByRole('link', { name: 'Rules' })).toHaveCount(0)
  await system(page).click()
  await page.getByRole('menuitem', { name: 'Themes' }).click()
  await title(page, 'Themes')
  await expect(page.locator('#content')).toBeFocused()
  expect(await sidebarWidth(page)).toBe(48)

  await page.waitForLoadState('networkidle') // what alice's page still asks would be asked as carol
  await open(page, 'carol', '/orders')
  await title(page, 'Orders')
  await expect(system(page)).toHaveCount(0)
})

/** How far the foot of the open group of the system is shaded, which the page draws a moment after it was scrolled. */
const shade = (page: Page) =>
  expect.poll(() =>
    page.locator('[data-goes-on]').evaluate((e) => {
      const style = getComputedStyle(e)
      return Math.max(0, Math.round(e.getBoundingClientRect().height - parseFloat(style.maxHeight) + parseFloat(style.getPropertyValue('--shade'))))
    }),
  )

for (const [where, reducedMotion] of [['at a desk', 'no-preference'], ['at a desk, with less motion', 'reduce'], ['on a phone', 'no-preference']] as const) {
  test(`the group of the system is shaded at its foot and cuts a row in half until its end is reached, and what has the focus is clear of the shade, ${where}`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion })
    await showList(page)
    const width = where === 'on a phone' ? 390 : 1280
    await page.setViewportSize({ width, height: 400 })
    if (where === 'on a phone') await toggle(page).click()
    await system(page).click()
    const list = page.locator('[data-goes-on]')
    await shade(page).toBe(32)
    const cut = await list.evaluate((e) => {
      const edge = e.getBoundingClientRect().bottom
      return [...e.children].map((row) => row.getBoundingClientRect()).filter(({ top, bottom }) => top < edge && bottom > edge).map(({ top, height }) => (edge - top) / height)
    })
    expect(cut).toHaveLength(1)
    expect(cut[0]).toBeGreaterThan(0.3)
    expect(cut[0]).toBeLessThan(0.7)
    const links = list.getByRole('link')
    for (let i = 0; i < (await links.count()); i++) {
      await links.nth(i).focus()
      const clear = () => links.nth(i).evaluate((e) => {
        const all = e.closest('ul') ?? e
        return e.getBoundingClientRect().bottom <= all.getBoundingClientRect().bottom - parseFloat(getComputedStyle(all).getPropertyValue('--shade')) + 1
      })
      await expect.poll(clear).toBe(true)
    }
    await list.evaluate((e) => { e.scrollTop = e.scrollHeight })
    await shade(page).toBe(0)
    await list.evaluate((e) => { e.scrollTop = 0 })
    await shade(page).toBe(32)
    await page.setViewportSize({ width, height: 1400 }) // where all of it has room
    await shade(page).toBe(0)
    await page.setViewportSize({ width, height: 400 })
    await shade(page).toBe(32)
  })
}

test('the theme is chosen at the foot of the sidebar, holds at once and after a load, and System follows the device', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await showList(page)
  const html = page.locator('html')
  const ground = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor)
  const light = await ground()
  const choose = async (name: string) => {
    await person(page).click()
    await page.getByRole('menuitemradio', { name }).click()
    await expect(page.getByRole('menu')).toBeVisible() // it stays, for whoever compares two
    await page.keyboard.press('Escape')
    await expect(page.getByRole('menu')).toHaveCount(0)
  }
  await choose('Dark')
  await expect(html).toHaveClass('dark')
  expect(await ground()).not.toBe(light)
  await page.reload()
  await expect(html).toHaveClass('dark')
  await choose('Light')
  await expect(html).toHaveClass('light')
  expect(await ground()).toBe(light)
  await choose('System')
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(html).toHaveClass('dark')
})

test('on a phone the page follows the device with the menu closed', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await showList(page)
  await onPhone(page)
  await expect(page.locator('html')).toHaveClass('light')
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(page.locator('html')).toHaveClass('dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await expect(page.locator('html')).toHaveClass('light')
})

test('signing out opens the page of the app that does it, and the app then asks to sign in', async ({ page }) => {
  await showList(page)
  await person(page).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await title(page, 'Who are you?')
  await page.goto('/app/orders')
  await expect(page).toHaveURL(/\/login\?return=%2Fapp%2Forders$/)
})

test('a session that ended sends the person to the login, and back to the page they asked for', async ({ page, watch }) => {
  watch.forgive(/401/)
  await showList(page)
  await page.context().clearCookies()
  await menu(page).getByRole('link', { name: 'Products' }).click()
  await expect(page).toHaveURL(/\/login\?return=%2Fapp%2Fproducts$/)
})

test('a failed load is read again by its button', async ({ page, watch }) => {
  watch.forgive(/503/)
  await page.route(/\/app\/api\/products\?/, (route) => route.fulfill({ status: 503, contentType: 'application/problem+json', body: '{"code":"unavailable","status":503,"title":"Service Unavailable"}' }))
  await open(page, 'alice', '/products')
  await expect(page.getByRole('alert')).toContainText('Service Unavailable')
  await page.unrouteAll()
  await page.getByRole('button', { name: 'Try again' }).click()
  await expect(page.getByRole('row')).toHaveCount(9)
})

for (const [who, path] of [['alice', '/orders'], ['dave', '']] as const) {
  test(`on a phone the person and the theme are in the sheet, for ${who === 'dave' ? 'who may list nothing' : 'who may list much'}`, async ({ page }) => {
    await open(page, who, path)
    await onPhone(page)
    await toggle(page).click()
    await page.getByRole('dialog').getByRole('button', { name: who === 'dave' ? 'dave@example.com' : /phuong/ }).click()
    await page.getByRole('menuitemradio', { name: 'Dark' }).click()
    await expect(page.locator('html')).toHaveClass('dark')
  })
}

test('on a phone the sheet closes on a link of it, and the focus is on the new page', async ({ page }) => {
  await showList(page)
  await onPhone(page)
  await toggle(page).click()
  await page.getByRole('dialog').getByRole('link', { name: 'Products' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await title(page, 'Products')
  await expect(page.locator('#content')).toBeFocused()
})

test('the keyboard opens and closes the sheet, the group and the menu of the person, and the focus comes back', async ({ page }) => {
  await showList(page)
  await system(page).focus()
  await page.keyboard.press('Enter')
  await expect(menu(page).getByRole('link', { name: 'Rules' })).toBeVisible()
  await page.keyboard.press('Enter')
  await expect(menu(page).getByRole('link', { name: 'Rules' })).toHaveCount(0)
  await expect(system(page)).toBeFocused()

  await person(page).focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('menu')).toBeVisible()
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('menu')).toHaveCount(0)
  await expect(person(page)).toBeFocused()

  await onPhone(page)
  await toggle(page).focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog')).toBeVisible()
  await expect.poll(() => page.evaluate(() => document.querySelector('[role="dialog"]')?.contains(document.activeElement))).toBe(true)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(toggle(page)).toBeFocused()
})

test('the focus is seen on everything the Tab key reaches, and the first is the way past the menu', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'Safari leaves links out of the Tab order unless the person asks for them in its settings')
  await showList(page)
  const reached: string[] = []
  for (let i = 0; i < 18; i++) {
    await page.keyboard.press('Tab')
    const at = await page.evaluate(() => {
      const e = document.activeElement
      if (!(e instanceof HTMLElement)) return undefined
      const look = () => [getComputedStyle(e), getComputedStyle(e, '::after')].map((s) => `${s.outlineStyle} ${s.outlineWidth} ${s.boxShadow} ${s.borderColor}`).join(' / ')
      const [r, focused] = [e.getBoundingClientRect(), look()]
      e.blur()
      const plain = look()
      e.focus()
      return { name: (e.getAttribute('aria-label') ?? e.innerText).trim(), seen: focused !== plain && r.width > 1 && r.top >= 0 && r.bottom <= window.innerHeight }
    })
    expect(at?.seen, `the focus on "${at?.name ?? 'nothing'}"`).toBe(true)
    reached.push(at?.name ?? '')
  }
  expect(reached[0]).toBe('Skip to the content')
  expect(reached).toEqual(expect.arrayContaining([expect.stringMatching(/^Search/), 'Orders', 'System', 'Open or close the menu']))
  await page.reload()
  await title(page, 'Orders')
  await page.keyboard.press('Tab')
  await page.keyboard.press('Enter')
  await expect(page.locator('#content')).toBeFocused()
})

for (const screen of SCREENS) {
  test(`no control is dead on ${screen.name}: each changes the page, asks for something or leads to a page that exists`, async ({ page, watch }) => {
    test.setTimeout(240_000)
    await pressEveryControl(page, watch, screen)
  })
}
