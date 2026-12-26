// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Nothing the page asks or says is out of reach: of an eye that follows a line while the page comes, of whoever sets the text large, uses the keyboard, a
// contrast theme or a small phone, and on paper. The amounts are written as the person writes them.
import type { Locator, Page } from '@playwright/test'
import { call, expect, field, geometry, inLargeText, onPhone, open, screenOf, scrollToRow30, showList, showLongActions, showPhoneList, showRecord, test } from './page'

const DESK = { width: 1440, height: 900 }
const names = (page: Page) => page.locator('a[data-row]')

for (const [where, viewport] of [['on a desk', DESK], ['on a phone', { width: 390, height: 844 }]] as const) {
  test(`a list hardly moves while it loads, ${where}`, async ({ page, browserName }) => {
    test.skip(browserName === 'webkit', 'WebKit does not measure how much a page moves')
    await page.setViewportSize(viewport)
    await page.addInitScript(() => {
      const moved: number[] = []
      Object.assign(window, { z0Moved: moved })
      new PerformanceObserver((list) => {
        for (const entry of list.getEntries()) moved.push((entry as unknown as { value: number }).value)
      }).observe({ type: 'layout-shift', buffered: true })
    })
    // as on a slow line: the rows come after the frame, and the names of the customers after the rows
    for (const [path, ms] of [['**/app/api/orders?*', 300], ['**/app/api/customers?id_in=*', 600]] as const) {
      await page.route(path, async (route) => {
        await new Promise((resolve) => setTimeout(resolve, ms))
        await route.continue()
      })
    }
    await open(page, 'alice', '/orders')
    await expect(names(page)).toHaveCount(50)
    await expect(page.getByText('Loading').first()).toBeAttached() // the names are not there yet
    await expect(page.getByText('Loading')).toHaveCount(0)
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    const moved = await page.evaluate(() => (window as unknown as { z0Moved: number[] }).z0Moved)
    expect(moved.reduce((sum, one) => sum + one, 0), `the movements ${moved.join(', ')}`).toBeLessThan(0.05)
  })
}

test('the headers of a list stay while its rows go by, over no menu and over nothing that has the focus', async ({ page }) => {
  await page.setViewportSize(DESK)
  await showList(page)
  await scrollToRow30(page)
  const header = page.getByRole('columnheader', { name: 'Total' })
  await expect.poll(async () => (await header.boundingBox())?.y).toBe(0)
  const over = (at: Locator) => at.evaluate((e) => {
    const { left, top, width, height } = e.getBoundingClientRect()
    const seen = document.elementFromPoint(left + width / 2, top + height / 2)
    return seen !== null && (e === seen || e.contains(seen))
  })
  expect(await over(header)).toBe(true)
  // and nothing of a row is seen through them
  expect(await page.locator('thead').evaluate((e) => {
    const [canvas, { backgroundColor }] = [document.createElement('canvas').getContext('2d'), getComputedStyle(e)]
    if (canvas === null) return -1
    canvas.fillStyle = backgroundColor
    canvas.fillRect(0, 0, 1, 1)
    return canvas.getImageData(0, 0, 1, 1).data[3]
  })).toBe(255)

  // the menu of a row that is half under the headers opens over them
  const button = page.getByRole('row').nth(28).getByRole('button', { name: /^Actions/ })
  await button.evaluate((e) => {
    window.scrollBy(0, e.getBoundingClientRect().top - 44)
  })
  await button.click()
  await expect(page.getByRole('menu')).toBeVisible()
  expect(await over(page.getByRole('menuitem').first())).toBe(true)
  await page.keyboard.press('Escape')

  // whoever goes back up by the keyboard sees where they are
  const low = (await header.boundingBox())?.height ?? 0
  for (const row of [20, 12, 3]) {
    const link = names(page).nth(row)
    await link.focus()
    expect((await link.boundingBox())?.y).toBeGreaterThan(low)
    expect(await over(link)).toBe(true)
  }

  // sorted from where one is
  const updated = page.getByRole('columnheader', { name: 'Updated' })
  await updated.getByRole('button').click()
  await expect(updated).toHaveAttribute('aria-sort', 'descending')
})

