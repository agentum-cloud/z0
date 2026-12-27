// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Somebody enters thirty orders a day, at a desk with the keyboard or on a phone, and never loses what they typed. What the page says is held against what the
// service has. Every test works with a customer and records it has made.
import { randomUUID } from 'node:crypto'
import type { Page } from '@playwright/test'
import { act, call, expect, field, make, onPhone, open, pick, screenOf, send, shipped, showEdit, showMade, showNew, test, truth } from './page'

const toast = (page: Page, text: string | RegExp) => page.getByRole('listitem').filter({ hasText: text })
const question = (page: Page) => page.getByRole('alertdialog')
const mark = () => randomUUID().slice(0, 8).toUpperCase()

/** What the service has of the records with this number. */
async function having(page: Page, path: string, number: string): Promise<readonly Record<string, unknown>[]> {
  const { body } = await call(page, 'GET', `${path}?number_contains=${number}`)
  return body['items'] as Record<string, unknown>[]
}

/** Answers the first question of the browser with yes, and counts how many it asked. */
function asks(page: Page): { readonly count: () => number } {
  let n = 0
  page.on('dialog', (dialog) => {
    n++
    void dialog.accept()
  })
  return { count: () => n }
}

test('an order is entered with the keyboard alone, and the next after it', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'Safari leaves buttons out of the Tab order unless the person asks for them in its settings')
  const { customer } = await showNew(page)
  const keys = page.keyboard
  const [first, second] = [`KEY-${mark()}`, `KEY-${mark()}`]
  for (const number of [first, second]) {
    await expect(field(page, 'Number')).toBeFocused()
    await keys.type(number)
    await keys.press('Tab') // the order of the page
    await expect(page.getByRole('combobox', { name: /^Customer/ })).toBeFocused()
    await keys.type(customer.name.slice(-8)) // the first letter opens the choices
    await expect(page.getByRole('option')).toHaveText([customer.name])
    await expect(page.getByRole('listbox')).toHaveAttribute('aria-busy', 'false') // the choices are those of the whole text
    await keys.press('Enter')
    await expect(page.getByRole('combobox', { name: /^Customer/ })).toHaveText(customer.name)
    await expect(page.getByRole('combobox', { name: /^Customer/ })).toBeFocused()
    await keys.press('Tab')
    await expect(field(page, 'Total')).toBeFocused()
    await keys.type('1250')
    await keys.press('Enter')
    await page.waitForTimeout(200)
    expect(await having(page, '/orders', number)).toEqual([]) // an Enter in the form sends nothing
    await keys.press(number === first ? 'Control+Shift+Enter' : 'Control+Enter')
    await expect(toast(page, `${number} is created`)).toBeVisible()
  }
  await expect(page.getByRole('heading', { level: 1, name: second })).toBeVisible()
  await expect(page.getByRole('article')).toBeVisible()
  for (const number of [first, second]) expect(await having(page, '/orders', number)).toMatchObject([{ total: 1250, status: 'new', customer_id: customer.path.replace('/customers/', '') }])
})

test('while the choices of a record are open the page behind takes no focus, and has it back after', async ({ page }) => {
  await showNew(page)
  await page.getByRole('combobox', { name: /^Customer/ }).click()
  await expect(page.getByRole('option')).not.toHaveCount(0)
  const inside = () => page.evaluate(() => document.activeElement?.closest('[data-slot="popover-content"]') != null)
  await expect.poll(inside).toBe(true)
  for (const key of ['Tab', 'Tab', 'Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab']) {
    await page.keyboard.press(key)
    expect(await inside(), key).toBe(true)
  }
  await page.evaluate(() => {
    for (const e of document.querySelectorAll<HTMLElement>('main input, main button, main a')) e.focus()
  })
  await expect.poll(inside).toBe(true)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('combobox', { name: /^Customer/ })).toBeFocused()
})

