// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The owner has a rule count and add up, by the keyboard alone: whose warnings, how many points, the shifts of the same person, the lines of a deed. After each the people it is about
// ask the app, and may what the page said and nothing else (TestALineIsChangedInABrowser).
import type { Page } from '@playwright/test'
import { chooseFor, go, looksRight, main, putInForce, readIt, tick } from './choose'
import { type Json, OWNERS, as, asks, begin, box, choose, line, lines, look, people, row } from './lines'
import { call, expect, test } from './page'

test.describe.configure({ mode: 'serial' })
test.use({ actionTimeout: 10_000 })

const counts = (page: Page) => page.getByRole('dialog', { name: 'Count or add up' })
const sentence = (page: Page) => counts(page).locator('[data-sentence]')
const answers = (page: Page) => counts(page).getByRole('region', { name: 'The number that comes out' })
const part = (page: Page) => main(page).getByRole('region', { name: 'What it counts' })
const ask = (page: Page) => page.getByRole('dialog', { name: 'Add a line' })

/** Presses one of several that exclude each other, by the keyboard. */
async function pick(page: Page, of: ReturnType<typeof counts>, name: string) {
  const radio = of.getByRole('radio', { name, exact: true })
  await radio.focus()
  await page.keyboard.press('Space')
  await expect(radio).toBeChecked()
}
async function listOf(page: Page, name: string) {
  const list = counts(page).getByRole('button', { name, exact: true })
  await list.press('Enter')
  await expect(list).toHaveAttribute('aria-pressed', 'true')
}
/** The number that stands beside, for somebody and the first record of somebody. */
async function comesTo(page: Page, number: string) {
  await expect(answers(page).locator('[data-number]')).toHaveText(number, { timeout: 20_000 })
}
/** Takes what was counted into the conditions: it waits there for the number it is compared with. */
async function use(page: Page, number: string) {
  await counts(page).getByRole('button', { name: 'Use this number' }).press('Enter')
  await expect(counts(page)).toHaveCount(0)
  const typed = box(page).getByRole('textbox', { name: 'The value' })
  await expect(typed).toBeFocused()
  await page.keyboard.type(number)
}
const putInTheLine = async (page: Page) => {
  await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
  await expect(box(page)).toHaveCount(0)
}
const edit = async (page: Page, rule: string) => {
  await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
  await expect(lines(page)).toBeVisible()
}
async function saveAndPutInForce(page: Page) {
  await main(page).getByRole('button', { name: 'Check', exact: true }).press('Enter')
  await expect(main(page)).toContainText('It can be saved.')
  await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
  await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
  await expect(main(page)).toContainText('What changes')
  await putInForce(page)
}
/** What is there on a desk and on a small screen, the picture first, for axe scrolls: nothing overflows, nothing that is hidden has the focus, and a picture of each. */
async function looksAt(page: Page, name: string) {
  for (const size of [{ width: 640, height: 400 }, { width: 1280, height: 800 }]) {
    await page.setViewportSize(size)
    await look(page, name)
    await looksRight(page)
  }
}
/** What was answered of whose they are stands in sight below the sentence, which stays on top of what scrolls on a desk. */
async function standsBelow(radio: ReturnType<typeof counts>) {
  await expect(radio).toBeFocused()
  await expect.poll(() => radio.evaluate((one) => {
    const [at, over] = [one.getBoundingClientRect(), one.closest('section')?.parentElement?.closest('section')?.querySelector('[data-sentence]')?.getBoundingClientRect()]
    return over !== undefined && at.top >= over.bottom && at.bottom <= globalThis.innerHeight && one.contains(document.elementFromPoint(at.x + at.width / 2, at.y + at.height / 2))
  })).toBe(true)
}
const ruleOf = async (page: Page, resource: string): Promise<string> => String(((await call(page, 'GET', `/decisions?resource=${resource}`)).body['items'] as Json[])[0]?.['id'])
/** (what somebody may not even see is not there for them) */
const status = async (who: Page, method: string, path: string, data?: object, version?: number) => { const code = (await call(who, method, path, data, version)).status; return [403, 404].includes(code) ? 'no' : code }
const invoice = async (who: Page, amount = '10.00', more: object = {}) => (await call(who, 'POST', '/invoices', { customer: 'Florist', amount, issued: '2026-12-01', ...more }))
const idOf = async (made: ReturnType<typeof invoice>) => { const { status: code, body } = await made; expect(code, JSON.stringify(body)).toBe(201); return String(body['id']) }
const approve = (who: Page, id: string) => status(who, 'POST', `/invoices/${id}/approve`, {}, 1)
const warn = async (page: Page, account: string, points?: number) => { expect((await call(page, 'POST', '/warnings', { reason: 'Late', account_id: account, ...(points === undefined ? {} : { points }) })).status).toBe(201) }