test('in a contrast theme the focus is seen on every kind of control, and the chosen one among choices', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'WebKit has no contrast themes')
  await page.emulateMedia({ forcedColors: 'active' })
  const line = (at: Locator) => at.evaluate((e) => {
    const { outlineStyle, outlineWidth, outlineColor } = getComputedStyle(e)
    return `${outlineStyle} ${outlineWidth}${outlineColor === 'rgba(0, 0, 0, 0)' ? ' of no colour' : ''}`
  })
  const seen = async (at: Locator) => {
    await page.keyboard.press('Shift') // (by the keyboard, as the browser tells it)
    await at.focus()
    expect(await line(at)).toBe('solid 2px')
  }
  await showList(page)
  await seen(page.getByRole('button', { name: 'Columns' }))
  await seen(page.getByRole('searchbox'))
  await page.getByRole('button', { name: 'Columns' }).press('Enter')
  await expect(page.getByRole('menuitemcheckbox').first()).toBeFocused()
  expect(await line(page.getByRole('menuitemcheckbox').first())).toBe('solid 2px')
  await page.keyboard.press('Escape')

  await page.getByRole('button', { name: 'Placed at' }).click()
  await page.getByRole('button', { name: 'Today' }).click()
  await page.getByRole('button', { name: /^Placed at/ }).first().click()
  const ground = (name: string) => page.getByRole('button', { name, exact: true }).evaluate((e) => getComputedStyle(e).backgroundColor)
  await expect(page.getByRole('button', { name: 'Today' })).toHaveAttribute('aria-pressed', 'true')
  expect(await ground('Today')).not.toBe(await ground('Last 7 days'))
  await page.keyboard.press('Escape')

  await open(page, 'lan', '/claims/new')
  await seen(field(page, 'Number'))
  await seen(field(page, 'Story'))
  await seen(page.getByRole('radio', { name: 'Yes' }).first())
  await seen(page.getByRole('combobox', { name: /^Reason/ }))
})

test('the focus is a line of the full colour of the ring in every theme', async ({ page }) => {
  await showList(page)
  const button = page.getByRole('button', { name: 'Columns' })
  await page.keyboard.press('Shift')
  await button.focus()
  const [line, ring] = await button.evaluate((e) => {
    const probe = document.createElement('i')
    probe.style.color = 'var(--ring)'
    document.body.append(probe)
    const { outlineColor, outlineStyle, outlineWidth } = getComputedStyle(e)
    const said = [`${outlineStyle} ${outlineWidth} ${outlineColor}`, getComputedStyle(probe).color] as const
    probe.remove()
    return said
  })
  expect(line).toBe(`solid 2px ${ring}`)
})

test('the long name of an action is read whole on the narrowest phone, before it is pressed', async ({ page }) => {
  await showLongActions(page)
  await onPhone(page, { width: 320, height: 640 })
  const button = page.getByRole('button', { name: 'Release to the warehouse' })
  await expect(button).toBeInViewport()
  for (const one of await page.locator('[data-over="true"] button').all()) {
    expect(await one.evaluate((e) => [e, ...e.querySelectorAll('*')].every((part) => part.scrollWidth <= part.clientWidth + 1 || getComputedStyle(part).overflowX === 'visible') && e.scrollWidth <= e.clientWidth + 1)).toBe(true)
  }
  await expect.poll(() => geometry(page)).toEqual([])
})

