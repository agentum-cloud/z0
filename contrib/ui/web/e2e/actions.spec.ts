// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Somebody opens an order, reads it, and pays, ships, cancels or deletes it, many times a day: each press does what it says once, and the person is told.
// What the page says is held against what the service has (`truth`). Every test changes an order it has made.
import type { Locator, Page } from '@playwright/test'
import { act, choose, expect, make, onPhone, open, restoreOf, showMade, showOrder, signInElsewhere, test, truth } from './page'

const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name })
const question = (page: Page) => page.getByRole('alertdialog')
const toast = (page: Page, text: string | RegExp) => page.getByRole('listitem').filter({ hasText: text })

/** Counts what the page asks the service to change. */
function writes(page: Page): string[] {
  const sent: string[] = []
  page.on('request', (r) => {
    if (r.url().includes('/app/api/') && r.method() !== 'GET') sent.push(`${r.method()} ${new URL(r.url()).pathname.replace(/^.*[0-9a-f-]{36}/, '')} ${r.headers()['idempotency-key'] ?? 'no key'}`)
  })
  return sent
}

test('an order is paid and shipped with a press each, and the page and the list say so', async ({ page }) => {
  const order = await showOrder(page)
  const sent = writes(page)
  await button(page, 'Pay').click()
  await expect(toast(page, `Done: Pay ${order.name}`)).toContainText('Status is now “Paid”')
  await expect(page.locator('dd').getByText('Paid')).toBeVisible()
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })
  await button(page, 'Ship').click()
  await expect(toast(page, `Done: Ship ${order.name}`)).toBeVisible()
  await expect(button(page, 'Ship')).toHaveCount(0)
  expect(await truth(page, order)).toEqual({ status: 'shipped', version: 3, deleted: false })
  expect(new Set(sent.map((line) => line.split(' ')[2])).size).toBe(2) // a key for each press
  await page.getByRole('navigation', { name: 'Where you are' }).getByRole('link', { name: 'Orders' }).click()
  await expect(page.getByRole('row').filter({ hasText: order.name })).toContainText('Shipped')
})

test('an order is cancelled only after a question that names it, whose first button does nothing', async ({ page }) => {
  const order = await showOrder(page)
  const sent = writes(page)
  await button(page, 'Cancel…').click()
  await expect(question(page)).toContainText(`Cancel ${order.name}?`)
  await expect(button(page, 'Go back')).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(question(page)).toHaveCount(0)
  await expect(button(page, 'Cancel…')).toBeFocused()
  expect(sent).toEqual([])
  await button(page, 'Cancel…').click()
  await button(page, `Cancel ${order.name}`).click()
  await expect(toast(page, `Done: Cancel ${order.name}`)).toBeVisible()
  expect(await truth(page, order)).toEqual({ status: 'cancelled', version: 2, deleted: false })
})

