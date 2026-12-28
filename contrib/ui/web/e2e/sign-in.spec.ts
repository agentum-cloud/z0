// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Signing in to z0 UI with contrib/identity, as a person does it: examples/identity over TLS. The page is watched (page.ts), so a violation of the policy
// and an error of the console fail each test here.
import { AxeBuilder } from '@axe-core/playwright'
import type { Locator, Page } from '@playwright/test'
import { expect, geometry, test } from './page'
import { ANOTHER, PAGES, PASSWORD, authenticator, change, code, fill, forgot, heading, mailed, makePasskey, notes, older, password, person, reset, secondFactor, signIn, signOut } from './people'

/** What a script of the page asks of the API of the page, with the session of the browser. */
function ask(page: Page, method: string, path: string, body?: unknown): Promise<number> {
  return page.evaluate(
    async ([verb, target, sent]) => {
      const answer = await fetch(`/app/api${target}`, { method: verb, headers: { 'Content-Type': 'application/json' }, ...(sent === '' ? {} : { body: sent }) })
      return answer.status
    },
    [method, path, body === undefined ? '' : JSON.stringify(body)] as const,
  )
}

// Firefox asks for /favicon.ico by itself, and the policy of the sign-in pages, which load nothing, blocks it. (The other two do not ask with no window.)
test.beforeEach(({ browserName, watch }) => {
  if (browserName === 'firefox') watch.forgive(/favicon\.ico/)
})


test('the password signs in and comes back to the address that was asked', async ({ page }) => {
  const who = await person(page)
  await page.goto('/app/notes?from=a%20mail')
  await expect(page).toHaveURL('/login?return=%2Fapp%2Fnotes%3Ffrom%3Da%2520mail')
  await expect(page.getByLabel('Email')).toBeFocused()
  await expect(page.getByLabel('Email')).toHaveAttribute('autocomplete', 'username webauthn')
  await expect(page.getByLabel('Password', { exact: true })).toHaveAttribute('autocomplete', 'current-password')
  await password(page, who)
  await expect(page).toHaveURL('/app/notes?from=a%20mail')
  await heading(page, 'Notes')
  await notes(page)
  await expect(page.getByRole('button', { name: who.email })).toBeVisible() // the shell says who is signed in
})

test('a wrong password says so, keeps the address typed, and the right one goes on', async ({ page, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  await page.goto('/app/notes')
  await password(page, who, 'not the password')
  await expect(page.getByRole('alert')).toContainText('The sign-in failed')
  await expect(page.getByLabel('Email')).toHaveValue(who.email)
  await expect(page.getByLabel('Password', { exact: true })).toHaveAccessibleDescription(/The sign-in failed/)
  await expect(page.getByLabel('Password', { exact: true })).toBeFocused()
  await password(page, who)
  await heading(page, 'Notes')
})

test('the password can be shown and hidden, and is sent the same', async ({ page }) => {
  const who = await person(page)
  await page.goto('/app/notes')
  const field = page.getByLabel('Password', { exact: true })
  await fill([field, 'correct'])
  await page.getByRole('button', { name: 'Show password' }).click()
  await expect(field).toHaveAttribute('type', 'text')
  await expect(field).toHaveValue('correct')
  await page.getByRole('button', { name: 'Hide password' }).click()
  await expect(field).toHaveAttribute('type', 'password')
  await page.getByRole('button', { name: 'Show password' }).click()
  await password(page, who)
  await heading(page, 'Notes')
})

test('a return to another site is not followed', async ({ page }) => {
  for (const to of ['//evil.example/app', '/\\evil.example', 'https://evil.example/app', '//evil.example/account', '/accounts']) {
    await page.goto(`/login?return=${encodeURIComponent(to)}`)
    await password(page, await person(page))
    await expect(page).toHaveURL(/^https:\/\/localhost:\d+\/app(\/notes)?$/)
    await heading(page, 'Notes')
  }
})

test('a person is told of the second factor they lack, sets one up, and signs in with its code', async ({ page, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  await signIn(page, who)
  // the rules of the app ask a second factor of this list: the page says so, and nothing was forced
  await page.goto('/app/oauth_grants')
  await expect(page.getByRole('heading', { level: 2, name: 'Sign in again to go on' })).toBeVisible()
  await expect(page.getByRole('alert')).toContainText('a sign-in with a second factor')
  await page.getByRole('link', { name: 'Sign in again' }).click()
  await expect(page.getByText('You have no second factor yet.')).toBeVisible()
  await page.goto('/app/notes')
  await notes(page)
  const secret = await secondFactor(page, '/app/oauth_grants')
  await heading(page, 'OAuth grants')
  await expect(page.getByRole('heading', { name: 'Nothing here yet' })).toBeVisible()

  await signOut(page)
  await page.goto('/app/oauth_grants')
  await password(page, who)
  await heading(page, 'Second factor')
  await expect(page.getByLabel('Code')).toBeFocused()
  await expect(page.getByLabel('Code')).toHaveAttribute('autocomplete', 'one-time-code')
  await page.getByLabel('Code').fill('000000')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByLabel('Code')).toHaveAccessibleDescription(/The code is wrong/)
  await page.getByLabel('Code').fill(code(secret))
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page).toHaveURL(/\/app\/oauth_grants$/)
  await heading(page, 'OAuth grants')
})

