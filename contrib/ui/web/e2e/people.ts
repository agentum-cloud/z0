// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the browser tests of the sign-in share: the people of examples/identity/web_test.go, the forms of the pages of contrib/identity, and those pages.
import { createHash, createHmac, randomUUID } from 'node:crypto'
import type { Locator, Page } from '@playwright/test'
import { type Screen, choose, expect } from './page'

export const PASSWORD = 'correct horse battery'
/** Another password than the one everybody begins with. */
export const ANOTHER = 'nine green bicycles'

export interface Person {
  readonly id: string
  readonly email: string
}

/** Makes a person with a password and one note. */
export async function person(page: Page): Promise<Person> {
  const email = `lan.${randomUUID().slice(0, 8)}@example.com`
  const made = await page.request.post(`/test/person?email=${encodeURIComponent(email)}`)
  expect(made.status()).toBe(200)
  return { id: await made.text(), email }
}

/** The owner the app is started with, who has the password of these tests. */
export const OWNER: Person = { id: '', email: 'owner@example.com' }

export const address = () => `minh.${randomUUID().slice(0, 8)}@example.com`

/** Does something to the app that no page does, by a route of the tests' own (examples/identity/web_test.go). */
export async function arrange(page: Page, what: 'mail' | 'end', about: Readonly<Record<string, string>>): Promise<string> {
  let said = ''
  await expect(async () => {
    const answer = await page.request.post(`/test/${what}?${new URLSearchParams(about).toString()}`)
    expect(answer.status()).toBe(200) // (a mail goes out after the answer that asked for it)
    said = await answer.text()
  }).toPass({ timeout: 20_000 })
  return said
}

/** What the newest mail to the address is about: a code, or the link of an invitation. */
export const mailed = (page: Page, to: string, purpose: 'invite' | 'reset' | 'verify') => arrange(page, 'mail', { to, purpose })

/** The owner does something through the API, as a program of theirs does with a login of this minute. */
export async function byOwner(page: Page, path: string, data: object = {}): Promise<void> {
  const login = await page.request.post('/auth/login', { data: { email: OWNER.email, password: PASSWORD } })
  const { access_token: token } = (await login.json()) as { readonly access_token: string }
  const headers = { Authorization: `Bearer ${token}` }
  const record = path.startsWith('/users/') ? await page.request.get(path.replace(/\/[^/]*$/, ''), { headers }) : undefined
  const done = await page.request.post(path, { data, headers: { ...headers, ...(record === undefined ? {} : { 'If-Match': record.headers()['etag'] ?? '' }) } })
  expect(done.status(), await done.text()).toBeLessThan(300)
}

/** Invites the address, and gives the link in the mail. */
export async function invite(page: Page, email: string): Promise<string> {
  await byOwner(page, '/invitations', { email })
  return mailed(page, email, 'invite')
}

/** Chooses a password on the page of an invitation, and sends it. */
export async function accept(page: Page, word: string): Promise<void> {
  await heading(page, 'Accept your invitation')
  await fill([page.getByLabel('Password', { exact: true }), word])
  await page.getByRole('button', { name: 'Accept the invitation' }).click()
}

/** Goes from the login to the page that sends a code, and asks for one. */
export async function forgot(page: Page, email: string): Promise<void> {
  await page.goto('/app/notes')
  await page.getByRole('link', { name: 'Forgot your password?' }).click()
  await heading(page, 'Forgot your password?')
  await fill([page.getByLabel('Email'), email])
  await page.getByRole('button', { name: 'Send the code' }).click()
}

/** Types the code of the mail and a new password, and sends them. */
export async function reset(page: Page, mail: string, word: string): Promise<void> {
  await heading(page, 'Choose a new password')
  await fill([page.getByLabel('Code from the mail'), mail], [page.getByLabel('New password'), word])
  await page.getByRole('button', { name: 'Set the new password' }).click()
}

/** Gives the person a passkey that no browser holds, for a page that lists it: only Chromium has an authenticator of its own to make one with. */
export async function keep(page: Page, who: Person, name: string): Promise<void> {
  expect((await page.request.post(`/test/passkey?${new URLSearchParams({ id: who.id, name }).toString()}`)).status()).toBe(200)
}

