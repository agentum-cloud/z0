// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The first day of a shop in which nobody may use anything yet (choice_test.go of contrib/ui): lan owns it, and bob, cara and dave help her. What its tests
// (choose.spec.ts) and its pictures (choose-pictures.spec.ts) share.
import { AxeBuilder } from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { call, expect, geometry } from './page'

export type Who = 'lan' | 'lan-ai' | 'lan-other' | 'bob' | 'bob-ai' | 'cara' | 'cara-ai' | 'dave'
export async function go(page: Page, who: Who, path: string): Promise<void> {
  await page.goto(`/login?as=${who}&return=${encodeURIComponent(`/app${path}`)}`)
}

export const main = (page: Page) => page.getByRole('main')
export const heading = (page: Page, name: string, level = 1) => page.getByRole('heading', { level, name, exact: true })
export const choice = (page: Page, name: string) => main(page).getByRole('radio', { name: new RegExp(`^${name}`) })

/** What only somebody who knows how it is built would understand. */
const INSIDE = /\b(polic(y|ies)|decisions?|deny|denied|rows?|scopes?|undefined|null)\b/i

/** Nothing that axe finds, nothing over anything or out of the window, and no word of the inside; `names` are of what z0 has rules of itself, on the page that lists them. */
export async function looksRight(page: Page, names = false): Promise<void> {
  // (an open box is what there is to be read and reached, and the page behind it was looked at before: as looks.ts has it)
  const box = page.getByRole('dialog')
  const axe = new AxeBuilder({ page })
  const { violations } = await ((await box.count()) === 0 ? axe : axe.include('[role="dialog"]').disableRules(['region', 'landmark-one-main', 'page-has-heading-one'])).analyze()
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((node) => node.html).join(' | ')}`)).toEqual([])
  await expect.poll(() => geometry(page)).toEqual([])
  // (the words for an AI lead to the page of the documents that is called policy.md)
  if (!names) expect((await main(page).innerText()).replace(/https:\S+\/docs\/\S+/g, '')).not.toMatch(INSIDE)
}

/** Ticks an answer with the keyboard. (The pointer of a test is quicker than a hand, and what it presses at one place within 300 ms is one double click to the page.) */
export async function tick(page: Page, name: string | RegExp): Promise<void> {
  const answer = main(page).getByRole('radio', { name })
  await answer.focus()
  await page.keyboard.press('Space')
  await expect(answer).toBeChecked()
}

/** Opens the page on which the rule of a resource is chosen. */
export async function chooseFor(page: Page, resource: string, many: string): Promise<void> {
  await go(page, 'lan', `/decisions/new?resource=${resource}`)
  await expect(heading(page, `Who may use ${many}?`)).toBeVisible()
  await expect(main(page).getByRole('radio').first()).toBeVisible()
}

/** Goes on to the page of the version that was saved, and gives its id. */
export async function readIt(page: Page): Promise<string> {
  await main(page).getByRole('button', { name: 'Next: read the rule' }).click()
  await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
  await expect(main(page).getByText('Not in force', { exact: true })).toBeVisible()
  await expect(heading(page, 'The whole version', 2)).toBeVisible()
  return new URL(page.url()).pathname.replace(/^.*\//, '')
}

/**
 * Puts the version on the page in force; the first one of a resource opens it, with a page that is loaded anew. With the keyboard: the button stands where "Next: read the
 * rule" stood, and a click there within 300 ms is the second one of a double click, which the page passes over.
 */
export async function putInForce(page: Page, /** Of a resource of the application's own, whose list the page then leads to. */ isOwn = true): Promise<void> {
  const asks = main(page).getByRole('button', { name: 'Put in force…' })
  await expect(asks).toBeEnabled() // (a key does not wait, as a click does, for what is said before the button)
  await asks.press('Enter')
  const yes = page.getByRole('alertdialog').getByRole('button', { name: 'Put in force', exact: true })
  await expect(yes).toHaveAttribute('aria-disabled', 'false')
  await expect(page.getByRole('alertdialog')).not.toContainText('What the page has no words for') // of a rule that the page wrote itself
  await yes.click()
  await expect(main(page).getByText('This version is in force.')).toBeVisible()
  if (isOwn) await expect(main(page).getByRole('link', { name: /^Go to / })).toBeVisible() // (which the page has once it is the one that was loaded anew)
  await page.waitForLoadState('load')
}

/** Chooses a rule for a resource and puts it in force, with what is there from the first. */
export async function openTo(page: Page, resource: string, many: string, name: string): Promise<void> {
  await chooseFor(page, resource, many)
  await choice(page, name).click()
  await readIt(page)
  await putInForce(page)
}

/** Puts somebody on the list of the members, as the owner does. */
export async function addMember(page: Page, name: string, position: 'helper' | 'manager'): Promise<void> {
  const accounts = (await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]
  const id = accounts.find((one) => one.name === name)?.id
  expect((await call(page, 'POST', '/members', { account_id: id, position })).status).toBe(201)
}
