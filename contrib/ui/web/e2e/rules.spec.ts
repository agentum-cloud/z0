// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The rules and the approvals of examples/erp, which two owners change together: one asks, the other reads what would change and says yes on a phone, and the
// first puts it in force. Every screen of it is looked at (looks.ts) and every control on it pressed.
import { AxeBuilder } from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { SCREENS, ask, askAlike, askAndApprove, button, call, change, newVersion, open, phoneOf, quoteOf, showRefused, title, toast, vote, yes } from './erp'
import { lookAtAll } from './looks'
import { expect, geometry, onPhone, pressEveryControl, test } from './page'

test('a version is put in force by two owners, and the one before it again the same way', async ({ page, browser }) => {
  test.setTimeout(120_000)
  // a small change of the rule of the contracts: from here on a contract needs one more yes
  const next = await newVersion(page, 'contract', { was: '"lt":1}', will: '"lt":2}' }, 'Two managers look at each contract')
  const bob = await phoneOf(browser)
  await open(bob, 'bob', '/approval_requests')

  await open(page, 'owner', next.rulePath)
  await title(page, 'Contracts')
  await expect(page.getByRole('list', { name: 'Versions' }).getByRole('listitem').filter({ has: page.getByText('In force', { exact: true }) })).toContainText('Version 1')
  await page.getByRole('link', { name: 'Version 2' }).click()
  await title(page, 'Contracts, version 2')
  await expect(change(page)).toContainText(/Now.*fewer than 1.*After.*fewer than 2/)
  await askAndApprove(page, bob, 'Contracts, version 2', [/Now.*fewer than 1.*After.*fewer than 2/])

  await page.reload()
  await button(page, 'Put in force…').click()
  await expect(change(page.getByRole('alertdialog'))).toContainText(/fewer than 1.*fewer than 2/)
  await yes(page, 'Put in force')
  await expect(toast(page, 'Contracts, version 2 is in force')).toBeVisible()
  await expect(page.getByText('This version is in force.')).toBeVisible()
  expect((await call(page, 'owner', 'GET', `/decisions/${next.rule}`))['active_version_id']).toBe(next.id)

  // what was asked for the rule as it was is worth nothing now, and says so
  await bob.goto('/app/approval_requests')
  await expect(bob.getByRole('list', { name: 'Done' })).toContainText('It was approved, and is done.')

  await page.goto(`/app${next.rulePath}`)
  await page.getByRole('link', { name: 'Version 1', exact: true }).click()
  await title(page, 'Contracts, version 1')
  await askAndApprove(page, bob, 'Contracts, version 1', [/Now.*fewer than 2.*After.*fewer than 1/])
  await page.reload()
  await button(page, 'Go back to this…').click()
  await expect(page.getByRole('alertdialog')).toContainText('Go back to “Contracts, version 1”?')
  await yes(page, 'Go back to this')
  await expect(page.getByText('This version is in force.')).toBeVisible()
  await bob.context().close()
})

test('a change that reads alike has its exact list open, and a yes', async ({ page }) => {
  await open(page, 'bob', await askAlike(page))
  const list = change(page).getByRole('button', { name: 'Exactly: 3 values change' })
  await expect(list).toHaveAttribute('aria-expanded', 'true')
  await expect(change(page).getByRole('listitem').filter({ hasText: 'when.all[1].not' })).toContainText('nothing → {"field": "discount_pct", "lte": 10}')
  await button(page, 'Approve').click()
  await expect(page.getByText('You approved it.')).toBeVisible()
  await list.click() // (whoever has read it puts it away)
  await expect(change(page).getByRole('listitem')).toHaveCount(0)
})

test('a request about a record that has changed since has no yes, and says why', async ({ page }) => {
  const version = await newVersion(page, 'customer', { row: { key: 'nobody', when: { field: '$actor.id', eq: '00000000-0000-4000-8000-000000000000' }, then: { effect: 'deny' } } }, 'For nobody')
  const request = await ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id })
  const now = await call(page, 'owner', 'GET', `/decisions/${version.rule}`)
  await call(page, 'owner', 'PATCH', `/decisions/${version.rule}`, { description: 'Changed after somebody was asked' }, { 'If-Match': `"${String(now['version'])}"` })
  await open(page, 'bob', request)
  await expect(page.getByText('The record has changed since this was asked for, so an approval would count for nothing. It has to be asked for again.')).toBeVisible()
  await expect(button(page, 'Approve')).toHaveCount(0)
  await open(page, 'owner', version.path)
  await expect(page.getByText(/^You asked for this before, and the record has changed since/)).toBeVisible()
})

