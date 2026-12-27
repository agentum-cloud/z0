// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The first day with what `z0 init` makes, over http://localhost as docker compose serves it: TestTheFirstMinutesInABrowser of cmd/z0. The page is
// watched (page.ts), so a violation of the policy and an error of the console fail it.
import { comeIn, firstInvoice, firstSignIn, inviteByPage, main, menu, owner, smallOnes, toast, underToast } from './first'
import { call, expect, field, geometry, onPhone, send, test } from './page'
import { fill } from './people'

const trail = 'What happened'

test('the owner signs in by the code of the inbox, approves an invoice and invites somebody, who may not and is told whose step it is', async ({ page, browser, watch }) => {
  test.setTimeout(180_000)
  await firstSignIn(page)
  await firstInvoice(page, 'Florist')
  await expect(main(page)).toContainText('1,250.50') // as it was typed
  await expect(page.getByRole('navigation', { name: 'Where you are' })).toHaveText('InvoicesFlorist')
  await page.getByRole('button', { name: 'Approve' }).click()
  await expect(main(page).getByText('Approved', { exact: false }).first()).toBeVisible()
  // who did what, for whoever may read it; and nothing is offered that the rules would refuse
  const happened = main(page).getByRole('list', { name: trail }).getByRole('listitem')
  await expect(happened).toHaveText([/^Approve · You, .*Status: New → Approved$/, /^Created · You, /])
  await expect(main(page).getByRole('link', { name: 'Edit' })).toHaveCount(0)
  await expect(main(page).getByRole('button', { name: /Delete|More actions/ })).toHaveCount(0)
  await expect(main(page).getByRole('term').filter({ hasText: /^(Id|Version)$/ })).toHaveCount(0)
  await main(page).getByRole('button', { name: 'About this record' }).press('Enter')
  await expect(main(page).getByRole('term').filter({ hasText: /^Version$/ })).toBeVisible()

  const bob = `bob.${owner}`
  await menu(page).getByRole('list', { name: 'People' }).getByRole('link', { name: 'Invitations' }).click()
  await expect(main(page)).toContainText('Records show up here once they are made.')
  const link = await inviteByPage(page, bob)
  // an action that takes something away asks first, and is no dark button; the page of the users says who is still to come
  await expect(page.getByRole('button', { name: 'Revoke…' })).toHaveAttribute('data-variant', 'outline')
  await menu(page).getByRole('list', { name: 'People' }).getByRole('link', { name: 'Users' }).click()
  await expect(main(page).getByRole('link', { name: owner })).toBeVisible()
  await expect(main(page)).toContainText(`Invited, and not in yet: ${bob}.`)

  const other = await (await browser.newContext({ viewport: { width: 390, height: 844 }, locale: 'en-GB', reducedMotion: 'reduce' })).newPage()
  const asked: string[] = []
  other.on('request', (request) => asked.push(new URL(request.url()).pathname))
  await comeIn(other, link, bob)
  await firstInvoice(other, 'Bakery', '80.00')
  // at 390 the message has a place of its own, over nothing, and what is opened is over it
  await expect(toast(other)).toContainText('Bakery is created')
  expect(await underToast(other)).toEqual([])
  await other.getByRole('button', { name: 'Open or close the menu' }).click()
  await expect(menu(other)).toBeVisible()
  expect(await underToast(other)).toEqual([])
  await expect(menu(other).getByRole('link')).toHaveText(['Invoices'])
  await expect(menu(other).getByRole('button', { name: /^System/ })).toHaveCount(0)
  await other.getByRole('button', { name: 'Search' }).click()
  await other.getByRole('combobox').fill('bakery')
  await expect(other.getByRole('dialog').getByText(/^No page is called so\. This finds pages, and no records/).first()).toBeVisible()
  await other.keyboard.press('Escape')
  await expect(other.getByRole('dialog', { name: 'Go to a page' })).toHaveCount(0)
  if (await menu(other).isVisible()) await other.getByRole('button', { name: 'Close the menu' }).click()
  await expect(other.getByRole('note')).toHaveText(/^Not possible for you now“Approve”: Only an owner approves\.\s*$/)
  await expect(other.getByRole('button', { name: 'Approve' })).toHaveCount(0)
  await expect(other.getByText(trail)).toHaveCount(0)
  expect(await geometry(other)).toEqual([])
  await other.getByRole('link', { name: 'Edit' }).click()
  await expect(main(other)).toContainText('“Approve” changes it, which is not possible for you now: Only an owner approves.')
  await other.goto('/app/invoices')
  await expect(other.getByText('Bakery')).toBeVisible()
  await expect(other.getByText('Florist')).toHaveCount(0)
  const mine = (await call(other, 'GET', '/invoices')).body['items'] as { id: string }[]
  const refused = await call(other, 'POST', `/invoices/${mine[0]?.id ?? ''}/approve`, {}, 1)
  expect([refused.status, refused.body['row']]).toEqual([403, 'only-an-owner-approves'])
  expect(asked.filter((path) => path.includes('audit')), 'the page of a helper asks for no trail').toEqual([])
  expect((await call(other, 'GET', '/audits')).status).toBe(403)

  // a rule that waits for a yes is said in the menu, in the list, at the rule and on its page; the question has its button in sight on a phone
  const { rule, version } = await smallOnes(page)
  await page.goto('/app/invoices')
  const system = menu(page).getByRole('button', { name: 'System 1 has a newer version that is not in force' })
  await system.click()
  await menu(page).getByRole('link', { name: 'Rules 1 has a newer version that is not in force' }).click()
  await expect(main(page).getByRole('list', { name: 'Who may do what' }).getByRole('listitem').filter({ hasText: 'A newer version is not in force' })).toHaveText([/^Invoice/])
  await expect(main(page)).toContainText('No page of the app writes a rule.')
  await main(page).getByRole('link', { name: 'Invoice', exact: true }).click()
  await expect(main(page).getByRole('note')).toContainText('Version 2 is newer, and not in force')
  // a new description of the rule is no word on the version, which waits on; the first is the app's own, in words
  await expect(main(page).getByRole('list', { name: 'Versions' }).getByRole('listitem').last()).toContainText('The first rules, put in force when the app was installed.')
  await main(page).getByRole('link', { name: 'Name and description' }).click()
  await field(page, 'Description').fill('Who may do what with an invoice of the shop')
  await send(page, 'Save')
  await expect(main(page)).toContainText('Who may do what with an invoice of the shop')
  await expect(main(page).getByRole('note')).toContainText('Version 2 is newer, and not in force')
  await main(page).getByRole('note').getByRole('link').click()
  await expect(page).toHaveURL(new RegExp(`/decision_versions/${version}$`))
  await expect(main(page)).toContainText('Written by you, through a program, ')
  await expect(main(page)).toContainText('Not in force')
  await onPhone(page)
  await main(page).getByRole('button', { name: 'Put in force…' }).click()
  const yes = page.getByRole('alertdialog').getByRole('button', { name: 'Put in force' })
  await expect(yes).toBeInViewport({ ratio: 1 })
  await expect(yes).toHaveAttribute('aria-disabled', 'false')
  await yes.click()
  await expect(main(page)).toContainText('This version is in force.')
  expect(await underToast(page)).toEqual([])
  expect((await call(page, 'GET', `/decisions/${rule}`)).body['active_version_id']).toBe(version)
  await other.goto(`/app/invoices/${mine[0]?.id ?? ''}`)
  await expect(other.getByRole('note')).toHaveCount(0)
  await send(other, 'Approve')
  await expect(toast(other)).toContainText('Done: Approve Bakery')
  await expect(field(other, 'Status')).toHaveCount(0)

  // on a list, which has no bar at its foot, a message that stays has a band of its own
  await other.goto('/app/invoices/new')
  await fill([field(other, 'Customer'), 'Mistake'], [field(other, 'Amount'), '5'])
  await field(other, 'Date').fill('2026-01-16')
  await send(other, 'Create')
  await expect(other.getByRole('heading', { level: 1, name: 'Mistake' })).toBeVisible()
  await other.goto('/app/invoices')
  await other.getByRole('button', { name: 'Actions: Mistake' }).click()
  await other.getByRole('menuitem', { name: 'Delete…' }).click()
  const gone = other.getByRole('alertdialog').getByRole('button', { name: 'Delete Mistake' })
  await expect(gone).toHaveAttribute('aria-disabled', 'false')
  await gone.click()
  await expect(toast(other)).toContainText('Mistake is deleted')
  expect(await underToast(other)).toEqual([])
  await expect(toast(other).getByRole('button', { name: 'Restore' })).toBeInViewport({ ratio: 1 })
  watch.forgive(/403/)
})
