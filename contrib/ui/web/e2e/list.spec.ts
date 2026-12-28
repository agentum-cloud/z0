// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A person finds one order of 200 by what they know of it, by the mouse, by the keyboard alone and on a phone; and what the address promises holds: a
// load of the page, a copied link and the back button give the same list. The order is the 101st of examples/orders/webui_test.go.
import type { Locator, Page } from '@playwright/test'
import { expect, onPhone, open, showAsked, showList, showPhoneList, showRecord, test } from './page'
import { fill } from './people'

const ORDER = 'SO-2026-0101'
const FOUND = '1 row'
const DESK = { width: 1440, height: 900 }

const rows = (page: Page) => page.getByRole('row')
const chip = (page: Page, name: string) => page.getByRole('button', { name: new RegExp(`^${name}`) }).first()
const opened = (page: Page, name = ORDER) => expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
const asked = (page: Page) => new URL(page.url()).searchParams

test('an order is found by its status, its customer and its day, with the mouse', async ({ page }) => {
  await showList(page)
  await chip(page, 'Status').click()
  await page.getByRole('option', { name: 'Shipped' }).click()
  await page.keyboard.press('Escape')
  await expect(chip(page, 'Status')).toHaveText(/Shipped/)
  await chip(page, 'Customer').click()
  const customers = page.getByRole('dialog', { name: 'Customer' })
  await fill([customers.getByRole('combobox'), 'graniczona']) // the middle of "Żółta Łódź Spółka z ograniczoną odpowiedzialnością", accents aside
  await expect(customers.getByRole('option')).toHaveCount(1)
  await expect(customers.getByRole('option')).toContainText('Żółta')
  await customers.getByRole('option').click()
  await page.keyboard.press('Escape')
  await chip(page, 'Placed at').click()
  await page.getByLabel('From').fill('2026-09-01') // the calendar goes with it
  await page.getByRole('button', { name: /17 September|September 17/ }).click()
  await page.getByRole('button', { name: 'Apply' }).click()
  await expect(chip(page, 'Placed at')).toHaveText(/1 Sept? 2026 to 17 Sept? 2026/)
  await fill([page.getByRole('searchbox', { name: 'Number contains…' }), '-0101']) // the end of its number
  await expect(page.getByText(FOUND, { exact: true })).toBeVisible()
  await page.getByRole('link', { name: ORDER }).click()
  await opened(page)
})

test('a filter that is opened a moment after another has closed stays open, on a busy machine too', async ({ page }) => {
  await page.addInitScript(() => {
    const real = window.setTimeout.bind(window)
    Object.assign(window, { z0Late: 0 })
    window.setTimeout = ((run: TimerHandler, ms = 0, ...rest: unknown[]) => real(run, ms === 0 ? (window as unknown as { z0Late: number }).z0Late : ms, ...rest)) as typeof window.setTimeout
  })
  await showList(page)
  const late = (ms: number) => page.evaluate((by) => { Object.assign(window, { z0Late: by }) }, ms)
  for (const [first, second] of [['Status', 'Customer'], ['Add filter', 'Status']] as const) {
    await late(0)
    await page.getByRole('button', { name: first }).first().click()
    if (first === 'Status') await page.getByRole('option', { name: 'Shipped' }).click()
    await expect(page.getByRole('dialog', { name: first })).toBeVisible()
    await late(300) // what is to run at once runs a moment later
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog', { name: first })).toHaveCount(0)
    await chip(page, second).click()
    const panel = page.getByRole('dialog', { name: second })
    await expect(panel).toBeVisible()
    await page.waitForTimeout(600) // (the moment has passed)
    await panel.getByRole('combobox').fill('a')
    await expect(panel.getByRole('combobox')).toHaveValue('a')
    await expect(panel).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(chip(page, second)).toBeFocused() // the button of a panel has the focus again when nobody took it
  }
})

/** Presses Tab until the focus is on this control. */
async function tabTo(page: Page, control: Locator): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (await control.evaluate((e) => e === document.activeElement)) return
    await page.keyboard.press('Tab')
  }
  throw new Error('the Tab key does not reach the control')
}