test('the way back from a new order is to the list it was begun from, which has it', async ({ page }) => {
  const { customer, order } = await make(page)
  await open(page, 'lan', `/orders?customer_id_in=${customer.path.replace('/customers/', '')}`)
  await expect(page.locator('a[data-row]')).toHaveText([order.name])
  await page.getByRole('link', { name: 'New order' }).click()
  const number = `NEXT-${mark()}`
  await field(page, 'Number').fill(number)
  await pick(page, 'Customer', customer.name.slice(-8), customer.name)
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: number })).toBeVisible()
  await page.goBack()
  await expect(page.locator('a[data-row]')).toHaveText([number, order.name])
})

test('what is typed before the choices have come finds the record all the same, and one that came late is not asked for twice', async ({ page }) => {
  const { customer } = await showNew(page)
  const asked: string[] = []
  await page.route(/\/app\/api\/customers(\?|$)/, async (route) => {
    asked.push(new URL(route.request().url()).search)
    await new Promise((resolve) => setTimeout(resolve, 900))
    await route.continue()
  })
  await pick(page, 'Customer', customer.name.slice(-8), customer.name)
  await expect(page.getByRole('combobox', { name: /^Customer/ })).toHaveText(customer.name)
  expect(asked).toEqual(['', `?name_contains=${customer.name.slice(-8)}`])
})

test('a second click on a choice that fades away does not take the choice back', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await open(page, 'lan', '/claims/new')
  await page.request.get('/login?as=lan')
  const title = `Bàn ${mark()}`
  await call(page, 'POST', '/products', { sku: `SKU-${mark()}`, title, price: 100 })
  const product = page.getByRole('combobox', { name: /^Product/ })
  await product.click()
  await page.getByPlaceholder('Type a part of the name').fill(title.slice(-8))
  await expect(page.getByRole('option')).toHaveText([title])
  await page.waitForTimeout(300) // it has come whole
  await page.getByRole('option').dblclick()
  await page.waitForTimeout(400)
  await expect(product).toHaveText(title)
})