/** Opens the page of an account to make, from the sign-in, and sends the address with a password. */
export async function signUp(page: Page, email: string, word = PASSWORD): Promise<void> {
  await page.goto('/app/notes')
  await page.getByRole('link', { name: 'Create an account' }).click()
  await heading(page, 'Create an account')
  await fill([page.getByLabel('Email'), email], [page.getByLabel('Password', { exact: true }), word])
  await page.getByRole('button', { name: 'Send the code' }).click()
}

/** Gives the browser an authenticator that says yes to everything, or, with nobody there, one that waits: in Chromium alone. */
export async function authenticator(page: Page, there = true): Promise<void> {
  const devtools = await page.context().newCDPSession(page)
  await devtools.send('WebAuthn.enable')
  await devtools.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: there },
  })
}

/** Makes the first passkey of a person on the page of the account, with the name the page proposes or another, and goes on from the codes it brings. */
export async function makePasskey(page: Page, name?: string): Promise<void> {
  await page.goto('/account')
  await page.getByRole('link', { name: 'Add a passkey' }).click()
  await heading(page, 'Add a passkey')
  if (name !== undefined) await fill([page.getByLabel('Name'), name])
  await page.getByRole('button', { name: 'Make the passkey' }).click()
  await heading(page, 'Keep your recovery codes')
  await page.getByRole('button', { name: 'I have saved them, continue' }).click()
  await expect(page.getByRole('status')).toContainText('Your passkey is ready.')
}

/** The recovery codes on the page. */
export const codes = (page: Page) => page.locator('#recovery_codes code').allInnerTexts()

/** Opens the page that changes the password of somebody who has signed in. */
async function showChange(page: Page): Promise<Person> {
  const who = await person(page)
  await signIn(page, who)
  await page.goto('/account')
  await page.getByRole('link', { name: 'Change' }).click()
  await heading(page, 'Change your password')
  return who
}

/** Types the password of now and a new one, and sends them. */
export async function change(page: Page, now: string, next: string): Promise<void> {
  await fill([page.getByLabel('Password you have now'), now], [page.getByLabel('New password'), next])
  await page.getByRole('button', { name: 'Change the password' }).click()
}

/** Makes the sign-ins of the person eleven minutes old. */
export async function older(page: Page, who: Person): Promise<void> {
  expect((await page.request.post(`/test/older?id=${who.id}`)).status()).toBe(200)
}

/**
 * Fills fields until each holds its own text. WebKit moves the caret to the first field of the login a moment after the page is loaded (autofocus), and
 * a panel that closes gives the focus back a moment later: what a test types into another field at that moment goes elsewhere.
 */
export async function fill(...fields: readonly (readonly [Locator, string])[]): Promise<void> {
  await expect(async () => {
    for (const [field, text] of fields) await field.fill(text)
    for (const [field, text] of fields) await expect(field).toHaveValue(text, { timeout: 500 })
  }).toPass({ timeout: 10_000 })
}

/** Fills the form of the login page and sends it. */
export async function password(page: Page, who: Person, word = PASSWORD): Promise<void> {
  await fill([page.getByLabel('Email'), who.email], [page.getByLabel('Password', { exact: true }), word])
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
}

export const heading = (page: Page, name: string) => expect(page.getByRole('heading', { level: 1, name, exact: true })).toBeVisible()

/** The notes of the person are there: the head and their one note. */
export const notes = (page: Page) => expect(page.getByRole('row')).toHaveCount(2)

/** Signs in with the password, from the page of the app at `path`. */
export async function signIn(page: Page, who: Person, path = '/app/notes'): Promise<void> {
  await page.goto(path)
  await heading(page, 'Sign in')
  await password(page, who)
  await expect(page).toHaveURL(new RegExp(`${path.replaceAll('?', '\\?')}$`))
  await page.waitForLoadState() // (the address is there before the page is, and on a slow machine WebKit lost the next one that was asked for in between)
}

