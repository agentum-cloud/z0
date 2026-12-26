// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The theme reaches the page: what the browser computes is what the tokens say, for the default and for a theme a person stored.
import type { Page } from '@playwright/test'
import { expect, showList, test } from './page'

/** What the browser draws, and the tokens it was told, both as the browser writes a colour. */
const drawn = (page: Page) =>
  page.evaluate(() => {
    const token = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim()
    const colour = (value: string) => {
      const probe = document.createElement('i')
      probe.style.color = value
      document.body.append(probe)
      const text = getComputedStyle(probe).color
      probe.remove()
      return text
    }
    const mark = document.querySelector('[data-sidebar="header"] a span')
    const columns = [...document.querySelectorAll('button')].find((e) => e.textContent === 'Columns')
    const place = document.querySelector('[data-sidebar="menu-button"][data-active="true"]')
    if (mark === null || columns === undefined || place === null) throw new Error('the page lacks a part this test reads')
    return {
      ground: getComputedStyle(document.body).backgroundColor,
      button: getComputedStyle(columns).backgroundColor,
      mark: getComputedStyle(mark).backgroundColor,
      radius: getComputedStyle(columns).borderRadius,
      place: place.getBoundingClientRect().height,
      gap: getComputedStyle(place).columnGap,
      font: getComputedStyle(document.body).fontFamily,
      loaded: [...document.fonts].some((face) => face.family.replaceAll('"', '') === 'Inter' && face.status === 'loaded'),
      told: { ground: colour(token('--background')), mark: colour(token('--sidebar-primary')), radius: token('--radius'), spacing: token('--spacing') },
    }
  })

for (const scheme of ['light', 'dark'] as const) {
  test(`the default theme is drawn as its tokens say, ${scheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme })
    await showList(page)
    const { told, ...page_ } = await drawn(page)
    expect(told).toMatchObject({ radius: '0.5rem', spacing: '.25rem' })
    expect(page_).toMatchObject({ ground: told.ground, mark: told.mark, radius: '6px', place: 36, gap: '8px', loaded: true })
    expect(page_.ground).toBe(scheme === 'light' ? 'rgb(247, 249, 251)' : 'rgb(8, 15, 23)')
    expect(page_.font).toMatch(/^Inter,/)
  })
}

test('a theme a person stored is on the page at the next load, and gone when the pointer is deleted', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await showList(page)
  const call = (method: string, path: string, body?: object) =>
    page.evaluate(
      async ([m, p, b]) => {
        // a delete names the version it saw, the first
        const response = await fetch(`/app/api${p}`, { method: m, headers: b === undefined ? { 'If-Match': '"1"' } : { 'Content-Type': 'application/json' }, ...(b === undefined ? {} : { body: b }) })
        const text = await response.text()
        if (!response.ok) throw new Error(`${m} ${p}: ${String(response.status)} ${text}`)
        return text === '' ? '' : (JSON.parse(text) as { id: string }).id
      },
      [method, path, body === undefined ? undefined : JSON.stringify(body)] as const,
    )
  const before = await drawn(page)
  const theme = await call('POST', '/ui_themes', { name: 'Vineyard', tokens: { light: { background: '#fdf8f4', 'sidebar-primary': '#7a1f3d' }, shared: { radius: '1rem' } } })
  const pointer = await call('POST', '/ui_appearances', { theme_id: theme })
  await page.reload()
  await expect(page.getByRole('row')).toHaveCount(51)
  expect(await drawn(page)).toMatchObject({ ground: 'rgb(253, 248, 244)', mark: 'rgb(122, 31, 61)', radius: '14px' })
  await call('DELETE', `/ui_appearances/${pointer}`)
  await page.reload()
  await expect(page.getByRole('row')).toHaveCount(51)
  expect(await drawn(page)).toEqual(before)
})