test('every kind of field is written as it was typed, and an edit changes what was changed and nothing else', async ({ page }) => {
  const number = `CL-${mark()}`
  await page.request.get('/login?as=lan')
  const { body: product } = await call(page, 'POST', '/products', { sku: `SKU-${mark()}`, title: `Ghế gỗ ${number}`, price: 100 })
  await open(page, 'lan', '/claims/new')
  await field(page, 'Number').fill(number)
  await field(page, 'Reason').selectOption({ label: 'Damaged' })
  await page.getByRole('radiogroup', { name: /^Heard by/ }).getByText('Mail').click() // the word is as good as the ring beside it
  await page.getByRole('radiogroup', { name: /^Urgent/ }).getByRole('radio', { name: 'No', exact: true }).click()
  await field(page, 'Parcels').fill('2')
  await field(page, 'Amount claimed').fill('12345678.90')
  await field(page, 'Bought on').fill('2026-02-28')
  await field(page, 'Found at').fill('2026-03-01T08:15')
  await field(page, 'Story').fill('Broken\nat the edge.\n\n<b>Vỡ</b>')
  await field(page, 'Parts').fill('{"serial": 9007199254740993, "at": {"x": 1, "y": 2}}')
  await expect(page.getByText('This can be read as JSON.')).toBeVisible()
  await field(page, 'Photo').setInputFiles({ name: 'ảnh vỡ (1).png', mimeType: 'image/png', buffer: Buffer.from('\x89PNG\r\n\x1a\n0000', 'latin1') })
  await expect(page.getByText('ảnh vỡ (1).png (12 bytes)')).toBeVisible()
  await field(page, 'Pin').fill('hoa sen')
  await field(page, 'Shop').fill('Hà Nội')
  await pick(page, 'Product', number.slice(3), `Ghế gỗ ${number}`)
  await send(page, 'Create')
  await expect(toast(page, `${number} is created`)).toBeVisible()
  const [claim] = await having(page, '/claims', number)
  expect(claim).toMatchObject({
    reason: 'damaged', heard_by: 'mail', urgent: false, insured: false, parcels: 2, amount: '12345678.90', bought_on: '2026-02-28', found_at: '2026-03-01T08:15:00Z',
    story: 'Broken\nat the edge.\n\n<b>Vỡ</b>', photo: { name: 'ảnh vỡ (1).png', size: 12, content_type: 'image/png' }, shop: 'Hà Nội', product_id: product['id'],
  })
  expect(claim).not.toHaveProperty('pin')
  await expect(page.locator('dd pre')).toContainText('9007199254740993') // on the record too

  await page.getByRole('link', { name: 'Edit' }).click()
  await expect(field(page, 'Parts')).toHaveValue(/9007199254740993/)
  await expect(field(page, 'Pin')).toHaveValue('')
  await expect(page.getByRole('main').getByLabel(/^Shop/)).toHaveCount(0)
  await expect(page.getByText('It is set when the record is made, and does not change afterwards.')).toBeVisible()
  await field(page, 'Parts').fill('{"serial": 9007199254740993, "at": {"x": 3}}')
  await page.getByRole('button', { name: 'Take away: Photo' }).click()
  await page.getByRole('button', { name: 'Take away: Product' }).click()
  let sent = ''
  page.on('request', (r) => {
    if (r.method() === 'PATCH') sent = r.postData() ?? ''
  })
  await send(page, 'Save')
  await expect(toast(page, `${number} is saved`)).toBeVisible()
  expect(JSON.parse(sent)).toEqual({ parts: { at: { x: 3, y: null } }, photo: null, product_id: null })
  const raw = await page.request.get(`/app/api/claims/${String(claim?.['id'])}`, { headers: { 'sec-fetch-site': 'same-origin' } })
  expect((await raw.text()).replaceAll(' ', '')).toContain('"parts":{"at":{"x":3},"serial":9007199254740993}')
  await expect(page.getByRole('heading', { level: 1, name: number })).toBeVisible() // where the edit was opened
})

test('each fault is at its field, in words, before anything is sent, and the service’s own land there too', async ({ page, watch }) => {
  watch.forgive(/40[09]|415/)
  const { order, customer } = await showNew(page)
  const posts: string[] = []
  page.on('request', (r) => {
    if (r.method() === 'POST') posts.push(r.url())
  })
  await field(page, 'Total').fill('12.5')
  await expect(page.getByRole('main').getByRole('alert')).toHaveCount(0) // not while it is typed first
  await field(page, 'Contact').focus()
  await expect(field(page, 'Total')).toHaveAccessibleDescription(/Write a whole number/)
  await field(page, 'Contact').fill('hoasen')
  await send(page, 'Create')
  await expect(field(page, 'Number')).toBeFocused()
  await expect(field(page, 'Number')).toHaveAccessibleDescription('Fill this in.')
  await expect(field(page, 'Contact')).toHaveAccessibleDescription(/ada@example.com/)
  expect(posts).toEqual([])

  await field(page, 'Number').fill(order.name) // there is one
  await field(page, 'Total').fill('12')
  await field(page, 'Contact').fill('')
  await pick(page, 'Customer', customer.name.slice(-8), customer.name)
  await send(page, 'Create')
  await expect(field(page, 'Number')).toHaveAccessibleDescription('Another record has this already. It has to be the only one.')
  await expect(field(page, 'Number')).toBeFocused()
  await expect(field(page, 'Total')).toHaveValue('12')

  await open(page, 'lan', '/claims/new')
  const photo = field(page, 'Photo')
  await photo.setInputFiles({ name: 'a.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF') })
  await expect(photo).toHaveAccessibleDescription(/This takes PNG, JPEG, and no other kind of file/)
  await photo.setInputFiles({ name: 'a.png', mimeType: 'image/png', buffer: Buffer.alloc(1024 * 1024 + 1) })
  await expect(photo).toHaveAccessibleDescription(/this takes 1 MB at most/)
  await photo.setInputFiles({ name: 'a.png', mimeType: 'image/png', buffer: Buffer.from('<html><script>alert(1)</script>') })
  await expect(photo).toHaveAccessibleDescription(/the body is HTML or XML/) // only the service can say so
})

