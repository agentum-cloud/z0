// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/** The content of the page, which has the focus where nothing better has it. */
const home = (): HTMLElement | null => document.querySelector<HTMLElement>('[data-home]') ?? document.querySelector<HTMLElement>('main [tabindex="-1"]')
const isNowhere = (): boolean => document.activeElement === null || document.activeElement === document.body

/** The end of the watch over the button that has the focus now: there is one at a time. */
let leave = (): void => undefined

/**
 * Gives the focus back to the button something was asked with, once the page is drawn again. The button may be gone, because the record takes another
 * action now: then the part of the page it stood in has the focus (`data-home`), and never the button that is in its place. It may go later too, when the
 * page has been read again: then the focus goes the same way, so whoever uses the keyboard or a screen reader is not sent to the top. A person who has put
 * the focus somewhere else keeps it there.
 */
export function giveBack(from: HTMLElement | undefined): void {
  setTimeout(() => {
    const kept = from !== undefined && document.activeElement === from // (it was pressed, and nothing has taken the focus from it)
    if (!isNowhere() && !kept) return
    const to = from?.isConnected === true ? from : home()
    if (!kept) to?.focus({ preventScroll: true })
    if (to === null || to !== from) return
    leave()
    const watch = new MutationObserver(() => {
      if (to.isConnected) return
      leave()
      if (isNowhere()) home()?.focus({ preventScroll: true })
    })
    leave = () => {
      watch.disconnect()
      document.removeEventListener('focusin', leave)
    }
    document.addEventListener('focusin', leave)
    watch.observe(document.body, { childList: true, subtree: true })
  })
}
