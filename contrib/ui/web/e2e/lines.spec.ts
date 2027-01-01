// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The owner changes the lines of a rule on its page, by the keyboard: what they do, which fields, and when, in the box of the conditions. She saves it and puts it in force,
// and those whom she lets in may then what the page said, and nothing else. Each test puts a rule of its own in force, one after the other (TestALineIsChangedInABrowser).
import type { Browser, Page } from '@playwright/test'
import { go, looksRight, main, putInForce } from './choose'
import { call, expect, test } from './page'

test.describe.configure({ mode: 'serial' })
test.use({ actionTimeout: 10_000 })

type Json = Readonly<Record<string, unknown>>
const row = (key: string, title: string, effect: string, all: readonly unknown[], more: object = {}) => ({ key, title, when: { all }, then: { effect, ...more } })
const asks = (...names: string[]) => ({ field: '$request.action', in: names })
const is = (id: string) => ({ field: '$actor.id', eq: id })
const OWNERS = { key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }

async function people(page: Page): Promise<Record<'Bob' | 'Cara' | 'Dave', string>> {
  const items = (await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]
  return Object.fromEntries(items.map(({ id, name }) => [name, id])) as Record<'Bob' | 'Cara' | 'Dave', string>
}

/** Puts a rule with these lines in force, and gives its id. */
async function begin(page: Page, resource: string, rows: readonly unknown[]): Promise<string> {
  await go(page, 'lan', '/decisions')
  await expect(main(page)).toBeVisible()
  const [found] = (await call(page, 'GET', `/decisions?resource=${resource}`)).body['items'] as { id: string }[]
  const rule = found?.id ?? String((await call(page, 'POST', '/decisions', { name: `rule-of-${resource}`, resource })).body['id'])
  const table = { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows }
  const saved = await call(page, 'POST', '/decision_versions', { decision_id: rule, table })
  expect(saved.status, JSON.stringify(saved.body)).toBe(201)
  const { version } = (await call(page, 'GET', `/decisions/${rule}`)).body
  expect((await call(page, 'POST', `/decisions/${rule}/activate`, { active_version_id: saved.body['id'] }, Number(version))).status).toBe(200)
  return rule
}
const activeOf = async (page: Page, rule: string): Promise<{ readonly rows: readonly Json[] }> => {
  const { active_version_id } = (await call(page, 'GET', `/decisions/${rule}`)).body
  return (await call(page, 'GET', `/decision_versions/${String(active_version_id)}`)).body['table'] as { rows: Json[] }
}
/** The browser of somebody else, who is signed in. */
async function as(browser: Browser, who: 'bob' | 'cara' | 'dave'): Promise<Page> {
  const page = await (await browser.newContext({ ignoreHTTPSErrors: true })).newPage()
  await go(page, who, '')
  return page
}

const lines = (page: Page) => main(page).getByRole('navigation', { name: 'The lines' })
const box = (page: Page) => page.getByRole('dialog', { name: /^When “/ })
const line = (page: Page, name: string) => main(page).getByRole('region', { name, exact: true })
async function choose(page: Page, name: string) {
  await lines(page).getByRole('link', { name: new RegExp(`^${name.replace(/[()]/g, '\\$&')}`) }).first().press('Enter')
  await expect(line(page, name)).toBeFocused()
  return line(page, name)
}
/** Presses a button that is on or off, with the keyboard, and waits until it is. */
async function turn(page: Page, group: string, name: string, on: boolean) {
  const button = main(page).getByRole('group', { name: group, exact: true }).getByRole('button', { name, exact: true })
  await button.press('Enter')
  await expect(button).toHaveAttribute('aria-pressed', String(on))
}
/** Takes somebody of the list that has just been opened, by their name. */
async function take(page: Page, name: string) {
  const list = page.locator('[data-slot="popover-content"] [data-slot="command-input"]')
  await expect(page.getByRole('option', { name, exact: true })).toBeVisible()
  await list.pressSequentially(name)
  await expect(page.getByRole('option', { name, exact: true })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('listbox')).toHaveAttribute('aria-busy', 'false')
  await page.keyboard.press('Enter')
}
const look = async (page: Page, name: string) => {
  const folder = process.env['Z0_UI_PICTURES']
  // (Playwright takes a picture in WebKit with a <style> of its own, which the policy of the page blocks)
  if (folder !== undefined && page.context().browser()?.browserType().name() === 'chromium') await page.screenshot({ path: `${folder}/${name}-${String(page.viewportSize()?.width)}.png` })
}

