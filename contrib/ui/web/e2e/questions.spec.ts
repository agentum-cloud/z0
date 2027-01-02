// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The owner begins with a ready-made rule and lets others do more by lines of her own, made in the table by the keyboard alone: who may approve, up to how much, who sees what, and what needs
// the yes of a second person. After each, those people ask the app, and may what the page said and nothing else (TestALineIsChangedInABrowser).
import type { Browser, Page } from '@playwright/test'
import { chooseFor, go, looksRight, main, putInForce, readIt, tick } from './choose'
import { type Json, OWNERS, activeOf, addALine, amount, as, asks, begin, box, choose, edit, is, line, lines, look, nameIt, nameOther, opened, people, pick, press, row, said, save, take, turn } from './lines'
import { call, expect, test } from './page'

test.describe.configure({ mode: 'serial' })
test.use({ actionTimeout: 10_000 })

/** One press makes the line by which the same people see the same records, and the line that is open stays so. */
const seeThese = (page: Page, which: string) => press(page, `Let them see these: ${which}`)
/** Another makes one of which the records are to be said, and nothing is saved before they are. */
async function seeAll(page: Page) {
  await press(page, 'Let them see other ones…')
  await expect(opened(page)).toContainText('It is still to be said which records it is about.')
  await expect(opened(page).getByRole('button', { name: 'All of them' })).toBeFocused()
  await expect(main(page).getByRole('button', { name: 'Save as a new version' })).toHaveAttribute('aria-disabled', 'true')
  await press(page, 'All of them')
  await expect(opened(page)).not.toContainText('still to be said')
}
const saveAndPutInForce = async (page: Page, isOwn = true) => {
  await save(page)
  await putInForce(page, isOwn)
}
/** Everybody of the shop, each with a page of their own. */
async function everybody(page: Page, browser: Browser) {
  const [bob, cara, dave] = [await as(browser, 'bob'), await as(browser, 'cara'), await as(browser, 'dave')]
  /** (what somebody may not even see is not there for them) */
  const status = async (who: Page, method: string, path: string, data?: object, version?: number) => { const code = (await call(who, method, path, data, version)).status; return [403, 404].includes(code) ? 'no' : code }
  const invoice = async (who: Page, much: string, more: object = {}) => (await call(who, 'POST', '/invoices', { customer: `Of ${much}`, amount: much, issued: '2026-12-01', ...more })).body as { id: string }
  const approve = (who: Page, { id }: { id: string }, version = 1) => status(who, 'POST', `/invoices/${id}/approve`, {}, version)
  return { lan: page, bob, cara, dave, status, invoice, approve, leave: async () => { for (const one of [bob, cara, dave]) await one.context().close() } }
}