/** The code of an authenticator (RFC 6238) for a secret in letters, `steps` steps of 30 seconds from now. */
export function code(secret: string, steps = 0): string {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  const bits = Array.from(secret, (letter) => alphabet.indexOf(letter).toString(2).padStart(5, '0')).join('')
  const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((byte) => Number.parseInt(byte, 2)))
  const counter = Buffer.alloc(8)
  counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000) + steps))
  const mac = createHmac('sha1', key).update(counter).digest()
  const at = (mac.at(-1) ?? 0) & 15
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1_000_000).padStart(6, '0')
}

const MFA = 'http://schemas.openid.net/pape/policies/2007/06/multi-factor'

/** Opens the enrolment of a second factor, from the login that says the person has none, and gives the secret the page shows. */
async function setUp(page: Page, back = '/app/notes'): Promise<string> {
  await page.goto(`/login?${new URLSearchParams({ return: back, acr_values: MFA }).toString()}`)
  await page.getByRole('button', { name: 'Set up a second factor' }).click()
  await heading(page, 'Set up a second factor')
  return page.locator('#totp_secret').innerText()
}

/** The code of the step before, which is taken until this step ends: read when there is room in the step to type it and send it, on a slow machine too. */
export async function codeBefore(secret: string): Promise<string> {
  await expect.poll(() => 30 - ((Date.now() / 1000) % 30), { message: 'a step with room in it', timeout: 25_000, intervals: [250] }).toBeGreaterThan(15)
  return code(secret, -1)
}

/** Sets a second factor up to its end, with the code of the step before, so that the code of this step still signs in. */
export async function secondFactor(page: Page, back = '/app/notes'): Promise<string> {
  const secret = await setUp(page, back)
  await page.getByLabel('Code of your authenticator').fill(await codeBefore(secret))
  await page.getByRole('button', { name: 'Turn it on and continue' }).click()
  await heading(page, 'Keep your recovery codes')
  await page.getByRole('button', { name: 'I have saved them, continue' }).click()
  await expect(page).toHaveURL(new RegExp(`${back}$`))
  await page.waitForLoadState()
  return secret
}

/** Sends the form of the enrolment twice, the first answer lost on its way: the server has done what was asked, and this browser has no word of it. */
export async function sendTwice(page: Page): Promise<string> {
  const secret = await setUp(page, '/account')
  await page.getByLabel('Code of your authenticator').fill(await codeBefore(secret))
  let done = false
  await page.route('**/mfa/enrol', async (route) => {
    if (done) {
      await route.continue()
      return
    }
    expect((await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })).status()).toBe(200)
    done = true
    await route.fulfill({ status: 204 }) // a browser stays where it is
  })
  const button = page.getByRole('button', { name: 'Turn it on and continue' })
  await button.click()
  await expect.poll(() => done).toBe(true)
  await page.context().clearCookies({ name: '__Host-z0_session' }) // (the answer that was lost had the new one)
  await button.click()
  return secret
}

/** A browser that cannot make or use a passkey: it has neither name of WebAuthn, as the WebKit of Playwright on Linux. */
export const noCeremony = (page: Page) =>
  page.addInitScript(() => {
    Object.defineProperty(window, 'PublicKeyCredential', { value: undefined, configurable: true })
    Object.defineProperty(navigator, 'credentials', { value: undefined, configurable: true })
  })

/** What a page asked the browser for when a passkey was to sign in: the place it is looked for, and the challenge. */
interface Asked {
  readonly at: string
  readonly challenge: string
}

/**
 * Notes what the pages ask of the browser's passkeys from now on. `none` answers in its place, as a device with no passkey does: the two names of WebAuthn
 * are the test's own then, so the script of the page runs alike in a browser that has none.
 */
export async function ceremonies(page: Page, none = false): Promise<() => Promise<readonly Asked[]>> {
  await page.addInitScript((isNone) => {
    if (isNone) {
      Object.defineProperty(window, 'PublicKeyCredential', { value: { getClientCapabilities: () => Promise.resolve({ immediateGet: true }) }, configurable: true })
      Object.defineProperty(navigator, 'credentials', { value: { get: () => Promise.reject(new DOMException('', 'NotAllowedError')) }, configurable: true })
    }
    const get = navigator.credentials.get.bind(navigator.credentials)
    Object.defineProperty(navigator.credentials, 'get', {
      value: (options: CredentialRequestOptions & { readonly uiMode?: string }) => {
        const challenge = options.publicKey?.challenge
        const asked: Asked = { at: options.uiMode ?? 'anywhere', challenge: challenge instanceof Uint8Array ? Array.from(challenge).join() : '' }
        sessionStorage.setItem('asked', JSON.stringify([...(JSON.parse(sessionStorage.getItem('asked') ?? '[]') as Asked[]), asked])) // (it is there on the next page too)
        return get(options)
      },
    })
  }, none)
  return () => page.evaluate(() => JSON.parse(sessionStorage.getItem('asked') ?? '[]') as Asked[])
}