for (const [where, size] of [['a desk', { width: 1280, height: 800 }], ['200 % zoom', { width: 640, height: 400 }]] as const) {
  test(`from “Each their own” at ${where}: nobody but an owner approves an invoice whose maker has more than 3 warnings`, async ({ page, browser, watch }) => {
    test.setTimeout(150_000)
    watch.forgive(/40[0349]|422/)
    await page.setViewportSize(size)
    await begin(page, 'warning', [OWNERS])
    await chooseFor(page, 'invoice', 'invoices')
    await tick(page, /^Each their own/)
    await readIt(page)
    await putInForce(page)
    const rule = await ruleOf(page, 'invoice')
    const who = await people(page)
    const [bob, cara] = [await as(browser, 'bob'), await as(browser, 'cara')]
    for (const one of (await call(page, 'GET', '/warnings?limit=200')).body['items'] as Json[]) await call(page, 'DELETE', `/warnings/${String(one['id'])}`, undefined, 1)
    for (let n = 0; n < 3; n++) await warn(page, who.Bob)

    const bobs = await idOf(invoice(bob))

    // others approve too, but what they wrote themselves
    await edit(page, rule)
    await main(page).getByRole('button', { name: 'Add a line' }).press('Enter')
    await pick(page, ask(page), 'Everybody who signs in')
    await ask(page).getByRole('button', { name: 'Approve', exact: true }).press('Enter')
    await ask(page).getByRole('textbox', { name: 'What this line is called' }).fill('Others approve')
    await ask(page).getByRole('button', { name: 'Put the 2 lines in the rule' }).press('Enter')
    await expect(line(page, 'Others approve')).toBeFocused()

    // and nobody but an owner where whoever made it has more than 3 warnings
    await main(page).getByRole('button', { name: 'Add a line' }).press('Enter')
    await pick(page, ask(page), 'Everybody who signs in')
    await pick(page, ask(page), 'They may not')
    await ask(page).getByRole('button', { name: 'Approve', exact: true }).press('Enter')
    await pick(page, ask(page), 'Others: I say it in the box')
    await ask(page).getByRole('textbox', { name: 'What this line is called' }).fill('Too many warnings')
    await ask(page).getByRole('button', { name: 'Put it in the rule' }).press('Enter')
    await expect(box(page)).toBeVisible()
    await box(page).getByRole('button', { name: /^Whether they are an owner/ }).press('Enter')
    await box(page).getByRole('combobox', { name: 'How it is compared' }).selectOption({ label: 'is not an owner of the app' })

    await box(page).getByRole('button', { name: 'Count or add up…' }).press('Enter')
    await expect(counts(page).getByRole('button', { name: 'Warnings', exact: true })).toBeVisible()
    await look(page, 'count-empty')
    await looksRight(page)
    await listOf(page, 'Warnings')
    await expect(sentence(page)).toContainText('Whose they are is still to be said.')
    await expect(counts(page).getByRole('radio').first()).toBeVisible()
    await expect(counts(page).getByRole('radio', { checked: true })).toHaveCount(0)
    await counts(page).getByRole('button', { name: 'Use this number' }).press('Enter')
    await expect(counts(page).getByRole('alert')).toHaveText('Say whose they are first.')
    await standsBelow(counts(page).getByRole('radio').first())
    await look(page, 'count-whose')
    await looksRight(page)
    await pick(page, counts(page), 'Warnings of the one who made this invoice')
    await standsBelow(counts(page).getByRole('radio', { name: 'Warnings of the one who made this invoice' }))
    await expect(sentence(page)).toHaveText(/^how many warnings the one who made this invoice has$/i)
    await expect(counts(page)).toContainText('Deleted warnings are not counted.')
    // the number, for an invoice of Bob's
    await answers(page).getByRole('combobox', { name: 'The record' }).selectOption({ label: 'Florist · made by Bob' })
    await comesTo(page, '3')
    await look(page, 'count-made')
    await looksRight(page)
    await use(page, '3')
    await expect(box(page).getByRole('combobox', { name: 'How it is compared' })).toContainText('is more than …')
    await look(page, 'count-used')
    await looksRight(page)
    await putInTheLine(page)
    const made = line(page, 'Too many warnings')
    await expect(made).toContainText('somebody who is not an owner of the app asks to approve an invoice whose maker has more than 3 warnings')
    await expect(part(page)).toContainText('how many warnings the one who made this invoice has')
    await expect(part(page)).toContainText('Read by “Too many warnings”.')
    await expect(part(page).getByRole('button', { name: 'Take away: warnings' })).toHaveAttribute('aria-disabled', 'true')
    await part(page).scrollIntoViewIfNeeded()
    await look(page, 'count-part')
    await looksRight(page)
    await saveAndPutInForce(page)

    const [second, third] = [await idOf(invoice(bob)), await idOf(invoice(bob))]
    expect(await approve(cara, bobs)).toBe(200)
    await warn(page, who.Bob)
    expect([await approve(cara, second), await approve(cara, await idOf(invoice(page))), await approve(page, second)]).toEqual(['no', 200, 200])
    expect((await call(cara, 'POST', `/invoices/${third}/approve`, {}, 1)).body['row_title']).toBe('Too many warnings')
    for (const one of [bob, cara]) await one.context().close()
  })
}

