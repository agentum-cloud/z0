// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/** The content of the page, which has the focus where nothing better has it. */
const home = (): HTMLElement | null => document.querySelector<HTMLElement>('[data-home]') ?? document.querySelector<HTMLElement>('main [tabindex="-1"]')
/** The actions of a record, wherever it is drawn now: a card has gone to another column. */
const placeOf = (record: string): HTMLElement | undefined => [...document.querySelectorAll<HTMLElement>('[data-record]')].find((e) => e.dataset['record'] === record)
/** Nothing has the focus. */
const isNowhere = (): boolean => document.activeElement === null || document.activeElement === document.body

/**
 * For a panel that has closed, before it gives the focus back to its button (`onCloseAutoFocus`): not to a person who has put it elsewhere meanwhile. Radix gives
 * it back a moment after the panel is gone, and on a busy machine the next button was pressed by then: its panel would see the focus go, and close.
 */
export function keepIfMoved(event: Event): void {
  if (!isNowhere()) event.preventDefault()
}

/** The end of the watch over the button that has the focus now: there is one at a time. */
let leave = (): void => undefined

/**
 * Gives the focus back to the button something was asked with, once the page is drawn again. The button may be gone, because the record takes another
 * action now: then the place of the actions of `record`, its `self` link, has the focus where there is one (`data-record`), or the part of the page it stood in
 * (`data-home`), and never the button that is in its place. It may go later too, when the
 * page has been read again: then the focus goes the same way, so whoever uses the keyboard or a screen reader is not sent to the top. A person who has put
 * the focus somewhere else keeps it there.
 */
export function giveBack(from: HTMLElement | undefined, record: string): void {
  const instead = () => placeOf(record) ?? home()
  setTimeout(() => {
    const kept = from !== undefined && document.activeElement === from // (it was pressed, and nothing has taken the focus from it)
    if (!isNowhere() && !kept) return
    const to = from?.isConnected === true ? from : instead()
    if (!kept) to?.focus({ preventScroll: true })
    if (to === null || to !== from) return
    leave()
    const watch = new MutationObserver(() => {
      if (to.isConnected) return
      leave()
      if (isNowhere()) instead()?.focus({ preventScroll: true })
    })
    leave = () => {
      watch.disconnect()
      document.removeEventListener('focusin', leave)
    }
    document.addEventListener('focusin', leave)
    watch.observe(document.body, { childList: true, subtree: true })
  })
}