test('half a day and a day that does not exist are said, and not taken for an empty field', async ({ page, browserName }) => {
  await open(page, 'lan', '/claims/new')
  const day = field(page, 'Bought on')
  await day.click()
  await page.keyboard.type(browserName === 'webkit' ? '17' : '1709')
  await field(page, 'Story').focus()
  await expect(day).toHaveAccessibleDescription('Give a whole day.')
  await day.fill('2026-09-17')
  await expect(day).not.toHaveAccessibleDescription(/whole/)
})

test('two people edit one order: what each changed alone is joined, what both changed stands side by side, and nothing is sent before a choice', async ({ page, watch }) => {
  watch.forgive(/412/)
  const order = await showEdit(page)
  const other = await page.context().newPage()
  await showMade(other, order)
  await other.getByRole('link', { name: 'Edit' }).click()
  await field(other, 'Total').fill('99')
  await field(other, 'Website').fill('https://example.com/other')
  await send(other, 'Save')
  await expect(toast(other, 'is saved')).toBeVisible()
  await other.close()

  await field(page, 'Total').fill('12')
  await field(page, 'Phone').fill('+84 912 345 678')
  await send(page, 'Save')
  const said = page.getByRole('main').getByRole('alert')
  await expect(said).toContainText(`${order.name} has changed since you last saw it`)
  await expect(said).toContainText('Changed meanwhile, and here now as it is saved: Website.')
  await expect(field(page, 'Website')).toHaveValue('https://example.com/other')
  await expect(page.getByRole('definition')).toHaveText(['12', '99'])
  await page.waitForTimeout(400)
  expect((await truth(page, order))?.version).toBe(2)
  await page.getByRole('button', { name: 'Take theirs' }).click()
  await expect(field(page, 'Total')).toHaveValue('99')
  await send(page, 'Save')
  await expect(toast(page, 'is saved')).toBeVisible()
  expect(await having(page, '/orders', order.name)).toMatchObject([{ total: 99, phone: '+84912345678', website: 'https://example.com/other', version: 3 }])
})

test('an order is made once by a double click, by keys that are held, and by a second try after the answer was lost', async ({ page, watch }) => {
  watch.forgive(/failed|could not|cannot|blocked|error|lost|network/i)
  const { customer } = await showNew(page)
  const enter = async (number: string) => {
    await field(page, 'Number').fill(number)
    await pick(page, 'Customer', customer.name.slice(-8), customer.name)
  }
  const slow = async (route: { continue: () => Promise<void> }) => {
    await new Promise((resolve) => setTimeout(resolve, 600))
    await route.continue()
  }
  const twice = `TWO-${mark()}`
  await enter(twice)
  await page.route('**/app/api/orders', (route) => (route.request().method() === 'POST' ? slow(route) : route.continue()))
  await page.getByRole('button', { name: 'Create', exact: true }).dblclick()
  await expect(toast(page, `${twice} is created`)).toBeVisible()
  expect(await having(page, '/orders', twice)).toHaveLength(1)

  await open(page, 'lan', '/orders/new')
  const held = `HELD-${mark()}`
  await enter(held)
  await page.keyboard.down('Control')
  for (let i = 0; i < 20; i++) {
    await page.keyboard.down('Enter')
    await page.waitForTimeout(40)
  }
  await page.keyboard.up('Enter')
  await page.keyboard.up('Control')
  await expect(toast(page, `${held} is created`)).toBeVisible()
  expect(await having(page, '/orders', held)).toHaveLength(1)
  await page.unrouteAll({ behavior: 'wait' })

  await open(page, 'lan', '/orders/new')
  const lost = `LOST-${mark()}`
  await enter(lost)
  let cut = 0
  await page.route('**/app/api/orders', async (route) => {
    if (route.request().method() !== 'POST') return route.continue()
    const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } }) // (it is written)
    return cut++ === 0 ? route.abort('connectionreset') : route.fulfill({ response })
  })
  await send(page, 'Create')
  await expect(page.getByRole('alert')).toContainText('We do not know whether it was done')
  asks(page)
  await page.reload() // and even so
  await expect(page.getByRole('note')).toContainText('It is safe to send again as it is')
  await expect(page.getByRole('combobox', { name: /^Customer/ })).toHaveText(customer.name)
  await send(page, 'Create')
  await expect(toast(page, `${lost} is created`)).toBeVisible()
  expect(cut).toBe(2)
  expect(await having(page, '/orders', lost)).toHaveLength(1)
})

