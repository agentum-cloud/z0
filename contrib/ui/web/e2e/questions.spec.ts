// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The owner begins with a ready-made rule and lets others do more by answering questions, by the keyboard alone: who may approve, up to how much, who sees what, and what needs
// the yes of a second person. After each, those people ask the app, and may what the page said and nothing else (TestALineIsChangedInABrowser).
import type { Browser, Page } from '@playwright/test'
import { chooseFor, go, looksRight, main, putInForce, readIt, tick } from './choose'
import { type Json, OWNERS, activeOf, as, asks, begin, box, choose, is, line, lines, look, people, row, take, turn } from './lines'
import { call, expect, test } from './page'

test.describe.configure({ mode: 'serial' })
test.use({ actionTimeout: 10_000 })

const dialog = (page: Page) => page.getByRole('dialog', { name: 'Add a line' })
const soFar = (page: Page) => dialog(page).getByRole('region', { name: 'What it says so far' })
async function answer(page: Page, question: string, name: string) {
  const radio = dialog(page).getByRole('radiogroup', { name: question }).getByRole('radio', { name, exact: true })
  await radio.focus()
  await page.keyboard.press('Space')
  await expect(radio).toBeChecked()
}
async function press(page: Page, name: string, on = true) {
  const button = dialog(page).getByRole('button', { name, exact: true })
  await button.press('Enter')
  await expect(button).toHaveAttribute('aria-pressed', String(on))
}
async function somebody(page: Page, ...names: readonly string[]) {
  await answer(page, 'Who is it for?', 'Somebody, by name')
  for (const name of names) {
    await dialog(page).getByRole('combobox', { name: 'The value' }).press('ArrowDown')
    await take(page, name)
    await expect(soFar(page)).toContainText(name)
  }
}
async function addALine(page: Page) {
  await main(page).getByRole('button', { name: 'Add a line' }).press('Enter')
  await expect(dialog(page).getByRole('radio', { name: 'Somebody, by name' })).toBeInViewport()
}
/** Gives the line its name and puts it in the rule. */
async function putIn(page: Page, name: string) {
  await dialog(page).getByRole('textbox', { name: 'What this line is called' }).fill(name)
  await dialog(page).getByRole('button', { name: /^Put (it|the \d lines) in the rule$/ }).press('Enter')
  await expect(dialog(page)).toHaveCount(0)
  await expect(line(page, name)).toBeFocused()
  return line(page, name)
}
/** A button beside a line opens the questions: which records and up to how much is open there, and nothing goes in the rule before it is said. */
async function beside(page: Page, button: string, ...says: readonly string[]) {
  await main(page).getByRole('button', { name: button }).press('Enter')
  for (const one of says) await expect(dialog(page).getByRole('region', { name: 'The line it is for' })).toContainText(one)
  await expect(soFar(page)).toContainText('It is still to be said which records it is about.')
  await dialog(page).getByRole('button', { name: /^Put (it|the \d lines) in the rule$/ }).press('Enter')
  await expect(dialog(page)).toContainText('Something is still open. Say which records it is about, and up to how much.')
}
const edit = async (page: Page, rule: string) => {
  await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
  await expect(lines(page)).toBeVisible()
}
async function save(page: Page) {
  await main(page).getByRole('button', { name: 'Check', exact: true }).press('Enter')
  await expect(main(page)).toContainText('It can be saved.')
  await expect(main(page)).not.toContainText('opens nothing')
  await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
  await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
  await expect(main(page)).toContainText('What changes')
}
const saveAndPutInForce = async (page: Page, isOwn = true) => {
  await save(page)
  await putInForce(page, isOwn)
}
/** Changes a number where it is read in the conditions of the line that is open. */
async function change(page: Page, name: string, from: string, to: string, then = name) {
  await line(page, name).getByRole('button', { name: `Change ${from}, the amount` }).press('Enter')
  await page.getByRole('textbox', { name: `Instead of ${from}` }).fill(to)
  await page.keyboard.press('Enter')
  await expect(line(page, then)).toContainText(`amount is ${to} or less`)
}

