// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// How a person gets in for the first time and looks after their own way in: an invitation, a forgotten password, a change of it and a second factor, on the
// pages of contrib/identity in examples/identity. (How each page looks, and what axe finds, is sign-in.spec.ts: it goes over PAGES.)
import type { Page } from '@playwright/test'
import { expect, test } from './page'
import { ANOTHER, OWNER, PASSWORD, accept, address, application, arrange, authenticator, byOwner, change, code, codeBefore, codes, fill, forgot, heading, invite, mailed, makePasskey, noCeremony, notes, older, password, person, reset, secondFactor, sendTwice, signIn, signOut, signUp } from './people'

const accountURL = process.env['Z0_ACCOUNT_URL']
if (accountURL !== undefined) test.use({ baseURL: accountURL })

const said = (page: Page) => page.getByRole('status')
const field = (page: Page, label: string) => page.getByLabel(label, { exact: true })
const OVER = /this invitation has been used, or it has ended/i

/** The browser of somebody else. */
async function elsewhere(page: Page): Promise<Page> {
  const context = await page.context().browser()?.newContext({ ignoreHTTPSErrors: true })
  if (context === undefined) throw new Error('no browser')
  return context.newPage()
}

test('a pending consent asks again when another tab changes the account', async ({ page }) => {
  const first = await person(page)
  const next = await person(page)
  await signIn(page, first)
  await page.goto(application('ai', 'decisions:list'))
  await expect(page.getByText(first.email, { exact: true })).toBeVisible()
  const other = await page.context().newPage()
  await signOut(other)
  await signIn(other, next)
  await other.close()
  await page.getByRole('button', { name: 'Allow' }).click()
  await expect(said(page)).toContainText('Review the account')
  await expect(page.getByText(next.email, { exact: true })).toBeVisible()
  await page.goto('/account')
  await expect(page.locator('#no_apps')).toBeVisible()
})

