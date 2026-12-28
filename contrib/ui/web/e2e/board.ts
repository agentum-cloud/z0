// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The screens of examples/ui-page, an app that has a page of its own: a board of the repairs of a bicycle shop, built by the preset of the package.
import { randomUUID } from 'node:crypto'
import type { Page } from '@playwright/test'
import { type Screen, act, call, expect, onPhone } from './page'

/** The people of examples/ui-page/dev.go: ann repairs and is the one who says that a repair is finished, ben is at the front desk, kim has no line in the rule of the repairs. */
export type Who = 'ann' | 'ben' | 'kim'

export async function go(page: Page, who: Who, path: string) {
  return page.goto(`/login?as=${who}&return=${encodeURIComponent(`/app${path}`)}`)
}

export const column = (page: Page, title: string) => page.getByRole('region', { name: title })
export const card = (page: Page, number: string) => page.getByRole('listitem').filter({ has: page.getByRole('link', { name: number, exact: true }) })

/** Takes a bike in, as ben, which only the test that did it moves. */
export async function takeIn(page: Page) {
  await page.request.get('/login?as=ben')
  const name = `R-${randomUUID().slice(0, 8)}`
  const due = new Date(Date.now() + 86_400_000).toISOString().slice(0, 10)
  const { status, body } = await call(page, 'POST', '/repairs', { number: name, bike: 'Koga Miyata, bell', customer: 'Lan Trần', due_on: due })
  expect(status).toBe(201)
  return { name, path: `/repairs/${String(body['id'])}` }
}

/** Opens the board and waits until its cards are there. */
export async function showBoard(page: Page, who: Who = 'ann'): Promise<void> {
  await go(page, who, '/board')
  await expect(card(page, 'R-1041')).toBeVisible()
}

/** The first read of the board, answered in place of the app. */
const answered = (page: Page, items: readonly object[]) =>
  page.route(/\/app\/api\/repairs\?/, async (route) => {
    const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
    await route.fulfill({ response, json: { ...((await response.json()) as object), _items: items } })
  })

const refused = async (page: Page) => {
  await page.route('**/app/api/repairs/*/start', (route) => route.fulfill({ status: 403, contentType: 'application/problem+json', body: JSON.stringify({ status: 403, code: 'forbidden', title: '', decision: 'repairs', row: 'only-one-bike-at-a-time' }) }))
  await card(page, 'R-1041').getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('alertdialog')).toBeVisible()
  await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
}

export const BOARD: readonly Screen[] = [
  { name: 'the board', show: (page) => showBoard(page) },
  {
    name: 'the board while it is read',
    show: async (page) => {
      await page.route(/\/app\/api\/repairs\?/, () => undefined) // the answer never comes
      await go(page, 'ann', '/board')
      await expect(page.getByRole('heading', { level: 1, name: 'Board' })).toBeVisible()
    },
  },
  {
    name: 'the board with no bike in the shop',
    show: async (page) => {
      await answered(page, [])
      await go(page, 'ann', '/board')
      await expect(page.getByRole('heading', { name: 'No bike is in the shop' })).toBeVisible()
    },
  },
  {
    name: 'the board that cannot be read',
    show: async (page, watch) => {
      watch.forgive(/503/)
      await page.route(/\/app\/api\/repairs\?/, (route) => route.fulfill({ status: 503, contentType: 'application/problem+json', body: JSON.stringify({ code: 'unavailable', status: 503, title: 'Service Unavailable', detail: 'The database is starting.' }) }))
      await go(page, 'ann', '/board')
      await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
    },
  },
  {
    name: 'a move a rule refuses, open',
    show: async (page, watch) => {
      watch.forgive(/403/)
      await showBoard(page)
      await refused(page)
    },
  },
  {
    name: 'a move of a card that somebody moved first, open',
    show: async (page, watch) => {
      watch.forgive(/412/)
      const repair = await takeIn(page)
      await showBoard(page)
      await act(page, repair, 'POST', '/start', {})
      await card(page, repair.name).getByRole('button', { name: 'Start' }).click()
      await expect(page.getByRole('alertdialog')).toContainText('has changed since you last saw it')
      await expect(page.locator('[role="alertdialog"] [aria-disabled="true"]')).toHaveCount(0)
    },
  },
  {
    name: 'the board on a phone',
    show: async (page) => {
      await showBoard(page)
      await onPhone(page)
    },
  },
  {
    name: 'a page that is not theirs',
    show: async (page, watch) => {
      watch.forgive(/403/)
      await go(page, 'kim', '/board')
      await expect(page.getByRole('heading', { level: 1, name: 'This page is not yours to open' })).toBeVisible()
    },
  },
  {
    name: 'a page the bundle has no screen for',
    show: async (page) => {
      await showBoard(page) // signs in
      // the app says that it has one more page than its bundle was built with
      await page.route('**/app/board', async (route) => {
        const headers = { ...route.request().headers(), 'sec-fetch-site': 'none', 'sec-fetch-mode': 'navigate', 'sec-fetch-dest': 'document' }
        const response = await route.fetch({ headers })
        await route.fulfill({ response, body: (await response.text()).replace('"pages":[', '"pages":[{"path":"/parts","title":"Parts"},') })
      })
      await page.goto('/app/board')
      await expect(page.getByRole('heading', { name: 'This page cannot start' })).toBeVisible()
    },
  },
]