for (const [where, size] of [['a desk', { width: 1280, height: 800 }], ['200 % zoom', { width: 640, height: 400 }]] as const) {
  test(`the owner changes, copies and takes away lines, and their conditions, by the keyboard at ${where}, and the others may then what they say`, async ({ page, browser, watch }) => {
    test.setTimeout(100_000)
    watch.forgive(/40[03]|422/) // (what a trial says is missing, and what the others are refused)
    await page.setViewportSize(size)
    await go(page, 'lan', '/decisions')
    await expect(main(page)).toBeVisible()
    const { Bob } = await people(page)
    const rule = await begin(page, 'invoice', [
      OWNERS,
      row('own', 'Their own', 'allow', [asks('get', 'list', 'create', 'patch', 'delete'), { field: 'created_by', eq: { ref: '$actor.id' } }]),
      row('small', 'Small ones', 'allow', [is(Bob), asks('get', 'list', 'approve'), { field: 'amount', lte: 100 }]),
      row('spare', 'Not needed', 'allow', [is(Bob), asks('restore')]),
    ])
    const [large, middle] = await Promise.all((['900.00', '400.00'] as const).map(async (amount) => (await call(page, 'POST', '/invoices', { customer: `Florist ${amount} ${where}`, amount, issued: '2026-12-01' })).body as { id: string; version: number }))
    if (large === undefined || middle === undefined) throw new Error('no invoices')

    await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
    // a line of the helpers is copied for Cara, who is to see every invoice and to change none that is not hers
    await choose(page, 'Their own')
    await look(page, 'line')
    await looksRight(page)
    await main(page).getByRole('button', { name: 'Copy this line' }).press('Enter')
    const copy = line(page, 'Their own (copy)')
    await expect(copy).toBeFocused()
    await copy.getByRole('textbox', { name: 'What this line is called' }).fill('Cara sees all')
    const hers = line(page, 'Cara sees all')
    for (const name of ['Create', 'Edit', 'Delete']) await turn(page, 'What they do', name, false)
    await expect(hers).toContainText('somebody asks to read an invoice')
    await hers.getByRole('button', { name: /^Take this condition away: / }).press('Enter')
    await expect(hers).toContainText('Always, for everybody who signs in.')
    await hers.getByRole('button', { name: 'Add a condition' }).press('Enter')
    await expect(box(page)).toBeVisible()
    await expect(box(page).getByRole('combobox', { name: 'What is compared' })).toBeFocused()
    await looksRight(page)
    // Esc asks nothing where nothing was said yet, and the focus is on the button again
    await page.keyboard.press('Escape')
    await expect(box(page)).toHaveCount(0)
    await expect(hers.getByRole('button', { name: 'Add a condition' })).toBeFocused()
    await page.keyboard.press('Enter')
    await box(page).getByRole('textbox', { name: 'Find what it may read' }).fill('who it is')
    await box(page).getByRole('button', { name: /^Who it is/ }).press('Enter')
    await expect(box(page).getByRole('combobox', { name: 'How it is compared' })).toBeFocused()
    // it cannot be put in the line before it is finished, and the keyboard goes to what is missing
    await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
    await expect(box(page).getByRole('alert')).toHaveText('This condition is not finished. Finish it, or take it away.')
    await box(page).getByRole('combobox', { name: 'The value', exact: true }).press('ArrowDown')
    await take(page, 'Cara')
    await expect(box(page)).toContainText('the one who asks is Cara')
    // is it so? for Bob it is not, and for Cara it is
    const answer = box(page).getByRole('region', { name: 'Is it so?' })
    await answer.getByRole('combobox', { name: 'The record' }).selectOption(large.id)
    await expect(answer).toContainText('Not so here') // (of herself)
    await answer.getByRole('combobox', { name: 'Who', exact: true }).selectOption({ label: 'Somebody of the list “Accounts”' })
    await answer.getByRole('combobox', { name: 'Their name' }).press('ArrowDown')
    await take(page, 'Cara')
    await expect(answer).toContainText('So here')
    await expect(answer).not.toContainText('Not so here')
    await looksRight(page)
    await look(page, 'box')
    // Esc asks, for something was changed, and what was said is there still
    await page.keyboard.press('Escape')
    const question = page.getByRole('alertdialog')
    await expect(question).toContainText('Leave what you have changed here?')
    await question.getByRole('button', { name: 'Keep editing' }).press('Enter')
    await expect(box(page)).toContainText('the one who asks is Cara')
    await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
    await expect(box(page)).toHaveCount(0)
    await expect(hers.getByRole('button', { name: 'Add a condition' })).toBeFocused()
    await expect(hers).toContainText('Cara asks to read an invoice')

    // "Approve" goes out of a line, and what else it says stays; the amount is 500, or who asks is an owner
    const small = await choose(page, 'Small ones')
    await turn(page, 'What they do', 'Approve', false)
    await expect(small).toContainText('Bob asks to read an invoice whose amount is 100 or less')
    await small.getByRole('button', { name: /^Change: its amount is 100 or less/ }).press('Enter')
    await box(page).getByRole('button', { name: /^Or another: its amount/ }).press('Enter')
    await box(page).getByRole('combobox', { name: 'What is compared' }).selectOption({ label: 'Whether they are an owner' })
    await expect(box(page).getByRole('combobox', { name: 'How it is compared' }).locator('option:checked')).toHaveText('is an owner of the app')
    await box(page).getByRole('button', { name: 'Change 100, the amount' }).press('Enter')
    await page.getByRole('textbox', { name: 'Instead of 100' }).fill('500')
    await page.keyboard.press('Enter')
    await expect(box(page).getByRole('group', { name: 'Any of these' })).toContainText(/its amount is 500 or less.*the one who asks is an owner of the app/i)
    await answer.getByRole('combobox', { name: 'The record' }).selectOption(middle.id)
    await answer.getByRole('group', { name: 'Suppose that Cara is an owner of the app?' }).getByRole('button', { name: 'No' }).press('Enter')
    const group = box(page).locator('li[data-piece]', { has: page.getByRole('group', { name: 'Any of these' }) })
    await expect(group.locator('[data-so]')).toHaveText(['So here', 'So here', 'Not so here'])
    await expect(answer).toContainText('Not so here') // (the line is about Bob)
    await looksRight(page)
    await look(page, 'group')
    await expect(answer.getByText('All of the conditions of this line')).toBeInViewport({ ratio: 1 })
    // the head and the foot stay in sight, wherever the box is scrolled to
    await expect(box(page).getByRole('heading', { name: 'When “Small ones” counts' })).toBeInViewport({ ratio: 1 })
    await expect(box(page).getByRole('button', { name: 'Put it in the line' })).toBeInViewport({ ratio: 1 })
    await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
    await expect(small).toContainText(/either its amount is 500 or less or the one who asks is an owner of the app/)

    // the same for Dave: a copy, with somebody else in its condition
    await main(page).getByRole('button', { name: 'Copy this line' }).press('Enter')
    const daves = line(page, 'Small ones (copy)')
    await expect(daves).toBeFocused()
    await daves.getByRole('button', { name: 'Change Bob' }).press('Enter')
    await take(page, 'Dave')
    await expect(daves).toContainText('Dave asks to read an invoice')

    // one goes, comes back, and goes
    await choose(page, 'Not needed')
    await main(page).getByRole('button', { name: 'Take this line away' }).press('Enter')
    await expect(lines(page)).not.toContainText('Not needed')
    await main(page).getByRole('status').filter({ hasText: '“Not needed” was taken away.' }).getByRole('button', { name: 'Undo' }).press('Enter')
    await choose(page, 'Not needed')
    await main(page).getByRole('button', { name: 'Take this line away' }).press('Enter')
    await expect(lines(page)).not.toContainText('Not needed')

    await main(page).getByRole('button', { name: 'Check', exact: true }).press('Enter')
    await expect(main(page)).toContainText('It can be saved. Read what it changes after that.')
    await looksRight(page)
    await page.reload()
    await expect(main(page)).toContainText('What you typed is here again')
    await expect(lines(page)).toContainText('Cara sees all')
    await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
    await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
    await expect(main(page)).toContainText('What changes: 4 lines')
    await looksRight(page)
    await putInForce(page)

    const { rows } = await activeOf(page, rule)
    expect(rows.map((one) => one['title'])).toEqual(['Owners', 'Their own', 'Cara sees all', 'Small ones', 'Small ones (copy)'])
    expect(rows.map((one) => one['key']).filter((key) => !/^line-[a-z]{6}$/.test(String(key)))).toEqual(['owners', 'own', 'small'])
    const [bob, cara, dave] = await Promise.all((['bob', 'cara', 'dave'] as const).map((who) => as(browser, who)))
    if (bob === undefined || cara === undefined || dave === undefined) throw new Error('nobody')
    const status = async (who: Page, method: string, path: string, data?: object, version?: number) => (await call(who, method, path, data, version)).status
    // Cara sees every invoice, and changes none that is not hers
    expect((await call(cara, 'GET', '/invoices?limit=100')).body['items']).toEqual(expect.arrayContaining([expect.objectContaining({ id: large.id }), expect.objectContaining({ id: middle.id })]))
    expect([await status(cara, 'PATCH', `/invoices/${large.id}`, { customer: 'Mine' }, large.version), await status(cara, 'DELETE', `/invoices/${large.id}`, undefined, large.version), await status(cara, 'POST', `/invoices/${large.id}/approve`, {}, large.version)]).toEqual([403, 403, 403])
    const own = (await call(cara, 'POST', '/invoices', { customer: 'Hers', amount: '10.00', issued: '2026-12-01' })).body as { id: string }
    expect(await status(cara, 'PATCH', `/invoices/${own.id}`, { customer: 'Still hers' }, 1)).toBe(200)
    // Bob and Dave see what is at most 500, and Bob approves nothing any more
    for (const who of [bob, dave]) expect([await status(who, 'GET', `/invoices/${middle.id}`), await status(who, 'GET', `/invoices/${large.id}`)]).toEqual([200, 404])
    expect(await status(bob, 'POST', `/invoices/${own.id}/approve`, {}, 2)).toBe(403)
    for (const who of [bob, cara, dave]) await who.context().close()
  })
}

