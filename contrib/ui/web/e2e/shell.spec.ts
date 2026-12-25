// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Every link and button of the shell is used, by the mouse and by the keyboard, and does what it says. The last tests find the controls of each screen by
// themselves, so one that is drawn and does nothing fails though no test names it.
import type { Page } from '@playwright/test'
import { CONTROLS, PANEL, SCREENS, expect, onPhone, open, showList, showRecord, test } from './page'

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
  await expect(page.getByRole('tooltip', { name: 'Products' })).toBeVisible()
  await page.locator('[data-sidebar="rail"]').click()
  await expect.poll(() => sidebarWidth(page)).toBe(256)
})

test('the group of the system is closed at first, opens by its button and by an address in it, and is absent for who may list none', async ({ page }) => {
  await showList(page)
  await expect(system(page)).toHaveAttribute('aria-expanded', 'false')
  await expect(menu(page).getByRole('link', { name: 'Decisions' })).toHaveCount(0)
  await system(page).click()
  await menu(page).getByRole('link', { name: 'Themes' }).click()
  await title(page, 'Themes')
  await system(page).click()
  await expect(menu(page).getByRole('link', { name: 'Themes' })).toHaveCount(0)

  await open(page, 'alice', '/decisions')
  await expect(system(page)).toHaveAttribute('aria-expanded', 'true')
  await expect(menu(page).getByRole('link', { name: 'Decisions' })).toHaveAttribute('aria-current', 'page')

  await toggle(page).click() // folded to its icons, the button of the group opens the sidebar with it
  await expect(menu(page).getByRole('link', { name: 'Decisions' })).toHaveCount(0)
  await system(page).click()
  await expect(menu(page).getByRole('link', { name: 'Decisions' })).toBeVisible()

  await page.waitForLoadState('networkidle') // what alice's page still asks would be asked as carol
  await open(page, 'carol', '/orders')
  await title(page, 'Orders')
  await expect(system(page)).toHaveCount(0)
})

