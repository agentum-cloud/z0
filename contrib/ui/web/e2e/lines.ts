// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the browser tests of the lines of a rule share (lines.spec.ts, questions.spec.ts): a rule that is put in force by the API, the people of the shop, and the ways about its page.
import type { Browser, Page } from '@playwright/test'
import { type Who, go, main } from './choose'
import { call, expect } from './page'

export type Json = Readonly<Record<string, unknown>>
export const row = (key: string, title: string, effect: string, all: readonly unknown[], more: object = {}) => ({ key, title, when: { all }, then: { effect, ...more } })
export const asks = (...names: string[]) => ({ field: '$request.action', in: names })
export const is = (id: string) => ({ field: '$actor.id', eq: id })
export const OWNERS = { key: 'owners', title: 'Owners', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }

export async function people(page: Page): Promise<Record<'Bob' | 'Cara' | 'Dave', string>> {
  const items = (await call(page, 'GET', '/accounts')).body['items'] as { id: string; name: string }[]
  return Object.fromEntries(items.map(({ id, name }) => [name, id])) as Record<'Bob' | 'Cara' | 'Dave', string>
}

/** Puts a rule with these lines in force, and gives its id. */
export async function begin(page: Page, resource: string, rows: readonly unknown[], more: object = {}): Promise<string> {
  await go(page, 'lan', '/decisions')
  await expect(main(page)).toBeVisible()
  const [found] = (await call(page, 'GET', `/decisions?resource=${resource}`)).body['items'] as { id: string }[]
  const rule = found?.id ?? String((await call(page, 'POST', '/decisions', { name: `rule-of-${resource}`, resource })).body['id'])
  const table = { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows, ...more }
  const saved = await call(page, 'POST', '/decision_versions', { decision_id: rule, table })
  expect(saved.status, JSON.stringify(saved.body)).toBe(201)
  const { version } = (await call(page, 'GET', `/decisions/${rule}`)).body
  expect((await call(page, 'POST', `/decisions/${rule}/activate`, { active_version_id: saved.body['id'] }, Number(version))).status).toBe(200)
  return rule
}
export const activeOf = async (page: Page, rule: string): Promise<{ readonly rows: readonly Json[] }> => {
  const { active_version_id } = (await call(page, 'GET', `/decisions/${rule}`)).body
  return (await call(page, 'GET', `/decision_versions/${String(active_version_id)}`)).body['table'] as { rows: Json[] }
}
/** The browser of somebody else, who is signed in. */
export async function as(browser: Browser, who: Who): Promise<Page> {
  const page = await (await browser.newContext({ ignoreHTTPSErrors: true })).newPage()
  await go(page, who, '')
  return page
}

export const lines = (page: Page) => main(page).getByRole('navigation', { name: 'The lines' })
export const box = (page: Page) => page.getByRole('dialog', { name: /^When “/ })
export const line = (page: Page, name: string) => main(page).getByRole('region', { name, exact: true })
export async function choose(page: Page, name: string) {
  await lines(page).getByRole('link', { name: new RegExp(`^${name.replace(/[()]/g, '\\$&')}`) }).first().press('Enter')
  await expect(line(page, name)).toBeFocused()
  return line(page, name)
}
/** Presses a button that is on or off, with the keyboard, and waits until it is. */
export async function turn(page: Page, group: string, name: string, on: boolean) {
  const button = main(page).getByRole('group', { name: group, exact: true }).getByRole('button', { name, exact: true })
  await button.press('Enter')
  await expect(button).toHaveAttribute('aria-pressed', String(on))
}
/** Takes somebody of the list that has just been opened, by their name. */
export async function take(page: Page, name: string) {
  const list = page.locator('[data-slot="popover-content"] [data-slot="command-input"]')
  await expect(page.getByRole('option', { name, exact: true })).toBeVisible()
  await list.pressSequentially(name)
  await expect(page.getByRole('option', { name, exact: true })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('listbox')).toHaveAttribute('aria-busy', 'false')
  await page.keyboard.press('Enter')
}
export const look = async (page: Page, name: string) => {
  const folder = process.env['Z0_UI_PICTURES']
  // (Playwright takes a picture in WebKit with a <style> of its own, which the policy of the page blocks)
  if (folder !== undefined && page.context().browser()?.browserType().name() === 'chromium') await page.screenshot({ path: `${folder}/${name}-${String(page.viewportSize()?.width)}.png` })
}