test('a person of the staff asks for the approval of a quote, and who wrote it is not offered to ask and is told that their yes may not count', async ({ page }) => {
  const quote = await quoteOf(page, 15)
  await open(page, 'sam', `/quotes/${quote}`)
  await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
  await expect(page.getByText(/needs the approval of others/)).toHaveCount(0) // (four eyes: no approval of others would let its writer do it)
  await open(page, 'kim', `/quotes/${quote}`)
  await expect(button(page, 'Reject')).toHaveAttribute('data-variant', 'outline') // (what waits is the one thing to press)
  await button(page, 'Ask for approval').click()
  await page.getByRole('link', { name: 'Open the request' }).click()
  await title(page, 'Approve quote “Two tables for the hall”?')
  const request = new URL(page.url()).pathname.replace(/^\/app/, '')
  await expect(page.getByText('You asked for this, so somebody else has to approve it.')).toBeVisible()
  await open(page, 'sam', request)
  await expect(page.locator('[data-over]').filter({ has: button(page, 'Approve') })).toContainText('You made or changed this quote')
  await open(page, 'lee', request)
  await button(page, 'Reject…').click()
  const reason = page.getByRole('dialog').getByLabel(/^Reason/)
  await expect(reason).toBeFocused()
  await reason.fill('Fifteen is too much')
  await button(page, 'Reject').click()
  await expect(page.getByText('You rejected it.')).toBeVisible()
  await expect(page.getByText('“Fifteen is too much”')).toBeVisible()
})

test('a clerk of a department, who reads their own membership alone, asks for the approval of a bill', async ({ page }) => {
  const bills = (await call(page, 'kim', 'GET', '/vendor_bills'))['items'] as readonly { id: string }[]
  const seats = (await call(page, 'kim', 'GET', '/group_members'))['items'] as readonly unknown[]
  expect([bills.length, seats.length]).toEqual([1, 1])
  await open(page, 'kim', `/vendor_bills/${String(bills[0]?.id)}`)
  await expect(page.getByText('“Approve” needs the approval of others first')).toBeVisible()
  await button(page, 'Ask for approval').click()
  await page.getByRole('link', { name: 'Open the request' }).click()
  const request = new URL(page.url()).pathname.replace(/^\/app/, '')
  await expect(page.getByText('You asked for this, so somebody else has to approve it.')).toBeVisible()
  await open(page, 'lee', request)
  await button(page, 'Approve').click()
  await expect(page.getByText('You approved it.')).toBeVisible()
})

test('who votes in a second tab is told that they have voted', async ({ page, watch }) => {
  watch.forgive(/422/)
  const version = await newVersion(page, 'vendor', { row: { key: 'programs-read', when: { all: [{ field: '$request.action', eq: 'get' }, { field: '$request.kind', eq: 'service' }] }, then: { effect: 'allow' } } }, 'The programs read the vendors')
  const request = await ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id })
  await open(page, 'bob', request)
  await expect(button(page, 'Approve')).toBeVisible() // (the page has read the votes: after this one it would not ask any more)
  await vote(page, 'bob', request, 'approve') // (in the other tab)
  await button(page, 'Approve').click()
  await expect(page.getByRole('alertdialog')).toContainText('Not done: Approve “Vendors, version 2”')
  await expect(page.getByRole('alertdialog')).toContainText('You have voted on this already.')
})

test('a refusal leads to the row that made it', async ({ page, watch }) => {
  watch.forgive(/403/)
  await showRefused(page)
  await expect(page.getByRole('alertdialog')).toContainText(/Not done: Delete Products, version \d+/) // (its number, and not the reason it was made for)
  await expect(page.getByRole('alertdialog')).toContainText('The rule that says so: Staff writes')
  await page.getByRole('link', { name: 'Read the rule' }).click()
  await title(page, 'Products')
  await expect(page.locator('#row-staff-writes')).toBeInViewport()
  await expect(page.locator('#row-staff-writes')).toHaveClass(/bg-accent/)
})