test('an order whose answer was lost is made once, though the page is loaded again and the session ends before the next try', async ({ page, watch }) => {
  watch.forgive(/401|failed|could not|cannot|blocked|error|lost|network/i)
  const { customer } = await showNew(page)
  asks(page)
  const number = `ONCE-${mark()}`
  await field(page, 'Number').fill(number)
  await pick(page, 'Customer', customer.name.slice(-8), customer.name)
  await page.route('**/app/api/orders', async (route) => {
    if (route.request().method() !== 'POST') return route.continue()
    await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } }) // (it is written)
    return route.abort('connectionreset')
  })
  await send(page, 'Create')
  await expect(page.getByRole('alert')).toContainText('We do not know whether it was done')
  await page.unrouteAll({ behavior: 'wait' })
  await page.reload()
  await expect(page.getByRole('note')).toContainText('It is safe to send again as it is')
  await page.context().clearCookies({ name: '__Host-z0_session' })
  await send(page, 'Create')
  await expect(page.getByRole('main')).toContainText('We do not know whether it was done')
  await expect(page.getByRole('main')).not.toContainText('Nothing was done')
  await page.getByRole('link', { name: 'Sign in' }).click()
  await open(page, 'lan', '/orders/new')
  await expect(page.getByRole('note')).toContainText('It is safe to send again as it is')
  await send(page, 'Create')
  await expect(toast(page, `${number} is created`)).toBeVisible()
  expect(await having(page, '/orders', number)).toHaveLength(1)
})

test('a secret is hidden until it is asked for, is no password to the browser, and is in no storage', async ({ page }) => {
  await open(page, 'lan', '/claims/new')
  const pin = field(page, 'Pin')
  const look = () => pin.evaluate((input) => getComputedStyle(input).getPropertyValue('-webkit-text-security'))
  await pin.fill('hoa sen')
  expect([await look(), await pin.getAttribute('type'), await pin.getAttribute('autocomplete')]).toEqual(['disc', 'text', 'off'])
  await page.getByRole('button', { name: 'Show: Pin' }).click()
  expect(await look()).toBe('none')
  await page.getByRole('button', { name: 'Hide: Pin' }).click()
  expect(await look()).toBe('disc')
  await field(page, 'Number').fill('CL-1')
  asks(page)
  await page.reload()
  await expect(page.getByRole('note')).toContainText('Not kept, to be given again: Pin')
  await expect(field(page, 'Number')).toHaveValue('CL-1')
  await expect(pin).toHaveValue('')
})

test('what was typed in a field that may not be written any more stays in sight, to be copied', async ({ page, watch }) => {
  await screenOf('an edit of a field that may not be written any more').show(page, watch)
  const lost = page.getByRole('note').filter({ hasText: 'This can no longer be written here' })
  await expect(lost).toContainText('https://example.com/mine')
  await expect(field(page, 'Total')).toHaveValue('50000')
  await page.getByRole('main').getByRole('alert').getByRole('button', { name: 'Total' }).click()
  await expect(field(page, 'Total')).toBeFocused()
  await expect(field(page, 'Total')).toBeInViewport()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(question(page)).toContainText('What you typed here is lost if you leave.')
})

