// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// An application that moved from https://lan-shop.test to https://lanshop.test and keeps its passkeys (WebAuthn Level 3 5.11): the browser's own part, which no
// test of the server sees. TestThePasskeysAfterAMoveInABrowser of examples/identity serves it at both names, and at a third that it does not name.
import type { Page } from '@playwright/test'
import { expect, test } from './page'
import { NO_PASSKEY, authenticator, heading, password, person } from './people'

const OLD = 'https://lan-shop.test'
const NEW = 'https://lanshop.test'

async function signInAt(page: Page, address: string): Promise<void> {
  await page.goto(`${address}/login?return=%2Faccount`)
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await heading(page, 'Your account')
  expect(new URL(page.url()).origin).toBe(address)
}

/** Signs a new person in with the password at the address, and makes their first passkey there. */
async function makeAt(page: Page, address: string): Promise<void> {
  await authenticator(page)
  const who = await person(page)
  await page.goto(`${address}/login?return=%2Faccount%2Fpasskey`)
  await password(page, who)
  await page.getByRole('button', { name: 'Make the passkey' }).click()
  await heading(page, 'Keep your recovery codes')
}

for (const [made, used] of [[OLD, NEW], [NEW, OLD]] as const) {
  test(`a passkey made at ${made} signs in at ${used}, and at no address the application does not name`, async ({ page }) => {
    await makeAt(page, made)
    await signInAt(page, used)
    await signInAt(page, made)

    // the same application at a name that is in no list: the browser refuses, and the server is asked for the options and for no sign-in
    const sent: string[] = []
    page.on('request', (request) => sent.push(`${request.method()} ${new URL(request.url()).pathname}`))
    await page.goto('https://other.test/login?return=%2Faccount')
    await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
    await expect(page.getByRole('alert')).toHaveText(NO_PASSKEY)
    await expect(page.getByRole('button', { name: 'Use a phone or a security key' })).toHaveCount(0) // (no key elsewhere would do either)
    expect(sent).toContain('POST /auth/login/passkey/options')
    expect(sent).not.toContain('POST /login/passkey')
  })
}

test('the file that the browser reads names the new address alone', async ({ page }) => {
  expect(await (await page.goto(`${OLD}/.well-known/webauthn`))?.json()).toEqual({ origins: [NEW] })
})
