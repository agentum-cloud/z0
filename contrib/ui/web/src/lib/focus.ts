// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/**
 * Gives the focus back to the button something was asked with, once the page is drawn again. The button may be gone, because the record takes another
 * action now: then the part of the page it stood in has the focus (`data-home`), and never the button that is in its place. A person who has put the
 * focus somewhere else keeps it there.
 */
export function giveBack(from: HTMLElement | undefined): void {
  setTimeout(() => {
    if (document.activeElement !== null && document.activeElement !== document.body) return
    const to = from?.isConnected === true ? from : (document.querySelector<HTMLElement>('[data-home]') ?? document.querySelector<HTMLElement>('main [tabindex="-1"]')) // (the content of the page)
    to?.focus({ preventScroll: true })
  })
}