test('a file that is not taken is put away, and the form goes without it', async ({ page }) => {
  const number = `CL-${mark()}`
  await open(page, 'lan', '/claims/new')
  await field(page, 'Number').fill(number)
  await field(page, 'Reason').selectOption({ label: 'Late' })
  await field(page, 'Amount claimed').fill('1')
  await field(page, 'Shop').fill('Huế')
  const photo = field(page, 'Photo')
  const large = { name: 'a.png', mimeType: 'image/png', buffer: Buffer.alloc(1024 * 1024 + 1) }
  await photo.setInputFiles(large)
  await expect(photo).toHaveAccessibleDescription(/this takes 1 MB at most/)
  await expect(photo).toHaveValue('')
  await page.getByRole('button', { name: 'Take away: Photo' }).click()
  await expect(photo).not.toHaveAccessibleDescription(/at most/)
  await send(page, 'Create')
  await expect(toast(page, `${number} is created`)).toBeVisible()
})

test('a session that ends in the middle of a form leads to the login, and what was typed is there for the same person and for nobody else', async ({ page, watch }) => {
  watch.forgive(/401/)
  const { customer } = await showNew(page)
  const asked = asks(page)
  const number = `BACK-${mark()}`
  const end = async () => {
    await page.context().clearCookies({ name: '__Host-z0_session' })
    await send(page, 'Create')
    await page.getByRole('link', { name: 'Sign in' }).click()
    await expect(page).toHaveURL(/\/login\?return=%2Fapp%2Forders%2Fnew$/)
  }
  await field(page, 'Number').fill(number)
  await pick(page, 'Customer', customer.name.slice(-8), customer.name)
  await end()
  await open(page, 'lan', '/orders/new')
  await expect(page.getByRole('note')).toContainText('What you typed is here again')
  await expect(field(page, 'Number')).toHaveValue(number)
  await expect(page.getByRole('combobox', { name: /^Customer/ })).toHaveText(customer.name)
  await end()
  await open(page, 'alice', '/orders/new')
  await expect(field(page, 'Number')).toHaveValue('')
  await open(page, 'lan', '/orders/new')
  await expect(field(page, 'Number')).toHaveValue('')
  expect(asked.count()).toBe(0) // the way to the login asks nothing, for nothing is lost by it
  expect(await having(page, '/orders', number)).toEqual([])
})

test('a wrong press on Back, on a link and on the cross of the tab asks first, and only when something was typed', async ({ page }) => {
  const { order } = await make(page)
  await showMade(page, order)
  await page.getByRole('link', { name: 'Edit' }).click()
  await expect(field(page, 'Number')).toBeFocused()
  await page.goBack()
  await expect(page.getByRole('heading', { level: 1, name: order.name, exact: true })).toBeVisible()
  await page.goForward()
  await field(page, 'Total').fill('12')
  await page.goBack()
  await expect(question(page)).toContainText('What you typed here is lost if you leave.')
  await expect(page).toHaveURL(new RegExp(`${order.path}/edit$`))
  await page.getByRole('button', { name: 'Stay here' }).click()
  await expect(question(page)).toHaveCount(0)
  await expect(field(page, 'Total')).toHaveValue('12')
  await page.getByRole('navigation', { name: 'Main menu' }).getByRole('link', { name: 'Products' }).click()
  await page.getByRole('button', { name: 'Stay here' }).click()
  await expect(question(page)).toHaveCount(0)
  // WebKit closes a page that is busy for some tenths of a second and does not ask: the page is quiet first, five timers in a row at their time,
  // or ten seconds: a machine that is busy all the while is no reason to stand still
  await page.evaluate(async () => {
    const end = performance.now() + 10_000
    for (let quiet = 0; quiet < 5 && performance.now() < end; ) {
      const from = performance.now()
      await new Promise((done) => setTimeout(done, 20))
      quiet = performance.now() - from < 60 ? quiet + 1 : 0
    }
  })

  const asked = page.waitForEvent('dialog')
  void page.close({ runBeforeUnload: true })
  const dialog = await asked
  expect(dialog.type()).toBe('beforeunload')
  await dialog.dismiss()

  await page.goBack()
  await page.getByRole('button', { name: 'Leave', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: order.name, exact: true })).toBeVisible()
  expect((await truth(page, order))?.version).toBe(1)
  await page.goForward()
  await expect(field(page, 'Total')).toHaveValue('48200')
})

