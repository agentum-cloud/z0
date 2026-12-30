// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The records of the system that a person acts on, in examples/identity: an account, a session, an API key and a stopped run of a flow. Whatever is
// offered there works, what cannot be taken back is asked first, and what belongs to a page of the sign-in is not offered.
import { randomUUID } from 'node:crypto'
import { AxeBuilder } from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { call, expect, field, geometry, inLargeText, pressEveryControl, send, test } from './page'
import { PASSWORD, RECORDS, ask, code, secondFactor, signOut, keyOf, person, showAccount, showStoppedRun, signIn } from './people'

const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name })
const toast = (page: Page, text: string) => page.getByRole('listitem').filter({ hasText: text })
/** The buttons of the actions of the record on screen, the one of the others (three points) as the last. */
const actions = (page: Page) => page.locator('main [data-over]').getByRole('button')
const row = (page: Page, name: string) => page.getByRole('main').getByRole('term').filter({ hasText: name })

/** What the page asks the service to change: the path after the record, and whether it went with a key. */
function writes(page: Page): string[] {
  const sent: string[] = []
  page.on('request', (r) => {
    if (r.url().includes('/app/api/') && r.method() !== 'GET') sent.push(`${new URL(r.url()).pathname.replace(/^.*[0-9a-f-]{36}/, '')} ${r.headers()['idempotency-key'] === undefined ? 'no key' : 'key'}`)
  })
  return sent
}

test('an account is disabled, enabled and signed out everywhere, and its second factor is reset, each by a yes and by nothing typed', async ({ page }) => {
  const who = await showAccount(page)
  const sent = writes(page)
  await expect(row(page, 'Email').filter({ hasNotText: 'verified' })).toHaveCount(1) // the address, once
  await expect(button(page, 'Enable')).toHaveCount(0) // nothing to enable yet
  for (const [action, what] of [
    ['Disable', 'They are signed out everywhere and cannot sign in until their account is enabled again.'],
    ['End sessions', 'They are signed out everywhere, and can sign in again at once.'],
    ['Reset factors', 'Their second factor is removed'],
  ] as const) {
    const question = await ask(page, action)
    await expect(question).toContainText(`${action} ${who.email}?`)
    await expect(question).toContainText(what)
    await expect(question.getByRole('textbox')).toHaveCount(0)
    await expect(question.getByRole('button')).toHaveText(['Cancel', new RegExp(`^${action} `)])
    await question.getByRole('button').nth(1).click()
    await expect(toast(page, `Done: ${action} ${who.email}`)).toBeVisible()
    await expect(page.getByRole('heading', { level: 1, name: who.email })).toBeVisible() // the record is still here, though one of them answers with nothing
  }
  await expect(row(page, 'Disabled at')).toBeVisible()
  await button(page, 'Enable').click()
  await expect(toast(page, `Done: Enable ${who.email}`)).toBeVisible()
  await expect(row(page, 'Disabled at')).toHaveCount(0)
  await expect(button(page, 'Enable')).toHaveCount(0)
  expect(sent).toEqual(['/disable key', '/end_sessions key', '/reset_factors no key', '/enable key'])
})

test('after an answer that was lost, an action that takes no key is said to be unknown for good, and is not sent again', async ({ page, watch }) => {
  watch.forgive(/failed|could not|cannot|blocked|error|lost|network/i)
  const who = await showAccount(page)
  const sent = writes(page)
  await page.route('**/reset_factors', async (route) => {
    await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
    await route.abort('connectionreset') // it was done, and the page does not see it
  })
  await (await ask(page, 'Reset factors')).getByRole('button').nth(1).click()
  const question = page.getByRole('alertdialog').filter({ hasText: 'We do not know whether it was done' })
  await expect(question).toContainText('Look at it before you ask for it again: it may be done twice.')
  await expect(question).not.toContainText('once at most')
  await expect(question.getByRole('term')).toHaveText(['Factors reset at'])
  await expect(question.getByRole('button')).toHaveText(['Close'])
  await question.getByRole('button').click()
  await expect(page.getByRole('heading', { level: 1, name: who.email })).toBeVisible()
  await expect(row(page, 'Factors reset at')).toBeVisible()
  expect(sent).toEqual(['/reset_factors no key'])
})