/** What the login says after a press that brought no passkey. */
export const NO_PASSKEY = 'No passkey was used. Try again, or sign in with your password. There may be none for this application on this device: you add one under “Your account”.'

export async function signOut(page: Page): Promise<void> {
  await page.goto('/end_session')
  await heading(page, 'Sign out?')
  await page.getByRole('button', { name: 'Sign out' }).click()
  await heading(page, 'Signed out')
}

/** Makes an API key of the person's, as a program of theirs does, and gives its id. */
export async function keyOf(page: Page, who: Person): Promise<string> {
  const login = await page.request.post('/auth/login', { data: { email: who.email, password: PASSWORD } })
  const { access_token: token } = (await login.json()) as { readonly access_token: string }
  const made = await page.request.post('/api_keys', {
    data: { name: 'The till of the shop', kind: 'agent', scopes: 'notes:read', audience: new URL(login.url()).origin },
    headers: { Authorization: `Bearer ${token}` },
  })
  expect(made.status(), await made.text()).toBe(201)
  return ((await made.json()) as { readonly id: string }).id
}

/** The page of a record, once it is whole. */
async function showRecordAt(page: Page, path: string): Promise<void> {
  await page.goto(`/app${path}`)
  await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

/** Signs an administrator in and opens the account of somebody else, or their own. */
export async function showAccount(page: Page, whose: 'colleague' | 'own' = 'colleague'): Promise<Person> {
  const admin = await person(page)
  const who = whose === 'own' ? admin : await person(page)
  await signIn(page, admin)
  await showRecordAt(page, `/users/${who.id}`)
  await heading(page, who.email)
  return who
}

/** Opens a run of a flow that a rule has stopped. */
export async function showStoppedRun(page: Page): Promise<void> {
  const who = await person(page)
  await signIn(page, who)
  const run = await page.request.post(`/test/run?id=${who.id}`)
  expect(run.status()).toBe(200)
  await page.goto(`/app/flow_runs/${await run.text()}`)
  await expect(page.getByRole('heading', { level: 2, name: 'Why it stopped' })).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
}

/** Presses an action of the record on screen that asks first, by its button or in the menu of the others, and gives the question. */
export async function ask(page: Page, action: string): Promise<Locator> {
  const button = page.getByRole('main').getByRole('button', { name: `${action}…` })
  if (await button.isVisible()) await button.click()
  else await choose(page, `${action}…`)
  const question = page.getByRole('alertdialog')
  await expect(question).toContainText(action)
  await expect(question.locator('[aria-disabled="true"]')).toHaveCount(0) // (it takes no press before it can have been read)
  await expect(page.getByRole('menu')).toHaveCount(0)
  return question
}

/** The records of the system that a person acts on: each opened anew, with people and records of its own. */
export const RECORDS: readonly Screen[] = [
  {
    name: 'the account of a colleague',
    part: 'main',
    show: async (page) => {
      await showAccount(page)
    },
  },
  {
    name: 'a session',
    part: 'main',
    show: async (page) => {
      await signIn(page, await person(page))
      await page.goto('/app/sessions')
      await page.locator('a[data-row]').first().click()
      await expect(page.getByRole('heading', { level: 2, name: 'Details' })).toBeVisible()
      await expect(page.getByText('Loading')).toHaveCount(0)
    },
  },
  {
    name: 'an API key',
    part: 'main',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await showRecordAt(page, `/api_keys/${await keyOf(page, who)}`)
    },
  },
  { name: 'a stopped run', part: 'main', show: showStoppedRun },
]