/** Opens the line by its name and counts for it, in its box: a new condition is begun by the number. */
async function countFor(page: Page, name: string) {
  const made = await choose(page, name)
  await made.getByRole('button', { name: 'Add a condition' }).press('Enter')
  await box(page).getByRole('button', { name: 'Count or add up…' }).press('Enter')
  await expect(counts(page)).toBeVisible()
}
const ALL = row('reads', 'Reads and makes', 'allow', [asks('get', 'list', 'create')])

test('a sum, whose records with no number are left out by one press, and how many there are of anybody: the lines hold what their sentences say, for a create too', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  await begin(page, 'warning', [OWNERS])
  const who = await people(page)
  for (const one of (await call(page, 'GET', '/warnings?limit=200')).body['items'] as Json[]) await call(page, 'DELETE', `/warnings/${String(one['id'])}`, undefined, 1)
  for (const points of [2, 3, undefined]) await warn(page, who.Bob, points)
  await begin(page, 'invoice', [OWNERS, ALL])
  const first = await idOf(invoice(page))
  const rule = await begin(page, 'invoice', [OWNERS, ALL, row('bobs', 'Points', 'deny', [asks('create')]), row('few', 'Few warnings', 'allow', [asks('approve')])])
  const [bob, cara] = [await as(browser, 'bob'), await as(browser, 'cara')]

  await edit(page, rule)
  await countFor(page, 'Points')
  await listOf(page, 'Warnings')
  await counts(page).getByRole('button', { name: 'The sum of a number of theirs' }).press('Enter')
  await pick(page, counts(page), 'Warnings of the one who asks')
  await expect(sentence(page)).toHaveText(/^the points of all warnings of the one who asks, added up$/i)
  await expect(counts(page)).toContainText('If one of them has no points, there is no number, and a line that refuses will refuse everybody it is about.')
  await answers(page).getByRole('combobox', { name: 'Who', exact: true }).selectOption({ label: 'Somebody of the list “Accounts”' })
  await answers(page).getByRole('combobox', { name: 'Their name' }).press('ArrowDown')
  await page.getByRole('option', { name: 'Bob', exact: true }).click()
  await answers(page).getByRole('combobox', { name: 'The record' }).selectOption({ label: 'Florist · made by you' })
  await expect(answers(page)).toContainText('It cannot be told here', { timeout: 20_000 })
  await looksAt(page, 'count-sum')
  await counts(page).getByRole('button', { name: 'Only those that have one' }).press('Enter')
  await comesTo(page, '5')
  await expect(counts(page)).not.toContainText('has no points')
  await use(page, '4')
  await putInTheLine(page)
  await expect(line(page, 'Points')).toContainText('and the warnings of the one who asks add up to more than 4 in points, of those that have one')

  // how many there are at all, which has to be said as any other
  await countFor(page, 'Few warnings')
  await listOf(page, 'Warnings')
  await pick(page, counts(page), 'All warnings, whoever they are about')
  await expect(sentence(page)).toHaveText(/^how many warnings, whoever they are about$/i)
  await use(page, '3')
  await box(page).getByRole('combobox', { name: 'How it is compared' }).selectOption({ label: 'is at most …' })
  await putInTheLine(page)
  await saveAndPutInForce(page)

  expect([await status(bob, 'POST', '/invoices', { customer: 'Baker', amount: '1.00', issued: '2026-12-01' }), await status(cara, 'POST', '/invoices', { customer: 'Baker', amount: '1.00', issued: '2026-12-01' })]).toEqual(['no', 201])
  expect(await approve(cara, first)).toBe(200)
  await warn(page, who.Dave, 1)
  expect(await approve(cara, await idOf(invoice(page)))).toBe('no')
  for (const one of [bob, cara]) await one.context().close()
})