/** How far the last line of a question reaches under its buttons, what of the question is seen below them, and whether it says that there is more. */
const endOf = (page: Page) =>
  page.getByRole('alertdialog').evaluate((of) => {
    const [text, foot, box] = [of.querySelector('[data-slot="alert-dialog-description"]'), of.querySelector('[data-slot="alert-dialog-footer"]'), of].map((one) => one?.getBoundingClientRect() ?? new DOMRect())
    return { isRead: (text?.bottom ?? 0) <= (foot?.top ?? 0) + 0.5, isCovered: (foot?.bottom ?? 0) >= (box?.bottom ?? 0) - 1, saysMore: (of as HTMLElement).innerText.includes('There is more to read') }
  })
const READ = { isRead: true, isCovered: true, saysMore: false }
const MORE = { isRead: false, isCovered: true, saysMore: true }

for (const [where, size] of [['a low window of a phone', { width: 390, height: 500 }], ['a desk at 200 % zoom', { width: 640, height: 360 }]] as const) {
  test(`the end of a long question is read in ${where}, with a finger and by the keyboard, and it says that there is more`, async ({ page, watch, browserName }) => {
    await SCREENS.find(({ name }) => name === 'a version that others have approved')?.show(page, watch)
    await onPhone(page, size)
    await button(page, 'Put in force…').click()
    const question = page.getByRole('alertdialog')
    await expect(question.locator('[aria-disabled="true"]')).toHaveCount(0)
    await expect(change(question)).toBeVisible()
    await expect.poll(() => endOf(page)).toEqual(MORE)
    expect(await geometry(page)).toEqual([])
    // the keys, from where the focus is when it opens
    await page.keyboard.press('End')
    await expect.poll(() => endOf(page)).toEqual(READ)
    await page.keyboard.press('Home')
    await expect.poll(() => endOf(page)).toEqual(MORE)
    // the finger, on the text
    const box = await question.boundingBox()
    const [x, y] = [(box?.x ?? 0) + (box?.width ?? 0) / 2, (box?.y ?? 0) + 60]
    if (browserName === 'chromium') {
      // (touch by touch, from the foot of the text up: the gesture that Chromium makes up by itself moves nothing in the headless one of Linux)
      const [session, foot] = [await page.context().newCDPSession(page), await question.locator('[data-slot="alert-dialog-footer"]').boundingBox()]
      const from = (foot?.y ?? 0) - 12
      for (let swipe = 0; swipe < 6; swipe++) {
        await session.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y: from }] })
        for (let at = from - 20; at > y - 40; at -= 20) await session.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x, y: at }] })
        await session.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      }
    } else {
      await page.mouse.move(x, y)
      await page.mouse.wheel(0, 2000)
    }
    await expect.poll(() => endOf(page)).toEqual(READ)
    await expect(question).toBeVisible()
  })
}

for (const [where, size] of [['a low window of a phone', { width: 390, height: 500 }], ['a desk at 200 % zoom', { width: 640, height: 360 }]] as const) {
  test(`a long question is read page by page in ${where}, and what has the focus is never under its buttons`, async ({ page }) => {
    test.setTimeout(120_000)
    const lines = ['one', 'two', 'three', 'four', 'five', 'six'].map((key) => JSON.stringify({ key: `auditors-read-${key}`, when: { all: [{ field: '$request.action', in: ['get', 'list'] }, { field: '$request.kind', eq: 'service' }] }, then: { effect: 'allow' } }))
    const version = await newVersion(page, 'workspace', { was: '"rows":[', will: `"rows":[${lines.join(',')},` }, 'The auditors read the workspaces')
    await vote(page, 'bob', await ask(page, 'owner', 'activate_decision', version.rule, { active_version_id: version.id }), 'approve')
    await open(page, 'owner', version.path)
    await onPhone(page, size)
    await button(page, 'Put in force…').click()
    const question = page.getByRole('alertdialog')
    await expect(question.locator('[aria-disabled="true"]')).toHaveCount(0)
    await expect(change(question)).toBeVisible()
    /** The part of the question in sight, from where to where of its whole length. */
    const seen = () =>
      question.evaluate((of) => {
        const [box, foot] = [of.getBoundingClientRect(), of.querySelector('[data-slot="alert-dialog-footer"]')?.getBoundingClientRect() ?? new DOMRect()]
        return { from: of.scrollTop, to: of.scrollTop + foot.top - box.top }
      })
    /** Waits until the question stands still: a browser may glide to the next page, on a busy machine for longer than a moment. */
    const rest = () =>
      question.evaluate(async (of) => {
        for (let [at, still] = [of.scrollTop, 0]; still < 5; still = of.scrollTop === at ? still + 1 : 0, at = of.scrollTop) await new Promise((next) => setTimeout(() => requestAnimationFrame(next), 60))
      })
    let pages = 0
    for (; ; pages++) {
      const before = await seen()
      if ((await endOf(page)).isRead) break
      await page.keyboard.press('PageDown')
      await expect.poll(async () => (await seen()).from).toBeGreaterThan(before.from)
      await rest()
      expect((await seen()).from, 'no line between what was in sight and what is').toBeLessThanOrEqual(before.to + 1)
    }
    expect(pages).toBeGreaterThan(1)
    // by Tab, from the first: each thing that takes the focus is wholly above the buttons, or one of them
    await page.keyboard.press('Home')
    const count = await question.getByRole('button').count()
    for (let i = 0; i < count; i++) {
      await page.keyboard.press('Tab')
      const under = () => question.evaluate((of) => {
        const [now, foot] = [document.activeElement, of.querySelector('[data-slot="alert-dialog-footer"]')]
        return now !== null && foot !== null && !foot.contains(now) && now.getBoundingClientRect().bottom > foot.getBoundingClientRect().top + 1 ? now.textContent : ''
      })
      await expect.poll(under).toBe('') // (asked again: the WebKit of Linux moves the box to what has the focus with the next frame)
    }
  })
}