/** The address of an application that asks to act for the person: the client of the application itself, or another one, which asks for more (examples/identity/web_test.go adds both). */
export function application(client = 'notes', scope = 'openid'): string {
  const challenge = createHash('sha256').update(randomUUID()).digest('base64url')
  const asked = { response_type: 'code', client_id: client, redirect_uri: 'http://localhost:3000/callback', scope, state: 's', code_challenge: challenge, code_challenge_method: 'S256' }
  return `/authorize?${new URLSearchParams(asked).toString()}`
}

export interface SignInPage {
  readonly name: string
  /** Opens the page; `forgive` takes the lines the browser writes for an answer that is no 200. */
  readonly show: (page: Page, watch: { readonly forgive: (line: RegExp) => void }) => Promise<void>
}

/** Every page of contrib/identity, each for a person of its own. */
export const PAGES: readonly SignInPage[] = [
  {
    name: 'login',
    show: async (page) => {
      await page.goto('/app/notes')
      await heading(page, 'Sign in')
    },
  },
  {
    name: 'login-failed',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await page.goto('/app/notes')
      await password(page, await person(page), 'not the password')
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'login-no-factor',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await page.goto(`/login?${new URLSearchParams({ return: '/app/notes', acr_values: MFA }).toString()}`)
      await expect(page.getByText('You have no second factor yet.')).toBeVisible()
    },
  },
  {
    name: 'second-factor',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await secondFactor(page)
      await page.goto('/login?return=%2Fapp%2Fnotes')
      await password(page, who)
      await heading(page, 'Second factor')
    },
  },
  {
    name: 'second-factor-failed',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await PAGES[3]?.show(page, watch)
      await page.getByLabel('Code').fill('000000')
      await page.getByRole('button', { name: 'Continue' }).click()
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'login-no-passkey',
    show: async (page) => {
      await ceremonies(page, true)
      await page.goto('/app/notes')
      await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
      await expect(page.getByRole('button', { name: 'Use a phone or a security key' })).toBeVisible()
    },
  },
  {
    name: 'second-factor-no-passkey',
    show: async (page) => {
      const who = await person(page)
      await keep(page, who, 'My phone')
      await ceremonies(page, true)
      await page.goto('/app/notes')
      await password(page, who)
      await heading(page, 'Second factor')
      await page.getByRole('button', { name: 'Use a passkey' }).click()
      await expect(page.getByRole('button', { name: 'Use a phone or a security key' })).toBeVisible()
    },
  },
  {
    name: 'enrolment',
    show: async (page) => {
      await signIn(page, await person(page))
      await setUp(page)
    },
  },
  {
    name: 'recovery-codes',
    show: async (page) => {
      await signIn(page, await person(page))
      const secret = await setUp(page)
      await page.getByLabel('Code of your authenticator').fill(code(secret))
      await page.getByRole('button', { name: 'Turn it on and continue' }).click()
      await heading(page, 'Keep your recovery codes')
    },
  },
  {
    name: 'recovery-codes-new',
    show: async (page) => {
      await signIn(page, await person(page))
      await secondFactor(page)
      await page.goto('/account/codes')
      await heading(page, 'Make new recovery codes')
    },
  },
  {
    name: 'recovery-codes-made-again',
    show: async (page) => {
      await signIn(page, await person(page))
      await secondFactor(page)
      await page.goto('/account/codes')
      await page.getByRole('button', { name: 'Make new recovery codes' }).click()
      await heading(page, 'Keep your recovery codes')
    },
  },
  {
    name: 'enrolment-sent-twice',
    show: async (page, watch) => {
      watch.forgive(/409/)
      await signIn(page, await person(page))
      await sendTwice(page)
      await heading(page, 'Your second factor is on')
    },
  },
  {
    name: 'consent',
    show: async (page) => {
      await page.goto(application('assistant', 'openid notes:list notes:read notes:create notes:patch sessions:list'))
      await password(page, await person(page))
      await heading(page, 'Allow access?')
      await expect(page.getByRole('listitem').filter({ hasText: /^List notes$/ })).toBeVisible()
      await expect(page.getByRole('listitem').filter({ hasText: /^View note$/ })).toBeVisible()
    },
  },
  {
    name: 'consent-of-an-ai',
    show: async (page) => {
      await page.goto(application('ai', '')) // (it may name none: then it asks for all it may)
      await password(page, await person(page))
      await heading(page, 'Allow access?')
      await expect(page.getByRole('main')).toContainText('An AI on this device asks to use your account in')
      await expect(page.getByRole('main')).toContainText('Another program on this device could pose as this one. Allow it only if you expected this page now. Never send anybody the address you come to after Allow.')
      await expect(page.getByRole('main')).toContainText('It cannot put a rule or a flow in force.')
      await expect(page.getByRole('listitem')).toHaveText(['read the rules of Notes', 'read the flows of Notes', 'try the rules of Notes', 'write drafts of rules for Notes', 'write drafts of flows for Notes', 'stay connected when you are away'])
    },
  },
  {
    name: 'consent-of-an-ai-exact',
    show: async (page) => {
      await page.goto(application('ai', ''))
      await password(page, await person(page))
      await page.getByText('The exact names').press('Enter')
      await expect(page.getByText('decision_versions:create decisions:create')).toBeVisible()
    },
  },
  {
    name: 'sign-up',
    show: async (page) => {
      await page.goto('/app/notes')
      await page.getByRole('link', { name: 'Create an account' }).click()
      await heading(page, 'Create an account')
    },
  },
  {
    name: 'sign-up-refused',
    show: async (page, watch) => {
      watch.forgive(/400/)
      await signUp(page, address(), 'password')
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'sign-up-code',
    show: async (page) => {
      await signUp(page, address())
      await heading(page, 'Look at your mail')
    },
  },
  {
    name: 'second-factor-lost',
    show: async (page, watch) => {
      await PAGES[3]?.show(page, watch)
      await page.getByText('You have none of these any more?').click()
    },
  },
  {
    name: 'account-with-nothing',
    show: async (page) => {
      await signIn(page, await person(page))
      await page.goto('/account')
      await heading(page, 'Your account')
    },
  },
  {
    name: 'account-with-a-passkey',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await keep(page, who, 'My phone')
      await page.goto('/account')
      await expect(page.getByText('This is your only passkey.')).toBeVisible()
    },
  },
  {
    name: 'account-with-both',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await secondFactor(page)
      await keep(page, who, 'My phone')
      await keep(page, who, 'The password manager of the office, on the computer at the front desk')
      await page.goto('/account')
      await expect(page.getByRole('link', { name: 'Remove My phone' })).toBeVisible()
    },
  },
  {
    name: 'passkey-new',
    show: async (page) => {
      await signIn(page, await person(page))
      await page.goto('/account/passkey')
      await heading(page, 'Add a passkey')
    },
  },
  {
    name: 'passkey-no-ceremony',
    show: async (page) => {
      await noCeremony(page)
      await signIn(page, await person(page))
      await page.goto('/account/passkey')
      await expect(page.getByText('This browser cannot make a passkey.')).toBeVisible()
    },
  },
  {
    name: 'passkey-rename',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await keep(page, who, 'My phone')
      await page.goto('/account')
      await page.getByRole('link', { name: 'Rename My phone' }).click()
      await heading(page, 'Rename this passkey')
    },
  },
  {
    name: 'passkey-remove',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await secondFactor(page)
      await keep(page, who, 'My phone')
      await page.goto('/account')
      await page.getByRole('link', { name: 'Remove My phone' }).click()
      await heading(page, 'Remove this passkey?')
    },
  },
  {
    name: 'login-for-a-passkey',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await older(page, who)
      await page.goto('/account/passkey')
      await expect(page.getByRole('status')).toBeVisible()
    },
  },
  {
    name: 'account',
    show: async (page) => {
      await signIn(page, await person(page))
      await secondFactor(page)
      await page.goto('/account')
      await heading(page, 'Your account')
    },
  },
  {
    name: 'account-with-an-app',
    show: async (page, watch) => {
      watch.forgive(/refused|could not connect/i) // (no application answers at the address the consent leads to)
      await signIn(page, await person(page))
      await secondFactor(page)
      await page.goto(application())
      const gone = page.waitForEvent('requestfailed', (request) => request.url().startsWith('http://localhost:3000/'))
      await page.getByRole('button', { name: 'Allow' }).click()
      await gone
      await expect(async () => {
        await page.goto('/account')
        await expect(page.locator('#apps summary bdi')).toHaveText('notes', { timeout: 2000 })
      }).toPass() // (the page of the failed address may still be on its way)
      await expect(page.locator('#apps')).toContainText('Application name unavailable')
      await page.locator('#apps summary').click()
      await expect(page.getByRole('button', { name: /^Disconnect notes at / })).toBeVisible()
    },
  },
  {
    name: 'account-signed-out',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await page.goto('/account')
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'login-to-set-up',
    show: async (page) => {
      const who = await person(page)
      await signIn(page, who)
      await older(page, who)
      await page.goto('/account')
      await page.getByRole('button', { name: 'Set up a second factor' }).click()
      await expect(page.getByRole('status')).toBeVisible()
    },
  },
  {
    name: 'password',
    show: async (page) => {
      await showChange(page)
    },
  },
  {
    name: 'password-wrong',
    show: async (page, watch) => {
      watch.forgive(/403/)
      await showChange(page)
      await change(page, 'not the password', ANOTHER)
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'password-weak',
    show: async (page, watch) => {
      watch.forgive(/400/)
      const who = await showChange(page)
      await change(page, PASSWORD, who.email.replace(/@.*/, ''))
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'password-changed',
    show: async (page) => {
      await showChange(page)
      await change(page, PASSWORD, ANOTHER)
      await expect(page.getByRole('status')).toBeVisible()
    },
  },
  {
    name: 'forgot',
    show: async (page) => {
      await page.goto('/forgot')
      await heading(page, 'Forgot your password?')
    },
  },
  {
    name: 'forgot-no-address',
    show: async (page, watch) => {
      watch.forgive(/400/)
      await forgot(page, 'minh@example') // (a browser takes it for an address)
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'reset',
    show: async (page) => {
      await forgot(page, address())
      await heading(page, 'Choose a new password')
    },
  },
  {
    name: 'reset-another-code',
    show: async (page) => {
      await forgot(page, address())
      await page.getByRole('button', { name: 'Send another code' }).click()
      await expect(page.getByText('Use the one in the newest mail')).toBeVisible()
    },
  },
  {
    name: 'reset-wrong-code',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await forgot(page, address())
      await reset(page, '00000000', ANOTHER)
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'reset-weak',
    show: async (page, watch) => {
      watch.forgive(/400/)
      const email = address()
      await forgot(page, email)
      await reset(page, '00000000', email.replace(/@.*/, ''))
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'reset-done',
    show: async (page) => {
      const { email } = await person(page)
      await forgot(page, email)
      await reset(page, await mailed(page, email, 'reset'), ANOTHER)
      await expect(page.getByRole('status')).toBeVisible()
    },
  },
  {
    name: 'invitation',
    show: async (page) => {
      await page.goto(await invite(page, address()))
      await heading(page, 'Accept your invitation')
    },
  },
  {
    name: 'invitation-weak',
    show: async (page, watch) => {
      watch.forgive(/400/)
      const email = address()
      await page.goto(await invite(page, email))
      await accept(page, email.replace(/@.*/, ''))
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'invitation-accepted',
    show: async (page) => {
      await page.goto(await invite(page, address()))
      await accept(page, ANOTHER)
      await expect(page.getByRole('status')).toBeVisible()
    },
  },
  {
    name: 'invitation-over',
    show: async (page, watch) => {
      watch.forgive(/401/)
      await page.goto('/invitation?token=used&client_id=notes')
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
  {
    name: 'sign-out',
    show: async (page) => {
      await signIn(page, await person(page))
      await page.goto('/end_session')
      await heading(page, 'Sign out?')
    },
  },
  {
    name: 'signed-out',
    show: async (page) => {
      await signIn(page, await person(page))
      await signOut(page)
    },
  },
  {
    name: 'error',
    show: async (page, watch) => {
      watch.forgive(/400/)
      await page.goto('/login?request=gone')
      await expect(page.getByRole('alert')).toBeVisible()
    },
  },
]
