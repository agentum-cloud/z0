// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the browser tests of the lines of a rule share (lines.spec.ts, questions.spec.ts): a rule that is put in force by the API, the people of the shop, and the ways about its table.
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

export const lines = (page: Page) => main(page).getByRole('table', { name: 'The lines' })
/** The line in the table, as its cells say it. */
export const said = (page: Page, name: string) => lines(page).locator('tr', { has: page.locator('[data-line]').filter({ hasText: new RegExp(`^${name.replace(/[()]/g, '\\$&')}`) }) })
export const box = (page: Page) => page.getByRole('dialog', { name: /^When “/ })
/** The line that is open, by its name; and the one that is open, whatever it is called by now. */
export const line = (page: Page, name: string) => main(page).getByRole('region', { name, exact: true })
export const opened = (page: Page) => main(page).locator('[data-chosen]')
export async function choose(page: Page, name: string) {
  const button = said(page, name).locator('[data-line]')
  if ((await button.getAttribute('aria-expanded')) !== 'true') await button.press('Enter')
  await expect(button).toHaveAttribute('aria-expanded', 'true')
  await expect(line(page, name)).toBeVisible()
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

/** Adds a line, which stands open in the table then. */
export async function addALine(page: Page) {
  await main(page).getByRole('button', { name: 'Add a line' }).press('Enter')
  await expect(opened(page)).toBeFocused()
  return opened(page)
}
/** Presses a button of the line that is open. */
export const press = async (page: Page, name: string | RegExp) => { await opened(page).getByRole('button', { name, exact: true }).press('Enter') }
/** Ticks somebody in the list that is open in the line, by their name. */
export async function pick(page: Page, name: string) {
  const list = opened(page).locator('[data-who-list]')
  const option = list.getByRole('option', { name, exact: true })
  await expect(option).toBeVisible()
  await list.locator('[data-slot="command-input"]').fill(name)
  await expect(list.getByRole('listbox')).toHaveAttribute('aria-busy', 'false')
  await expect(option).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Enter')
  await expect(lines(page).locator('tr', { has: page.locator('[aria-expanded="true"]') }).locator('[data-cell="who"]')).toContainText(name)
}
/** Puts a card in the cell of when, and types its number. */
export async function amount(page: Page, name: string, number: string) {
  await press(page, name)
  const typed = opened(page).getByRole('group', { name, exact: true }).getByRole('textbox', { name: 'The value' })
  await expect(typed).toBeFocused()
  await page.keyboard.type(number)
}
/** Gives the line that is open its name. */
export async function nameIt(page: Page, name: string) {
  await opened(page).getByRole('textbox', { name: 'What this line is called' }).fill(name)
  await expect(line(page, name)).toBeVisible()
  return line(page, name)
}
/** The same of the line that was made beside the one that is open, and that has no name yet; the one that was open is open again. */
export async function nameOther(page: Page, name: string) {
  const was = (await opened(page).getAttribute('aria-label')) ?? ''
  const other = lines(page).locator('[data-line][aria-expanded="false"]').filter({ hasText: /^Line \d/ })
  await expect(other).toHaveCount(1)
  await other.press('Enter')
  await expect(opened(page)).toHaveAttribute('aria-label', /^Line \d/)
  await nameIt(page, name)
  await choose(page, was)
}
export const edit = async (page: Page, rule: string) => {
  await go(page, 'lan', `/decision_versions/new?decision_id=${rule}`)
  await expect(lines(page)).toBeVisible()
}
export async function save(page: Page) {
  await main(page).getByRole('button', { name: 'Check', exact: true }).press('Enter')
  await expect(main(page)).toContainText('It can be saved.')
  await expect(main(page)).not.toContainText('A line that opens nothing')
  await main(page).getByRole('button', { name: 'Save as a new version' }).press('Enter')
  await expect(page).toHaveURL(/\/app\/decision_versions\/[0-9a-f-]{36}$/)
  await expect(main(page)).toContainText('What changes')
}