test('Dave approves what is New: the page says that this never holds, and compares it before the change; then his request ends as the page answers', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[03]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  await go(page, 'lan', '/decisions')
  await expect(main(page)).toBeVisible()
  const { Dave } = await people(page)
  const isNew = { field: 'status', eq: 'new' }
  const rule = await begin(page, 'invoice', [OWNERS, row('reads', 'Reads', 'allow', [asks('get', 'list')]), row('dave', 'Dave approves', 'allow', [is(Dave), asks('approve')])])
  const invoice = (await call(page, 'POST', '/invoices', { customer: 'Carpenter', amount: '40.00', issued: '2026-12-01' })).body as { id: string; version: number }
  const dave = await as(browser, 'dave')
  const approves = async () => (await call(dave, 'POST', `/invoices/${invoice.id}/approve`, {}, invoice.version)).status
  const answer = box(page).getByRole('region', { name: 'Is it so?' })
  const ask = async () => {
    await answer.getByRole('combobox', { name: 'Who', exact: true }).selectOption({ label: 'Somebody of the list “Accounts”' })
    await answer.getByRole('combobox', { name: 'Their name' }).press('ArrowDown')
    await take(page, 'Dave')
    await answer.getByRole('combobox', { name: 'The record' }).selectOption(invoice.id)
  }
  const save = async () => {
    await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
    await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
    await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
    await putInForce(page)
  }

  await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
  await choose(page, 'Dave approves')
  await line(page, 'Dave approves').getByRole('button', { name: 'Add a condition' }).press('Enter')
  await box(page).getByRole('combobox', { name: 'What is compared' }).selectOption('status')
  await box(page).getByRole('combobox', { name: 'The value' }).selectOption({ label: 'New' })
  await expect(box(page).getByRole('note')).toContainText('Approve makes the status Approved, and a line has to be so before and after it: this is never so.')
  await ask()
  await expect(answer).toContainText('So before the change, not after it')
  await expect(box(page).locator('[data-so]')).toHaveText(['So before the change, not after it', 'So here', 'So before the change, not after it'])
  await looksRight(page)
  await look(page, 'never')
  await save()
  expect((await activeOf(page, rule)).rows.at(-1)?.['when']).toEqual({ all: [is(Dave), asks('approve'), isNew] })
  expect(await approves()).toBe(403)

  await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
  await choose(page, 'Dave approves')
  await line(page, 'Dave approves').getByRole('button', { name: /^Change: its status is New/ }).press('Enter')
  await box(page).getByRole('button', { name: 'Compare it before the change' }).press('Enter')
  await expect(box(page).getByRole('note')).toHaveCount(0)
  await expect(box(page)).toContainText('its status was New')
  await ask()
  await expect(box(page).locator('[data-so]')).toHaveText(['So here', 'So here', 'So here'])
  await save()
  expect(await approves()).toBe(200)
  await dave.context().close()
})