test('an order is found with the keyboard alone, and the focus is never lost', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'Safari leaves buttons and links out of the Tab order unless the person asks for them in its settings')
  await showList(page)
  await tabTo(page, chip(page, 'Status'))
  await page.keyboard.press('Enter')
  await page.keyboard.type('ship')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('option', { name: 'Shipped' })).toHaveAttribute('aria-checked', 'true')
  await page.keyboard.press('Escape')
  await expect(chip(page, 'Status')).toBeFocused()
  await tabTo(page, chip(page, 'Customer'))
  await page.keyboard.press('Enter')
  await page.keyboard.type('zo')
  await expect(page.getByRole('option')).toHaveCount(1)
  await expect(page.getByRole('option')).toContainText('Żółta')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('option')).toHaveAttribute('aria-checked', 'true')
  await page.keyboard.press('Escape')
  await expect(chip(page, 'Customer')).toBeFocused()
  await tabTo(page, page.getByRole('button', { name: 'Add filter' }))
  await page.keyboard.press('Enter')
  await page.keyboard.type('total')
  await page.keyboard.press('Enter')
  await expect(page.getByLabel('From')).toBeFocused()
  await page.keyboard.type('12000')
  await page.keyboard.press('Tab')
  await page.keyboard.type('13000')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Add filter' })).toBeFocused()
  await expect(chip(page, 'Total')).toHaveText(/12,000 to 13,000/)
  await expect(page.getByText(/^\d+ rows?$/)).toBeVisible()

  // taken away again: the focus stays in the toolbar
  await page.keyboard.press('Shift+Tab')
  await expect(page.getByRole('button', { name: 'Remove the filter: Total' })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('button', { name: 'Add filter' })).toBeFocused()

  await tabTo(page, chip(page, 'Placed at'))
  await page.keyboard.press('Enter')
  await tabTo(page, page.getByLabel('From'))
  await page.keyboard.type('09092026') // the browser of one machine takes the day first and of another the month: these two days are the same in both
  await tabTo(page, page.getByLabel('To', { exact: true }))
  await page.keyboard.type('10102026')
  await page.keyboard.press('Enter')
  await expect(chip(page, 'Placed at')).toHaveText(/9 Sept? 2026 to 10 Oct 2026/)
  await expect(page.getByText('2 rows', { exact: true })).toBeVisible()
  await expect(chip(page, 'Placed at')).toBeFocused()
  await tabTo(page, page.getByRole('link', { name: ORDER }))
  await page.keyboard.press('Enter')
  await opened(page)
  await page.goBack()
  await expect(page.getByRole('link', { name: ORDER })).toBeFocused()
})

test.describe('with a finger', () => {
  test.use({ hasTouch: true })

  test('an order is found on a phone, and nothing scrolls sideways', async ({ page }) => {
    await showPhoneList(page)
    const wide = () => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(await wide()).toBe(0)
    await page.getByRole('button', { name: /^Filters/ }).tap()
    const sheet = page.getByRole('dialog')
    await sheet.getByRole('button', { name: 'Status' }).tap()
    await sheet.getByRole('option', { name: 'Shipped' }).tap()
    await sheet.getByRole('button', { name: /^Status/ }).tap()
    await sheet.getByRole('button', { name: 'Placed at' }).tap()
    await sheet.getByLabel('From').fill('2026-09-17')
    await sheet.getByLabel('To', { exact: true }).fill('2026-09-17')
    await sheet.getByRole('button', { name: 'Apply' }).tap()
    await expect(sheet.getByText('2 filters are on.')).toBeVisible()
    await expect(sheet.getByRole('button', { name: /^Placed at/ })).toHaveText(/17 Sept? 2026/)
    await sheet.getByRole('button', { name: 'Show the list' }).tap()
    await expect(page.getByRole('button', { name: /^Filters/ })).toHaveText(/2/)
    expect(await wide()).toBe(0)
    await fill([page.getByRole('searchbox'), 'so-2026-01'])
    await expect(page.getByText(FOUND, { exact: true })).toBeVisible()
    await page.getByRole('link', { name: ORDER }).tap()
    await opened(page)
  })

  test('the whole of a cut name is read by touch, by the keyboard and by the mouse', async ({ page }) => {
    const long = `${'Liên hiệp các tổ chức hữu nghị thành phố '.repeat(8)}(hết)`
    await page.route('**/app/api/customers?id_in=*', async (route) => {
      // asked for again as the page asks: this header is the browser's to write, so a route does not see it
      const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
      const body = (await response.json()) as { _items: { name: string }[] }
      const [first] = body._items
      if (first !== undefined) first.name = long
      await route.fulfill({ response, json: body })
    })
    await showList(page)
    const cut = page.getByRole('button', { name: /^Show the whole text: Liên hiệp/ }).first()
    const whole = page.getByRole('dialog', { name: 'Show the whole text' })
    await cut.tap()
    await expect(whole).toHaveText(long)
    await page.keyboard.press('Escape')
    await expect(cut).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(whole).toHaveText(long)
    await page.keyboard.press('Escape')
    await cut.click()
    await expect(whole).toBeVisible()
    await expect(page).toHaveURL(/\/app\/orders$/) // the button lies over the link of the row, and is not it
  })
})

