// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The owner changes the lines of a rule on its page, by the keyboard: what they do, which fields, and when, in the box of the conditions. She saves it and puts it in force,
// and those whom she lets in may then what the page said, and nothing else. Each test puts a rule of its own in force, one after the other (TestALineIsChangedInABrowser).
import type { Locator, Page } from '@playwright/test'
import { go, looksRight, main, putInForce } from './choose'
import { OWNERS, activeOf, as, asks, begin, box, choose, is, line, lines, look, nameIt, opened, pick, people, press, row, said, take, turn } from './lines'
import { call, expect, test } from './page'

test.describe.configure({ mode: 'serial' })
test.use({ actionTimeout: 10_000 })

/** Opens the group that stands behind a card, which is in the window first: the page may still go to what had the focus before, and the box opens beside its card wherever that is. */
async function openCard(page: Page, within: Locator) {
  const card = within.getByRole('button', { name: /^Any of \d/ })
  await expect(async () => {
    await card.scrollIntoViewIfNeeded()
    await card.focus()
    await expect(card).toBeInViewport({ timeout: 1000 })
  }).toPass({ timeout: 10_000 })
  await card.press('Enter')
  await expect(page.getByRole('dialog', { name: /^Any of \d/ })).toBeVisible()
  return card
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
    const copy = opened(page)
    await expect(copy).toBeFocused()
    await expect(copy).toHaveAttribute('aria-label', /^Line \d$/) // (it has no name before somebody gives it one)
    await copy.getByRole('textbox', { name: 'What this line is called' }).fill('Cara sees all')
    const hers = line(page, 'Cara sees all')
    for (const name of ['Create', 'Delete']) await turn(page, 'What', name, false)
    // (it says that they edit and do not replace: once that is off, both are one choice again)
    await press(page, 'Edit, not Replace')
    await expect(hers.getByRole('button', { name: 'Edit, not Replace' })).toHaveCount(0)
    await expect(hers.getByRole('button', { name: 'Edit', exact: true })).toHaveAttribute('aria-pressed', 'false')
    await expect(said(page, 'Cara sees all')).toContainText('See')
    await hers.getByRole('button', { name: /^Take this condition away: / }).press('Enter')
    await expect(hers).toContainText('Always, for everybody who signs in.')
    await hers.getByRole('button', { name: 'Advanced…' }).press('Enter')
    await expect(box(page)).toBeVisible()
    await expect(box(page).getByRole('combobox', { name: 'What is compared' })).toBeFocused()
    await looksRight(page)
    // Esc asks nothing where nothing was said yet, and the focus is on the button again
    await page.keyboard.press('Escape')
    await expect(box(page)).toHaveCount(0)
    await expect(hers.getByRole('button', { name: 'Advanced…' })).toBeFocused()
    await page.keyboard.press('Enter')
    await box(page).getByRole('textbox', { name: 'Find what it may read' }).fill('who it is')
    await box(page).getByRole('button', { name: /^Who it is/ }).press('Enter')
    await expect(box(page).getByRole('combobox', { name: 'How it is compared' })).toBeFocused()
    // it cannot be put in the line before it is finished, and the keyboard goes to what is missing
    await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
    await expect(box(page).getByRole('alert')).toHaveText('This condition is not finished. Finish it, or take it away.')
    await box(page).getByRole('combobox', { name: 'The value', exact: true }).press('ArrowDown')
    await take(page, 'Cara')
    await expect(box(page)).toContainText('The one who asks: Cara')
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
    await expect(box(page)).toContainText('The one who asks: Cara')
    await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
    await expect(box(page)).toHaveCount(0)
    await expect(hers.getByRole('button', { name: 'Advanced…' })).toBeFocused()
    await expect(said(page, 'Cara sees all').locator('[data-cell="who"]')).toContainText('Cara')

    // "Approve" goes out of a line, and what else it says stays; the amount is 500, or who asks is an owner
    const small = await choose(page, 'Small ones')
    await turn(page, 'What', 'Approve', false)
    await expect(said(page, 'Small ones')).toContainText(/Bob.*See.*Amount ≤ 100/)
    const editFormula = small.getByRole('button', { name: 'Edit formula for Amount' })
    await expect(editFormula).toHaveCount(0)
    await small.getByRole('textbox', { name: 'The value' }).focus()
    await editFormula.press('Enter')
    const formula = page.getByRole('dialog', { name: 'Amount', exact: true })
    const input = formula.getByRole('textbox', { name: 'Formula', exact: true })
    await expect(input).toBeFocused()
    await input.selectText()
    await page.keyboard.type('500 × 1.2')
    await expect(formula.getByText('600', { exact: true })).toBeVisible()
    await expect(formula.getByRole('button', { name: 'Insert date' })).toHaveCount(0)
    await look(page, 'rule-formula-box')
    await formula.getByRole('button', { name: 'Cancel' }).press('Enter')
    await expect(editFormula).toBeFocused()
    await expect(small.getByRole('textbox', { name: 'The value' })).toHaveValue('100')
    await small.getByRole('button', { name: 'Advanced…' }).press('Enter')
    await box(page).getByRole('button', { name: /^Or another: Amount/ }).press('Enter')
    await box(page).getByRole('combobox', { name: 'What is compared' }).selectOption({ label: 'Whether they are an owner' })
    await expect(box(page).getByRole('combobox', { name: 'How it is compared' }).locator('option:checked')).toHaveText('Yes')
    await box(page).getByRole('button', { name: 'Change Amount: 100' }).press('Enter')
    await page.getByRole('textbox', { name: 'Instead of 100' }).fill('500')
    await page.keyboard.press('Enter')
    await expect(box(page).getByRole('group', { name: 'Any of these' })).toContainText(/Amount ≤ 500.*Owner of the app: yes/)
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
    await expect(small).toContainText(/Any of these.*Amount ≤ 500.*Owner of the app: yes/)
    // (on the row it is behind a press, which says all of it)
    const card = await openCard(page, said(page, 'Small ones'))
    await expect(page.getByRole('dialog', { name: /^Any of \d/ })).toContainText(/Any of these.*Amount ≤ 500.*Owner of the app: yes/)
    await looksRight(page)
    await look(page, 'advanced')
    await page.keyboard.press('Escape')
    await expect(card).toBeFocused() // (the focus comes back a moment after the box is gone, and would take the next key)

    // the same for Dave: a copy, with somebody else in its condition
    await main(page).getByRole('button', { name: 'Copy this line' }).press('Enter')
    await expect(opened(page)).toBeFocused()
    const daves = await nameIt(page, 'Small ones for Dave')
    await press(page, 'Somebody')
    await pick(page, 'Dave')
    const bobs = daves.getByRole('option', { name: 'Bob', exact: true })
    await daves.locator('[data-slot="command-input"]').fill('Bob')
    await expect(bobs).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('Enter') // (who is ticked, and goes)
    await expect(said(page, 'Small ones for Dave').locator('[data-cell="who"]')).not.toContainText('Bob')

    // one goes, comes back, and goes
    await choose(page, 'Not needed')
    await main(page).getByRole('button', { name: 'Take this line away' }).press('Enter')
    await expect(said(page, 'Not needed')).toHaveCount(0)
    await main(page).getByRole('status').filter({ hasText: '“Not needed” was taken away.' }).getByRole('button', { name: 'Undo' }).press('Enter')
    await choose(page, 'Not needed')
    await main(page).getByRole('button', { name: 'Take this line away' }).press('Enter')
    await expect(said(page, 'Not needed')).toHaveCount(0)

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
    expect(rows.map((one) => one['title'])).toEqual(['Owners', 'Their own', 'Cara sees all', 'Small ones', 'Small ones for Dave'])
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
  await line(page, 'Dave approves').getByRole('button', { name: 'Advanced…' }).press('Enter')
  await box(page).getByRole('combobox', { name: 'What is compared' }).selectOption('status')
  await box(page).getByRole('combobox', { name: 'The value' }).selectOption({ label: 'New' })
  await expect(box(page).getByRole('note')).toContainText('Approve sets “Status” to “Approved”, and a line has to be so before and after it: this is never so.')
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
  await expect(line(page, 'Dave approves').getByRole('note')).toContainText('this is never so')
  await looksRight(page)
  await look(page, 'never-card')
  await line(page, 'Dave approves').getByRole('button', { name: 'Advanced…' }).press('Enter')
  await box(page).getByRole('button', { name: 'Compare it before the change' }).press('Enter')
  await expect(box(page).getByRole('note')).toHaveCount(0)
  await expect(box(page)).toContainText('Status before: New')
  await ask()
  await expect(box(page).locator('[data-so]')).toHaveText(['So here', 'So here', 'So here'])
  await save()
  expect(await approves()).toBe(200)
  await dave.context().close()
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

test('the line of somebody whose account was deleted is taken out on the page, and gone back to: their id stands there, and no name is found', async ({ page }) => {
  await begin(page, 'invoice', [OWNERS])
  const gone = (await call(page, 'POST', '/accounts', { name: 'Eve' })).body as { id: string; version: number }
  const rule = await begin(page, 'invoice', [OWNERS, row('eve', 'Eve approves', 'allow', [asks('approve'), is(gone.id)])])
  const named = String((await call(page, 'GET', `/decisions/${rule}`)).body['active_version_id'])
  expect((await call(page, 'DELETE', `/accounts/${gone.id}`, undefined, gone.version)).status).toBe(204)
  const without = String((await call(page, 'POST', '/decision_versions', { decision_id: rule, table: { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [OWNERS] } })).body['id'])
  for (const [version, puts] of [[without, 'Put in force'], [named, 'Go back to this']] as const) {
    await go(page, 'lan', `/decision_versions/${version}`)
    const asks_ = main(page).getByRole('button', { name: `${puts}…` })
    await expect(asks_).toHaveAttribute('aria-disabled', 'false')
    await asks_.press('Enter')
    const question = page.getByRole('alertdialog')
    await expect(question).toContainText('One of these has a name that cannot be found')
    await expect(question).toContainText(gone.id)
    await looksRight(page)
    const yes = question.getByRole('button', { name: puts, exact: true })
    await expect(yes).toHaveAttribute('aria-disabled', 'false')
    await yes.press('Enter')
    await expect(main(page)).toContainText('This version is in force.')
    expect((await call(page, 'GET', `/decisions/${rule}`)).body['active_version_id']).toBe(version)
  }
})

test('what stands under “Advanced” is read to its end in a low window, by the keyboard, however long it is', async ({ page }) => {
  await page.setViewportSize({ width: 640, height: 400 })
  const names = Array.from({ length: 24 }, (_, i) => `Customer number ${String(i + 1)}`)
  const rule = await begin(page, 'invoice', [OWNERS, row('some', 'Some of them', 'allow', [asks('get'), { any: names.map((eq) => ({ field: 'customer', eq })) }])])
  for (const path of [`/decisions/${rule}`, `/decision_versions/new?decision_id=${rule}`]) {
    await go(page, 'lan', path)
    await openCard(page, lines(page))
    const whole = page.getByRole('dialog', { name: /^Any of \d/ })
    await expect(whole).toBeFocused()
    await looksRight(page)
    await expect(whole).toBeInViewport({ ratio: 1 })
    const last = whole.getByText('Customer number 24')
    await expect(last).not.toBeInViewport()
    await page.keyboard.press('End')
    await expect(last).toBeInViewport({ ratio: 1 })
  }
})

test('a resource with 27 fields and three steps of its own has all of them to choose from, in a window, at 200 % and on a phone', async ({ page, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[03]|422/)
  const rule = await begin(page, 'estate', [OWNERS, row('agents', 'Agents', 'allow', [asks('get', 'list', 'offer'), { any: [{ field: 'agent_id', eq: { ref: '$actor.id' } }, { field: 'stage', in: ['offered', 'reserved'] }] }])])
  for (const size of [{ width: 1280, height: 800 }, { width: 640, height: 400 }, { width: 390, height: 800 }]) {
    await page.setViewportSize(size)
    await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
    await choose(page, 'Agents')
    const does = main(page).getByRole('group', { name: 'What' })
    await expect(does.getByRole('button', { pressed: true })).toHaveText(['Offer', 'See'])
    await does.getByRole('button', { name: 'Anything' }).press('Enter')
    await expect(line(page, 'Agents')).toContainText('Also Offer, Reserve, Sell, and any step that the app gets later.')
    await main(page).getByRole('button', { name: 'Undo', exact: true }).press('Enter')
    await expect(does.getByRole('button', { pressed: true })).toHaveCount(2)
    await looksRight(page)
    await look(page, 'wide')
    await line(page, 'Agents').getByRole('button', { name: /^Change: Any of these/ }).press('Enter')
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