/** Everybody of the shop, each with a page of their own. */
async function everybody(page: Page, browser: Browser) {
  const [bob, cara, dave] = [await as(browser, 'bob'), await as(browser, 'cara'), await as(browser, 'dave')]
  /** (what somebody may not even see is not there for them) */
  const status = async (who: Page, method: string, path: string, data?: object, version?: number) => { const code = (await call(who, method, path, data, version)).status; return [403, 404].includes(code) ? 'no' : code }
  const invoice = async (who: Page, amount: string, more: object = {}) => (await call(who, 'POST', '/invoices', { customer: `Of ${amount}`, amount, issued: '2026-12-01', ...more })).body as { id: string }
  const approve = (who: Page, { id }: { id: string }, version = 1) => status(who, 'POST', `/invoices/${id}/approve`, {}, version)
  return { lan: page, bob, cara, dave, status, invoice, approve, leave: async () => { for (const one of [bob, cara, dave]) await one.context().close() } }
}

for (const [where, size] of [['a desk', { width: 1280, height: 800 }], ['200 % zoom', { width: 640, height: 400 }]] as const) {
  test(`from “Each their own”, by questions at ${where}: Bob approves up to 100 and then 200, Dave sees all, nobody sees the notes, and above 500 somebody else says yes`, async ({ page, browser, watch }) => {
    test.setTimeout(150_000)
    watch.forgive(/40[0349]|422/)
    await page.setViewportSize(size)
    await chooseFor(page, 'invoice', 'invoices')
    await tick(page, /^Each their own/)
    await readIt(page)
    await putInForce(page)
    const [{ id: rule = '' } = {}] = (await call(page, 'GET', '/decisions?resource=invoice')).body['items'] as { id?: string }[]
    const { lan, bob, cara, dave, status, invoice, approve, leave } = await everybody(page, browser)
    const [small, middle, large, bobs] = [await invoice(cara, '80.00'), await invoice(cara, '150.00'), await invoice(cara, '250.00'), await invoice(bob, '50.00')]
    expect(await approve(bob, small)).toBe('no')

    // Bob approves invoices of up to 100
    await edit(page, rule)
    await addALine(page)
    await looksRight(page)
    await look(page, 'ask-empty')
    await somebody(page, 'Bob')
    await press(page, 'Approve')
    await dialog(page).getByRole('textbox', { name: 'Amount up to' }).fill('100')
    await expect(soFar(page)).toContainText('Bob, in person and not through an AI, asks to approve an invoice that they neither wrote nor had an agent write, whose amount is 100 or less')
    await expect(soFar(page)).toContainText('Bob, in person and not through an AI, asks to read an invoice whose amount is 100 or less')
    await looksRight(page)
    await look(page, 'ask-bob')
    const bobApproves = await putIn(page, 'Bob approves')
    await expect(bobApproves).not.toContainText('has to see')
    await looksRight(page)
    await look(page, 'asked-line')
    await saveAndPutInForce(page)
    expect([await status(bob, 'GET', `/invoices/${small.id}`), await approve(bob, small)]).toEqual([200, 200])
    expect([await status(bob, 'GET', `/invoices/${middle.id}`), await approve(bob, middle), await approve(bob, bobs)]).toEqual(['no', 'no', 'no'])
    const ai = await as(browser, 'bob-ai')
    const another = await invoice(cara, '90.00')
    expect([await approve(ai, another), await approve(dave, another), await approve(bob, another)]).toEqual(['no', 'no', 200])
    await ai.context().close()

    // and then up to 200: the line that lets him see them is changed with it, by one press
    await edit(page, rule)
    await choose(page, 'Bob approves')
    await change(page, 'Bob approves', '100', '200')
    await expect(line(page, 'Bob approves')).toContainText('“Bob sees up to 100” lets them see the records of this line, and still says what this line said before.')
    await looksRight(page)
    await look(page, 'asked-unseen')
    await line(page, 'Bob approves').getByRole('button', { name: 'Change that one too' }).press('Enter')
    await expect(lines(page)).toContainText('Bob sees up to 200') // (a name that the page made goes with its line)
    await expect(line(page, 'Bob approves')).not.toContainText('still says')
    await expect(line(page, 'Bob approves')).not.toContainText('has to see')
    await saveAndPutInForce(page)
    expect([await approve(bob, middle), await approve(bob, large), await approve(bob, bobs)]).toEqual([200, 'no', 'no'])

    // Dave sees every invoice, and changes none that is not his
    await edit(page, rule)
    await addALine(page)
    await somebody(page, 'Dave')
    await press(page, 'Open')
    await press(page, 'List')
    await expect(soFar(page)).toContainText('Dave asks to read an invoice')
    await putIn(page, 'Dave sees all')
    // and nobody of them sees the notes
    for (const name of ['Your own', 'Dave sees all', 'Bob sees up to 200']) {
      await choose(page, name)
      await turn(page, 'Which fields', 'Only these', true)
      await turn(page, 'Only these', 'Note', false)
    }
    await saveAndPutInForce(page)
    const noted = await invoice(lan, '30.00', { note: 'pays late' })
    for (const who of [dave, bob]) {
      const { body } = await call(who, 'GET', `/invoices/${noted.id}`)
      expect([body['customer'], 'note' in body]).toEqual(['Of 30.00', false])
    }
    expect([await status(dave, 'GET', `/invoices/${large.id}`), await status(dave, 'PATCH', `/invoices/${large.id}`, { customer: 'Mine' }, 1), await status(dave, 'DELETE', `/invoices/${large.id}`, undefined, 1), await approve(dave, large)]).toEqual([200, 'no', 'no', 'no'])
    expect('note' in (await call(cara, 'GET', `/invoices/${large.id}`)).body).toBe(false)
    expect(await status(cara, 'PATCH', `/invoices/${large.id}`, { note: 'mine' }, 1)).toBe('no')
    expect((await call(lan, 'GET', `/invoices/${noted.id}`)).body['note']).toBe('pays late')

    // above 500 somebody else has to say yes, to an owner too
    await edit(page, rule)
    await addALine(page)
    await answer(page, 'Who is it for?', 'Everybody who signs in')
    await answer(page, 'May they?', 'Only with somebody’s yes')
    await press(page, 'Approve')
    await dialog(page).getByRole('textbox', { name: 'Amount above' }).fill('500')
    await expect(soFar(page)).toContainText('somebody asks to approve an invoice whose amount is above 500, until 1 other person has said yes')
    await looksRight(page)
    await look(page, 'ask-yes')
    const needs = await putIn(page, 'Above 500 somebody else says yes')
    await expect(needs).toContainText('Everybody, an owner too.')
    await expect(needs).toContainText('Owners may ask for this yes and give it. Is it somebody else too?')
    await looksRight(page)
    await look(page, 'asked-yes')
    await save(page)
    await expect(main(page)).toContainText('By the rules in force owners alone may ask for it, and owners alone may give it.')
    await looksRight(page, true) // (the exact text of a line with several values is open on this page)
    await look(page, 'yes-version')
    await putInForce(page)
    const [six, four] = [await invoice(cara, '600.00'), await invoice(cara, '400.00')]
    const held = await call(lan, 'POST', `/invoices/${six.id}/approve`, {}, 1)
    expect([held.status, held.body['approvable'], held.body['row_title']]).toEqual([403, true, 'Above 500 somebody else says yes'])
    expect(await approve(lan, four)).toBe(200)
    expect((await activeOf(page, rule)).rows.filter((one: Json) => /^line-/.test(String(one['key'])))).toHaveLength(4)
    await leave()
  })
}