test('a load of the page and a copied address give the same list, and Back undoes one filter at a time', async ({ page }) => {
  await showList(page)
  const first = () => rows(page).nth(1).getByRole('link').innerText()
  await chip(page, 'Status').click()
  await page.getByRole('option', { name: 'New' }).click()
  await page.getByRole('option', { name: 'Paid' }).click()
  await page.keyboard.press('Escape')
  await page.getByRole('columnheader', { name: 'Updated' }).getByRole('button').click()
  await expect(page.getByRole('columnheader', { name: 'Updated' })).toHaveAttribute('aria-sort', 'descending')
  await expect(page.getByText('Rows 1 to 50. There are more.')).toBeVisible()
  await page.getByRole('button', { name: 'Next' }).click()
  await expect(page.getByText('Rows 51 to 100. There are more.')).toBeVisible()
  const [address, name] = [page.url(), await first()]
  expect([asked(page).get('status_in'), asked(page).get('sort')]).toEqual(['new,paid', '-updated_at'])

  await page.reload()
  await expect(page.getByText('Rows 51 to 100. There are more.')).toBeVisible()
  expect(await first()).toBe(name)
  await expect(chip(page, 'Status')).toHaveText(/New, Paid/)
  await expect(page.getByRole('button', { name: 'Previous' })).toBeVisible()

  const other = await page.context().newPage()
  await other.goto(address)
  await expect(other.getByText('50 rows, from further down the list')).toBeVisible() // nobody told this page how many are before
  expect(await rows(other).nth(1).getByRole('link').innerText()).toBe(name)
  await other.getByRole('button', { name: 'First page' }).click()
  await expect(other.getByText('Rows 1 to 50. There are more.')).toBeVisible()
  await other.close()

  await page.goBack()
  await expect(page.getByText('Rows 1 to 50. There are more.')).toBeVisible()
  await page.goBack()
  await expect(page.getByRole('columnheader', { name: 'Updated' })).toHaveAttribute('aria-sort', 'none')
  await expect(chip(page, 'Status')).toHaveText(/New, Paid/)
  await page.goBack()
  await expect(chip(page, 'Status')).toHaveText('Status')
  await expect(page).toHaveURL(/\/app\/orders$/)
})

test('the pages give all 200 orders, each once, and begin at their top', async ({ page }) => {
  await showList(page)
  const names = new Set<string>()
  for (const place of ['1 to 50. There are more.', '51 to 100. There are more.', '101 to 150. There are more.', '151 to 200. This is the last page.']) {
    await expect(page.getByText(`Rows ${place}`)).toBeVisible()
    await expect.poll(() => rows(page).nth(1).evaluate((e) => e.getBoundingClientRect().top)).toBeGreaterThanOrEqual(0)
    for (const name of await page.locator('a[data-row]').allInnerTexts()) names.add(name)
    if (!place.endsWith('last page.')) await page.getByRole('button', { name: 'Next' }).click()
  }
  expect(names.size).toBe(200)
  await expect(page.getByRole('button', { name: 'Next' })).toHaveCount(0)
})