for (const [where, viewport] of [['at a desk', { width: 1280, height: 720 }], ['on a phone', { width: 390, height: 844 }]] as const) {
  test(`a person reviews shared access and disconnects by keyboard, ${where}`, async ({ page }) => {
    await page.setViewportSize(viewport)
    await signIn(page, await person(page))
    // Routing sees the first request of a redirect chain. Follow the real consent
    // response as a new navigation so the loopback route gets both callbacks.
    await page.route(/^http:\/\/localhost:3000\/callback\?/, (route) => route.fulfill({ body: 'Done', contentType: 'text/plain' }))
    await page.route('**/consent', async (route) => {
      const response = await route.fetch({ maxRedirects: 0, headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
      expect(response.status()).toBe(303)
      const to = response.headers()['location'] ?? ''
      expect(to).toMatch(/^http:\/\/localhost:3000\/callback\?/)
      await route.fulfill({ contentType: 'text/html', body: `<meta http-equiv="refresh" content="0; url=${to.replaceAll('&', '&amp;')}">` })
    })
    await page.goto(application('ai', 'decisions:list'))
    await page.getByRole('button', { name: 'Allow' }).press('Enter')
    await expect(page).toHaveURL(/localhost:3000\/callback/)
    expect(new URL(page.url()).searchParams.get('code')).toBeTruthy()
    await page.goto(application('ai', 'decisions:read'))
    await expect(page.getByText(/Already granted/)).toBeVisible()
    await expect(page.getByText(/Declining keeps/)).toBeVisible()
    await page.getByRole('button', { name: 'Deny' }).press('Enter')
    await expect(page).toHaveURL(/access_denied/)
    await page.goto('/account')
    const apps = page.locator('#apps')
    await expect(apps).toContainText('decisions:list')
    await expect(apps).not.toContainText('decisions:read')
    const review = apps.locator('summary')
    const confirm = apps.getByRole('button', { name: /^Disconnect .+ at / })
    await expect(confirm).toBeHidden()
    await review.press('Enter')
    await expect(confirm).toBeVisible()
    await expect(review).toContainText('Cancel')
    await expect(apps).toContainText('all sessions')
    await review.press('Enter')
    await expect(confirm).toBeHidden()
    await page.reload()
    await expect(apps).toContainText('decisions:list')
    await review.press('Enter')
    await expect(page.getByText(/Each key is separate/)).toBeVisible()
    await confirm.press('Enter')
    await expect(page.locator('#no_apps')).toBeVisible()
    await expect(page.getByRole('heading', { name: 'What stays' })).toBeVisible()
  })

  test(`an owner invites a person, who opens the link, chooses a password, signs in and is in the application, ${where}`, async ({ page }) => {
    await page.setViewportSize(viewport)
    const email = address()
    await signIn(page, OWNER, '/app/invitations')
    await page.getByRole('link', { name: 'New invitation' }).first().click() // (an empty list has a second one)
    await fill([page.getByLabel(/^Email/), email])
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(page.getByRole('heading', { level: 1, name: email })).toBeVisible()

    const guest = await elsewhere(page)
    await guest.setViewportSize(viewport)
    await guest.goto(await mailed(page, email, 'invite'))
    await heading(guest, 'Accept your invitation')
    await expect(field(guest, 'Email')).toHaveValue(email)
    await expect(field(guest, 'Email')).toHaveAttribute('autocomplete', 'username')
    await expect(field(guest, 'Email')).not.toBeEditable()
    await expect(field(guest, 'Password')).toHaveAttribute('autocomplete', 'new-password')
    await expect(field(guest, 'Password')).toBeFocused()
    await accept(guest, ANOTHER)
    await expect(said(guest)).toContainText('The invitation is accepted. Sign in with the password you have chosen.')
    await password(guest, { id: '', email }, ANOTHER)
    await expect(guest).toHaveURL(/\/app(\/notes)?$/)
    await heading(guest, 'Notes')
    await guest.context().close()
  })
}

test('a link of an invitation is only read by who opens it, is good once, and ends', async ({ page, watch }) => {
  watch.forgive(/40[01]/)
  const email = address()
  const link = await invite(page, email)
  for (const look of ['the scanner of a mailbox', 'its second look']) expect((await page.request.get(link)).status(), look).toBe(200)
  expect((await page.request.head(link)).status()).toBeLessThan(500)
  // a password that is refused says so at its field, and the link is as good as before
  await page.goto(link)
  await accept(page, email.replace(/@.*/, ''))
  await expect(field(page, 'Password')).toHaveAccessibleDescription(/Choose another password/)
  await expect(field(page, 'Password')).toBeFocused()
  // a second tab, opened before the first is sent
  const second = await page.context().newPage()
  await second.goto(link)
  await heading(second, 'Accept your invitation')
  await accept(page, ANOTHER)
  await expect(said(page)).toContainText('The invitation is accepted.')
  await accept(second, 'the password of a second tab')
  await expect(second.getByRole('alert')).toContainText(OVER)
  await second.getByRole('link', { name: 'Sign in' }).click()
  await password(second, { id: '', email }, ANOTHER) // the first is the password
  await heading(second, 'Notes')
  await page.goto(link)
  await expect(page.getByRole('alert')).toContainText(OVER)

  const late = address()
  const ended = await invite(page, late)
  await arrange(page, 'end', { email: late })
  await page.goto(ended)
  await expect(page.getByRole('alert')).toContainText(OVER)
})

test('an invitation to somebody who has an account leaves their password alone, and the words are those of everybody', async ({ page, watch }) => {
  watch.forgive(/401/)
  const words: string[] = []
  const who = await person(page)
  for (const email of [who.email, address()]) {
    await page.goto(await invite(page, email))
    await accept(page, ANOTHER)
    await heading(page, 'Sign in')
    words.push((await page.getByRole('main').innerText()).replaceAll(email, ''))
  }
  expect(words[0]).toBe(words[1])
  expect(words[0]).toContain('Forgot your password?')
  await password(page, who, ANOTHER)
  await expect(page.getByRole('alert')).toContainText('The sign-in failed')
  await password(page, who)
  await heading(page, 'Notes')
})

test('a forgotten password: the pages say the same of an address that is known, unknown and disabled, and every old session ends', async ({ page, watch }) => {
  watch.forgive(/401/)
  const [known, disabled] = [await person(page), await person(page)]
  await byOwner(page, `/users/${disabled.id}/disable`)
  const words: string[] = []
  for (const email of [address(), disabled.email, known.email]) {
    await forgot(page, email)
    await heading(page, 'Choose a new password')
    words.push((await page.getByRole('main').innerText()).replaceAll(email, ''))
    await reset(page, '00000000', ANOTHER)
    await expect(field(page, 'Code from the mail')).toHaveAccessibleDescription(/The code is wrong, used or too old/)
    words.push((await page.getByRole('main').innerText()).replaceAll(email, ''))
  }
  expect(new Set(words).size).toBe(2) // the page that asks for the code, and the one that says it is wrong

  const old = await elsewhere(page)
  await signIn(old, known)
  await notes(old) // a page that still reads when its session ends loads itself again, and would cross the step below
  await expect(field(page, 'Code from the mail')).toHaveAttribute('autocomplete', 'one-time-code')
  await expect(field(page, 'New password')).toHaveAttribute('autocomplete', 'new-password')
  await reset(page, await mailed(page, known.email, 'reset'), ANOTHER)
  await expect(page).toHaveURL(/\/login\?/)
  await expect(said(page)).toHaveText('Your password is changed. Sign in with the new one.')
  await expect(page.getByLabel('Email')).toHaveValue(known.email)
  await expect(page.getByText('you are asked for one of them, or for a recovery code, after the password.')).toBeHidden()
  await page.getByText('What else is different now?').click()
  await expect(page.getByText('you are asked for one of them, or for a recovery code, after the password.')).toBeVisible()
  await old.goto('/app/notes')
  await heading(old, 'Sign in')
  await old.context().close()
  await password(page, known, ANOTHER)
  await expect(page).toHaveURL('/app/notes') // the page they had asked for before they forgot
  await heading(page, 'Notes')
})

test('the page of the code is there after a new load, Back and a tab that was dropped, and sends another code by itself', async ({ page, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  await forgot(page, who.email)
  await heading(page, 'Choose a new password')
  const kept = page.url()
  expect(decodeURIComponent(kept)).not.toContain(who.email)
  const first = await mailed(page, who.email, 'reset')
  await page.reload()
  await heading(page, 'Choose a new password')
  const dropped = await page.context().newPage() // the phone opens the address again
  await dropped.goto(kept)
  await expect(field(dropped, 'Email')).toHaveValue(who.email)
  await dropped.close()
  await page.getByRole('link', { name: 'Use another address' }).click()
  await heading(page, 'Forgot your password?')
  await page.goBack()
  await heading(page, 'Choose a new password')

  await page.getByRole('button', { name: 'Send another code' }).click()
  await expect(page.getByText('Use the one in the newest mail')).toBeVisible()
  await expect(field(page, 'Email')).toHaveValue(who.email)
  let second = first
  await expect(async () => {
    second = await mailed(page, who.email, 'reset')
    expect(second).not.toBe(first)
  }).toPass({ timeout: 20_000 })
  await reset(page, first, ANOTHER)
  await expect(field(page, 'Code from the mail')).toHaveAccessibleDescription(/Look at the newest mail/)
  await page.goBack()
  await reset(page, second, ANOTHER)
  await expect(said(page)).toContainText('Your password is changed. Sign in with the new one.')
})

test('the account is a line of the menu, and there the password is changed: this browser stays signed in, the others do not', async ({ page, watch }) => {
  watch.forgive(/403/)
  const who = await person(page)
  const old = await elsewhere(page)
  await signIn(old, who)
  await notes(old) // (as above)
  await signIn(page, who)
  await page.getByRole('button', { name: who.email }).click()
  await page.getByRole('menuitem', { name: 'Your account' }).click()
  await heading(page, 'Your account')
  await page.getByRole('link', { name: 'Change' }).click()
  await expect(field(page, 'Password you have now')).toBeFocused()
  await expect(field(page, 'Password you have now')).toHaveAttribute('autocomplete', 'current-password')
  await expect(field(page, 'New password')).toHaveAttribute('autocomplete', 'new-password')
  await change(page, 'not the password', ANOTHER)
  await expect(field(page, 'Password you have now')).toHaveAccessibleDescription(/not the password you have now/)
  await change(page, PASSWORD, ANOTHER)
  await heading(page, 'Your account')
  await expect(said(page)).toContainText('Your password is changed')
  await page.goto('/app/notes')
  await heading(page, 'Notes')
  await old.goto('/app/notes')
  await heading(old, 'Sign in')
  await old.context().close()
  await signOut(page)
  await page.goto('/app/notes')
  await password(page, who, ANOTHER)
  await heading(page, 'Notes')
})

test('a second factor is set up from the account, with a picture for the phone and the key beside it', async ({ page }) => {
  const who = await person(page)
  await signIn(page, who)
  await page.goto('/account')
  await page.getByRole('button', { name: 'Set up a second factor' }).click()
  await heading(page, 'Set up a second factor')
  const picture = page.getByRole('img', { name: /QR/ })
  await expect(picture).toBeVisible()
  for (const colorScheme of ['light', 'dark'] as const) { // dark on light in both: a camera reads no other
    await page.emulateMedia({ colorScheme })
    expect(await picture.locator('path').evaluateAll((paths) => paths.map((path) => getComputedStyle(path).fill))).toEqual(['rgb(255, 255, 255)', 'rgb(0, 0, 0)'])
  }
  await page.getByLabel('Code of your authenticator').fill(await codeBefore(await page.locator('#totp_secret').innerText()))
  await page.getByRole('button', { name: 'Turn it on and continue' }).click()
  await page.getByRole('button', { name: 'I have saved them, continue' }).click()
  await expect(page).toHaveURL('/account')
  await expect(page.getByText('On. After your password you are asked for a code or a passkey.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Set up a second factor' })).toHaveCount(0)
})

test('a sign-in asked for by a page of the account leads back to that page, and says what it is for', async ({ page, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  await page.goto('/account/password')
  await page.getByRole('link', { name: 'Sign in' }).click()
  await password(page, who)
  await expect(page).toHaveURL('/account/password')
  await heading(page, 'Change your password')
  await page.goto('/account')
  await older(page, who)
  await page.getByRole('button', { name: 'Set up a second factor' }).click()
  await expect(said(page)).toContainText('Setting up a second factor needs a sign-in of the last ten minutes.')
  await password(page, who)
  await expect(page).toHaveURL('/account')
  await page.getByRole('button', { name: 'Set up a second factor' }).click()
  await heading(page, 'Set up a second factor')
})

test('a passkey is made on the page of the account, signs in, is renamed and removed', async ({ page, browserName, watch }) => {
  test.skip(browserName !== 'chromium', 'only Chromium has a virtual authenticator')
  watch.forgive(/401|409/)
  await authenticator(page)
  const who = await person(page)
  await signIn(page, who)
  await page.goto('/account')
  await expect(page.getByText('A passkey signs you in with your fingerprint, your face or the PIN of your device')).toBeVisible()
  await page.getByRole('link', { name: 'Add a passkey' }).click()
  await expect(page.getByLabel('Name')).toBeFocused()
  await expect(page.getByLabel('Name')).toHaveAccessibleDescription(/with no password to type.*your password alone does not sign you in/)
  await fill([page.getByLabel('Name'), 'My laptop'])
  await page.getByRole('button', { name: 'Make the passkey' }).click()
  await heading(page, 'Keep your recovery codes')
  const [first = '', next = ''] = await codes(page)
  expect(await codes(page)).toHaveLength(10)
  await page.getByRole('button', { name: 'I have saved them, continue' }).click()
  await expect(said(page)).toContainText('Your passkey is ready.')
  await expect(page).toHaveURL('/account?notice=passkey')
  await expect(page.getByText('This is your only passkey. If you lose it, you need your password and a recovery code.')).toBeVisible()
  await expect(page.getByText('10 left.')).toBeVisible()

  // the device is not at hand: the password and one of the codes, each once
  await signOut(page)
  for (const [word, landed] of [[first, true], [first, false], [next, true]] as const) {
    await page.goto('/login?return=%2Faccount')
    await password(page, who)
    await heading(page, 'Second factor')
    await page.getByLabel('Code').fill(word)
    await page.getByRole('button', { name: 'Continue' }).click()
    if (landed) await heading(page, 'Your account')
    else await expect(page.getByLabel('Code')).toHaveAccessibleDescription(/The code is wrong/)
  }
  await expect(page.getByText('8 left.')).toBeVisible()
  await older(page, who)

  // a sign-in that is old: the next step is a new one, and then the page that was asked for
  await page.getByRole('link', { name: 'Remove My laptop' }).click()
  await expect(said(page)).toContainText('This needs a sign-in of the last ten minutes, and one with your second factor')
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await heading(page, 'Remove this passkey?')
  await expect(page.getByText('It is your only second factor.')).toBeVisible()
  await page.getByRole('link', { name: 'Keep it' }).click()
  await expect(page.getByText('last used on')).toBeVisible()

  // the authenticator that has it makes no second one, and the page says why
  await page.getByRole('link', { name: 'Add a passkey' }).click()
  await expect(page.getByLabel('Name')).toHaveValue('Passkey 2')
  await page.getByRole('button', { name: 'Make the passkey' }).click()
  await expect(page.getByRole('alert')).toHaveText('This device or password manager has a passkey for your account already.')
  await page.getByRole('link', { name: 'Back to your account' }).click()

  await page.getByRole('link', { name: 'Rename My laptop' }).click()
  await fill([page.getByLabel('Name'), 'The old laptop'])
  await page.getByRole('button', { name: 'Rename it' }).click()
  await page.getByRole('link', { name: 'Remove The old laptop' }).click()
  await page.getByRole('button', { name: 'Remove it' }).dblclick()
  await expect(said(page)).toContainText('The passkey is removed.')
  await expect(page.getByRole('link', { name: /^Remove/ })).toHaveCount(0)
  await signOut(page)
  await page.goto('/app/notes')
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await expect(page.getByRole('alert')).toBeVisible() // (the browser's word when it has forgotten the passkey, as the account told it to, else the server's)
  await password(page, who) // and the password alone signs in again
  await heading(page, 'Notes')
})

test('a password manager is led to the page that makes a passkey, through the sign-in, and a sign-in that grew old is made again from the button', async ({ page, browserName, watch }) => {
  watch.forgive(/401/)
  const who = await person(page)
  const { enroll, manage } = (await (await page.request.get('/.well-known/passkey-endpoints')).json()) as { readonly enroll: string; readonly manage: string }
  await page.goto(manage)
  await page.getByRole('link', { name: 'Sign in' }).click()
  await password(page, who)
  await heading(page, 'Your account')
  await older(page, who)
  await page.goto(enroll)
  await expect(page.getByLabel('Email')).toHaveAccessibleDescription(/you come back to the same page/)
  await password(page, who)
  await heading(page, 'Add a passkey')
  if (browserName !== 'chromium') return // (the ceremony)
  await authenticator(page)
  await older(page, who)
  await page.getByRole('button', { name: 'Make the passkey' }).click()
  await expect(said(page)).toContainText('This needs a sign-in of the last ten minutes')
  await password(page, who)
  await heading(page, 'Add a passkey')
  await makePasskey(page)
})

test('a browser that cannot make a passkey is offered none, and is told so where a link leads', async ({ page }) => {
  await noCeremony(page)
  const who = await person(page)
  await page.goto('/app/notes')
  await expect(page.getByRole('button', { name: 'Sign in with a passkey' })).toBeHidden()
  await signIn(page, who)
  await page.goto('/account')
  await expect(page.getByRole('heading', { name: 'Passkeys' })).toBeVisible()
  await expect(page.getByText('Add a passkey')).toBeHidden()
  await page.goto('/account/passkey')
  await expect(page.getByText('This browser cannot make a passkey.')).toBeVisible()
  await expect(page.getByRole('button')).toHaveCount(0)
})

test('a browser with no JSON of WebAuthn of its own makes a passkey, as it signs in with one', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium has a virtual authenticator')
  await page.addInitScript(() => {
    for (const [of, name] of [[PublicKeyCredential, 'parseCreationOptionsFromJSON'], [PublicKeyCredential, 'parseRequestOptionsFromJSON'], [PublicKeyCredential.prototype, 'toJSON']] as const) Reflect.deleteProperty(of, name)
  })
  await authenticator(page)
  const who = await person(page)
  await signIn(page, who)
  await makePasskey(page)
  await signOut(page)
  await page.goto('/app/notes')
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await heading(page, 'Notes')
  expect(await page.evaluate(() => [Reflect.has(PublicKeyCredential, 'parseCreationOptionsFromJSON'), Reflect.has(PublicKeyCredential.prototype, 'toJSON')])).toEqual([false, false])
})

test('a new passkey says at once that it waits for the device, and what to do when nothing comes', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium has a virtual authenticator')
  await authenticator(page, false)
  await signIn(page, await person(page))
  await page.goto('/account/passkey')
  await expect(said(page)).toHaveText('')
  await page.getByRole('button', { name: 'Make the passkey' }).click()
  await expect(said(page)).toContainText('Waiting for your device')
  await expect(said(page)).toContainText('Does nothing come?')
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('a visitor makes an account with the code of the mail, and is in at the page they came for', async ({ page, watch }) => {
  watch.forgive(/40[01]/)
  const email = address()
  await signUp(page, email, `${email.replace(/@.*/, '')}2026`)
  await expect(field(page, 'Password')).toHaveAccessibleDescription(/not the name in your address or of this site, with numbers or without/)
  await signUp(page, email)
  await heading(page, 'Look at your mail')
  await expect(field(page, 'Code from the mail')).toBeFocused()
  await expect(field(page, 'Code from the mail')).toHaveAttribute('autocomplete', 'one-time-code')
  await field(page, 'Code from the mail').fill('00000000')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(field(page, 'Code from the mail')).toHaveAccessibleDescription(/The code is wrong/)
  await expect(field(page, 'Code from the mail')).toHaveValue('00000000')
  await fill([field(page, 'Code from the mail'), await mailed(page, email, 'verify')])
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page).toHaveURL('/app/notes')
  await heading(page, 'Notes')
})

test('the account says each moment by the clock of who reads it, and leads who lost a device to what to end', async ({ page }) => {
  const context = await page.context().browser()?.newContext({ ignoreHTTPSErrors: true, timezoneId: 'Asia/Ho_Chi_Minh' })
  if (context === undefined) throw new Error('no browser')
  const there = await context.newPage()
  await signIn(there, await person(page))
  await there.goto('/account')
  const time = there.locator('#sessions time').first()
  const at = new Date((await time.getAttribute('datetime')) ?? '')
  await expect(time).toHaveText(new Intl.DateTimeFormat('en-GB', { dateStyle: 'long', timeStyle: 'short', timeZone: 'Asia/Ho_Chi_Minh' }).format(at))
  await there.getByText('I lost a device').click()
  await there.getByRole('link', { name: 'Sign it out' }).click()
  await expect(there).toHaveURL('/account#sessions')
  await context.close()
})

test('the recovery codes are copied, sign in, and are made again', async ({ page, watch }) => {
  watch.forgive(/401/)
  await page.addInitScript(() => {
    const kept = window as unknown as { copied: string; full: boolean }
    Object.defineProperty(navigator, 'clipboard', {
      value: {
        writeText: (text: string) => {
          if (kept.full) return Promise.reject(new Error('no'))
          kept.copied = text
          return Promise.resolve()
        },
      },
    })
  })
  const copied = () => page.evaluate(() => (window as unknown as { copied: string }).copied)
  const who = await person(page)
  await signIn(page, who)
  await secondFactor(page, '/account')
  await expect(page.getByText('10 left.')).toBeVisible()
  const again = async () => {
    await page.getByRole('link', { name: 'Make new recovery codes' }).click()
    await expect(page.getByText('The codes you have now stop working at that moment.')).toBeVisible()
    await page.getByRole('button', { name: 'Make new recovery codes' }).dblclick()
    await expect(page.getByText('the ones you had before do not work any more')).toBeVisible()
    return codes(page)
  }
  const first = await again()
  expect(first).toHaveLength(10)
  await page.evaluate(() => {
    ;(window as unknown as { full: boolean }).full = true
  })
  await page.getByRole('button', { name: 'Copy the codes' }).click()
  await expect(said(page)).toHaveText(/The browser did not copy them/)
  await page.evaluate(() => {
    ;(window as unknown as { full: boolean }).full = false
  })
  await page.getByRole('button', { name: 'Copy the codes' }).click()
  await expect(said(page)).toHaveText(/The codes are copied/)
  expect(await copied()).toBe(first.join('\n'))
  await page.getByRole('button', { name: 'I have saved them, continue' }).click()
  await expect(page).toHaveURL('/account')

  const signInBy = async (word: string) => {
    await signOut(page)
    await page.goto('/login?return=%2Faccount')
    await password(page, who)
    await heading(page, 'Second factor')
    await page.getByLabel('Code').fill(word)
    await page.getByRole('button', { name: 'Continue' }).click()
  }
  await signInBy(first[0] ?? '')
  await expect(page.getByText('9 left.')).toBeVisible()
  const second = await again()
  await signInBy(first[1] ?? '')
  await expect(page.getByLabel('Code')).toHaveAccessibleDescription(/The code is wrong/)
  await page.getByLabel('Code').fill((second[0] ?? '').replaceAll('-', '').toLowerCase()) // as a person types it
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('9 left.')).toBeVisible()
})

test('a browser with no script gets the recovery codes, and new ones', async ({ page }) => {
  const context = await page.context().browser()?.newContext({ ignoreHTTPSErrors: true, javaScriptEnabled: false })
  if (context === undefined) throw new Error('no browser')
  const plain = await context.newPage()
  await plain.goto('/login?return=%2Faccount')
  await password(plain, await person(page))
  await plain.getByRole('button', { name: 'Set up a second factor' }).click()
  await plain.getByLabel('Code of your authenticator').fill(await codeBefore(await plain.locator('#totp_secret').innerText()))
  await plain.getByRole('button', { name: 'Turn it on and continue' }).click()
  await heading(plain, 'Keep your recovery codes')
  await expect(plain.getByRole('listitem')).toHaveCount(10)
  await expect(plain.getByRole('button', { name: 'Copy the codes' })).toBeHidden()
  await plain.getByRole('button', { name: 'I have saved them, continue' }).click()
  await plain.getByRole('link', { name: 'Make new recovery codes' }).click()
  await plain.getByRole('button', { name: 'Make new recovery codes' }).click()
  await expect(plain.getByText('the ones you had before do not work any more')).toBeVisible()
  await expect(plain.getByRole('listitem')).toHaveCount(10)
  await context.close()
})

test('the answer of the enrolment is lost, and the person comes to recovery codes all the same', async ({ page, watch }) => {
  watch.forgive(/409/)
  const who = await person(page)
  await signIn(page, who)
  const secret = await sendTwice(page)
  await heading(page, 'Your second factor is on')
  await expect(page.getByText('press “Make new recovery codes”')).toBeVisible()
  await page.getByRole('link', { name: 'Go to your account' }).click()
  await password(page, who)
  await page.getByLabel('Code').fill(code(secret))
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('link', { name: 'Make new recovery codes' }).click()
  await page.getByRole('button', { name: 'Make new recovery codes' }).click()
  await heading(page, 'Keep your recovery codes')
  expect(await codes(page)).toHaveLength(10)
})