test('a deleted order is restored from the toast that says it, and an erase is for good', async ({ page }) => {
  const order = await showOrder(page)
  await choose(page, 'Delete…')
  await expect(button(page, 'Cancel')).toBeFocused()
  await button(page, `Delete ${order.name}`).click()
  await expect(page.getByText('This record is deleted')).toBeVisible()
  expect((await truth(page, order))?.deleted).toBe(true)
  await restoreOf(page).click()
  await expect(toast(page, `${order.name} is restored`)).toBeVisible()
  await page.waitForTimeout(800) // it stays to be read, though the toast whose button was pressed goes
  await expect(toast(page, `${order.name} is restored`)).toBeVisible()
  await expect(button(page, 'Restore')).toHaveCount(0)
  await expect(button(page, 'Pay')).toBeVisible()
  expect(await truth(page, order)).toEqual({ status: 'new', version: 3, deleted: false })

  await choose(page, 'Delete…')
  await button(page, `Delete ${order.name}`).click()
  await choose(page, 'Erase…')
  await expect(question(page)).toContainText('Nobody can bring it back')
  await button(page, `Erase ${order.name}`).click()
  await expect(page.getByRole('heading', { level: 1, name: 'This record is not here any more' })).toBeVisible()
  expect(await truth(page, order)).toBeUndefined()
  await page.getByRole('link', { name: 'Go to Orders' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Orders' })).toBeVisible()
})

test('two tabs: the second to press is told what the first has changed, and is not run until it is pressed again', async ({ page, watch }) => {
  watch.forgive(/412/)
  const order = await showOrder(page)
  const other = await page.context().newPage()
  await showMade(other, order)
  await button(other, 'Pay').click()
  await expect(toast(other, 'Done: Pay')).toBeVisible()
  await other.close()
  await button(page, 'Cancel…').click()
  await button(page, `Cancel ${order.name}`).click()
  await expect(question(page)).toContainText(`${order.name} has changed since you last saw it`)
  await expect(question(page).getByRole('term')).toHaveText(['Status'])
  await expect(question(page).getByRole('definition')).toHaveText(['before:New', 'now:Paid'])
  await expect(question(page)).toContainText('The record does not offer “Cancel” any more.')
  await button(page, 'Close').click()
  await expect(button(page, 'Ship')).toBeVisible() // the page is the record of now

  await act(page, order, 'PATCH', '', { total: 7 })
  await button(page, 'Ship').click()
  await expect(question(page).getByRole('definition')).toHaveText(['before:48,200', 'now:7'])
  await page.waitForTimeout(500)
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 3, deleted: false })
  await button(page, `Ship ${order.name}`).click()
  await expect(toast(page, 'Done: Ship')).toBeVisible()
  expect(await truth(page, order)).toEqual({ status: 'shipped', version: 4, deleted: false })
})

test('a slow answer that is pressed for twice writes once', async ({ page, browserName }) => {
  const order = await showOrder(page)
  const sent = writes(page)
  await page.route('**/pay', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1200))
    await route.continue()
  })
  await button(page, 'Pay').click()
  const working = page.getByRole('main').getByRole('button', { name: 'Working…' })
  await expect(working).toBeVisible()
  if (browserName === 'chromium') await expect(working).toBeFocused() // (Safari gives a button no focus for a click)
  await expect(toast(page, 'Done')).toHaveCount(0)
  await working.click({ force: true })
  await page.keyboard.press('Enter')
  await expect(toast(page, 'Done: Pay')).toBeVisible()
  expect(sent).toHaveLength(1)
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })
})

test('a double click and a key that is held down run one action, and not the one that comes in its place', async ({ page }) => {
  const order = await showOrder(page)
  const box = await button(page, 'Pay').boundingBox()
  if (box === null) throw new Error('no button')
  const [x, y] = [box.x + box.width / 2, box.y + box.height / 2]
  await page.mouse.click(x, y)
  await expect(button(page, 'Ship')).toBeVisible()
  await page.mouse.click(x, y, { clickCount: 2 }) // the second click of a double click, on what is there now
  await page.waitForTimeout(400)
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })

  const held = await showOrder(page)
  await button(page, 'Pay').focus()
  for (let i = 0; i < 12; i++) {
    await page.keyboard.down('Enter')
    await page.waitForTimeout(60)
  }
  await page.keyboard.up('Enter')
  await page.waitForTimeout(400)
  expect(await truth(page, held)).toEqual({ status: 'paid', version: 2, deleted: false })
})

/** Holds a key down as a keyboard does, which presses it again and again, and lets it go. */
async function hold(page: Page, key: string): Promise<void> {
  for (let i = 0; i < 25; i++) {
    await page.keyboard.down(key)
    await page.waitForTimeout(40)
  }
  await page.keyboard.up(key)
  await page.waitForTimeout(300)
}

