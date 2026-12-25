// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/** Two presses at one place within this time are one double click or one double tap, whatever the browser says of them. It knows slower ones too (`detail`). */
const DOUBLE_MS = 300
/** How far apart, in CSS pixels, they still are at one place. */
const NEAR = 24

const CONTROL = 'a, button, input, select, textarea, label, [role^="menuitem"], [role="option"]'

/**
 * Passes over the second press of a double click or a double tap when it is on another control than the first. The answer to the first may have put another
 * page under the pointer, or closed what lay over this one, and nobody has read what is there now: the button that sends a form stands on a phone where the
 * record it opens has "Pay". It stands once for the whole page, before any control sees the click. A second press of the same control is that control's to
 * judge, and a press of a key is no click at a place.
 *
 * What the person does between two presses makes the second one of its own: a key, a turn of the wheel, a finger that scrolls (the browser then takes the
 * pointer away: `pointercancel`), and a step in the history, of which `onStep` tells. What the page does by itself, as the scroll of an answer or its own
 * way back, does not, nor what a hand does without meaning it: a key that is still held, the wheel under a finger that clicks. Gives the function that stops it.
 */
export function passSecondPressOver(doc: Document, onStep: (anew: () => void) => () => void): () => void {
  let last: { readonly control: Element | null; readonly at: number; readonly x: number; readonly y: number } | undefined
  const anew = () => {
    last = undefined
  }
  const pass = (event: MouseEvent) => {
    if (event.detail === 0 || !(event.target instanceof Element)) return // (0 is a key, or the click a label gives its input)
    const control = event.target.closest(CONTROL)
    const { timeStamp: at, clientX: x, clientY: y } = event
    const before = last
    const byLabel = before?.control instanceof HTMLLabelElement && before.control.control === control // the browser presses the input of a label that was pressed
    const second = before !== undefined && (event.detail > 1 || at - before.at < DOUBLE_MS) && Math.hypot(x - before.x, y - before.y) < NEAR
    if (second && !byLabel && control !== before.control) {
      event.preventDefault()
      event.stopPropagation()
      last = { ...before, at } // a third goes with them
      return
    }
    last = { control, at, x, y }
  }
  const key = (event: KeyboardEvent) => {
    if (!event.repeat) anew()
  }
  const wheel = (event: WheelEvent) => {
    if (Math.hypot(event.deltaX, event.deltaY) >= NEAR) anew()
  }
  const until = new AbortController()
  const options = { capture: true, passive: true, signal: until.signal }
  doc.addEventListener('click', pass, { capture: true, signal: until.signal })
  doc.addEventListener('keydown', key, options)
  doc.addEventListener('wheel', wheel, options)
  doc.addEventListener('pointercancel', anew, options)
  const release = onStep(anew)
  return () => {
    until.abort()
    release()
  }
}