/** Cites a request for an approval, as the page does. */
const cites = async (page: Page, path: string, request: string, version = 1): Promise<number> =>
  (await page.request.fetch(`/app/api${path}`, { method: 'POST', headers: { 'sec-fetch-site': 'same-origin', 'If-Match': `"${String(version)}"`, 'Approval-Request': request }, data: {} })).status()
const asksFor = (who: Page, id: string) => call(who, 'POST', '/approval_requests', { operation: 'approve_invoice', record_id: id, input: {}, expires_at: new Date(Date.now() + 3600_000).toISOString() })
const says = (who: Page, request: unknown) => call(who, 'POST', '/approvals', { approval_request_id: request, verdict: 'approve' })

test('Bob asks for a yes, Cara gives it, and he approves once: the lines for both are made ready in the other rules, and count when the owner puts them in force', async ({ page, browser, watch }) => {
  test.setTimeout(150_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const template = { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }, { key: 'makes', title: 'Makes', when: { all: [{ field: '$request.action', in: ['get', 'list', 'create'] }, { field: 'created_by', eq: { ref: '$actor.id' } }] }, then: { effect: 'allow' } }] }
  const rule = await begin(page, 'invoice', template.rows)
  const { lan, bob, cara, dave, invoice, approve, leave } = await everybody(page, browser)

  // what Bob is held back from, and that he may do it with a yes, are one answer more: the lines are made together, each called after what it says
  await edit(page, rule)
  await addALine(page)
  await somebody(page, 'Bob')
  await answer(page, 'May they?', 'Only with somebody’s yes')
  await press(page, 'Approve')
  await dialog(page).getByRole('textbox', { name: 'Amount above' }).fill('500')
  await expect(dialog(page)).toContainText('A no does not hold it back: what counts is the number of yeses.')
  await expect(dialog(page).getByRole('textbox', { name: 'What this line is called' })).toHaveAttribute('placeholder', 'Bob: above 500 somebody else says yes')
  await answer(page, 'Who may do it, once somebody has said yes?', 'The same people')
  await expect(soFar(page)).toContainText('Bob, in person and not through an AI, asks to approve an invoice that they neither wrote nor had an agent write, whose amount is above 500')
  await dialog(page).getByRole('button', { name: 'Put the 3 lines in the rule' }).press('Enter')
  const waits = 'Bob: above 500 somebody else says yes'
  await expect(line(page, waits)).not.toContainText('Look whether another line')
  await expect(lines(page)).toContainText('Bob: approve above 500')
  await expect(lines(page)).toContainText('Bob sees above 500')

  // who asks and who says yes: two lines in each of two other rules, and Cara has to see the invoice
  const yes = line(page, waits)
  const who = async () => {
    await choose(page, waits)
    for (const [group, name] of [['Who may ask for it too', 'Bob'], ['Who may say yes too', 'Cara']] as const) {
      await yes.getByRole('group', { name: group }).getByRole('combobox', { name: group }).press('ArrowDown')
      await take(page, name)
    }
  }
  await who()
  await expect(yes).toContainText('Owners may ask for this yes and give it. Is it somebody else too?')
  await expect(yes).toContainText('Whoever says yes has to see the invoice. Look whether a line lets them.')
  await looksRight(page)
  await look(page, 'yes-who')
  await beside(page, 'Let them see it too', 'Bob asks to approve an invoice whose amount is above 500')
  await expect(soFar(page)).toContainText('Cara asks to read an invoice')
  await looksRight(page)
  await look(page, 'ask-beside')
  await answer(page, 'Which invoices?', 'All of them')
  await press(page, 'No limit')
  await dialog(page).getByRole('button', { name: 'Put it in the rule' }).press('Enter')
  await expect(line(page, 'Cara sees')).toBeFocused()
  await expect(line(page, 'Cara sees')).toContainText('Cara asks to read an invoice')
  // (whom she chose stays chosen while another line is open)
  await choose(page, waits)
  for (const [group, name] of [['Who may ask for it too', 'Bob'], ['Who may say yes too', 'Cara']] as const) await expect(yes.getByRole('group', { name: group }).getByRole('combobox', { name: group })).toContainText(name)
  await expect(yes).not.toContainText('has to see the invoice')
  const before = (await call(page, 'GET', '/decision_versions?limit=200')).body['items'] as Json[]
  // one press makes the lines of both rules ready, and each page says what still waits and leads to it
  await yes.getByRole('button', { name: 'Read it in the rule “Approvals”' }).press('Enter')
  await expect(main(page)).toContainText('2 lines were made ready here. Read them, save them and put them in force: until then they do nothing.')
  await expect(line(page, 'Bob asks for a yes: approve invoice')).toContainText('whose operation is “approve invoice”')
  await expect(main(page).getByRole('note').filter({ hasText: 'Changed in this tab and not saved yet:' }).getByRole('link')).toHaveText(['“Invoices”', '“Saying yes”'])
  await looksRight(page)
  await look(page, 'yes-asks')
  expect((await call(page, 'GET', '/decision_versions?limit=200')).body['items']).toHaveLength(before.length) // (nothing was saved for her)
  await saveAndPutInForce(page, false)
  await main(page).getByRole('link', { name: '“Saying yes”' }).press('Enter')
  await expect(line(page, 'Cara says yes: approve invoice')).toBeVisible()
  await expect(lines(page)).toContainText('Bob hears what is said: approve invoice')
  await looksRight(page)
  await look(page, 'yes-gives')
  await saveAndPutInForce(page, false)
  await main(page).getByRole('link', { name: '“Invoices”' }).press('Enter')
  await expect(lines(page)).toContainText('Cara sees')
  await saveAndPutInForce(page)
  await expect(main(page)).not.toContainText('not saved yet')

  // Bob asks on the page of the invoice, Cara finds it under the approvals, and Bob approves it once
  const large = await invoice(dave, '700.00')
  expect(await approve(bob, large)).toBe('no')
  await go(bob, 'bob', `/invoices/${large.id}`)
  await main(bob).getByRole('button', { name: 'Ask for approval' }).press('Enter')
  await expect(main(bob)).toContainText('It waits for approval, until')
  const [{ id: request = '' } = {}] = (await call(bob, 'GET', '/approval_requests')).body['items'] as { id?: string }[]
  expect([(await says(bob, request)).status, await cites(bob, `/invoices/${large.id}/approve`, request)]).toEqual([403, 403])
  await go(cara, 'cara', '/approval_requests')
  await main(cara).getByRole('list', { name: 'Waiting for you' }).getByRole('link').first().press('Enter')
  await expect(main(cara)).toContainText('700')
  await looksRight(cara)
  await look(cara, 'yes-cara')
  await main(cara).getByRole('button', { name: 'Approve', exact: true }).press('Enter')
  await expect(main(cara)).toContainText('You approved it.')
  await go(bob, 'bob', `/invoices/${large.id}`)
  await expect(main(bob)).toContainText('“Approve” has the approval it needs')
  await look(bob, 'yes-bob')
  await main(bob).getByRole('button', { name: 'Approve…' }).press('Enter')
  const asked = bob.getByRole('alertdialog').getByRole('button', { name: /^Approve/ })
  await expect(asked).toHaveAttribute('aria-disabled', 'false')
  await asked.press('Enter')
  await expect.poll(async () => (await call(lan, 'GET', `/invoices/${large.id}`)).body['status']).toBe('approved')
  // the yes is used, for this and for any other
  const second = await invoice(dave, '800.00')
  expect([await cites(bob, `/invoices/${large.id}/approve`, request, 2), await cites(bob, `/invoices/${second.id}/approve`, request)]).toEqual([409, 409])

  // a no of Cara's is read by Bob, with its reason, and holds nothing back once somebody else says yes
  const third = await invoice(dave, '750.00')
  const refused = String((await asksFor(bob, third.id)).body['id'])
  expect((await call(cara, 'POST', '/approvals', { approval_request_id: refused, verdict: 'reject', reason: 'Too dear' })).status).toBe(201)
  await go(bob, 'bob', `/approval_requests/${refused}`)
  await expect(main(bob)).toContainText('Too dear')
  expect(((await call(bob, 'GET', '/approvals?limit=50')).body['items'] as Json[]).map((one) => one['verdict']).toSorted()).toEqual(['approve', 'reject'])
  expect((await says(lan, refused)).status).toBe(201)
  expect(await cites(bob, `/invoices/${third.id}/approve`, refused)).toBe(200)

  // whose yes counts: not that of Bob or of his AI, nor of an AI of hers, nor of Cara for what she wrote; and a request for anything else is none of theirs
  const ask = async (of: { id: string }) => (await asksFor(bob, of.id)).body['id']
  const open = await ask(second)
  for (const name of ['bob-ai', 'cara-ai'] as const) expect((await says(await as(browser, name), open)).status, name).toBe(403)
  expect([(await says(dave, open)).status, await cites(bob, `/invoices/${second.id}/approve`, String(open))]).toEqual([403, 403])
  const hers = await invoice(cara, '900.00')
  const ofHers = await ask(hers)
  expect([(await says(cara, ofHers)).status, await cites(bob, `/invoices/${hers.id}/approve`, String(ofHers))]).toEqual([201, 403])
  expect((await call(bob, 'POST', '/approval_requests', { operation: 'delete_invoice', record_id: second.id, input: {}, expires_at: new Date(Date.now() + 3600_000).toISOString() })).status).toBe(403)
  const lans = (await call(lan, 'POST', '/approval_requests', { operation: 'cancel_invoice', record_id: second.id, input: {}, expires_at: new Date(Date.now() + 3600_000).toISOString() })).body['id']
  expect([(await call(cara, 'GET', `/approval_requests/${String(lans)}`)).status, (await says(cara, lans)).status]).toEqual([404, 403])
  await leave()
})