test('an edit from a row leads back to the list as it was, with what is new in it', async ({ page }) => {
  const { order } = await make(page)
  await open(page, 'lan', `/orders?number_contains=${order.name}`)
  await page.getByRole('button', { name: `Actions: ${order.name}` }).click()
  await page.getByRole('menuitem', { name: 'Edit' }).click()
  await field(page, 'Total').fill('777')
  await send(page, 'Save')
  await expect(page).toHaveURL(new RegExp(`/app/orders\\?number_contains=${order.name}$`))
  await expect(page.getByRole('row').filter({ hasText: order.name })).toContainText('777')
})

test('an action that takes a value asks for it, and nothing else writes that field', async ({ page }) => {
  const order = await shipped(page)
  await open(page, 'lan', `${order.path}/edit`)
  await expect(field(page, 'Number')).toBeVisible()
  await expect(page.getByLabel(/^Return reason/)).toHaveCount(0) // it has no value yet, and the edit does not write it
  await expect(page.getByText('It is not changed here, but by: Return.')).toBeVisible()
  await showMade(page, order)
  await page.getByRole('button', { name: 'Return…' }).click()
  const reason = field(page, 'Return reason')
  await expect(reason).toBeFocused()
  await reason.fill('Too small.\nThe customer wants the next size.')
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'Stay here' }).click()
  await expect(reason).toHaveValue(/next size/)
  await send(page, `Return ${order.name}`)
  await expect(toast(page, `Done: Return ${order.name}`)).toContainText('Status is now “Returned”')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(await having(page, '/orders', order.name)).toMatchObject([{ status: 'returned', return_reason: 'Too small.\nThe customer wants the next size.' }])
})

test('what was typed for an action is there again after the login, in the dialog it was typed in, and nothing is sent by itself', async ({ page, watch }) => {
  watch.forgive(/401/)
  const order = await shipped(page)
  await showMade(page, order)
  await page.getByRole('button', { name: 'Return…' }).click()
  await field(page, 'Return reason').fill('Too small.')
  await page.context().clearCookies({ name: '__Host-z0_session' })
  await send(page, `Return ${order.name}`)
  await page.getByRole('link', { name: 'Sign in' }).click()
  await expect(page).toHaveURL(/\/login\?return=/)
  await open(page, 'lan', order.path)
  await expect(page.getByRole('dialog')).toContainText('What you typed is here again')
  await expect(field(page, 'Return reason')).toHaveValue('Too small.')
  await page.waitForTimeout(300)
  expect((await truth(page, order))?.status).toBe('shipped')
  await send(page, `Return ${order.name}`)
  await expect(toast(page, `Done: Return ${order.name}`)).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { level: 1, name: order.name })).toBeVisible()
  await page.waitForTimeout(300)
  await expect(page.getByRole('dialog')).toHaveCount(0)
})