for (const whose of ['colleague', 'own'] as const) {
  test(`no step of the sign-in is offered on an account: ${whose}`, async ({ page }) => {
    await showAccount(page, whose)
    await expect(actions(page)).toHaveText(['Disable…', 'End sessions…', ''])
    await button(page, 'More actions').click()
    await expect(page.getByRole('menuitem')).toHaveText(['Reset factors…'])
  })
}

test('a stopped run whose steps a person may not see says why, has “Try again”, and offers neither to undo nor to end what it cannot name', async ({ page, watch }) => {
  watch.forgive(/403/) // (the steps and the waits are asked for, and refused)
  await showStoppedRun(page)
  const [main, sent] = [page.getByRole('main'), writes(page)]
  await expect(main).toContainText('The rules did not allow “Expire”. Nothing was done.')
  await expect(main).toContainText('the page cannot say what would be undone, and does not offer it')
  await expect(main).toContainText('the page cannot say what would stay done, and does not offer to end it')
  await expect(actions(page)).toHaveText(['Try again'])
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: 800 })
    await expect(actions(page)).toHaveText(['Try again'])
    await expect.poll(() => geometry(page), { message: `in ${String(width)}px` }).toEqual([]) // (once the page has taken the new width)
  }
  await button(page, 'Try again').click()
  await expect(toast(page, 'It is tried again')).toBeVisible()
  expect(sent).toEqual(['/retry key'])
})

for (const screen of RECORDS) {
  test(`no control is dead on ${screen.name}`, async ({ page, watch }) => {
    test.setTimeout(240_000)
    await pressEveryControl(page, watch, screen)
  })
  if (screen.show === showStoppedRun) continue // (its other acts are of what it did, which these people may not read: it has no menu)
  test(`no entry is dead in the menu of ${screen.name}`, async ({ page, watch }) => {
    test.setTimeout(240_000)
    await pressEveryControl(page, watch, {
      name: screen.name,
      show: async (on, watched) => {
        await screen.show(on, watched)
        await button(on, 'More actions').click()
        await expect(on.getByRole('menu')).toBeVisible()
      },
    })
  })
}