test('the yes of the people in a list alone counts, and the page says that it is not offered to ask for there', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  await begin(page, 'member', [{ key: 'owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }])
  const rule = await begin(page, 'invoice', [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }])
  const { lan, bob, cara, dave, invoice, leave } = await everybody(page, browser)
  const accounts = (await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]
  const idOf = (name: string) => accounts.find((one) => one.name === name)?.id ?? ''
  for (const [name, position] of [['Cara', 'manager'], ['Dave', 'helper']] as const) expect((await call(page, 'POST', '/members', { account_id: idOf(name), position })).status).toBe(201)
  for (const resource of ['approval', 'approval_request']) await begin(page, resource, [{ key: 'all', when: { field: '$actor.present', eq: true }, then: { effect: 'allow' } }])
  await edit(page, rule)
  await addALine(page)
  await answer(page, 'Who is it for?', 'Everybody who signs in')
  await answer(page, 'May they?', 'Only with somebody’s yes')
  await press(page, 'Approve')
  await answer(page, 'Of whom?', 'Of the people in a list alone')
  await dialog(page).getByRole('combobox', { name: 'The list' }).selectOption({ label: 'Members' })
  await dialog(page).getByRole('combobox', { name: 'Who of them' }).selectOption({ label: 'Position: Manager' })
  await expect(soFar(page)).toContainText('that of people, not of an AI, who neither asked for it nor wrote the invoice, of those on the member list')
  await looksRight(page)
  await look(page, 'ask-list')
  await putIn(page, 'A manager says yes')
  await saveAndPutInForce(page)
  const one = await invoice(lan, '10.00')
  const { body: { id: request } } = await asksFor(lan, one.id)
  expect((await says(dave, request)).status).toBe(201)
  expect(await cites(lan, `/invoices/${one.id}/approve`, String(request))).toBe(403)
  // (Lan wrote it and asks for it: the yes is that of somebody who did neither)
  expect((await says(cara, request)).status).toBe(201)
  expect(await cites(lan, `/invoices/${one.id}/approve`, String(request))).toBe(200)

  // where anybody may give one, none counts of whoever asked, of an AI of theirs or of anybody, and of whoever wrote it, though the rule of the votes takes all of them
  await begin(page, 'invoice', [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }, { key: 'makes', when: { field: '$request.action', in: ['create', 'get', 'list'] }, then: { effect: 'allow' } }])
  await edit(page, rule)
  await addALine(page)
  await answer(page, 'Who is it for?', 'Everybody who signs in')
  await answer(page, 'May they?', 'Only with somebody’s yes')
  await press(page, 'Approve')
  await putIn(page, 'Somebody else says yes')
  await saveAndPutInForce(page)
  const bobs = await invoice(bob, '20.00')
  const again = String((await asksFor(lan, bobs.id)).body['id'])
  const approves = () => cites(lan, `/invoices/${bobs.id}/approve`, again)
  for (const who of [lan, bob, await as(browser, 'cara-ai')]) {
    expect((await says(who, again)).status).toBe(201)
    expect(await approves()).toBe(403)
  }
  expect((await says(dave, again)).status).toBe(201)
  expect([await approves(), await approves()]).toEqual([200, 409])
  await leave()
})

