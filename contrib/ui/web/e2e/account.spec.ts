// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// How a person gets in for the first time and looks after their own way in: an invitation, a forgotten password, a change of it and a second factor, on the
// pages of contrib/identity in examples/identity. (How each page looks, and what axe finds, is sign-in.spec.ts: it goes over PAGES.)
import type { Page } from '@playwright/test'
import { expect, test } from './page'
import { ANOTHER, OWNER, PASSWORD, accept, address, arrange, byOwner, change, codeBefore, fill, forgot, heading, invite, mailed, notes, older, password, person, reset, signIn, signOut } from './people'

const said = (page: Page) => page.getByRole('status')
const field = (page: Page, label: string) => page.getByLabel(label, { exact: true })
const OVER = /this invitation has been used, or it has ended/i

/** The browser of somebody else. */
async function elsewhere(page: Page): Promise<Page> {
  const context = await page.context().browser()?.newContext({ ignoreHTTPSErrors: true })
  if (context === undefined) throw new Error('no browser')
  return context.newPage()
}

for (const [where, viewport] of [['at a desk', { width: 1280, height: 720 }], ['on a phone', { width: 390, height: 844 }]] as const) {
  test(`an owner invites a person, who opens the link, chooses a password, signs in and is in the application, ${where}`, async ({ page }) => {
    await page.setViewportSize(viewport)
    const email = address()
    await signIn(page, OWNER, '/app/invitations')
    await page.getByRole('link', { name: 'New invitation' }).click()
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
    words.push(await said(page).innerText())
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
  await expect(said(page)).toHaveText('Your password is changed. Sign in with the new one. If you have a passkey or an authenticator app, you are asked for it after the password.')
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
