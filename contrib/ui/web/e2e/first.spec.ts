// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The first day with what `z0 init` makes, over http://localhost as docker compose serves it: TestTheFirstMinutesInABrowser of cmd/z0. The page is
// watched (page.ts), so a violation of the policy and an error of the console fail it.
import { DRAFTS, PASSWORD, asks, chooseFirst, comeIn, firstInvoice, firstSignIn, inviteByPage, mailed, main, menu, owner, smallOnes, toast, underToast } from './first'
import { call, expect, field, geometry, inLargeText, onPhone, send, test } from './page'
import { fill } from './people'

const trail = 'What happened'

test('the owner signs in by the code of the inbox, chooses who may use the invoices, approves one and invites somebody, who may not and is told whose step it is', async ({ page, browser, watch }) => {
  test.setTimeout(180_000)
  const pictures = process.env['Z0_IDENTITY_PICTURES']
  // the bare address leads to the sign-in, which says how a password is got: nobody makes an account here yet
  await page.goto('/')
  await expect(page).toHaveURL(/\/login\?return=%2Fapp$/)
  await expect(page.getByText('Here for the first time?')).toBeVisible()
  await expect(page.getByRole('link', { name: 'Create an account' })).toHaveCount(0)
  if (pictures !== undefined) await page.screenshot({ path: pictures + '/login.png' })
  await firstSignIn(page)
  // nothing of the shop is open: the menu says so, the page has the choice alone, and what the app is made of is there
  await expect(menu(page).getByRole('link', { name: 'Invoices not open yet' })).toBeVisible()
  await expect(main(page)).toContainText('Nobody may use them yet, not even you. Choose who may do what.')
  await expect(main(page).getByRole('link', { name: 'New invoice' })).toHaveCount(0)
  await expect(menu(page).getByRole('list', { name: 'People' }).getByRole('link')).toHaveText(['Users', 'Invitations', 'Who may join'])
  await chooseFirst(page)
  await expect(menu(page).getByRole('link', { name: 'Invoices', exact: true })).toBeVisible()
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
  expect(await mailed(page, bob, /^\S+ invites you to Shop\./)).toBe(`${owner} invites you to Shop.`)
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
  await expect(other.getByRole('note')).toHaveText(/^Not possible for you now“Approve”: Only an owner\.\s*$/)
  await expect(other.getByRole('button', { name: 'Approve' })).toHaveCount(0)
  await expect(other.getByText(trail)).toHaveCount(0)
  expect(await geometry(other)).toEqual([])
  await other.getByRole('link', { name: 'Edit' }).click()
  await expect(main(other)).toContainText('“Approve” changes it, which is not possible for you now: Only an owner.')
  await other.goto('/app/invoices')
  await expect(other.getByText('Bakery')).toBeVisible()
  await expect(other.getByText('Florist')).toHaveCount(0)
  const mine = (await call(other, 'GET', '/invoices')).body['items'] as { id: string }[]
  const refused = await call(other, 'POST', `/invoices/${mine[0]?.id ?? ''}/approve`, {}, 1)
  expect([refused.status, refused.body['row']]).toEqual([403, 'only-an-owner'])
  expect(asked.filter((path) => path.includes('audit')), 'the page of a helper asks for no trail').toEqual([])
  expect((await call(other, 'GET', '/audits')).status).toBe(403)

  // a rule that waits for a yes is said in the menu, in the list, at the rule and on its page; the question has its button in sight on a phone
  const { rule, version } = await smallOnes(page)
  await page.goto('/app/invoices')
  const system = menu(page).getByRole('button', { name: 'System 1 has a newer version that is not in force' })
  await system.click()
  await menu(page).getByRole('link', { name: 'Rules 1 has a newer version that is not in force' }).click()
  await expect(main(page).getByRole('list', { name: 'Waits to be put in force' }).getByRole('listitem')).toHaveText([/^Invoice/])
  await expect(main(page)).toContainText('You choose one of the ready-made rules, or an AI that is connected to this app writes one in your words.')
  await main(page).getByRole('link', { name: 'Invoices', exact: true }).click()
  await expect(main(page)).toContainText('The rule “Who may use invoices”')
  await expect(main(page).getByRole('note')).toContainText('Version 2 is newer, and not in force')
  // a new description of the rule is no word on the version, which waits on; the first is the one that was chosen
  await expect(main(page).getByRole('list', { name: 'Versions' }).getByRole('listitem').last()).toContainText('Each their own')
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

  await page.setViewportSize({ width: 1280, height: 720 })
  // the shop opens to customers by a choice on the screen, and one of them comes in by the code of her mail
  await menu(page).getByRole('list', { name: 'People' }).getByRole('link', { name: 'Who may join' }).click()
  await expect(main(page).getByRole('row', { name: /Shop/ })).toContainText('Invitation only')
  await main(page).getByRole('link', { name: 'New app' }).first().click()
  await expect(page.getByRole('radio', { name: 'Invitation only' })).toBeChecked()
  await expect(main(page)).toContainText('Open: everybody, with an address of mail that they can read.')
  await expect(field(page, 'Kind ceiling')).toBeHidden()
  await page.getByText('For whoever builds the app').click()
  await expect(field(page, 'Allowed scopes')).toHaveValue('openid')
  await field(page, 'Allowed scopes').fill('')
  await page.getByText('For whoever builds the app').click()
  await expect(field(page, 'Allowed scopes')).toHaveAttribute('aria-invalid', 'true') // it is judged when it is left, and the group does not close over what is wrong
  await expect(field(page, 'Allowed scopes')).toBeVisible()
  await fill([field(page, 'Name'), 'Phone'], [field(page, 'Addresses'), '["https://phone.example.test/back"]'])
  await send(page, 'Create')
  await expect(field(page, 'Allowed scopes')).toBeFocused()
  await field(page, 'Allowed scopes').fill('openid')
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: 'Phone' })).toBeVisible()
  // the owner makes the client of an AI (docs/mcp.md): its page shows the id, and the AI that asks by it is let in
  await menu(page).getByRole('link', { name: 'Who may join' }).click()
  await expect(main(page).getByRole('row', { name: /An AI on this device/ })).toHaveCount(0)
  await main(page).getByRole('link', { name: 'New app' }).first().click()
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 844 })
    if (width === 390) {
      for (const name of ['Browser app', 'Web server', 'Native app', 'An assistant']) {
        const type = main(page).getByRole('button', { name, exact: true })
        await type.press('Enter')
        await expect(type).toHaveAttribute('aria-pressed', 'true')
      }
    }
    await expect(page.getByRole('radio', { name: 'Closed' })).toBeChecked()
    if (width === 390) {
      await expect(field(page, 'Addresses')).toHaveValue('')
      // Measure the callback targets while they are actionable. Completed buttons do not receive pointer events.
      await page.setViewportSize({ width: 1280, height: 844 })
      await inLargeText(page)
      await expect.poll(() => geometry(page)).toEqual([])
      await page.evaluate(() => document.documentElement.style.removeProperty('font-size'))
      await page.setViewportSize({ width, height: 844 })
      await main(page).getByRole('button', { name: 'Add Claude Code' }).click()
      await main(page).getByRole('button', { name: 'Add Codex CLI' }).click()
    }
    await expect(main(page).getByRole('button', { name: 'OpenCode v2 callback added' })).toBeDisabled()
    await expect(field(page, 'Addresses')).toHaveValue(/localhost.*127\.0\.0\.1/)
    if (pictures !== undefined) {
      await expect(page.locator('[data-sonner-toast]').first()).toBeHidden()
      await page.setViewportSize({ width, height: 1600 })
      await main(page).locator('section').filter({ has: page.getByRole('button', { name: 'An assistant' }) }).first().screenshot({ path: pictures + '/client-' + String(width) + '.png' })
      await page.setViewportSize({ width, height: 844 })
    }
    const offline = page.getByRole('checkbox', { name: /Stay connected/ })
    await offline.press('Space')
    await expect(offline).toBeChecked()
    await offline.press('Space')
  }
  await fill([field(page, 'Name'), 'The AI of Lan'])
  await expect(main(page)).toContainText('when the access token expires')
  const findScope = main(page).getByRole('searchbox', { name: 'Find a scope or operation' })
  await findScope.fill('api_keys:')
  await expect(page.getByRole('checkbox', { name: /List API keys .*api_keys:list/i })).toBeVisible()
  await expect(page.getByRole('checkbox', { name: /Read API keys .*api_keys:read/i })).toBeVisible()
  await expect(page.getByRole('checkbox', { name: /Use .*Activate.* on API keys .*api_keys:activate/i })).toBeVisible()
  await findScope.fill('invoices:patch')
  await expect(page.getByRole('checkbox', { name: /Stay connected/ })).toHaveCount(0)
  await expect(page.getByRole('checkbox', { name: /Change invoices .*invoices:patch/i })).toBeVisible()
  await page.getByText('For whoever builds the app').click()
  await expect(field(page, 'Allowed scopes')).toHaveValue('openid')
  await field(page, 'Allowed scopes').fill(DRAFTS)
  await send(page, 'Create')
  await expect(page.getByRole('heading', { level: 1, name: 'The AI of Lan' })).toBeVisible()
  await expect(main(page).getByRole('heading', { name: /Integration details/ })).toBeVisible()
  const saved = await call(page, 'GET', new URL(page.url()).pathname.replace(/^\/app/, ''))
  expect(saved.body).toMatchObject({ redirect_uris: ['http://localhost/callback', 'http://127.0.0.1/callback'], token_endpoint_auth_method: 'none', pkce_required: true, trusted: false, kind_ceiling: 'agent', signup_mode: 'closed' })
  const id = (await main(page).getByRole('definition').filter({ hasText: /^[\w-]{32}$/ }).textContent()) ?? ''
  expect(id).toHaveLength(32)
  await page.goto(asks(id))
  await expect(page.getByRole('listitem')).toHaveCount(6)
  await expect(page.getByText('Another program on this device could pose as this one.')).toBeVisible()
  await page.goto('/app')
  // The settings screen uses the same local issuer and address as the client guide.
  await page.goto('/app/settings')
  await expect(main(page).getByRole('heading', { name: 'MCP server' })).toBeVisible()
  await expect(main(page)).toContainText('HTTP route mounted')
  await expect(main(page).getByRole('link', { name: 'Accept HTTP requests' })).toHaveAttribute('href', '#z0.mcp.http_enabled')
  await expect(main(page).getByRole('link', { name: 'Collect recent activity' })).toHaveAttribute('href', '#z0.mcp.log_enabled')
  const registration = main(page).getByRole('link', { name: 'Dynamic client registration (DCR)' })
  await expect(registration).toHaveAttribute('href', '#identity.registration.enabled')
  if (pictures !== undefined) await main(page).getByRole('heading', { name: 'MCP server' }).locator('xpath=ancestor::*[@data-slot="card"][1]').screenshot({ path: pictures + '/mcp.png' })
  await inLargeText(page)
  await expect.poll(() => geometry(page)).toEqual([])
  await page.evaluate(() => document.documentElement.style.removeProperty('font-size'))
  await registration.click()
  await expect(page.locator('[id="identity.registration.enabled"]')).toBeInViewport()
  // The same editor updates the switch. An authenticated request to the mounted
  // stateless endpoint sees 405 while accepting calls and 503 while paused.
  const login = await page.request.post('/auth/login', { data: { email: owner, password: PASSWORD } })
  expect(login.status()).toBe(200)
  const credentials = await login.json() as { access_token: string }
  const check = async () => (await page.request.get('/mcp', { headers: { Authorization: 'Bearer ' + credentials.access_token } })).status()
  expect(await check()).toBe(405)
  for (const value of [false, true]) {
    await main(page).getByRole('link', { name: 'Accept HTTP requests' }).click()
    await page.locator('[id="z0.mcp.http_enabled"]').getByRole('button', { name: /Change/ }).click()
    const edit = page.getByRole('dialog')
    await edit.getByRole('radio', { name: value ? 'Yes' : 'No', exact: true }).check({ timeout: 5000 })
    await edit.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(edit).toHaveCount(0)
    expect(await check()).toBe(value ? 405 : 503)
    await page.reload()
    await expect(main(page).getByRole('link', { name: 'Accept HTTP requests' }).locator('..')).toContainText(value ? 'Enabled' : 'Disabled')
  }
  const savedSettings = (await call(page, 'GET', '/settings')).body['items'] as { id: string; key: string; version: number }[]
  const savedSwitch = savedSettings.find((s) => s.key === 'z0.mcp.http_enabled')
  if (!savedSwitch) throw new Error('Missing saved MCP switch')
  const path = '/settings/' + savedSwitch.id
  const pause = { value: 'false' }
  expect((await call(page, 'PATCH', path, pause, savedSwitch.version - 1)).status).toBe(412)
  expect((await call(page, 'PATCH', path, { value: '"invalid"' }, savedSwitch.version)).status).toBe(422)
  expect([403, 404]).toContain((await call(other, 'PATCH', path, pause, savedSwitch.version)).status)
  expect(await check()).toBe(405)
  // The fixture has no grant to read activity, even for a settings editor.
  watch.forgive(/403/)
  await main(page).getByRole('button', { name: 'Check this instance' }).click()
  await expect(main(page)).toContainText('You do not have access to the activity report.')
  // while nobody can join nobody is invited, and the page says where that is chosen
  const joins = async (mode: 'Closed' | 'Open') => {
    await menu(page).getByRole('link', { name: 'Who may join' }).click()
    await main(page).getByRole('link', { name: 'Shop', exact: true }).click()
    await main(page).getByRole('link', { name: 'Edit' }).click()
    await expect(main(page)).toContainText('Not given: nobody new either.')
    await page.getByRole('radio', { name: mode }).check()
  }
  await joins('Closed')
  await send(page, 'Save')
  await expect(page).toHaveURL(/\/oauth_clients\/[0-9a-f-]{36}$/)
  await expect(main(page).getByText('Closed', { exact: true })).toBeVisible()
  watch.forgive(/422/)
  await page.goto('/app/invitations/new')
  await field(page, 'Email').fill(`hana.${owner}`)
  await send(page, 'Send the invitation')
  await expect(main(page)).toContainText('Nobody can join at the moment, not even by invitation: “Who may join” is closed. An owner chooses “Invitation only” there first. Nothing was sent.')
  await expect(page.getByText('is on its way')).toHaveCount(0)
  await field(page, 'Email').fill('')
  // the choice of a rule speaks of no list that is of the sign-in
  await page.goto('/app/decisions/new?resource=invoice')
  await main(page).getByRole('radio', { name: /^Owners only/ }).click()
  await main(page).getByRole('radio', { name: /^The owners, and the people in a list/ }).click()
  await expect(main(page)).toContainText('There is no list to choose here.')
  await expect(main(page)).not.toContainText('cannot be chosen')

  await joins('Open')
  await send(page, 'Save')
  await expect(main(page).getByText('Open', { exact: true })).toBeVisible()

  const mai = `mai.${owner}`
  const hers = await (await browser.newContext()).newPage()
  await hers.goto('/')
  await hers.getByRole('link', { name: 'Create an account' }).click()
  await fill([hers.getByLabel('Email'), mai], [hers.getByLabel('Password', { exact: true }), PASSWORD])
  await hers.getByRole('button', { name: 'Send the code' }).click()
  await fill([hers.getByLabel('Code from the mail'), await mailed(page, mai, /\b\d{8}\b/)])
  await hers.getByRole('button', { name: 'Continue' }).click()
  await expect(hers).toHaveURL(/\/app\/invoices$/)
  await expect(menu(hers).getByRole('link')).toHaveText(['Invoices'])
})