for (const width of [390, 1280]) {
  test(`a key is made through the API and revoked from its page at ${String(width)}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const who = await person(page)
    await signIn(page, who, '/app/api_keys')
    const sent = writes(page)
    const main = page.getByRole('main')
    for (const path of ['/app/api_keys', '/app/api_keys/new']) {
      if (path.endsWith('/new')) await page.goto(path)
      const start = main.getByRole('button', { name: 'Create API key', exact: true })
      await expect(start).toBeVisible()
      await start.press('Enter')
      const creation = page.getByRole('dialog')
      await expect(creation.getByLabel('Key name')).toBeVisible()
      await creation.getByRole('button', { name: 'Cancel' }).click()
      await expect(main.getByRole('link', { name: /^New / })).toHaveCount(0)
      if (path.endsWith('/new')) await expect(main.getByRole('textbox')).toHaveCount(0)
    }
    expect(sent).toEqual([])
    const path = `/api_keys/${await keyOf(page, who)}`
    await page.goto(`/app${path}`)
    await expect(main.locator('dd').getByText('Active')).toBeVisible()
    await button(page, 'More actions').press('Enter')
    await page.getByRole('menuitem', { name: 'Delete…' }).press('Enter')
    const dialog = page.getByRole('alertdialog')
    await expect(dialog).toContainText('Anyone using this key will lose access through it on their next request. You cannot restore it.')
    await expect(dialog).not.toContainText('“Restore”')
    await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused()
    await expect(dialog.locator('[aria-disabled="true"]')).toHaveCount(0)
    await page.keyboard.press('Tab')
    await expect(dialog.getByRole('button', { name: /^Delete / })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(main.getByText('Revoked. This key can no longer be used.')).toBeVisible()
    await expect(main.getByText('Active', { exact: true })).toHaveCount(0)
    await expect(button(page, 'Restore')).toHaveCount(0)
    await expect.poll(() => geometry(page)).toEqual([])

    // The same record shape when deletion came before activation. No key is issued for this case.
    await page.route(`**/app/api${path}`, async (route) => {
      const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
      const doc = await response.json() as Record<string, unknown>
      await route.fulfill({ response, json: { ...doc, status: 'pending' } })
    })
    await page.reload()
    await expect(main.getByText('This key was never usable.')).toBeVisible()
    await expect(main.getByText('Pending', { exact: true })).toHaveCount(0)
    await expect.poll(() => geometry(page)).toEqual([])
  })
}

// Type before clicking the button replacing Review. A programmatic fill does
// not send the keydown that separates consecutive clicks at the same spot.
test('web key creation checks a direct sign-in and displays the secret once', async ({ page, watch }) => {
  watch.forgive(/403/) // The first password is deliberately wrong.
  const who = await person(page)
  await signIn(page, who, '/app/api_keys')
  await page.getByRole('button', { name: 'Create API key' }).first().click()
  const form = page.getByRole('dialog')
  await form.getByLabel('Key name').fill('Inventory reader')
  await form.getByLabel('Scopes, separated').fill('notes:read')
  await form.getByRole('button', { name: 'Review key' }).click()
  await expect(form).toContainText('Inventory reader')
  await expect(form).toContainText('Key owner')
  await expect(form).toContainText('Signing out leaves this key active')
  const { violations } = await new AxeBuilder({ page }).analyze()
  expect(violations.map((v) => [v.id, v.nodes.map((n) => n.target)])).toEqual([])
  await expect.poll(() => geometry(page)).toEqual([])
  const pictures = process.env['Z0_IDENTITY_PICTURES']
  if (pictures !== undefined) await form.screenshot({ path: pictures + '/key-review.png' })
  const confirm = form.getByRole('button', { name: 'Create API key', exact: true })
  await form.getByLabel('Current password').pressSequentially('a deliberately wrong password')
  const refused = page.waitForResponse((response) => response.url().endsWith('/api/_web_key'), { timeout: 5000 })
  await confirm.click()
  expect((await refused).status()).toBe(403)
  await expect(form.getByRole('alert')).toContainText('Confirmation failed')
  await expect(form.getByLabel('Current password')).toHaveValue('')
  await form.getByLabel('Current password').pressSequentially(PASSWORD)
  await confirm.click()
  await expect(form.getByRole('heading')).toHaveText('Issued API key')
  expect((await form.locator('code').textContent())?.startsWith('z0k_')).toBe(true)
  await form.getByRole('link', { name: 'View API keys' }).click()
  await expect(page.getByRole('main')).toContainText('Inventory reader')
  await expect(page.getByRole('main').locator('code').filter({ hasText: /^z0k_.{20}/ })).toHaveCount(0)
})

test('web key creation requires the second factor of the current user', async ({ page, watch }) => {
  watch.forgive(/403/) // No second factor on the first attempt.
  const who = await person(page)
  await signIn(page, who)
  const secret = await secondFactor(page, '/app/api_keys')
  await page.getByRole('button', { name: 'Create API key' }).first().click()
  const form = page.getByRole('dialog')
  await form.getByLabel('Key name').fill('Second factor')
  await form.getByLabel('Scopes, separated').fill('notes:read')
  await form.getByRole('button', { name: 'Review key' }).click()
  await form.getByLabel('Current password').pressSequentially(PASSWORD)
  const challenge = page.waitForResponse((response) => response.url().endsWith('/api/_web_key'), { timeout: 5000 })
  await form.getByRole('button', { name: 'Create API key', exact: true }).click()
  expect((await challenge).status()).toBe(403)
  await expect(form.getByRole('alert')).toContainText('a code from your authenticator')
  await form.getByLabel('Current password').pressSequentially(PASSWORD)
  await form.getByLabel('Second factor or recovery code').fill(code(secret))
  await form.getByRole('button', { name: 'Create API key', exact: true }).click()
  await expect(form.getByRole('heading')).toHaveText('Issued API key')
})

test('web key creation stops after a change of account in another tab', async ({ page, watch }) => {
  watch.forgive(/401/) // The browser session has changed.
  const who = await person(page)
  const next = await person(page)
  await signIn(page, who, '/app/api_keys')
  await page.getByRole('button', { name: 'Create API key' }).first().click()
  const form = page.getByRole('dialog')
  await form.getByLabel('Key name').fill('Wrong account')
  await form.getByLabel('Scopes, separated').fill('notes:read')
  await form.getByRole('button', { name: 'Review key' }).click()
  const other = await page.context().newPage()
  await signOut(other)
  await signIn(other, next)
  await form.getByLabel('Current password').pressSequentially(PASSWORD)
  const answer = page.waitForResponse((response) => response.url().endsWith('/api/_web_key'))
  await form.getByRole('button', { name: 'Create API key', exact: true }).click()
  expect((await answer).status()).toBe(401)
  await expect(form).toContainText('Reload the keys list')
  await expect(form.getByLabel('Current password')).toHaveCount(0)
  await other.goto('/app/api_keys')
  await expect(other.getByRole('main')).toContainText('Create API key')
  await expect(other.getByRole('main')).not.toContainText('Wrong account')
  await other.close()
})

test('web key creation requires another review after the same user signs in again', async ({ page, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  await signIn(page, who, '/app/api_keys')
  await page.getByRole('button', { name: 'Create API key' }).first().click()
  const form = page.getByRole('dialog')
  await form.getByLabel('Key name').fill('Old session')
  await form.getByLabel('Scopes, separated').fill('notes:read')
  await form.getByRole('button', { name: 'Review key' }).click()
  const other = await page.context().newPage()
  await signOut(other)
  await signIn(other, who)
  await form.getByLabel('Current password').pressSequentially(PASSWORD)
  await form.getByRole('button', { name: 'Create API key', exact: true }).click()
  await expect(form).toContainText('Reload the keys list')
  await expect(form.getByLabel('Current password')).toHaveCount(0)
  await other.close()
})

test('web key creation preserves safe edits after a rejected scope', async ({ page, watch }) => {
  watch.forgive(/422/)
  const who = await person(page)
  await signIn(page, who, '/app/api_keys')
  await page.getByRole('button', { name: 'Create API key' }).first().click()
  const form = page.getByRole('dialog')
  await form.getByLabel('Key name').fill('Needs correction')
  await form.getByLabel('Scopes, separated').fill('bogus:scope')
  await form.getByRole('button', { name: 'Review key' }).press('Enter')
  await form.getByLabel('Current password').fill(PASSWORD)
  await form.getByRole('button', { name: 'Create API key', exact: true }).press('Enter')
  await expect(form.getByRole('alert')).toContainText('scopes')
  await expect(form.getByLabel('Key name')).toHaveValue('Needs correction')
  await expect(form.getByLabel('Scopes, separated')).toHaveValue('bogus:scope')
  await expect(form.getByLabel('Current password')).toHaveCount(0)
})

test('web key creation after a lost response replays without a secret', async ({ page }) => {
  const who = await person(page)
  await signIn(page, who, '/app/api_keys')
  const config = JSON.parse(await page.locator('#z0-ui').textContent() ?? '{}') as { user: { mark: string }; server: { keySession: string } }
  const headers = { 'sec-fetch-site': 'same-origin', 'Z0-Person': config.user.mark, 'Z0-Key-Session': config.server.keySession, 'Idempotency-Key': randomUUID() }
  const data = { password: PASSWORD, key: { name: 'Single request', kind: 'agent', scopes: 'notes:read', audience: new URL(page.url()).origin } }
  const issue = () => page.request.post('/app/api/_web_key', { data, headers })
  const first = await issue()
  expect(first.status()).toBe(201)
  expect(first.headers()['cache-control']).toContain('no-store')
  const initial = await first.json() as { id: string; digest: string }
  expect(initial.digest.startsWith('z0k_')).toBe(true)
  const replay = await issue()
  expect(replay.status()).toBe(201)
  expect(replay.headers()['idempotent-replayed']).toBe('true')
  const again = await replay.json() as { id: string; digest?: string }
  expect(again.id).toBe(initial.id)
  expect(again.digest).toBeUndefined()
  expect((await replay.text()).includes(initial.digest)).toBe(false)
  const scope = await page.request.post('/app/api/_web_key', { data: { ...data, key: { ...data.key, scopes: 'bogus:scope' } }, headers: { ...headers, 'Idempotency-Key': randomUUID() } })
  expect(scope.status()).toBe(422)
})

test('web key creation reviews a pending key and activates only the reviewed version', async ({ page, watch }) => {
  watch.forgive(/412/)
  const who = await person(page)
  await signIn(page, who, '/app/api_keys')
  const cfg = JSON.parse(await page.locator('#z0-ui').textContent() ?? '{}') as { user: { mark: string }; server: { keySession: string } }
  const headers = { 'sec-fetch-site': 'same-origin', 'Z0-Person': cfg.user.mark, 'Z0-Key-Session': cfg.server.keySession, 'Idempotency-Key': randomUUID() }
  const data = { password: PASSWORD, key: { name: 'Waiting for review', kind: 'agent', scopes: 'notes:read', audience: new URL(page.url()).origin } }
  const res = await page.request.post('/app/api/_web_key', { data, headers })
  expect(res.status()).toBe(201)
  const key = await res.json() as { id: string; version: number; digest?: string; status: string }
  expect(key.status).toBe('pending')
  expect(key.digest).toBeUndefined()
  const path = '/api_keys/' + key.id
  const review = async () => {
    await page.goto('/app' + path)
    await button(page, 'Activate pending key').click({ timeout: 5000 })
    const dialog = page.getByRole('dialog')
    await dialog.getByRole('button', { name: 'Review key' }).click()
    await dialog.getByLabel('Current password').fill(PASSWORD)
    return dialog
  }
  const first = await review()
  expect((await call(page, 'PATCH', path, { name: 'After review' }, key.version)).status).toBe(200)
  await first.getByRole('button', { name: 'Activate pending key' }).click()
  await expect(first).toContainText('The key changed')
  const next = await review()
  await expect(next).toContainText('After review')
  await next.getByRole('button', { name: 'Activate pending key' }).click()
  await expect(next.getByRole('heading')).toHaveText('Issued API key')
  expect((await next.locator('code').textContent())?.startsWith('z0k_')).toBe(true)
  expect((await call(page, 'GET', path)).body['status']).toBe('active')
})

test('a delegated integrator registers a public client but cannot edit it, a member cannot register one', async ({ page }) => {
  const member = await person(page)
  const path = '/app/oauth_clients'
  await signIn(page, member, path)
  const main = page.getByRole('main')
  await expect(main.getByRole('heading', { level: 1 })).toBeVisible()
  await expect(main.getByRole('link', { name: /^New / })).toHaveCount(0)
  await signOut(page)
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, { id: '', email: 'integrator@example.com' }, path)
  const start = main.getByRole('link', { name: /^New / }).first()
  await expect(start).toBeVisible()
  await start.press('Enter')
  await main.getByRole('button', { name: 'An assistant' }).press('Enter')
  // Measure actionable buttons before the two matching callbacks are disabled.
  await expect.poll(() => geometry(page)).toEqual([])
  await main.getByRole('button', { name: 'Add Codex CLI' }).press('Enter')
  await expect(field(page, 'Addresses')).toHaveValue(/127\.0\.0\.1/)
  await expect(main.getByRole('button', { name: 'Codex CLI callback added' })).toBeDisabled()
  await expect(main.getByRole('textbox', { name: 'Name', exact: true })).toBeVisible()
  await field(page, 'Name').fill('Notes helper')
  await field(page, 'Allowed scopes').fill('notes:list offline_access')
  await send(page, 'Create')
  await expect(main.getByRole('heading', { level: 1, name: 'Notes helper' })).toBeVisible()
  await expect(main.getByRole('heading', { name: /Integration details/ })).toBeVisible()
  await expect(main.getByRole('link', { name: 'Edit' })).toHaveCount(0)
  const { violations } = await new AxeBuilder({ page }).analyze()
  expect(violations.map((v) => [v.id, v.nodes.map((n) => n.target)])).toEqual([])
  await expect.poll(() => geometry(page)).toEqual([])
  await page.setViewportSize({ width: 1280, height: 900 })
  // Resize leaves the menu in icon mode. Expand its labels to measure text.
  const sidebar = page.locator('[data-slot="sidebar"]')
  await expect(sidebar).toBeVisible()
  if (await sidebar.getAttribute('data-state') === 'collapsed') await main.getByRole('button', { name: 'Open or close the menu' }).press('Enter')
  await expect(sidebar).toHaveAttribute('data-state', 'expanded')
  await inLargeText(page)
  await expect.poll(() => geometry(page)).toEqual([])
})