for (const key of ['Enter', 'Space']) {
  test(`${key} held down on the menu of a row opens it and runs nothing; on an entry it runs that one, and on a yes it answers once`, async ({ page }) => {
    const { order } = await make(page)
    await open(page, 'lan', `/orders?number_contains=${order.name}`)
    const menu = button(page, `Actions: ${order.name}`)
    await menu.focus()
    await page.waitForTimeout(500) // the menu hears the keyboard a moment after its button is there, up to 24 ms in WebKit: nobody presses in it, this test did
    await hold(page, key)
    await expect(page.getByRole('menuitem', { name: 'Edit' })).toBeFocused()
    await page.keyboard.press('ArrowDown')
    await expect(page.getByRole('menuitem', { name: 'Pay' })).toBeFocused()
    expect(await truth(page, order)).toEqual({ status: 'new', version: 1, deleted: false })
    await hold(page, key)
    await expect(toast(page, 'Done: Pay')).toBeVisible()
    expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })
    await expect(menu).toBeFocused()

    await page.keyboard.press('Enter')
    await page.getByRole('menuitem', { name: 'Delete…' }).click()
    const yes = button(page, `Delete ${order.name}`)
    await expect(yes).toBeEnabled()
    await yes.focus()
    await hold(page, key)
    await expect(question(page)).toHaveCount(0)
    expect(await truth(page, order)).toEqual({ status: 'paid', version: 3, deleted: true })
  })
}

test('a double click on an entry of the menu of a row, and on a yes, is one press', async ({ page }) => {
  const { order } = await make(page)
  await open(page, 'lan', `/orders?number_contains=${order.name}`)
  const menu = button(page, `Actions: ${order.name}`)
  await menu.click()
  await page.getByRole('menuitem', { name: 'Pay' }).dblclick()
  await page.waitForTimeout(400)
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })
  await open(page, 'lan', `/orders?number_contains=${order.name}`) // (the second click was on the row, whose link it is)
  await menu.click()
  await page.getByRole('menuitem', { name: 'Delete…' }).click()
  await button(page, `Delete ${order.name}`).dblclick()
  await page.waitForTimeout(400)
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 3, deleted: true })
})

test('a second click while the menu of a row fades away is not a press of what has come in the place of the first', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' }) // the menu is seen going, and the answer comes before it is gone
  const { order } = await make(page)
  await open(page, 'lan', `/orders?number_contains=${order.name}`)
  await button(page, `Actions: ${order.name}`).click()
  const pay = page.getByRole('menuitem', { name: 'Pay' })
  await pay.hover()
  await page.waitForTimeout(300) // it has come whole
  const box = await pay.boundingBox()
  const [x, y] = [(box?.x ?? 0) + (box?.width ?? 0) / 2, (box?.y ?? 0) + (box?.height ?? 0) / 2]
  const answered = page.waitForResponse((r) => r.request().method() !== 'GET' && r.ok())
  await page.mouse.click(x, y)
  await answered
  for (let i = 0; i < 4; i++) {
    await page.mouse.click(x, y)
    await page.waitForTimeout(15)
  }
  await page.waitForTimeout(400)
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })
})

test('what is pressed on the page of one person never leaves in the name of another, and the page is then the new one’s', async ({ page, watch }) => {
  watch.forgive(/401|failed|could not|cannot|blocked|error|lost|network/i)
  const answers: number[] = []
  page.on('response', (r) => {
    if (r.url().includes('/app/api/') && r.request().method() !== 'GET') answers.push(r.status())
  })
  const another = async () => {
    await expect(question(page)).toContainText('Somebody else has signed in')
    expect(answers.splice(0)).toEqual([401]) // refused before the API, which would say 404: this record is not alice's
  }
  // the yes of a question that was open
  const order = await showOrder(page)
  await button(page, 'Cancel…').click()
  await signInElsewhere(page, 'alice')
  await button(page, `Cancel ${order.name}`).click()
  await another()
  await expect(question(page)).toContainText(`Not done: Cancel ${order.name}`)
  // a press
  await button(page, 'Close').click()
  await button(page, 'Pay').click()
  await another()
  // "Try again", after an answer that was lost
  await signInElsewhere(page, 'lan')
  await button(page, 'Close').click()
  await page.route('**/pay', (route) => route.abort('connectionreset'))
  await button(page, 'Pay').click()
  await expect(question(page)).toContainText('We do not know whether it was done')
  await page.unrouteAll()
  await signInElsewhere(page, 'alice')
  await button(page, 'Try again').click()
  await another()
  await expect(question(page)).toContainText('We do not know whether it was done') // nothing is known of the press before
  // a read
  await button(page, 'Close').click()
  await page.getByRole('navigation', { name: 'Main menu' }).getByRole('link', { name: 'Orders' }).click()
  await expect(button(page, /phuong@example.com/)).toBeVisible()
  await expect(page.getByRole('link', { name: 'SO-2026-0200' })).toBeVisible()
  await signInElsewhere(page, 'lan')
  expect(await truth(page, order)).toEqual({ status: 'new', version: 1, deleted: false })
})