test('a page whose stylesheet comes late begins at its top all the same, and has the entry of its list in sight', async ({ page }) => {
  await page.route('**/*.css', async (route) => {
    await new Promise((resolve) => { setTimeout(resolve, 700) })
    await route.continue()
  })
  await showList(page)
  await expect(page.getByRole('navigation', { name: 'Main menu' }).getByRole('link', { name: 'Orders' })).toBeInViewport({ ratio: 1 })
  expect(await page.evaluate(() => window.scrollY)).toBe(0)
})

test('a page is drawn when its stylesheets are there, whatever else is still on its way', async ({ page }) => {
  await page.addInitScript(() => {
    const picture = new Image()
    picture.src = '/never.png'
    Object.assign(window, { z0Never: picture })
  })
  await page.route('**/never.png', () => undefined) // (it is never answered, so the page has no `load`)
  await page.route('**/*.css', async (route) => {
    await new Promise((resolve) => { setTimeout(resolve, 700) })
    await route.continue()
  })
  await page.request.get('/login?as=alice')
  await page.goto('/app/orders', { waitUntil: 'commit' })
  await expect(rows(page)).toHaveCount(51)
  expect(await page.evaluate(() => document.readyState)).toBe('interactive')
})

test('an answer that comes after a newer one changes nothing', async ({ page }) => {
  await showList(page)
  let release: () => void = () => undefined
  const wait = new Promise<void>((resolve) => {
    release = resolve
  })
  await page.route('**/app/api/orders?number_contains=SO-2026-00&*', async (route) => {
    await wait
    await route.continue().catch(() => undefined) // the page gave the call up
  })
  const box = page.getByRole('searchbox')
  const sent = page.waitForRequest('**/app/api/orders?number_contains=SO-2026-00&*')
  await fill([box, 'SO-2026-00'])
  await sent
  await expect(page.getByRole('table')).toHaveAttribute('aria-busy', 'true')
  await expect(rows(page)).toHaveCount(51) // the rows of before stay
  await box.fill(ORDER)
  await expect(page.getByText(FOUND, { exact: true })).toBeVisible()
  release()
  await page.waitForTimeout(500)
  await expect(page.getByText(FOUND, { exact: true })).toBeVisible()
  await expect(box).toHaveValue(ORDER)
  expect(asked(page).get('number_contains')).toBe(ORDER)
})

test('two people have the columns and the filters of what each may see, in one order', async ({ page, browser, baseURL }) => {
  await showList(page)
  await expect(page.getByRole('columnheader')).toHaveText(['Number', 'Customer', 'Status', 'Total', 'Placed at', 'Updated']) // a small laptop: one less than there is room for on a desk
  await page.setViewportSize(DESK)
  await expect(page.getByRole('columnheader')).toHaveText(['Number', 'Customer', 'Status', 'Total', 'Placed at', 'Contact', 'Updated'])
  const context = await browser.newContext({ baseURL: baseURL ?? '', ignoreHTTPSErrors: true })
  const other = await context.newPage()
  await open(other, 'carol', '/orders?status_in=paid&total_gte=20000')
  await expect(other.getByRole('heading', { name: 'Nothing matches these filters' })).toBeVisible() // a hidden field reads as empty
  await other.getByRole('button', { name: 'Remove the filter: Total' }).click()
  await expect(other.getByRole('columnheader')).toHaveText(['Number', 'Status', 'Updated'])
  await expect(other.getByRole('button', { name: 'Customer' })).toHaveCount(0)
  await context.close()
})

test('an address that asks for the first letters, as an older page wrote it, is told what is left out and shows the rest', async ({ page }) => {
  await showAsked(page, 'number_prefix=SO-2026-01&status_in=paid')
  await expect(page.getByText(/^A part of the address does not fit this list/)).toContainText('number_prefix')
  await expect(chip(page, 'Status')).toHaveText(/Paid/)
  await expect(page.getByRole('searchbox')).toHaveValue('')
})