test('a passkey signs in alone and as the second step, and after a new password beside it first', async ({ page, browserName, watch }) => {
  test.skip(browserName !== 'chromium', 'only Chromium has a virtual authenticator')
  watch.forgive(/401/)
  await authenticator(page)
  const who = await person(page)
  await signIn(page, who)
  await makePasskey(page)

  await signOut(page)
  await page.goto('/app/notes?with=a-key')
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await expect(page).toHaveURL('/app/notes?with=a-key')
  await heading(page, 'Notes')

  await signOut(page)
  await page.goto('/app/notes')
  await password(page, who)
  await heading(page, 'Second factor')
  await page.getByRole('button', { name: 'Use a passkey' }).click()
  await heading(page, 'Notes')

  await signOut(page)
  await forgot(page, who.email)
  await heading(page, 'Choose a new password')
  await expect(page.getByText('This signs you out everywhere.')).toBeVisible()
  await page.getByText('What else it changes').click()
  await expect(page.getByText('Passkeys, an authenticator app and recovery codes stay')).toBeVisible()
  await reset(page, await mailed(page, who.email, 'reset'), ANOTHER)
  await expect(page.getByRole('status')).toContainText('Your password is changed.')
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await expect(page.getByRole('alert')).toContainText('After a password reset or change, sign in with the new password first')
  await password(page, who, ANOTHER)
  await heading(page, 'Second factor')
  await expect(page.getByText('One more step to sign in: your passkey.')).toBeVisible()
  await expect(page.getByText('authenticator')).toHaveCount(0)
  await page.getByText('You have none of these any more?').click()
  await expect(page.getByText('Ask an owner of Notes.')).toBeVisible()
  await page.getByRole('button', { name: 'Use a passkey' }).click()
  await heading(page, 'Notes')

  await signOut(page)
  await page.goto('/app/notes')
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await heading(page, 'Notes')

  // a change of the password: this browser stays signed in, and the next sign-in asks for the passkey after the new password
  await page.goto('/account/password')
  await expect(page.getByText('Your second factor stays')).toBeVisible()
  await change(page, ANOTHER, PASSWORD)
  await heading(page, 'Your account')
  await page.goto('/app/notes')
  await heading(page, 'Notes')
  await signOut(page)
  await page.goto('/app/notes')
  await password(page, who)
  await heading(page, 'Second factor')
  await page.getByRole('button', { name: 'Use a passkey' }).click()
  await heading(page, 'Notes')
})

/** Presses "Sign out" in the menu of the person, as `press` does it, and the person is out: no question, and the cookie of before is no way in. */
async function outOf(page: Page, who: { readonly email: string }, press: (way: Locator) => Promise<void>): Promise<void> {
  const cookies = await page.context().cookies()
  await press(page.getByRole('button', { name: who.email }))
  await press(page.getByRole('menuitem', { name: 'Sign out' }))
  await heading(page, 'Signed out')
  await page.context().addCookies(cookies)
  await page.goto('/app/notes')
  await heading(page, 'Sign in')
}