test('a connection that is cut after the write is not said to have failed: the record is read, and the same press is tried again without a second write', async ({ page, watch }) => {
  watch.forgive(/failed|could not|cannot|blocked|error|lost|network/i)
  const order = await showOrder(page)
  const sent = writes(page)
  let cut = 0
  await page.route('**/pay', async (route) => {
    // (the page does not see that it was done; this header is the browser's to write, so a route does not see it)
    const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
    if (cut++ === 0) await route.abort('connectionreset')
    else await route.fulfill({ response })
  })
  await button(page, 'Pay').click()
  await expect(question(page)).toContainText('We do not know whether it was done')
  await expect(question(page).getByRole('definition')).toHaveText(['before:New', 'now:Paid'])
  await expect(toast(page, 'Done')).toHaveCount(0)
  await button(page, 'Try again').click()
  await expect(toast(page, 'Done: Pay')).toBeVisible()
  expect(sent).toHaveLength(2)
  expect(new Set(sent).size).toBe(1) // the same request, with the same key
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })
})

test('a customer whose orders are there is not deleted, and the way to them is there', async ({ page, watch }) => {
  watch.forgive(/409/)
  const { customer, order } = await make(page)
  await showMade(page, customer)
  await choose(page, 'Delete…')
  await button(page, /^Delete Đại lý/).click()
  await expect(question(page)).toContainText('Other records still name this one')
  await question(page).getByRole('link', { name: 'Orders' }).click()
  await expect(question(page)).toHaveCount(0)
  await expect(page.locator('a[data-row]')).toHaveText([order.name])
  await expect(button(page, /^Customer/).first()).toHaveText(new RegExp(customer.name)) // the list says whose it is
  await page.goBack()
  await page.getByRole('main').getByRole('link', { name: 'Orders' }).last().click()
  await expect(page.locator('a[data-row]')).toHaveText([order.name])
})

test('a session that has ended leads to the login and back, and what was pressed is not done by itself', async ({ page, watch }) => {
  watch.forgive(/401/)
  const order = await showOrder(page)
  const session = await page.context().cookies()
  await page.context().clearCookies({ name: '__Host-z0_session' })
  await button(page, 'Pay').click()
  await expect(question(page)).toContainText('Your session has ended')
  await question(page).getByRole('link', { name: 'Sign in' }).click()
  await expect(page).toHaveURL(new RegExp(`/login\\?return=${encodeURIComponent(`/app${order.path}`)}$`))
  await page.context().addCookies(session)
  await page.goto(`/app${order.path}`)
  await expect(button(page, 'Pay')).toBeVisible()
  await page.waitForTimeout(400)
  expect(await truth(page, order)).toEqual({ status: 'new', version: 1, deleted: false })
})

test('no address and no step back runs or asks anything', async ({ page }) => {
  const order = await showOrder(page)
  const sent = writes(page)
  await page.goto(`/app${order.path}?action=pay&run=delete#pay`)
  await button(page, 'Cancel…').click()
  await expect(question(page)).toBeVisible()
  await page.goBack()
  await expect(question(page)).toHaveCount(0)
  await page.goForward()
  await expect(button(page, 'Pay')).toBeVisible()
  await expect(question(page)).toHaveCount(0)
  expect(sent).toEqual([])
})