test('with the text at twice its size no word of a heading is broken and nothing is cut', async ({ page }) => {
  const lines = () =>
    page.getByRole('main').getByRole('heading', { level: 1 }).evaluate((e) => {
      const [text, range] = [document.createTreeWalker(e, NodeFilter.SHOW_TEXT).nextNode(), document.createRange()]
      if (text === null) return ['no text']
      const broken: string[] = []
      for (const { 0: word, index } of (text.textContent ?? '').matchAll(/\S+/g)) {
        range.setStart(text, index)
        range.setEnd(text, index + word.length)
        if (new Set([...range.getClientRects()].map(({ top }) => top)).size > 1) broken.push(word)
      }
      return broken
    })
  await page.setViewportSize(DESK)
  for (const show of [showList, showRecord, screenOf('a new order').show]) {
    await show(page, { forgive: () => undefined })
    await inLargeText(page)
    expect(await lines()).toEqual([])
    const main = page.getByRole('main')
    expect(await main.evaluate((e) => [e.scrollWidth - e.clientWidth, document.documentElement.scrollWidth - document.documentElement.clientWidth])).toEqual([0, 0])
    const cut = await main.locator('button, a, h1, h2, label').evaluateAll((all) => all.filter((e) => e.getClientRects().length > 0 && getComputedStyle(e).overflowX !== 'visible' && e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent))
    expect(cut).toEqual([])
  }
  // the menu of a phone leaves a way back to the page
  await showList(page)
  await onPhone(page)
  await inLargeText(page)
  await page.getByRole('button', { name: 'Open or close the menu' }).click()
  await expect.poll(async () => (await page.getByRole('dialog').boundingBox())?.width ?? 0).toBeLessThanOrEqual(390 - 48)
})

test('on paper a list and a record are their words, with no menu, no button and no toolbar', async ({ page }) => {
  await page.emulateMedia({ media: 'print' })
  const bare = async () => {
    await expect(page.getByRole('navigation', { name: 'Main menu' })).toBeHidden()
    expect(await page.locator('button, [data-slot="button"], input, select').filter({ visible: true }).evaluateAll((all) => all.filter((e) => e.closest('thead') === null).map((e) => e.outerHTML))).toEqual([])
  }
  await showList(page)
  await bare()
  await expect(page.getByRole('columnheader', { name: 'Total' })).toBeVisible()
  await expect(page.getByRole('heading', { level: 1, name: 'Orders' })).toBeVisible()
  await expect(names(page)).toHaveCount(50)
  await page.emulateMedia({ media: 'screen' })
  await showRecord(page)
  await page.emulateMedia({ media: 'print' })
  await bare()
  await expect(page.getByRole('definition').first()).toBeVisible()
})

test.describe('of a person who writes 1.234,56', () => {
  test.use({ locale: 'de-DE' })

  test('an amount is in their form where it is read, and as the service has it where it is typed, in the address and in what is sent', async ({ page }) => {
    await page.request.get('/login?as=lan')
    const { body } = await call(page, 'POST', '/claims', { number: `DE-${String(Date.now()).slice(-8)}`, reason: 'late', shop: 'Huế', amount: '12345678.90' })
    const path = `/claims/${String(body['id'])}`
    await open(page, 'lan', path)
    await expect(page.getByRole('definition').filter({ hasText: '12.345.678,90' })).toBeVisible()
    await page.getByRole('link', { name: 'Edit' }).click()
    await expect(field(page, 'Amount claimed')).toHaveValue('12345678.90')
    await field(page, 'Amount claimed').fill('1250,5')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('definition').filter({ hasText: '1.250,50' })).toBeVisible()
    expect((await call(page, 'GET', path)).body['amount']).toBe('1250.50')

    await page.setViewportSize(DESK)
    await showList(page)
    await page.getByRole('button', { name: 'Add filter' }).click()
    await page.getByRole('option', { name: 'Total' }).click()
    await page.getByLabel('From').fill('20000')
    await page.getByRole('button', { name: 'Apply' }).click()
    const chip = page.getByRole('button', { name: /^Total/ }).first()
    await expect(chip).toHaveText(/from 20\.000$/)
    expect(new URL(page.url()).searchParams.get('total_gte')).toBe('20000')
    await expect(page.getByRole('table')).toHaveAttribute('aria-busy', 'false')
    for (const amount of await page.locator('tbody td.text-right').allInnerTexts()) expect(amount).toMatch(/^\d{2,3}\.\d{3}$/)
    await chip.click()
    await expect(page.getByLabel('From')).toHaveValue('20000')
  })
})

test('a name on a phone keeps to its line, and the whole is behind its button', async ({ page }) => {
  await showPhoneList(page)
  const button = page.getByRole('button', { name: /^Show the whole text: Müller/ }).first()
  await button.click()
  await expect(page.getByRole('dialog', { name: 'Show the whole text' })).toHaveText('Müller & Söhne Großhandelsgesellschaft für Bürobedarf mbH')
})