test('signing out from the menu is one press, and the way back is the sign-in', async ({ page }) => {
  const who = await person(page)
  await signIn(page, who)
  await outOf(page, who, (way) => way.click())
  await signIn(page, who)
  await signOut(page)
  await page.getByRole('link', { name: 'Sign in' }).click()
  await password(page, who)
  await heading(page, 'Notes')
})

test('signing out from the menu is one press on a phone too, and one key', async ({ page }) => {
  const who = await person(page)
  await signIn(page, who)
  await outOf(page, who, async (way) => {
    await way.focus()
    await page.keyboard.press('Enter')
  })
  await signIn(page, who)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: 'Open or close the menu' }).click()
  await outOf(page, who, (way) => way.click())
})

test('a link that signs out asks first, and the person may stay', async ({ page }) => {
  await signIn(page, await person(page))
  await page.goto('/end_session')
  await heading(page, 'Sign out?')
  await page.getByRole('button', { name: 'Stay signed in' }).click()
  await heading(page, 'Still signed in')
  await page.getByRole('link', { name: 'Go back to Notes' }).click()
  await heading(page, 'Notes')
})

test('an old sign-in is told why, comes back after the login, and nothing runs until it is pressed again', async ({ page, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  await signIn(page, who)
  await older(page, who)
  expect(await ask(page, 'POST', '/notes', { text: 'pressed' })).toBe(401)
  await page.getByRole('row').nth(1).getByRole('link').click()
  await heading(page, 'Sign in again to go on')
  await expect(page.getByRole('alert')).toContainText('yours is too old')
  await expect(page.getByRole('alert')).toContainText('Nothing has been done')
  const address = page.url()
  await page.getByRole('link', { name: 'Sign in again' }).click()
  await expect(page.getByText('You have no second factor yet.')).toHaveCount(0) // a newer sign-in is all it asks
  await password(page, who)
  await expect(page).toHaveURL(address)
  await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
  await page.goto('/app/notes')
  await notes(page) // the note that was refused was not made meanwhile
  expect(await ask(page, 'POST', '/notes', { text: 'pressed' })).toBe(201)
  await page.reload()
  await expect(page.getByRole('row')).toHaveCount(3)
})

test('a session ended in another browser sends the person to the sign-in, and back to what they opened', async ({ page, browser, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  await signIn(page, who)
  await notes(page) // (a page that still reads when its session ends goes to the sign-in by itself, and has no row to press)
  const other = await browser.newContext({ ignoreHTTPSErrors: true })
  const elsewhere = await other.newPage()
  await signIn(elsewhere, who)
  expect(await ask(elsewhere, 'POST', `/users/${who.id}/end_other_sessions`, {})).toBe(200)
  await page.getByRole('row').nth(1).getByRole('link').click()
  await expect(page).toHaveURL(/\/login\?return=%2Fapp%2Fnotes%2F[0-9a-f-]{36}$/)
  await password(page, who)
  await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
  await elsewhere.goto('/app/notes')
  await notes(elsewhere)
  await other.close()
})

for (const scheme of ['light', 'dark'] as const) {
  test.describe(scheme, () => {
    test.use({ colorScheme: scheme })
    for (const { name, show } of PAGES) {
      test(`the page ${name} has no fault axe finds, and holds on a narrow phone and at 200 % zoom`, async ({ page, watch }) => {
        await show(page, watch)
        const { violations } = await new AxeBuilder({ page }).analyze()
        expect(violations.map((v) => `${v.id}: ${v.nodes.map((node) => `${node.html} ${node.failureSummary ?? ''}`).join(' | ')}`)).toEqual([])
        for (const size of [{ width: 1280, height: 720 }, { width: 320, height: 640 }, { width: 640, height: 400 }]) {
          await page.setViewportSize(size)
          await expect.poll(() => geometry(page), { message: `in ${String(size.width)}px` }).toEqual([])
        }
      })
    }
  })
}