test('a new line is for nobody until somebody is chosen, and lets in nobody else', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[03]|422/)
  for (const size of [{ width: 640, height: 400 }, { width: 1280, height: 800 }]) {
    await page.setViewportSize(size)
    const rule = await begin(page, 'invoice', [OWNERS])
    const invoice = (await call(page, 'POST', '/invoices', { customer: 'Mason', amount: '40.00', issued: '2026-12-01' })).body as { id: string }
    await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
    await choose(page, 'Owners')
    await main(page).getByRole('button', { name: 'A new line' }).press('Enter')
    await expect(box(page).getByRole('combobox', { name: 'What is compared' })).toBeFocused()
    await looksRight(page)
    await page.keyboard.press('Escape')
    const fresh = line(page, 'New line')
    await expect(fresh).toContainText('Nobody yet: this line is not finished')
    await looksRight(page)
    await look(page, 'new-line')
    await turn(page, 'What they do', 'Open', true)
    await expect(main(page).getByRole('button', { name: 'Save as a new version' })).toHaveAttribute('aria-disabled', 'true')
    // nor is it tried: the page says which line is not finished and what it needs, and does not ask the service
    const tried: string[] = []
    page.on('request', (request) => { if (request.url().endsWith('/evaluate')) tried.push(request.url()) })
    await main(page).getByRole('link', { name: 'Try it as…' }).press('Enter')
    await expect(page.getByText('“New line”: It is still to be said who it is for.')).toBeVisible()
    await looksRight(page)
    await look(page, 'try-unfinished')
    expect(tried).toEqual([])
    await page.getByRole('link', { name: 'Back' }).press('Enter')
    await fresh.getByRole('button', { name: 'Change: Nobody yet' }).press('Enter')
    await box(page).getByRole('combobox', { name: 'The value', exact: true }).press('ArrowDown')
    await take(page, 'Bob')
    await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
    await expect(fresh).toContainText('Bob asks to open an invoice')
    await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
    await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
    await putInForce(page)
    const [bob, dave] = [await as(browser, 'bob'), await as(browser, 'dave')]
    expect([(await call(bob, 'GET', `/invoices/${invoice.id}`)).status, (await call(dave, 'GET', `/invoices/${invoice.id}`)).status]).toEqual([200, 403])
    for (const who of [bob, dave]) await who.context().close()
  }
})