test('a row of the list is changed by its menu where it stands, and the row after it does not come under the pointer', async ({ page }) => {
  const { order } = await make(page)
  const { order: after } = await make(page) // newer, so it is the row before
  await open(page, 'lan', '/orders?number_contains=LAN-')
  const row = page.getByRole('row').filter({ hasText: order.name })
  await expect(row).toBeVisible()
  const menu = page.getByRole('button', { name: `Actions: ${order.name}` })
  await menu.click()
  await page.getByRole('menuitem', { name: 'Pay' }).click()
  await expect(row).toContainText('Paid')
  await expect(menu).toBeFocused()
  await expect(page).toHaveURL(/\/app\/orders\?number_contains=LAN-$/) // the menu lies over the link of the row, and is not it
  const place = await row.boundingBox()
  await menu.click()
  await page.getByRole('menuitem', { name: 'Delete…' }).click()
  await button(page, `Delete ${order.name}`).click()
  await expect(row).toContainText('Deleted')
  expect((await row.boundingBox())?.y).toBe(place?.y)
  await restoreOf(page).click()
  await expect(row).not.toContainText('Deleted')
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 4, deleted: false })
  expect(await truth(page, after)).toEqual({ status: 'new', version: 1, deleted: false })
})

test('with the keyboard alone an order is paid, a delete is thought better of, and the focus is never lost', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'Safari leaves buttons and links out of the Tab order unless the person asks for them in its settings')
  const order = await showOrder(page)
  await page.getByRole('main').getByRole('link', { name: 'Orders' }).focus()
  await page.keyboard.press('Tab')
  await expect(page.getByRole('link', { name: 'Edit' })).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(button(page, 'Pay')).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(button(page, 'Ship')).toBeVisible()
  await expect(page.getByRole('article')).toBeFocused() // not on Ship, which another Enter would press
  await page.keyboard.press('Tab')
  await page.keyboard.press('Tab') // past "Edit"
  await expect(button(page, 'Ship')).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(button(page, 'More actions')).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('menuitem', { name: 'Delete…' })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(button(page, 'Cancel')).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(button(page, `Delete ${order.name}`)).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(button(page, 'Cancel')).toBeFocused() // the focus stays in the question
  await page.keyboard.press('Escape')
  await expect(question(page)).toHaveCount(0)
  await expect(button(page, 'More actions')).toBeFocused()
  expect(await truth(page, order)).toEqual({ status: 'paid', version: 2, deleted: false })
})