test('columns are shown and hidden without the address, for this visit', async ({ page }) => {
  await page.setViewportSize(DESK)
  await showList(page)
  const column = (name: string) => page.getByRole('columnheader', { name })
  await page.getByRole('button', { name: 'Columns' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Contact' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Phone' }).click()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('columnheader')).toHaveText(['Number', 'Customer', 'Status', 'Total', 'Placed at', 'Phone', 'Updated'])
  await expect(page).toHaveURL(/\/app\/orders$/)
  await page.getByRole('link', { name: 'SO-2026-0200' }).click()
  await opened(page, 'SO-2026-0200')
  await page.getByRole('navigation', { name: 'Main menu' }).getByRole('link', { name: 'Orders' }).click()
  await expect(column('Phone')).toBeVisible()
  await page.reload()
  await expect(column('Contact')).toBeVisible()
  await expect(column('Phone')).toHaveCount(0)
})

test('a hostile address runs nothing, asks for nothing it names, and is said', async ({ page }) => {
  const calls: string[] = []
  page.on('request', (r) => {
    if (r.url().includes('/app/api/orders')) calls.push(new URL(r.url()).search)
  })
  const evil = '<img src=x onerror=alert(1)>'
  await showAsked(page, new URLSearchParams([[evil, evil], ['status_in', `${evil},new`], ['customer_id_in', '../../customers'], ['number_contains', '‮evil'], ['cursor', '//evil.test/x'], ['sort', evil], ['status_in', 'paid']]).toString())
  await expect(page.getByText(/^A part of the address does not fit this list/)).toContainText('<img src=x')
  expect(calls).toEqual(['?sort=-created_at', '?status_in=new&sort=-created_at'])
  expect(await page.locator('main img').count()).toBe(0)
})

test('a list one comes back to is where it was, by the back button and by the trail', async ({ page }) => {
  await showAsked(page, 'status_in=paid')
  const row = page.locator('a[data-row]').nth(40)
  await row.scrollIntoViewIfNeeded()
  await page.mouse.wheel(0, 100)
  await page.waitForTimeout(300)
  const [name, y] = [await row.innerText(), await page.evaluate(() => window.scrollY)]
  expect(y).toBeGreaterThan(500)
  let reads = 0
  page.on('request', (r) => {
    if (/\/app\/api\/orders(\?|$)/.test(r.url())) reads++
  })
  const isBack = async () => {
    await expect(row).toBeFocused()
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(y)
    expect(asked(page).get('status_in')).toBe('paid')
    await page.waitForLoadState('networkidle') // what is read behind the rows moves nothing
    await expect(row).toBeFocused()
    expect(await page.evaluate(() => window.scrollY)).toBe(y)
  }
  await row.click()
  await opened(page, name)
  expect(await page.evaluate(() => window.scrollY)).toBe(0)
  await page.goBack()
  await isBack()
  await row.click()
  await opened(page, name)
  await page.getByRole('navigation', { name: 'Where you are' }).getByRole('link', { name: 'Orders' }).click()
  await isBack()
  expect(reads).toBe(2) // once for each time one comes back: the rows of before are only what is shown until then
})

test('a person who has signed out elsewhere comes back to the login, not to the rows', async ({ page, watch }) => {
  watch.forgive(/401/)
  await showRecord(page)
  await page.context().clearCookies() // as a sign-out in another tab does
  await page.goBack()
  await expect(page).toHaveURL(/\/login\?return=%2Fapp%2Forders$/)
})