test('whoever made an invoice has it approved by somebody else: a button beside the line opens nothing by itself, and what is answered there opens what it says', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const rule = await begin(page, 'invoice', [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }, { key: 'own', title: 'Their own', when: { all: [{ field: '$request.action', in: ['get', 'list', 'create'] }, { field: 'created_by', eq: { ref: '$actor.id' } }] }, then: { effect: 'allow' } }])
  const { lan, bob, cara, dave, invoice, status, leave } = await everybody(page, browser)
  await edit(page, rule)
  await addALine(page)
  await answer(page, 'Who is it for?', 'Whoever made the invoice')
  await answer(page, 'May they?', 'Only with somebody’s yes')
  await press(page, 'Approve')
  await dialog(page).getByRole('button', { name: 'Put it in the rule' }).press('Enter')
  const waits = line(page, 'Whoever wrote it: somebody else says yes to approve')
  await expect(waits).toContainText('Look whether another line lets them approve what this one is about.')
  await looksRight(page)
  await look(page, 'yes-maker')
  // the button asks for whom, for the line names nobody: Bob approves what he made
  await beside(page, 'Let them do it, with a yes', 'somebody asks to approve an invoice that they wrote')
  await somebody(page, 'Bob')
  await press(page, 'Open', false)
  await press(page, 'List', false)
  await press(page, 'Not what they wrote themselves', false)
  await answer(page, 'Which invoices?', 'Those that they made')
  await press(page, 'No limit')
  await dialog(page).getByRole('button', { name: 'Put it in the rule' }).press('Enter')
  await expect(line(page, 'Bob: approve, if they made it')).toContainText('asks to approve an invoice that they made')
  await saveAndPutInForce(page)
  const [bobs, caras] = [await invoice(bob, '20.00'), await invoice(cara, '30.00')]
  const request = String((await call(lan, 'POST', '/approval_requests', { operation: 'approve_invoice', record_id: bobs.id, input: {}, expires_at: new Date(Date.now() + 3600_000).toISOString() })).status)
  expect(request).toBe('201')
  expect([await status(dave, 'GET', `/invoices/${caras.id}`), await status(bob, 'GET', `/invoices/${caras.id}`), await status(bob, 'GET', `/invoices/${bobs.id}`)]).toEqual(['no', 'no', 200])
  await leave()
})