for (const [where, size] of [['a desk', { width: 1280, height: 800 }], ['200 % zoom', { width: 640, height: 400 }]] as const) {
  test(`from “Each their own”, by lines of her own at ${where}: Bob approves up to 100 and then 200, Dave sees all, nobody sees the notes, and above 500 somebody else says yes`, async ({ page, browser, watch }) => {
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

    // Bob approves invoices of up to 100, and sees them
    await edit(page, rule)
    await addALine(page)
    await looksRight(page)
    await look(page, 'line-new')
    await pick(page, 'Bob')
    await press(page, 'Approve')
    await amount(page, 'Amount', '100')
    await nameIt(page, 'Bob: approve up to 100')
    await expect(said(page, 'Bob: approve up to 100')).toContainText(/Bob.*In person alone.*Allowed.*Approve.*Not their own.*Amount ≤ 100/)
    await looksRight(page)
    await look(page, 'line-bob')
    await seeThese(page, 'Amount ≤ 100')
    await expect(line(page, 'Bob: approve up to 100')).toBeVisible()
    await nameOther(page, 'Bob sees up to 100')
    await expect(said(page, 'Bob sees up to 100')).toContainText(/Bob.*In person alone.*Allowed.*See.*Amount ≤ 100/)
    await expect(line(page, 'Bob: approve up to 100')).toBeVisible()
    await looksRight(page)
    await look(page, 'line-sees')
    await expect(line(page, 'Bob: approve up to 100')).not.toContainText('has to see')
    await nameIt(page, 'Bob approves')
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
    await line(page, 'Bob approves').getByRole('textbox', { name: 'The value' }).fill('200')
    await expect(line(page, 'Bob approves')).toContainText('“Bob sees up to 100” lets them see the records of this line, and still says what this line said before.')
    await looksRight(page)
    await look(page, 'line-left')
    await line(page, 'Bob approves').getByRole('button', { name: 'Change that one too' }).press('Enter')
    await expect(said(page, 'Bob sees up to 100')).toContainText('Amount ≤ 200') // (a name is whose wrote it, and the page changes none)
    await expect(line(page, 'Bob approves')).not.toContainText('still says')
    await expect(line(page, 'Bob approves')).not.toContainText('has to see')
    await saveAndPutInForce(page)
    expect([await approve(bob, middle), await approve(bob, large), await approve(bob, bobs)]).toEqual([200, 'no', 'no'])

    // Dave sees every invoice, and changes none that is not his
    await edit(page, rule)
    await addALine(page)
    await pick(page, 'Dave')
    await press(page, 'See')
    await nameIt(page, 'Dave sees all')
    // and nobody of them sees the notes
    for (const name of ['Your own', 'Dave sees all', 'Bob sees up to 100']) {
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
    await press(page, 'Everybody')
    await press(page, 'Needs a yes')
    await press(page, 'Approve')
    await amount(page, 'Amount', '500')
    await expect(main(page).getByRole('button', { name: 'Save as a new version' })).toHaveAttribute('aria-disabled', 'true') // (whoever is refused reads its name, and it has none yet)
    await nameIt(page, 'Above 500 somebody else says yes')
    await expect(said(page, 'Above 500 somebody else says yes')).toContainText(/Everybody.*Needs a yes.*1 yes.*Approve.*Amount > 500/)
    await expect(said(page, 'Above 500 somebody else says yes')).not.toContainText('In person') // (a refusal is not narrower for what its step brought)
    const needs = line(page, 'Above 500 somebody else says yes')
    await expect(needs).toContainText('Everybody, an owner too.')
    await expect(needs).toContainText('Owners may ask for this yes and give it. Is it somebody else too?')
    await looksRight(page)
    await look(page, 'line-yes')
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

  // what Bob is held back from, and by one press more the line by which he does it with a yes, each called after what it says
  await edit(page, rule)
  await addALine(page)
  await pick(page, 'Bob')
  await press(page, 'Needs a yes')
  await press(page, 'Approve')
  await amount(page, 'Amount', '500')
  const waits = 'Bob: above 500 somebody else says yes'
  await nameIt(page, waits)
  await expect(line(page, waits)).toContainText('A no does not hold it back: what counts is the number of yeses.')
  await expect(line(page, waits)).toContainText('lets them approve what this one is about.')
  await press(page, 'Let them: Approve, with a yes')
  await nameIt(page, 'Bob: approve above 500')
  await expect(said(page, 'Bob: approve above 500')).toContainText(/Bob.*In person alone.*Allowed.*Approve.*Amount > 500.*Not their own/)
  await seeThese(page, 'Amount > 500')
  await nameOther(page, 'Bob sees above 500')
  await expect(said(page, 'Bob sees above 500')).toBeVisible()
  await expect(await choose(page, waits)).not.toContainText('lets them approve')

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
  await seeAll(page)
  await nameIt(page, 'Cara sees')
  await expect(said(page, 'Cara sees')).toContainText(/Cara.*In person alone.*Allowed.*See.*Always/)
  await looksRight(page)
  await look(page, 'line-cara')
  // (whom she chose stays chosen while another line is open)
  await choose(page, waits)
  for (const [group, name] of [['Who may ask for it too', 'Bob'], ['Who may say yes too', 'Cara']] as const) await expect(yes.getByRole('group', { name: group }).getByRole('combobox', { name: group })).toContainText(name)
  await expect(yes).not.toContainText('has to see the invoice')
  const before = (await call(page, 'GET', '/decision_versions?limit=200')).body['items'] as Json[]
  // one press makes the lines of both rules ready, and each page says what still waits and leads to it
  await yes.getByRole('button', { name: 'Read it in the rule “Approvals”' }).press('Enter')
  await expect(main(page)).toContainText('2 lines were made ready here. Read them, save them and put them in force: until then they do nothing.')
  await expect(opened(page)).toHaveAttribute('aria-label', /^Line \d$/)
  await nameIt(page, 'Bob asks for a yes')
  await expect(said(page, 'Bob asks for a yes')).toContainText(/Bob.*Operation: “approve invoice”/)
  await expect(main(page).getByRole('note').filter({ hasText: 'Changed in this tab and not saved yet:' }).getByRole('link')).toHaveText(['“Invoices”', '“Saying yes”'])
  await looksRight(page)
  await look(page, 'yes-asks')
  expect((await call(page, 'GET', '/decision_versions?limit=200')).body['items']).toHaveLength(before.length) // (nothing was saved for her)
  await saveAndPutInForce(page, false)
  await main(page).getByRole('link', { name: '“Saying yes”' }).press('Enter')
  await expect(lines(page)).toContainText('Cara')
  await expect(lines(page)).toContainText('Bob')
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
  await main(bob).getByRole('button', { name: 'Ask for approval…' }).press('Enter')
  const why = bob.getByRole('dialog', { name: 'Ask for approval' })
  await why.getByRole('textbox', { name: 'Why you ask' }).fill('Early, to keep the price')
  await looksRight(bob)
  await look(bob, 'ask-why')
  await expect(why.getByRole('button', { name: 'Ask for approval' })).toHaveAttribute('aria-disabled', 'false')
  await why.getByRole('button', { name: 'Ask for approval' }).press('Enter')
  await expect(main(bob)).toContainText('It waits for approval, until')
  const [{ id: request = '' } = {}] = (await call(bob, 'GET', '/approval_requests')).body['items'] as { id?: string }[]
  expect([(await says(bob, request)).status, await cites(bob, `/invoices/${large.id}/approve`, request)]).toEqual([403, 403])
  await go(cara, 'cara', '/approval_requests')
  await main(cara).getByRole('list', { name: 'Waiting for you' }).getByRole('link').first().press('Enter')
  await expect(main(cara)).toContainText('700')
  await expect(main(cara)).toContainText('Why it is asked · Bob“Early, to keep the price”')
  // a no begins with nothing that somebody else wrote, and with what was typed for the yes
  const isNo = async (typed: string) => {
    await main(cara).getByRole('button', { name: 'Reject…' }).press('Enter')
    await expect(cara.getByRole('dialog').getByRole('textbox', { name: /^Reason/ })).toHaveValue(typed)
    await cara.keyboard.press('Escape')
    await expect(cara.getByRole('dialog')).toHaveCount(0)
  }
  await isNo('')
  await main(cara).getByRole('textbox', { name: 'Why, if you want to say it with your yes' }).fill('As we agreed')
  await isNo('As we agreed')
  await looksRight(cara)
  await look(cara, 'yes-cara')
  await main(cara).getByRole('button', { name: 'Approve', exact: true }).press('Enter')
  await expect(main(cara)).toContainText('You approved it.')
  await expect(main(cara)).toContainText('“As we agreed”')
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
  await press(page, 'Everybody')
  await press(page, 'Needs a yes')
  await press(page, 'Approve')
  const alone = opened(page).getByRole('radio', { name: 'Of the people in a list alone' })
  await alone.focus()
  await page.keyboard.press('Space')
  await expect(opened(page)).toContainText('No list is chosen yet, and until then nothing can be saved.')
  await expect(main(page).getByRole('button', { name: 'Save as a new version' })).toHaveAttribute('aria-disabled', 'true')
  await opened(page).getByRole('combobox', { name: 'The list' }).selectOption({ label: 'Members' })
  await opened(page).getByRole('combobox', { name: 'Who of them' }).selectOption({ label: 'Position: Manager' })
  await expect(opened(page)).toContainText(/votes < 1.*Works out.*Count.*By author: no.*Kind of maker: a person/)
  await looksRight(page)
  await look(page, 'line-list')
  await nameIt(page, 'A manager says yes')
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
  await press(page, 'Everybody')
  await press(page, 'Needs a yes')
  await press(page, 'Approve')
  await nameIt(page, 'Somebody else says yes')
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

test('whoever made an invoice has it approved by somebody else: the line that one press makes is for the same people and the same records, and opens nothing more', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const rule = await begin(page, 'invoice', [{ key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }, { key: 'own', title: 'Their own', when: { all: [{ field: '$request.action', in: ['get', 'list', 'create'] }, { field: 'created_by', eq: { ref: '$actor.id' } }] }, then: { effect: 'allow' } }])
  const { lan, bob, cara, dave, invoice, status, leave } = await everybody(page, browser)
  await edit(page, rule)
  await addALine(page)
  await pick(page, 'Bob')
  await press(page, 'Needs a yes')
  await press(page, 'Approve')
  await press(page, 'Their own')
  const waits = 'Bob: somebody else says yes to approve, if they wrote it'
  await nameIt(page, waits)
  await expect(line(page, waits)).toContainText('lets them approve what this one is about.')
  await looksRight(page)
  await look(page, 'line-maker')
  // what is his own he then does with a yes, and "not their own" is not brought to that
  await press(page, 'Let them: Approve, with a yes')
  await expect(opened(page)).toContainText('Their own')
  await expect(opened(page)).not.toContainText('Not their own:')
  await saveAndPutInForce(page)
  const [bobs, caras] = [await invoice(bob, '20.00'), await invoice(cara, '30.00')]
  const request = String((await call(lan, 'POST', '/approval_requests', { operation: 'approve_invoice', record_id: bobs.id, input: {}, expires_at: new Date(Date.now() + 3600_000).toISOString() })).status)
  expect(request).toBe('201')
  expect([await status(dave, 'GET', `/invoices/${caras.id}`), await status(bob, 'GET', `/invoices/${caras.id}`), await status(bob, 'GET', `/invoices/${bobs.id}`)]).toEqual(['no', 'no', 200])
  await leave()
})

test('whoever sees first and approves then is told that it has no limit, and one press parts the two: they approve what others wrote, and see all of them', async ({ page, browser, watch }) => {
  test.setTimeout(120_000)
  watch.forgive(/40[0349]|422/)
  await page.setViewportSize({ width: 1280, height: 800 })
  const rule = await begin(page, 'invoice', [OWNERS, row('makes', 'Makes', 'allow', [asks('create')])])
  const { bob, cara, invoice, approve, status, leave } = await everybody(page, browser)
  await edit(page, rule)
  await addALine(page)
  await pick(page, 'Bob')
  await press(page, 'See')
  await press(page, 'Approve')
  await amount(page, 'Amount', '100')
  await expect(opened(page).getByRole('note')).toContainText('Whoever may change the invoice and then Approve it has no limit.')
  await looksRight(page)
  await look(page, 'line-parts')
  await press(page, 'Give See a line of its own, and make this one “Not their own”')
  await nameIt(page, 'Bob: approve up to 100')
  await nameOther(page, 'Bob sees up to 100')
  await expect(said(page, 'Bob: approve up to 100')).toContainText(/Bob.*In person alone.*Approve.*Amount ≤ 100.*Not their own/)
  await expect(said(page, 'Bob sees up to 100')).toContainText(/Bob.*In person alone.*See.*Amount ≤ 100/)
  await expect(opened(page).getByRole('note')).toHaveCount(0)
  await saveAndPutInForce(page)
  const [bobs, caras, large] = [await invoice(bob, '20.00'), await invoice(cara, '30.00'), await invoice(cara, '300.00')]
  expect([await status(bob, 'GET', `/invoices/${bobs.id}`), await status(bob, 'GET', `/invoices/${caras.id}`), await status(bob, 'GET', `/invoices/${large.id}`)]).toEqual([200, 200, 'no'])
  expect([await approve(bob, bobs), await approve(bob, caras), await approve(bob, large)]).toEqual(['no', 200, 'no'])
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
  await line(page, 'Owners').getByRole('button', { name: 'Advanced…' }).press('Enter')
  await box(page).getByRole('button', { name: /^Whether they have signed in/ }).press('Enter')
  await expect(box(page)).toContainText('Signed in: yes')

  await edit(page, rule)
  await addALine(page)
  await press(page, 'Everybody')
  await press(page, 'Needs a yes')
  await press(page, 'Approve')
  await nameIt(page, 'Somebody else says yes: approve')
  const waits = line(page, 'Somebody else says yes: approve')
  await waits.getByRole('group', { name: 'Who may ask for it too' }).getByRole('combobox', { name: 'Who may ask for it too' }).press('ArrowDown')
  await take(page, 'Bob')
  await waits.getByRole('button', { name: 'Read it in the rule “Approvals”' }).press('Enter')
  await expect(page.getByText('A line was made ready here, beside what you had changed in this rule before.')).toBeAttached()
  await expect(box(page)).toContainText('Signed in: yes')
  await box(page).getByRole('button', { name: 'Put it in the line' }).press('Enter')
  await expect(box(page)).toHaveCount(0)
  await expect(lines(page)).toContainText(/Bob.*Operation: “approve invoice”/)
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
    await expect(main(page).getByRole('heading', { level: 1 })).toContainText('Approvals')
    await expect(lines(page)).toContainText('Dave')
  }
  await again('Who may ask for it too', 'Dave')
  await expect(lines(page)).toContainText(/Dave.*Operation: “approve invoice”/)
  await expect(lines(page)).not.toContainText('Bob')
  await again('Who may say yes too', 'Cara')
  await expect(page.getByText('2 lines were made ready here, beside what you had changed')).toBeAttached()
  await expect(lines(page)).toContainText(/Dave.*Operation: “approve invoice”/)
  const toTheOther = async () => {
    await main(page).getByRole('link', { name: '“Saying yes”' }).press('Enter')
    const leaves = page.getByRole('alertdialog').getByRole('button', { name: 'Leave', exact: true }) // (what is changed here is kept)
    await expect(leaves).toHaveAttribute('aria-disabled', 'false')
    await leaves.press('Enter')
  }
  await toTheOther()
  await expect(main(page)).toContainText('2 lines were made ready here. Read them')
  await expect(lines(page)).toContainText('Dave')
  await expect(lines(page)).not.toContainText('Bob')
  // one that she changed since is hers, and stays
  const hers = lines(page).locator('tr', { has: page.locator('[data-line]') }).filter({ hasText: 'Cara' }).filter({ hasText: 'Delete' })
  if ((await hers.locator('[data-line]').getAttribute('aria-expanded')) !== 'true') await hers.locator('[data-line]').press('Enter')
  await turn(page, 'What', 'Delete', false)
  await again('Who may say yes too', 'Bob')
  await toTheOther()
  await expect(lines(page)).toContainText('Bob')
  await expect(lines(page)).toContainText('Cara')
})

test('beside a line whose yes stands in a group with an amount, the line that one press makes lets him do nothing without one', async ({ page, browser, watch }) => {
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
  await expect(said(page, 'Bob has to ask')).toContainText(/Bob.*Needs a yes.*Approve.*Amount > 500/)
  // the line that lets him is of what is held back, and of nothing below it
  await press(page, 'Let them: Approve, with a yes')
  await nameIt(page, 'Bob: approve above 500')
  await seeThese(page, 'Amount > 500')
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
    await pick(page, 'Bob')
    await press(page, 'Approve')
    await nameIt(page, 'Bob: approve')
    await expect(said(page, 'Bob: approve')).toContainText('Only the fields Customer, Amount and Status')
    await addALine(page)
    await pick(page, 'Bob')
    await press(page, 'See')
    await nameIt(page, 'Bob sees')
    await expect(said(page, 'Bob sees')).toContainText('Only the fields Customer, Amount and Status')
    if (every) await press(page, 'Every field')
    await looksRight(page)
    await look(page, every ? 'line-every-field' : 'line-fields')
    await saveAndPutInForce(page)
    expect(await sees()).toEqual([200, 'Of 40.00', note])
  }
  expect(await approve(bob, noted)).toBe(200)
  await leave()
})