test('a page of a person who is not signed in any more loads again as the new one, before a record of theirs is drawn in it', async ({ page, watch }) => {
  watch.forgive(/401/)
  await showRecord(page)
  const drawn: string[] = []
  await page.exposeFunction('z0Drawn', (text: string) => drawn.push(text))
  await page.evaluate(() => {
    const report = (window as unknown as { z0Drawn: (text: string) => void }).z0Drawn
    new MutationObserver(() => {
      const headers = [...document.querySelectorAll<HTMLElement>('thead th')].map((e) => e.innerText)
      if (headers.length > 0) report(`${headers.join()} ${String(document.querySelectorAll('tbody a').length)} ${String(document.querySelectorAll('tbody td:nth-child(2) [data-slot="badge"]').length)}`)
    }).observe(document.body, { childList: true, subtree: true })
  })
  const other = await page.context().newPage()
  await open(other, 'carol', '/orders') // the same browser, another person
  await expect(other.getByRole('columnheader')).toHaveText(['Number', 'Status', 'Updated'])
  await page.goBack()
  await expect(page.getByRole('columnheader')).toHaveText(['Number', 'Status', 'Updated']) // as carol has them: Alice's columns are gone with her page
  await expect(page.getByRole('button', { name: /carol@example.com/ })).toBeVisible()
  // until then her own rows stood in them: never a row of carol's, whose second column would have been empty
  expect(drawn.filter((text) => text.startsWith('Number,Customer') && !/ 50 0$/.test(text))).toEqual([])
  await other.close()
})

test('a list opens with the newest first and says so, with nothing of it in the address, and the oldest can be asked for', async ({ page }) => {
  const calls: string[] = []
  page.on('request', (r) => {
    if (r.url().includes('/app/api/orders')) calls.push(new URL(r.url()).search)
  })
  await showList(page)
  expect(calls).toEqual(['?sort=-created_at']) // in one read
  await expect(page.getByText('Newest first', { exact: true })).toBeVisible()
  await expect(page).toHaveURL(/\/app\/orders$/)
  await expect(rows(page).nth(1).getByRole('link')).toHaveText('SO-2026-0200')
  await onPhone(page)
  await expect(page.getByText('Newest first', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: /^Filters/ }).click()
  await page.getByRole('button', { name: /^Sort by/ }).click()
  await page.getByRole('button', { name: 'Created, oldest first' }).click()
  await page.getByRole('button', { name: 'Show the list' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByText('Created, oldest first', { exact: true })).toBeVisible()
  await expect(page.locator('a[data-row]').first()).toHaveText('SO-2026-0001')
  expect(asked(page).get('sort')).toBe('created_at')
})

test('Enter takes a choice of what was typed, and none of the choices of before', async ({ page }) => {
  await showList(page)
  await chip(page, 'Customer').click()
  await expect(page.getByRole('option')).toHaveCount(12)
  await expect(page.getByRole('combobox')).toBeFocused()
  await page.keyboard.type('fabri')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('option')).toHaveCount(1)
  expect(asked(page).has('customer_id_in')).toBe(false)
  await page.keyboard.press('Enter')
  await expect(chip(page, 'Customer')).toHaveText(/Fabrikam/)
})

test('a day that is typed by halves is said, and nothing is applied without it', async ({ page }) => {
  await showList(page)
  await chip(page, 'Placed at').click()
  const [from, to] = [page.getByLabel('From'), page.getByLabel('To', { exact: true })]
  await from.click()
  await page.keyboard.type('1709')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('alert')).toHaveText('Type a whole day, such as 17/09/2026.')
  await to.fill('2026-09-20')
  await page.getByRole('button', { name: 'Apply' }).click()
  await expect(page.getByRole('alert')).toBeVisible()
  await expect(page).toHaveURL(/\/app\/orders$/)
  await from.fill('2026-09-17')
  await page.getByRole('button', { name: 'Apply' }).click()
  await expect(chip(page, 'Placed at')).toHaveText(/17 Sept? 2026 to 20 Sept? 2026/)
})

test('letters that are typed while a page is on its way all go into the search box', async ({ page }) => {
  await showList(page)
  await page.route('**/app/api/orders?*cursor=*', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 700))
    await route.continue().catch(() => undefined) // the letters may have asked for another list
  })
  await page.getByRole('button', { name: 'Next' }).click()
  const box = page.getByRole('searchbox')
  await box.click()
  await page.keyboard.type(ORDER, { delay: 110 })
  await expect(page.getByText(FOUND, { exact: true })).toBeVisible()
  await expect(box).toHaveValue(ORDER)
  await expect(box).toBeFocused()
})