test('a line that is made ready in a rule with changes of its own says so, and stays when the box that was open there is put in its line', async ({ page, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const requests = await begin(page, 'approval_request', [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }, { key: 'spare', title: 'Not needed', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }])
  await begin(page, 'approval', [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }])
  const rule = await begin(page, 'invoice', [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }])
  // the rule of the requests has a line less, and the box of another line open, with something said in it
  await edit(page, requests)
  await choose(page, 'Not needed')
  await main(page).getByRole('button', { name: 'Take this line away' }).press('Enter')
  await choose(page, 'Owners')
  await line(page, 'Owners').getByRole('button', { name: 'Add a condition' }).press('Enter')
  await box(page).getByRole('button', { name: /^Whether they have signed in/ }).press('Enter')
  await expect(box(page)).toContainText('the one who asks has signed in')

  await edit(page, rule)
  await addALine(page)
  await answer(page, 'Who is it for?', 'Everybody who signs in')
  await answer(page, 'May they?', 'Only with somebody’s yes')
  await press(page, 'Approve')
  await dialog(page).getByRole('button', { name: 'Put it in the rule' }).press('Enter')
  const waits = line(page, 'Somebody else says yes: approve')
  await waits.getByRole('group', { name: 'Who may ask for it too' }).getByRole('combobox', { name: 'Who may ask for it too' }).press('ArrowDown')
  await take(page, 'Bob')
  await waits.getByRole('button', { name: 'Read it in the rule “Approvals”' }).press('Enter')
  await expect(page.getByText('A line was made ready here, beside what you had changed in this rule before.')).toBeAttached()
  await expect(box(page)).toContainText('the one who asks has signed in')
  await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
  await expect(box(page)).toHaveCount(0)
  await expect(lines(page)).toContainText('Bob asks for a yes: approve invoice')
  await expect(lines(page)).not.toContainText('Not needed')
  await edit(page, requests)
  await expect(main(page)).toContainText('3 lines changed, not saved')
  await looksRight(page)

  // Bob was the wrong one: Dave takes his place in both rules, and Cara beside him is one line more
  const again = async (group: string, name: string) => {
    await edit(page, rule)
    await choose(page, 'Somebody else says yes: approve')
    await waits.getByRole('group', { name: group }).getByRole('combobox', { name: group }).press('ArrowDown')
    await take(page, name)
    await waits.getByRole('button', { name: 'Read it in the rule “Approvals”' }).press('Enter')
    await expect(lines(page)).toContainText(`${name} `)
  }
  await again('Who may ask for it too', 'Dave')
  await expect(lines(page)).toContainText('Dave asks for a yes: approve invoice')
  await expect(lines(page)).not.toContainText('Bob')
  await again('Who may say yes too', 'Cara')
  await expect(page.getByText('2 lines were made ready here, beside what you had changed')).toBeAttached()
  await expect(lines(page)).toContainText('Dave asks for a yes: approve invoice')
  const toTheOther = async () => {
    await main(page).getByRole('link', { name: '“Saying yes”' }).press('Enter')
    const leaves = page.getByRole('alertdialog').getByRole('button', { name: 'Leave', exact: true }) // (what is changed here is kept)
    await expect(leaves).toHaveAttribute('aria-disabled', 'false')
    await leaves.press('Enter')
  }
  await toTheOther()
  await expect(main(page)).toContainText('2 lines were made ready here. Read them')
  await expect(lines(page)).toContainText('Dave hears what is said: approve invoice')
  await expect(lines(page)).not.toContainText('Bob')
  // one that she changed since is hers, and stays: and its name goes with the change
  await choose(page, 'Cara says yes: approve invoice')
  await turn(page, 'What they do', 'Delete', false)
  await expect(line(page, 'A line without a name')).toContainText('Changed: give it a name.')
  await again('Who may say yes too', 'Bob')
  await toTheOther()
  await expect(lines(page)).toContainText('Bob says yes: approve invoice')
  await expect(lines(page)).toContainText('A line without a name')
})