test('a field that a line leaves out is not seen and not changed, and the others are as they were', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[03]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const rule = await begin(page, 'invoice', [OWNERS, row('helpers', 'Helpers', 'allow', [asks('get', 'list', 'patch')])])
  const invoice = (await call(page, 'POST', '/invoices', { customer: 'Tailor', amount: '70.00', issued: '2026-12-01', note: 'pays late' })).body as { id: string; version: number }
  await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
  await choose(page, 'Helpers')
  await turn(page, 'Which fields', 'Only these', true)
  const some = main(page).getByRole('group', { name: 'Only these' })
  await expect(some.getByRole('button', { pressed: true })).toHaveCount(7) // (all are chosen still, and who made it among them)
  await turn(page, 'Only these', 'Note', false)
  await expect(line(page, 'Helpers')).toContainText('By this line they do not see what is left out, and do not change it.')
  await looksRight(page)
  await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
  await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
  await putInForce(page)
  const bob = await as(browser, 'bob')
  const seen = (await call(bob, 'GET', `/invoices/${invoice.id}`)).body
  expect([seen['customer'], seen['created_by'], 'note' in seen]).toEqual(['Tailor', 'lan', false])
  expect((await call(bob, 'PATCH', `/invoices/${invoice.id}`, { note: 'pays well' }, invoice.version)).status).toBe(403)
  expect((await call(bob, 'PATCH', `/invoices/${invoice.id}`, { customer: 'Taylor' }, invoice.version)).status).toBe(200)
  expect((await call(page, 'GET', `/invoices/${invoice.id}`)).body['note']).toBe('pays late')
  await bob.context().close()
})

