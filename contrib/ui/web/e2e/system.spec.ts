// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The records of the system that a person acts on, in examples/identity: an account, a session, an API key and a stopped run of a flow. Whatever is
// offered there works, what cannot be taken back is asked first, and what belongs to a page of the sign-in is not offered.
import type { Page } from '@playwright/test'
import { expect, geometry, pressEveryControl, test } from './page'
import { RECORDS, ask, keyOf, person, showAccount, showStoppedRun, signIn } from './people'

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
      await expect(main).toContainText('use the API with a direct sign-in from the last 10 minutes. Permissions still apply.')
      const guide = main.getByRole('link', { name: 'Making a key' })
      const config = JSON.parse(await page.locator('#z0-ui').textContent() ?? '{}') as { release?: string }
      await expect(guide).toHaveAttribute('href', `https://github.com/agentum-cloud/z0/blob/${config.release ?? 'main'}/docs/identity.md#making-a-key`)
      await guide.focus()
      await expect(guide).toBeFocused()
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