test('beside a line whose yes stands in a group with an amount, a button opens nothing that its answers do not say', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  await go(page, 'lan', '')
  const { Bob } = await people(page)
  const votes = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }] } } } }
  const rule = await begin(page, 'invoice', [OWNERS, { key: 'grouped', title: 'Bob has to ask', when: { all: [asks('approve'), is(Bob), { all: [{ field: 'amount', gt: 500 }, { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }] }] }, then: { effect: 'deny' } }], { inputs: [votes] })
  const { lan, bob, status, invoice, approve, leave } = await everybody(page, browser)
  const [small, large] = [await invoice(lan, '40.00'), await invoice(lan, '600.00')]
  expect(await approve(bob, small)).toBe('no')

  await edit(page, rule)
  await choose(page, 'Bob has to ask')
  await beside(page, 'Let them do it, with a yes', 'whose amount is above 500')
  await expect(soFar(page)).toContainText('Bob, in person')
  // with no limit he would do it alone up to there, which is said; the first answer is where the yes is needed
  await answer(page, 'Which invoices?', 'All of them')
  await press(page, 'No limit')
  await expect(dialog(page).getByRole('status')).toHaveText('This lets Bob approve up to 500 with nobody’s yes.')
  await looksRight(page)
  await press(page, 'Only where a yes is needed: above 500')
  await expect(dialog(page).getByRole('status')).toHaveCount(0)
  await expect(soFar(page)).toContainText('whose amount is above 500')
  await dialog(page).getByRole('button', { name: 'Put the 2 lines in the rule' }).press('Enter')
  await expect(line(page, 'Bob: approve above 500')).toBeVisible()
  await look(page, 'beside-yes')
  await saveAndPutInForce(page)
  expect([await approve(bob, small), await approve(bob, large), await status(bob, 'GET', `/invoices/${small.id}`), await status(bob, 'GET', `/invoices/${large.id}`)]).toEqual(['no', 'no', 'no', 200])
  await leave()
})

