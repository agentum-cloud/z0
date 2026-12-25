// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/** What Space presses. Anywhere else it is a letter, or it scrolls. */
const PRESSED = 'button, [role^="menuitem"], [role="option"]'

/**
 * Passes over the repeats of a key that is held down, wherever one would press something or send a form. The first press may have moved the focus, to an
 * entry of the menu it opened or back to the button of the row, and the next one, a moment later, would press what nobody has read. It stands once for
 * the whole page, before any control sees the key, so no control has a guard of its own. A held Escape closes one thing, not the answer that waited behind it. A line in a text area, a letter and a scroll repeat as ever; Ctrl or Cmd and Enter make
 * no line there, and send the form.
 * Gives the function that stops it.
 */
export function passHeldKeysOver(doc: Document): () => void {
  const pass = (event: KeyboardEvent) => {
    const { target, key } = event
    if (!event.repeat || !(target instanceof Element)) return
    if (key !== 'Escape' && (key === 'Enter' ? target.matches('textarea') && !event.ctrlKey && !event.metaKey : key !== ' ' || target.closest(PRESSED) === null)) return
    event.preventDefault()
    event.stopPropagation()
  }
  doc.addEventListener('keydown', pass, true)
  return () => {
    doc.removeEventListener('keydown', pass, true)
  }
}
