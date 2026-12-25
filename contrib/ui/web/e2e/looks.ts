// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// How a screen has to look, light and dark: no violation of the policy and no error (the page is watched, page.ts), nothing axe finds, and a geometry that
// holds on a desk, on the narrowest phone (320px) and at 200 % zoom, which is a window of half the size.
import { AxeBuilder } from '@axe-core/playwright'
import { type Screen, expect, geometry, onPhone, test } from './page'

export function lookAtAll(screens: readonly Screen[]): void {
  for (const scheme of ['light', 'dark'] as const) {
    test.describe(scheme, () => {
      test.use({ colorScheme: scheme })
      for (const screen of screens) {
        test(screen.name, async ({ page, watch }) => {
          await screen.show(page, watch)
          await expect(page.locator('html')).toHaveClass(scheme)
          // Behind an open menu, and behind the choices of a record in a form, Radix hides the page from a screen reader and keeps the focus in what is open
          // (forms.spec.ts asks it to leave), which axe knows of a dialog that fills the page and not of these (it asks the page for its landmarks and its
          // heading): then what is open is asked alone.
          const axe = new AxeBuilder({ page })
          const open = (await page.locator('[role="menu"][data-state="open"]').count()) > 0 ? '[role="menu"]' : (await page.locator('button[role="combobox"][aria-expanded="true"]').count()) > 0 ? '[data-slot="popover-content"]' : undefined
          const { violations } = await (open === undefined ? axe : axe.include(open).disableRules(['region', 'landmark-one-main', 'page-has-heading-one'])).analyze()
          expect(violations.map((v) => `${v.id}: ${v.nodes.map((node) => `${node.html} ${node.failureSummary ?? ''}`).join(' | ')}`)).toEqual([])
          for (const size of [undefined, { width: 320, height: 640 }, { width: 640, height: 400 }]) {
            // a sheet or a menu that is open is measured at its own size: another window is another menu
            if (size !== undefined && screen.name.endsWith('open')) break
            if (size !== undefined) await onPhone(page, size)
            // (asked again until it holds: a window that has just changed its size is a moment ahead of the page in it)
            await expect.poll(() => geometry(page), { message: size === undefined ? 'as it opened' : `in ${String(size.width)}px` }).toEqual([])
          }
        })
      }
    })
  }
}