test('a line that is made in a rule which shows some of the fields alone shows the same, unless it is said that it shows every one', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const some = { ...row('all', 'Everybody sees some', 'allow', [asks('get', 'list')]), then: { effect: 'allow', fields: ['customer', 'amount', 'status'] } }
  const first = () => begin(page, 'invoice', [OWNERS, some], { outputs: [{ name: 'effect', values: ['deny', 'allow'] }, { name: 'fields', type: 'list' }] })
  await first()
  const { lan, bob, invoice, approve, leave } = await everybody(page, browser)
  const noted = await invoice(lan, '40.00', { note: 'pays late' })
  const sees = async () => { const { status: code, body } = await call(bob, 'GET', `/invoices/${noted.id}`); return [code, body['customer'], body['note']] }
  for (const [every, note] of [[false, undefined], [true, 'pays late']] as const) {
    await edit(page, await first())
    await addALine(page)
    await somebody(page, 'Bob')
    await press(page, 'Approve')
    await expect(dialog(page).getByRole('radio', { name: 'The same as the others see' })).toBeChecked()
    await expect(dialog(page)).toContainText('As “Everybody sees some” gives them: customer, amount and status.')
    await expect(dialog(page)).toContainText(/Also .*note.*, which that line does not show\./)
    if (every) await answer(page, 'Which fields?', 'Every field')
    else await expect(soFar(page)).toContainText('and only its')
    await looksRight(page)
    await look(page, every ? 'ask-every-field' : 'ask-fields')
    await dialog(page).getByRole('button', { name: 'Put the 2 lines in the rule' }).press('Enter')
    await expect(dialog(page)).toHaveCount(0)
    await saveAndPutInForce(page)
    expect(await sees()).toEqual([200, 'Of 40.00', note])
  }
  expect(await approve(bob, noted)).toBe(200)
  await leave()
})