test('a hostile text is text in a form, in its choices, and in what is said', async ({ page, watch }) => {
  watch.forgive(/412/)
  const hostile = `<img src=x onerror=alert(1)>${mark()}`
  await page.request.get('/login?as=lan')
  const { body: customer } = await call(page, 'POST', '/customers', { name: hostile })
  await open(page, 'lan', '/orders/new')
  await field(page, 'Number').fill(hostile)
  await field(page, 'Note').fill(hostile)
  await pick(page, 'Customer', hostile.slice(-8), hostile)
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: hostile })).toBeVisible()
  const [order] = await having(page, '/orders', encodeURIComponent(hostile))
  await page.getByRole('link', { name: 'Edit' }).click()
  await field(page, 'Note').fill(`${hostile} mine`)
  await act(page, { name: hostile, path: `/orders/${String(order?.['id'])}` }, 'PATCH', '', { note: `${hostile} theirs` })
  await send(page, 'Save')
  await expect(page.getByRole('definition')).toHaveText([`${hostile} mine`, `${hostile} theirs`])
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(`Edit ${hostile}`)
  expect(await page.locator('main img').count()).toBe(0)
  expect(customer['name']).toBe(hostile)
})

test.describe('with a finger', () => {
  test.use({ hasTouch: true })

  test('on a phone each field has the keys it needs, and the button that sends is in reach wherever the page is', async ({ page }) => {
    const { customer } = await make(page)
    await open(page, 'lan', '/orders?number_contains=LAN-')
    await onPhone(page)
    await expect(page.getByRole('link', { name: 'New order' })).toHaveText('New') // (there is no room for more)
    await page.getByRole('link', { name: 'New order' }).tap()
    await expect(page.getByRole('heading', { level: 1, name: 'New order' })).toBeVisible()
    await expect(field(page, 'Number')).not.toBeFocused() // the keys would cover the page before it was read
    const keys = async (name: string) => field(page, name).getAttribute('inputmode')
    expect([await keys('Total'), await keys('Contact'), await keys('Phone'), await keys('Website')]).toEqual(['numeric', 'email', 'tel', 'url'])
    const create = page.getByRole('button', { name: 'Create', exact: true })
    for (const y of [10_000, 0]) {
      await page.evaluate((to) => {
        window.scrollTo(0, to)
      }, y)
      expect((await create.boundingBox())?.y).toBeGreaterThan(844 - 100)
    }
    const number = `TAP-${mark()}`
    await field(page, 'Number').fill(number)
    await page.getByRole('combobox', { name: /^Customer/ }).tap()
    await page.getByPlaceholder('Type a part of the name').fill(customer.name.slice(-8))
    await page.getByRole('option', { name: customer.name }).tap()
    await create.tap()
    await expect(toast(page, `${number} is created`)).toBeVisible()
    expect(await having(page, '/orders', number)).toHaveLength(1)
  })

  test('on a phone the second tap of a double tap on the button that saves does not press what the record has in its place', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    const { order } = await make(page)
    await showMade(page, order)
    await onPhone(page)
    const middle = async (name: string) => {
      const box = await page.getByRole('button', { name, exact: true }).boundingBox()
      return [(box?.x ?? 0) + (box?.width ?? 0) / 2, (box?.y ?? 0) + (box?.height ?? 0) / 2] as const
    }
    const pay = await middle('Pay')
    await page.getByRole('link', { name: 'Edit' }).tap()
    await field(page, 'Total').fill('12')
    const save = await middle('Save')
    expect(Math.hypot(pay[0] - save[0], pay[1] - save[1])).toBeLessThan(60) // they are at one place, near enough for a thumb
    const at = [pay[0], save[1]] as const // on both
    for (let i = 0; i < 25; i++) {
      await page.mouse.click(...at) // each a click of its own to the browser, as in one that does not count taps
      await page.waitForTimeout(30)
    }
    await page.waitForTimeout(500)
    await expect(page.getByRole('button', { name: 'Pay' })).toBeVisible()
    expect(await truth(page, order)).toEqual({ status: 'new', version: 2, deleted: false })
    await page.touchscreen.tap(...at) // and later it is a press like any other
    await expect(toast(page, 'Done: Pay')).toBeVisible()
  })
})
