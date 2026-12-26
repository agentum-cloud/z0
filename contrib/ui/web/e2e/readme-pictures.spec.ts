// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the README of z0, of examples/orders: `sh scripts/pictures.sh <folder> readme`. One run takes the light and the dark one of the same records.
// What is in a frame is the application as a person has it on a screen of that size; the frame, and the words over it, are of the page this makes around it.
import { readFileSync } from 'node:fs'
import type { Page } from '@playwright/test'
import { read, readWish, wish, write } from './orders'
import { expect, onPhone, test } from './page'

const folder = process.env['Z0_UI_PICTURES'] ?? ''
const FONT = readFileSync('src/fonts/inter-latin-wght-normal.woff2').toString('base64')
/** How high the bar over a page is, with the button of the menu and the way back: a picture begins under it, at the title. */
const HEADER = 57
/** What GitHub draws a text, a quiet one and a line in. */
const INK = { light: ['#1f2328', '#59636e', '#d1d9e0'], dark: ['#f0f6fc', '#9198a1', '#3d444d'] } as const
type Scheme = keyof typeof INK
interface Part {
  readonly x: number
  readonly y: number
  readonly width: number
  readonly height: number
}

/** Takes what a person sees of this part of the window, light and dark, and puts a frame around each on a page that has no ground of its own. */
async function take(page: Page, name: string, part: Part, words: readonly string[] = []): Promise<void> {
  for (const scheme of ['light', 'dark'] as const satisfies readonly Scheme[]) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.reload()
    await expect(page.locator('html')).toHaveClass(scheme)
    await expect(page.locator('main [data-over="true"]').getByRole('button').first()).toBeInViewport({ ratio: 1 })
    await page.waitForLoadState('networkidle')
    await page.evaluate(() => document.fonts.ready)
    const seen = (await page.screenshot({ clip: part, animations: 'disabled' })).toString('base64')
    const [ink, quiet, line] = INK[scheme]
    const [title = '', reason = ''] = words
    const sheet = await page.context().newPage()
    await sheet.setContent(`<!doctype html><style>
      @font-face { font-family: Inter; src: url(data:font/woff2;base64,${FONT}); font-weight: 100 900 }
      * { margin: 0; box-sizing: border-box } body { background: none; font-family: Inter }
      figure { width: ${String(part.width + 14)}px; padding: ${words.length > 0 ? '4px 6px 6px' : '6px'} }
      b { display: block; font-size: 22px; line-height: 30px; color: ${ink} }
      p { font-size: 17px; line-height: 24px; margin-bottom: 12px; color: ${quiet} }
      img { display: block; width: ${String(part.width + 2)}px; border: 1px solid ${line}; border-radius: 12px }</style>
      <figure>${words.length > 0 ? `<b>${title}</b><p>${reason}</p>` : ''}<img src="data:image/png;base64,${seen}"></figure>`)
    await sheet.evaluate(() => Promise.all([document.fonts.ready, ...[...document.images].map((image) => image.decode())]))
    await sheet.locator('figure').screenshot({ path: `${folder}/${name}-${scheme}.png`, omitBackground: true })
    await sheet.close()
  }
}

test.use({ deviceScaleFactor: 2, colorScheme: 'light' })

test('readme: one order, as Alice who wrote it and as Bob', async ({ page }) => {
  const order = await write(page, 'SO-2026-0199')
  for (const [who, name, words] of [
    ['Alice Nguyen', 'order-alice', ['Alice wrote this order', 'So she gets no “Pay”']],
    ['Bob Keller', 'order-bob', ['Bob did not write it', 'So he may pay it']],
  ] as const) {
    await page.setViewportSize({ width: 390, height: 844 })
    await read(page, who, order)
    await onPhone(page, { width: 390, height: 390 })
    await take(page, name, { x: 0, y: HEADER, width: 390, height: 390 - HEADER }, words)
  }
})

test('readme: what Alice’s AI asks for, as Bob reads it', async ({ page }) => {
  await readWish(page, await wish(page, 'Alice pays her orders herself'))
  await onPhone(page, { width: 720, height: 456 }) // (a small tablet, on which the buttons stand at the foot as on a phone)
  await take(page, 'rule-asked', { x: 0, y: HEADER, width: 720, height: 456 - HEADER })
})
