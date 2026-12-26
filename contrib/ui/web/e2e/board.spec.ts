// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A page of an application's own, in examples/ui-page: it is z0 UI in every way a person can see, and the rows decide who has it and what it offers.
import { BOARD, card, column, go, showBoard, takeIn } from './board'
import { lookAtAll } from './looks'
import { call, expect, test, truth } from './page'

lookAtAll(BOARD)

test('a card moves by what its record offers, and goes when the bike does', async ({ page }) => {
  const repair = await takeIn(page)
  await showBoard(page)
  const mine = card(page, repair.name)
  await expect(column(page, 'Waiting').getByRole('link', { name: repair.name })).toBeVisible()

  // with the keys: the focus goes with the card, so the next step is one Tab away
  await mine.getByRole('button', { name: 'Start' }).focus()
  await page.keyboard.press('Enter')
  await expect(column(page, 'In progress').getByRole('link', { name: repair.name })).toBeVisible()
  await expect(column(page, 'Waiting').getByRole('link', { name: repair.name })).toHaveCount(0)
  await expect(page.getByText(`Done: Start ${repair.name}`)).toBeVisible()
  await expect(page.getByRole('group', { name: `Actions: ${repair.name}` })).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(mine.getByRole('button', { name: 'Finish' })).toBeFocused()

  await mine.getByRole('button', { name: 'Finish' }).click()
  await expect(column(page, 'Ready to collect').getByRole('link', { name: repair.name })).toBeVisible()
  // one that takes something asks for it, by the form of z0
  await mine.getByRole('button', { name: `Actions: ${repair.name}` }).click()
  await page.getByRole('menuitem', { name: 'Reopen…' }).click()
  await page.getByRole('dialog').getByLabel(/^What to do/).fill('The bell is still loose.')
  await page.getByRole('dialog').getByRole('button', { name: 'Reopen' }).click()
  await expect(column(page, 'In progress').getByRole('link', { name: repair.name })).toBeVisible()
  await mine.getByRole('button', { name: 'Finish' }).click()
  // what cannot be taken back asks first, in the words of the application
  await mine.getByRole('button', { name: 'Hand over…' }).click()
  await expect(page.getByRole('alertdialog')).toContainText('The bike leaves the shop')
  await page.getByRole('button', { name: `Hand over ${repair.name}` }).click()
  await expect(mine).toHaveCount(0)
  expect(await truth(page, repair)).toMatchObject({ status: 'collected', version: 6 })
})

test('who is not the mechanic is not offered her step', async ({ page }) => {
  await showBoard(page, 'ben')
  const started = column(page, 'In progress')
  await expect(started.getByRole('link', { name: 'R-1045' })).toBeVisible()
  await expect(started.getByRole('button', { name: 'Finish' })).toHaveCount(0)
  await showBoard(page, 'ann')
  await expect(card(page, 'R-1045').getByRole('button', { name: 'Finish' })).toBeVisible()
})

test('the page stands before the lists in the menu and behind the approvals, is the first one, has its title, and leads to a record and to the form of a new one and back', async ({ page }) => {
  await go(page, 'ann', '')
  await expect(page).toHaveURL(/\/app\/board$/)
  await expect(page).toHaveTitle('Board · Northside Cycles')
  await expect(page.getByRole('navigation', { name: 'Main menu' }).getByRole('link')).toHaveText(['Approvals', 'Board', 'Repairs'])
  await expect(page.getByRole('navigation', { name: 'Where you are' })).toHaveText('Board')
  await page.getByRole('link', { name: 'R-1041' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'R-1041' })).toBeVisible()
  await page.goBack()
  await page.getByRole('link', { name: 'New repair' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'New repair' })).toBeVisible()
})

test('who has no need of the page has neither its entry nor the page', async ({ page, watch }) => {
  watch.forgive(/403/)
  const answer = await go(page, 'kim', '/board')
  expect(answer?.status()).toBe(403)
  const text = (await answer?.text()) ?? ''
  expect(text).toContain('"pages":[]')
  expect(text).not.toMatch(/Board|\/board/)
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('This page is not yours to open')
  await expect(page.getByRole('navigation', { name: 'Main menu' }).getByRole('link')).toHaveCount(0)
  expect((await call(page, 'GET', '/repairs')).status).toBe(403)
})

test('an app with a page its bundle was built without says which, on a page that can be read', async ({ page, watch }) => {
  await BOARD.find(({ name }) => name === 'a page the bundle has no screen for')?.show(page, watch)
  await expect(page.getByRole('alert')).toContainText('The app has a page at /parts, and the interface it ships has no screen for it.')
})