test('the lines of this deed, and the shifts of the same account as a member: and a count that two lines read is changed for both, said before, and not taken away', async ({ page, browser, watch }) => {
  test.setTimeout(150_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  for (const resource of ['deed_line', 'shift']) await begin(page, resource, [{ key: 'all', title: 'All', then: { effect: 'allow' } }])
  const who = await people(page)
  const [bob, cara] = [await as(browser, 'bob'), await as(browser, 'cara')]
  const deeds = await begin(page, 'deed', [ALL, row('look', 'Looks', 'allow', [asks('look')]), row('void', 'Voids', 'allow', [asks('void')]), row('makes', 'Makes', 'allow', [asks('create')])])
  const deed = async () => String((await call(bob, 'POST', '/deeds', { name: 'Lease' })).body['id'])
  const addLine = async (of: string, amount = '5.00') => { expect((await call(cara, 'POST', '/deed_lines', { deed_id: of, amount })).status).toBe(201) }
  const [with2, with1] = [await deed(), await deed()]
  for (const of of [with2, with2, with1]) await addLine(of)

  await edit(page, deeds)
  for (const [name, number] of [['Looks', '1'], ['Voids', '1']] as const) {
    await countFor(page, name)
    await listOf(page, 'Deed lines')
    await pick(page, counts(page), 'Deed lines of this deed')
    await expect(sentence(page)).toHaveText(/^how many deed lines of this deed$/i)
    await use(page, number)
    await putInTheLine(page)
    await expect(line(page, name)).toContainText('with more than 1 deed lines of its own')
  }
  // (a deed that is being made has no lines yet, so a line of that alone is not offered them)
  await countFor(page, 'Makes')
  await listOf(page, 'Deed lines')
  await expect(counts(page).getByRole('radio', { name: 'All deed lines, whoever wrote them', exact: true })).toBeVisible()
  await expect(counts(page).getByRole('radio', { name: 'Deed lines of this deed', exact: true })).toHaveCount(0)
  await counts(page).getByRole('button', { name: 'Leave it' }).press('Enter')
  const yes = page.getByRole('alertdialog').getByRole('button', { name: 'Leave it' })
  await expect(yes).toHaveAttribute('aria-disabled', 'false') // (it takes no press before it can have been read)
  await yes.press('Enter')
  await expect(box(page).getByRole('button', { name: 'Count or add up…' })).toBeFocused()
  await box(page).getByRole('button', { name: 'Leave it' }).press('Enter')
  await expect(box(page)).toHaveCount(0)
  const item = part(page).getByRole('listitem')
  await expect(item).toHaveCount(1) // (equal ones are one)
  await expect(item).toContainText('how many deed lines of this deed')
  await expect(item).toContainText('Read by “Looks” and “Voids”.')
  const take = item.getByRole('button', { name: 'Take away: deed lines' })
  await take.press('Enter')
  await expect(item).toHaveCount(1)

  // only those of more than 4, for both lines, which is said before
  await item.getByRole('button', { name: 'Change: deed lines' }).press('Enter')
  await expect(counts(page)).toContainText('2 lines read it, and change with it: “Looks” and “Voids”.')
  await expect(counts(page).getByRole('radio', { name: 'Deed lines of this deed', exact: true })).toBeChecked()
  await counts(page).getByRole('button', { name: 'Add a condition' }).press('Enter')
  await counts(page).getByRole('combobox', { name: 'What is compared' }).selectOption({ label: 'Amount' })
  await counts(page).getByRole('combobox', { name: 'How it is compared' }).selectOption({ label: 'is above …' })
  await counts(page).getByRole('textbox', { name: 'The value' }).fill('4')
  await expect(sentence(page)).toContainText('how many deed lines of this deed, whose amount is above 4')
  await looksAt(page, 'count-changed')
  // (it is there again when the page is loaded anew)
  await page.reload()
  await expect(sentence(page)).toContainText('how many deed lines of this deed, whose amount is above 4')
  await counts(page).getByRole('button', { name: 'Change it' }).press('Enter')
  await expect(counts(page)).toHaveCount(0)
  for (const name of ['Looks', 'Voids']) await expect(lines(page).getByRole('link', { name: new RegExp(`^${name}`) })).toContainText('whose amount is above 4')
  await saveAndPutInForce(page)
  const small = await deed()
  for (const amount of ['1.00', '2.00', '9.00']) await addLine(small, amount)
  // (a line is a part of its deed, whose version goes on with each)
  const does = async (id: string, name: string) => status(cara, 'POST', `/deeds/${id}/${name}`, {}, Number((await call(cara, 'GET', `/deeds/${id}`)).body['version']))
  expect([await does(small, 'look'), await does(small, 'void'), await does(with1, 'look'), await does(with2, 'look')]).toEqual(['no', 'no', 'no', 200])

  // the shifts of the same account as the member
  const members = await begin(page, 'member', [OWNERS, row('on', 'On duty', 'allow', [asks('get', 'list')])])
  await edit(page, members)
  await countFor(page, 'On duty')
  await listOf(page, 'Shifts')
  await pick(page, counts(page), 'Shifts for the same account as this member')
  await use(page, '0')
  await putInTheLine(page)
  await saveAndPutInForce(page)
  const member = async (account: string) => String((await call(page, 'POST', '/members', { account_id: account, position: 'helper' })).body['id'])
  const [hers, his] = [await member(who.Cara), await member(who.Bob)]
  expect((await call(cara, 'POST', '/shifts', { day: '2026-12-01', account_id: who.Cara })).status).toBe(201)
  expect((await call(cara, 'POST', '/shifts', { day: '2026-12-01' })).status).toBe(201) // (one of nobody is nobody's)
  expect([await status(bob, 'GET', `/members/${hers}`), await status(bob, 'GET', `/members/${his}`)]).toEqual([200, 'no'])
  for (const one of [bob, cara]) await one.context().close()
})

test('a sum of what somebody made themselves: the box says that one that is being made is not in it yet, and that one that is changed is in it as it was, and so it is', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const rule = await begin(page, 'invoice', [OWNERS, row('all', 'All', 'allow', [asks('get', 'list', 'create', 'patch')]), row('makes', 'Makes', 'deny', [asks('create')]), row('changes', 'Changes', 'deny', [asks('patch')])])
  const cara = await as(browser, 'cara')
  await edit(page, rule)
  const [isMade, isChanged] = ['The invoice that is being made is not counted yet.', 'This invoice is counted as it was before the change.']
  for (const [name, says, not] of [['Makes', isMade, isChanged], ['Changes', isChanged, isMade]] as const) {
    await countFor(page, name)
    await listOf(page, 'Invoices')
    await counts(page).getByRole('button', { name: 'The sum of a number of theirs' }).press('Enter')
    await pick(page, counts(page), 'Invoices that the one who asks wrote')
    await expect(counts(page)).toContainText(says)
    await expect(counts(page)).not.toContainText(not)
    if (name === 'Changes') await expect(counts(page)).toContainText('The rule has this number already, as “amount of invoices”. It is not made twice.')
    await looksAt(page, `count-own-${name.toLowerCase()}`)
    await use(page, '500')
    await putInTheLine(page)
    await expect(line(page, name)).toContainText('the invoices that the one who asks wrote add up to more than 500 in amount')
  }
  await saveAndPutInForce(page)
  await idOf(invoice(cara, '400.00'))
  const last = await idOf(invoice(cara, '900.00'))
  expect((await invoice(cara, '1.00')).status).toBe(403)
  expect(await status(cara, 'PATCH', `/invoices/${last}`, { amount: '1.00' }, 1)).toBe('no')
  await cara.context().close()
})