lookAtAll(SCREENS)

for (const screen of SCREENS) {
  test(`no control is dead on ${screen.name}`, async ({ page, watch }) => {
    test.setTimeout(240_000)
    await pressEveryControl(page, watch, screen)
  })
}

for (const width of [390, 1280]) {
  test(`the name on a version follows it through Approvals at ${String(width)}px`, async ({ page, watch }) => {
    await page.setViewportSize({ width, height: 844 })
    // Only the names and ids returned by the reads vary. There is no table to change.
    const parent = '00000001-0000-4000-8000-000000000001'
    const version = '00000002-0000-4000-8000-000000000002'
    const request = '00000003-0000-4000-8000-000000000003'
    const now = new Date().toISOString()
    const doc = (list: string, id: string, values: object) => ({ id, version: 1, created_at: now, _links: { self: { href: `/app/api/${list}/${id}` } }, _fields: [], ...values })
    let variant = ''
    watch.forgive(/404/)
    await page.route(/\/app\/api\/(decisions|decision_versions|approval_requests)(\/|\?|$)/, async (route) => {
      const url = new URL(route.request().url())
      const [list = '', id] = url.pathname.slice('/app/api/'.length).split('/')
      const items = list === 'decisions'
        ? variant === 'hidden' ? [] : [doc(list, parent, { name: 'who-may-use-contracts', resource: 'contract', ...(variant === 'custom' ? { title: 'our-terms' } : {}) })]
        : list === 'decision_versions'
          ? variant === 'missing' ? [] : [doc(list, version, { decision_id: parent })]
          : url.searchParams.has('status_in') ? [] : [doc(list, request, { operation: 'activate_decision', resource: 'decision', record_id: parent, record_version: 1, input: { active_version_id: version }, authors: [], status: 'open', expires_at: new Date(Date.now() + 86_400_000).toISOString() })]
      const record = items.find((item) => item.id === id)
      if (id !== undefined && record === undefined) {
        await route.fulfill({ status: 404, contentType: 'application/problem+json', json: { status: 404, title: 'Not found', code: 'not_found' } })
        return
      }
      await route.fulfill({ contentType: 'application/vnd.z0+json', json: record ?? { _links: { self: { href: url.pathname } }, _fields: [], _items: items, _controls: {} } })
    })
    for (const [kind, expected] of [['generated', 'Contracts'], ['custom', 'our-terms'], ['missing', 'Contracts'], ['hidden', '']] as const) {
      variant = kind
      if (kind === 'generated' || kind === 'custom') {
        // Let sign-in land on the first version itself. A second navigation
        // while the sign-in page still shows its main can interrupt it.
        const path = `/decision_versions/${version}`
        if (kind === 'generated') await open(page, 'bob', path)
        else await page.goto(`/app${path}`)
        await title(page, `${expected}, version 1`)
      }
      await page.goto('/app/approval_requests')
      const question = kind === 'hidden' ? 'Put a version of a rule in force?' : kind === 'missing' ? `Put a version of “${expected}” in force?` : `Put “${expected}, version 1” in force?`
      const link = page.getByRole('link', { name: question, exact: true })
      await expect(link).toBeVisible()
      await link.press('Enter')
      await title(page, question)
      await expect.poll(() => geometry(page)).toEqual([])
    }
  })
}