test('a resource with 27 fields and three steps of its own has all of them to choose from, in a window and at 200 %', async ({ page, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[03]|422/)
  const rule = await begin(page, 'estate', [OWNERS, row('agents', 'Agents', 'allow', [asks('get', 'list', 'offer'), { any: [{ field: 'agent_id', eq: { ref: '$actor.id' } }, { field: 'stage', in: ['offered', 'reserved'] }] }])])
  for (const size of [{ width: 1280, height: 800 }, { width: 640, height: 400 }]) {
    await page.setViewportSize(size)
    await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
    await choose(page, 'Agents')
    const does = main(page).getByRole('group', { name: 'What they do' })
    await expect(does.getByRole('button', { pressed: true })).toHaveText(['Offer', 'Open', 'List'])
    await does.getByRole('button', { name: 'Anything' }).press('Enter')
    await expect(line(page, 'Agents')).toContainText('Also Offer, Reserve, Sell, and any step that the app gets later.')
    await main(page).getByRole('button', { name: 'Undo', exact: true }).press('Enter')
    await expect(does.getByRole('button', { pressed: true })).toHaveCount(3)
    await looksRight(page)
    await look(page, 'wide')
    await line(page, 'Agents').getByRole('button', { name: /^Change: either/ }).press('Enter')
    // (a door code is a secret, and no line reads one)
    const names = box(page).getByRole('region', { name: 'What it may read' })
    await expect(names.getByRole('button', { name: /^Asking price/ })).toHaveCount(3)
    await expect(names).not.toContainText('door_code')
    await looksRight(page)
    await look(page, 'wide-box')
    await page.keyboard.press('Escape')
    await expect(box(page)).toHaveCount(0)
  }
})