test('two readings of a changing list cannot establish the number of warnings', async ({ page, watch }) => {
  watch.forgive(/400|422/)
  await begin(page, 'warning', [OWNERS])
  const who = await people(page)
  for (const one of (await call(page, 'GET', '/warnings?limit=200')).body['items'] as Json[]) await call(page, 'DELETE', `/warnings/${String(one['id'])}`, undefined, 1)
  for (let n = 0; n < 9; n++) await warn(page, who.Bob)
  const warnings = (await call(page, 'GET', '/warnings')).body['items'] as Json[]
  const rule = await begin(page, 'invoice', [OWNERS, ALL, row('few', 'Few warnings', 'allow', [asks('approve')])])
  const id = await idOf(invoice(page))
  await edit(page, rule)
  await countFor(page, 'Few warnings')
  await listOf(page, 'Warnings')
  await pick(page, counts(page), 'All warnings, whoever they are about')
  let changed = false
  await page.route('**/decisions/*/evaluate', async (route) => {
    if (changed || !(route.request().postData() ?? '').includes(id)) return route.continue()
    const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
    if (response.ok()) {
      changed = true
      for (const warning of warnings.slice(2)) expect(await status(page, 'DELETE', `/warnings/${String(warning['id'])}`, undefined, 1)).toBe(204)
    }
    await route.fulfill({ response })
  })
  await answers(page).getByRole('combobox', { name: 'The record' }).selectOption(id)
  await expect(answers(page)).toContainText('The number changed', { timeout: 20_000 })
  await expect(answers(page).locator('[data-number]')).toHaveCount(0)
  await answers(page).getByRole('button', { name: 'Try again' }).press('Enter')
  await comesTo(page, '2')
})