test('the theme is chosen at the foot of the sidebar, holds at once and after a load, and System follows the device', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await showList(page)
  const html = page.locator('html')
  const ground = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor)
  const light = await ground()
  const choose = async (name: string) => {
    await person(page).click()
    await page.getByRole('menuitemradio', { name }).click()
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

test('signing out opens the page of the app that does it, and the app then asks to sign in', async ({ page }) => {
  await showList(page)
  await person(page).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await title(page, 'Signed out')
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
  await expect(menu(page).getByRole('link', { name: 'Decisions' })).toBeVisible()
  await page.keyboard.press('Enter')
  await expect(menu(page).getByRole('link', { name: 'Decisions' })).toHaveCount(0)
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
  for (let i = 0; i < 16; i++) {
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
  expect(reached).toEqual(expect.arrayContaining(['Orders', 'System', 'Open or close the menu']))
  await page.reload()
  await title(page, 'Orders')
  await page.keyboard.press('Tab')
  await page.keyboard.press('Enter')
  await expect(page.locator('#content')).toBeFocused()
})

/** What a person would see of the page, and where it is: without the tooltip a hover opened, whose going away is no answer to a click. */
const seen = (page: Page) =>
  page
    .evaluate(() => {
      const body = document.body.cloneNode(true) as HTMLElement
      for (const tip of body.querySelectorAll('[data-radix-popper-content-wrapper]:has([role="tooltip"])')) tip.remove()
      for (const e of body.querySelectorAll('*')) {
        for (const name of ['aria-describedby', 'data-radix-popper-side', 'data-radix-popper-align']) e.removeAttribute(name)
        if (e.getAttribute('data-state')?.endsWith('-open') === true) e.setAttribute('data-state', 'closed')
      }
      const typed = [...document.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>('input, select, textarea')].map((e) => e.value) // (which is not in the markup)
      const led = document.activeElement?.matches('#content, input, select, textarea') === true ? document.activeElement.id : '' // (a click on a button that does nothing puts the focus on the button)
      return [location.href, document.documentElement.className, led, ...typed, body.innerHTML].join('\n')
    })
    .catch(() => 'on its way to another page')

for (const screen of SCREENS) {
  test(`no control is dead on ${screen.name}: each changes the page, asks for something or leads to a page that exists`, async ({ page, watch }) => {
    test.setTimeout(240_000)
    watch.forgive(/./) // the screens that fail on purpose; the policy and the scripts are still watched
    let asked = 0
    page.on('request', () => asked++)
    const refused: string[] = []
    page.on('response', (r) => {
      if (r.request().isNavigationRequest() && r.status() >= 400) refused.push(`${String(r.status())} ${r.url()}`)
    })
    const desk = page.viewportSize() ?? { width: 1280, height: 720 }
    const show = async () => {
      await page.unrouteAll({ behavior: 'ignoreErrors' }) // the click before may have a request on its way through a route
      // and what was typed would be there again: this page keeps no draft
      await page
        .evaluate(() => {
          sessionStorage.clear()
          Storage.prototype.setItem = () => undefined
        })
        .catch(() => undefined) // (the first page has no storage, and one on its way to another has no script)
      // and the page may be on its way to another (a session that ended leads to the login): it is left first, or that way crosses the next one
      await expect(async () => {
        await page.goto('about:blank')
      }).toPass({ timeout: 10_000 })
      await page.context().clearCookies()
      await page.setViewportSize(desk) // the screens of a phone leave the window small
      await screen.show(page, watch)
      return page.locator(PANEL).or(page.locator(screen.part ?? 'body')).last().locator(CONTROLS).filter({ visible: true })
    }
    const count = await (await show()).count()
    expect(count).toBeGreaterThan(0)
    for (let i = 0; i < count; i++) {
      const control = (await show()).nth(i)
      const { name, link, typed, skip, here } = await control.evaluate((e) => ({
        name: `${e.getAttribute('role') ?? e.tagName} "${(e.getAttribute('aria-label') ?? (e as HTMLElement).innerText).trim()}"`,
        link: e.tagName === 'A',
        // an input is used by typing in it, a select and a file by choosing
        typed: e.tagName === 'INPUT' ? ({ date: '2026-08-01', 'datetime-local': '2026-08-01T10:30', file: 'file' }[(e as HTMLInputElement).type] ?? 'SO-7') : e.tagName === 'TEXTAREA' ? 'SO-7' : e.tagName === 'SELECT' ? 'select' : undefined,
        skip: e.getAttribute('href') === '#content',
        // the link to the page one is on leads nowhere, rightly, and one of a few that is chosen is chosen
        here: e.hasAttribute('aria-current') || (e.getAttribute('role') === 'radio' && e.getAttribute('aria-checked') === 'true') || (e.textContent === 'Keep mine' && e.getAttribute('aria-pressed') === 'true'),
      }))
      if (here) continue
      await (skip ? control.focus() : control.hover())
      await page.waitForTimeout(300)
      const [before, requests] = [await seen(page), asked]
      refused.length = 0
      if (skip) await page.keyboard.press('Enter')
      else if (typed === undefined) await control.click()
      else if (typed === 'file') await control.setInputFiles({ name: 'a.png', mimeType: 'image/png', buffer: Buffer.from('x') })
      else if (typed === 'select') await control.selectOption({ index: 1 })
      else await control.fill(typed)
      await expect.poll(async () => asked > requests || (await seen(page)) !== before, { message: `${name} does something` }).toBe(true)
      if (!link || skip) continue
      await page.waitForLoadState('networkidle')
      await expect(page.getByRole('heading', { name: /^(This page does not exist|Nothing was found here|Not Found)$/ }), `${name} leads to a page`).toHaveCount(0)
      expect(refused, `${name} leads to a page`).toEqual([])
    }
  })
}