test.describe('with a finger', () => {
  test.use({ hasTouch: true })

  test('on a phone the actions are at the foot of the window, wherever the page is, and what was done is said over them', async ({ page }) => {
    const order = await showOrder(page)
    await onPhone(page)
    const pay = button(page, 'Pay')
    for (const y of [10_000, 0]) {
      await page.evaluate((to) => {
        window.scrollTo(0, to)
      }, y)
      expect((await pay.boundingBox())?.y).toBeGreaterThan(844 - 80)
    }
    await pay.tap()
    await expect(toast(page, 'Done: Pay')).toBeVisible()
    expect(await page.evaluate(() => window.scrollY)).toBe(0) // a press of a button that is in sight moves nothing
    const [said, bar] = [await toast(page, 'Done: Pay').boundingBox(), await button(page, 'Ship').boundingBox()]
    expect((said?.y ?? 0) + (said?.height ?? 0)).toBeLessThanOrEqual(bar?.y ?? 0)
    await button(page, 'More actions').tap()
    await page.getByRole('menuitem', { name: 'Delete…' }).tap()
    await button(page, `Delete ${order.name}`).tap()
    await restoreOf(page).tap()
    await expect(toast(page, 'is restored')).toBeVisible()
    expect(await truth(page, order)).toEqual({ status: 'paid', version: 4, deleted: false })
  })

  test('on a phone nothing that has the focus is under the message that stays on a list', async ({ page }) => {
    const { order } = await make(page)
    await open(page, 'lan', '/orders')
    await onPhone(page)
    await button(page, `Actions: ${order.name}`).tap()
    await page.getByRole('menuitem', { name: 'Delete…' }).tap()
    await button(page, `Delete ${order.name}`).tap()
    await expect(restoreOf(page)).toBeVisible()
    await page.getByRole('main').getByRole('link').first().focus()
    let onRows = 0
    for (let i = 0; i < 40; i++) {
      await page.keyboard.press('Tab')
      const isRow = await page.evaluate(() => {
        const at = document.activeElement
        return at?.closest('[data-list]') !== null && at?.closest('[data-sonner-toast]') === null
      })
      if (!isRow) continue
      onRows++
      const under = () =>
        page.evaluate(() => {
          const said = document.querySelector('[data-sonner-toast][data-front="true"]')?.getBoundingClientRect().top ?? 0
          return (document.activeElement?.getBoundingClientRect().bottom ?? 0) - said
        })
      // (asked again: the WebKit of Linux moves the page to what has the focus with the next frame, and not at once)
      await expect.poll(under, { message: 'how far what has the focus goes under the message', timeout: 2000 }).toBeLessThanOrEqual(0)
    }
    expect(onRows).toBeGreaterThan(20)
  })

  test('a double tap on an entry that asks is no answer to the question, whose yes opens under the finger', async ({ page }) => {
    const { order } = await make(page)
    await open(page, 'lan', `/orders?number_contains=${order.name}`)
    await onPhone(page)
    const [menu, entry, yes] = [button(page, `Actions: ${order.name}`), page.getByRole('menuitem', { name: 'Cancel…' }), button(page, `Cancel ${order.name}`)]
    const middle = async (at: Locator) => {
      const box = await at.boundingBox()
      if (box === null) throw new Error('it is not there')
      return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
    }
    await menu.tap()
    const from = await middle(entry)
    await entry.tap()
    await question(page).evaluate((dialog) => Promise.all(dialog.getAnimations().map((one) => one.finished))) // it grows into its place: until then the yes stands elsewhere
    const to = await middle(yes)
    await button(page, 'Go back').tap()
    await expect(question(page)).toHaveCount(0)
    await page.evaluate((down) => {
      document.querySelector('main')?.style.setProperty('margin-top', `${String(down)}px`) // as a list scrolled so far that the entry is where the yes will be
    }, to.y - from.y)
    await menu.tap()
    const { x, y } = await middle(entry)
    expect(Math.abs(y - to.y)).toBeLessThan(16)
    await page.touchscreen.tap(x, y)
    await page.waitForTimeout(150)
    expect(await yes.evaluate((e, [left, top]) => e.contains(document.elementFromPoint(left, top)), [x, y] as const)).toBe(true) // the second tap is on the yes
    await page.touchscreen.tap(x, y)
    await page.waitForTimeout(500)
    await expect(question(page)).toContainText(`Cancel ${order.name}?`)
    expect(await truth(page, order)).toEqual({ status: 'new', version: 1, deleted: false })
    await yes.tap()
    await expect(toast(page, `Done: Cancel ${order.name}`)).toBeVisible()
  })
})

for (const width of [390, 1280]) {
  test(`the delete question uses the catalogue at ${String(width)}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const order = await showOrder(page)
    await button(page, 'More actions').press('Enter')
    await page.getByRole('menuitem', { name: 'Delete…' }).press('Enter')
    await expect(question(page)).toContainText('“Restore” can bring it back if you have permission.')
    await expect(button(page, 'Cancel')).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(question(page)).toHaveCount(0)
    await expect(button(page, 'More actions')).toBeFocused()
    expect((await truth(page, order))?.deleted).toBe(false)
  })
}