test('the back button closes the sheet of a phone first and leaves the filters, then takes them away', async ({ page }) => {
  await showPhoneList(page)
  const sheet = page.getByRole('dialog')
  const filters = page.getByRole('button', { name: /^Filters/ })
  await filters.click()
  await sheet.getByRole('button', { name: 'Status' }).click()
  await sheet.getByRole('option', { name: 'Shipped' }).click()
  await sheet.getByRole('option', { name: 'Paid' }).click()
  await page.goBack()
  await expect(sheet).toHaveCount(0)
  await expect(filters).toHaveText(/1/)
  await expect(filters).toBeFocused()
  expect(asked(page).get('status_in')).toBe('shipped,paid')
  await filters.click()
  await sheet.getByRole('button', { name: 'Show the list' }).click()
  await expect(sheet).toHaveCount(0)
  expect(asked(page).get('status_in')).toBe('shipped,paid')
  await page.goBack()
  await expect(page).toHaveURL(/\/app\/orders\??$/)
  await expect(sheet).toHaveCount(0)
})

test('what takes the filters away stands beside the columns, however many are on, and a small tablet has a table', async ({ page }) => {
  await page.setViewportSize({ width: 768, height: 1024 })
  await showAsked(page, 'status_in=paid,shipped&total_gte=20000&placed_at_null=false')
  await expect(page.getByRole('table')).toBeVisible()
  for (const width of [768, 834, 1024, 1180, 1280]) {
    await page.setViewportSize({ width, height: 1024 })
    // no column is cut, that of the menus among them; the digits are of one width, so the hour of the run does not matter
    await expect.poll(() => page.getByRole('table').evaluate((e) => e.scrollWidth - (e.parentElement?.clientWidth ?? 0)), { message: `at ${String(width)}px` }).toBeLessThanOrEqual(0)
  }
  for (const width of [768, 1440]) {
    await page.setViewportSize({ width, height: 900 })
    const [reset, columns] = [await page.getByRole('button', { name: 'Reset' }).boundingBox(), await page.getByRole('button', { name: 'Columns' }).boundingBox()]
    expect(reset?.y).toBe(columns?.y)
  }
})

test('a session that ends on a list comes back to it with its filters', async ({ page, watch }) => {
  watch.forgive(/401/)
  await showAsked(page, 'status_in=new%2Cpaid')
  await page.context().clearCookies()
  await page.getByRole('button', { name: 'Next' }).click()
  await expect(page).toHaveURL(/\/login\?return=/)
  const back = new URL(asked(page).get('return') ?? '', 'https://app.test')
  expect(back.pathname).toBe('/app/orders')
  expect(back.searchParams.get('status_in')).toBe('new,paid')
  expect(back.searchParams.get('cursor')).not.toBeNull()
})

test('a list that asks for a newer sign-in says so and leads to the login and back to its filters', async ({ page, watch }) => {
  watch.forgive(/401/)
  await showList(page)
  await page.route('**/app/api/orders?*', (route) =>
    route.fulfill({ status: 401, contentType: 'application/problem+json', headers: { 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", max_age="300"' }, body: '{"code":"insufficient_user_authentication","status":401,"title":"Unauthorized","max_age":300}' }),
  )
  await chip(page, 'Status').click()
  await page.getByRole('option', { name: 'New' }).click()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('alert')).toContainText('Sign in again to go on')
  await expect(page.getByRole('link', { name: 'Sign in again' })).toHaveAttribute('href', /return=%2Fapp%2Forders%3Fstatus_in%3Dnew/)
  await expect(chip(page, 'Status')).toHaveText(/New/) // the filters are still in sight
})

test('a phone turned on its side keeps the list, and draws it as a table when there is room', async ({ page }) => {
  await showPhoneList(page)
  await onPhone(page, { width: 740, height: 390 })
  await expect(page.getByRole('table')).toBeVisible()
  await onPhone(page)
  await expect(page.getByRole('list', { name: 'Records of Orders' })).toBeVisible()
})