test('a FIRST result formula stays a draft until its author saves a new version', async ({ page, browserName, watch }) => {
  // Only Sam's read at the end is meant to fail. Check every 403, as the browser's console leaves out the URL.
  const refused: string[] = []
  page.on('response', (r) => {
    if (r.status() === 403) refused.push(`${r.request().method()} ${new URL(r.url()).pathname}`)
  })
  test.setTimeout(120_000)
  const decision = await call(page, 'owner', 'POST', '/decisions', { name: `price-${String(Date.now())}` })
  const table = {
    hit: 'FIRST',
    inputs: [
      { name: 'amount', type: 'int' },
      { name: 'heads', type: 'int' },
    ],
    outputs: [{ name: 'price', type: 'decimal' }],
    default: { price: 0 },
    rows: [{ key: 'price', then: { price: { '/': [{ ref: '$input.amount' }, { ref: '$input.heads' }] } } }],
  }
  const body = { decision_id: decision['id'], table }
  const version = await call(page, 'owner', 'POST', '/decision_versions', body)
  const original = `/decision_versions/${String(version['id'])}`
  const writes: string[] = []
  page.on('request', (r) => {
    if (r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/decision_versions')) writes.push(r.postData() ?? '')
  })
  await open(page, 'owner', original)
  const edit = page.getByRole('button', { name: 'Edit formula', exact: true })
  await expect(edit).toBeVisible()
  await page.getByRole('textbox', { name: /\$input\.amount/ }).fill('21')
  await page.getByRole('textbox', { name: /\$input\.heads/ }).fill('2')
  await page.getByRole('button', { name: 'Try saved table' }).click()
  await expect(page.getByText('Server result · Row price · price = 10.5')).toBeVisible()
  for (const width of [1280, 390]) {
    if (width === 390) await onPhone(page)
    else await page.setViewportSize({ width, height: 844 })
    await edit.press('Enter')
    const dialog = page.getByRole('dialog')
    const formula = dialog.getByRole('textbox', { name: 'Formula', exact: true })
    await expect(formula).toBeFocused()
    await expect(formula).toHaveValue('$input.amount / $input.heads')
    await formula.fill('($input.amount / $input.heads) + 1')
    await expect(dialog.getByText('11.5', { exact: true })).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    const { violations } = await new AxeBuilder({ page }).include('[role="dialog"]').analyze()
    expect(violations.map((v) => [v.id, v.nodes.map((n) => n.failureSummary)])).toEqual([])
    await expect(dialog.getByRole('button', { name: 'Apply to draft' })).toBeEnabled()
    const folder = process.env['Z0_FORMULA_PICTURES']
    // Playwright synchronizes WebKit screenshots with an inline <style>. Keep the CSP check on both engines.
    if (folder && browserName === 'chromium') await page.screenshot({ path: `${folder}/formula-${browserName}-${String(width)}.png`, animations: 'disabled' })
    if (width === 1280) {
      await page.keyboard.press('Escape')
      await expect(edit).toBeFocused()
    } else {
      await dialog.getByRole('button', { name: 'Apply to draft' }).click()
      await expect(edit).toBeFocused()
    }
  }
  const quick = page.getByRole('textbox', { name: 'Number 1' })
  await quick.fill('2')
  await expect(page.getByText('12.5', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Apply to draft' }).press('Enter')
  await page.getByRole('button', { name: 'Undo', exact: true }).press('Enter')
  await expect(quick).toHaveValue('1')
  expect(writes).toEqual([])
  await page.getByRole('button', { name: 'Save new version' }).press('Enter')
  await expect.poll(() => new URL(page.url()).pathname.endsWith(original)).toBe(false)
  await page.reload()
  await expect(quick).toHaveValue('1')
  expect(writes).toHaveLength(1)
  expect(JSON.parse(writes[0] ?? '')).toEqual({
    ...body,
    reason: expect.any(String),
    table: { ...table, rows: [{ key: 'price', then: { price: { '+': [table.rows[0]?.then.price, 1] } } }] },
  })
  expect((await call(page, 'owner', 'GET', original))['table']).toEqual(table)
  // Prove the digits through a second save, including an undo, with a fresh browser read.
  const firstPath = new URL(page.url()).pathname
  await quick.fill('9007199254740993')
  await page.getByRole('button', { name: 'Apply to draft' }).press('Enter')
  await expect(page.getByRole('button', { name: 'Apply to draft' })).toHaveCount(0)
  await quick.fill('0')
  await page.getByRole('button', { name: 'Apply to draft' }).press('Enter')
  await page.getByRole('button', { name: 'Undo', exact: true }).press('Enter')
  await expect(quick).toHaveValue('9007199254740993')
  await page.getByRole('button', { name: 'Save new version' }).press('Enter')
  await expect.poll(() => new URL(page.url()).pathname).not.toBe(firstPath)
  await page.reload()
  await expect(quick).toHaveValue('9007199254740993')
  expect(writes).toHaveLength(2)
  expect(writes[1]).toContain('9007199254740993')
  await page.getByRole('textbox', { name: /\$input\.amount/ }).fill('21')
  await page.getByRole('textbox', { name: /\$input\.heads/ }).fill('2')
  await page.getByRole('button', { name: 'Try saved table' }).click()
  await expect(page.getByText('Server result · Row price · price = 9007199254741003.5')).toBeVisible()
  const secondPath = new URL(page.url()).pathname
  await edit.press('Enter')
  const dialog = page.getByRole('dialog')
  const formula = dialog.getByRole('textbox', { name: 'Formula', exact: true })
  const precise = '0.12345678901234567'
  await formula.fill(`($input.amount / $input.heads) + ${precise}`)
  await dialog.getByText('Compare JSON').click()
  await expect(dialog.locator('pre').first()).toContainText('9007199254740993')
  await expect(dialog.locator('pre').last()).toContainText(precise)
  await dialog.getByRole('button', { name: 'Apply to draft' }).click()
  // Closing the dialog returns focus to its trigger. Let that complete
  // before WebKit moves focus into the quick editor.
  await expect(edit).toBeFocused()
  await expect(quick).toHaveValue(precise)
  await quick.fill('0')
  await expect(quick).toHaveValue('0')
  await page.getByRole('button', { name: 'Apply to draft' }).press('Enter')
  await page.getByRole('button', { name: 'Undo', exact: true }).press('Enter')
  await expect(quick).toHaveValue(precise)
  await page.getByRole('button', { name: 'Save new version' }).press('Enter')
  await expect.poll(() => new URL(page.url()).pathname).not.toBe(secondPath)
  await page.reload()
  await expect(quick).toHaveValue(precise)
  expect(writes).toHaveLength(3)
  expect(writes[2]).toContain(precise)
  await page.getByRole('textbox', { name: /\$input\.amount/ }).fill('21')
  await page.getByRole('textbox', { name: /\$input\.heads/ }).fill('1')
  await page.getByRole('button', { name: 'Try saved table' }).click()
  await expect(page.getByText('Server result · Row price · price = 21.12345678901234567')).toBeVisible()
  await open(page, 'bob', new URL(page.url()).pathname.slice('/app'.length))
  await expect(page.getByRole('textbox', { name: /\$input\.amount/ })).toHaveValue('')
  await expect(page.getByText(/Server result · Row/)).toHaveCount(0)
  expect(refused).toEqual([])
  await open(page, 'sam', original)
  await expect(page.getByRole('alert')).toContainText('Status 403')
  expect(refused).toEqual([`GET /app/api${original}`])
  watch.forgive(/^console: Failed to load resource: the server responded with a status of 403 \(Forbidden\)$/)
  await expect(edit).toHaveCount(0)
})

test('numeric draft checks keep null distinct from an arithmetic error', async ({ page }) => {
  await open(page, 'owner', '/decision_versions/new')
  const editor = page.getByRole('main').locator('textarea').first()
  const bad = { '/': [1, 0] }
  const inputs = [bad, { '/': [1, null] }, { '/': [null, 0] }, { '*': [null, bad] }].map((value, i) => ({ name: 'x' + String(i), value }))
  const rows = inputs.map(({ name }) => ({ key: name, when: { field: '$input.' + name, eq: null }, then: { effect: 'allow' } }))
  const text = JSON.stringify({ inputs, rows })
  await editor.fill(text)
  await page.getByText('Check draft expressions', { exact: true }).click()
  for (const [i, want] of ['Unknown.', 'True on this sample.', 'Unknown.', 'Unknown.'].entries()) {
    const heading = page.getByText('/rows/' + String(i) + '/when', { exact: true })
    await heading.click()
    const panel = heading.locator('..')
    await panel.getByRole('button', { name: 'Try condition' }).click()
    await expect(panel.getByRole('status')).toContainText(want)
  }
  await expect(editor).toHaveValue(text)
})
