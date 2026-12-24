// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/**
 * Gives the nonce of the page to the one part that adds a `<style>` element when it runs: `react-remove-scroll`, which Radix puts behind an open
 * Sheet and an open DropdownMenu so that the page does not scroll. It reads the nonce from the global webpack names (package `get-nonce`), whatever the
 * bundler. Without it the browser refuses the element, and the page behind an open sheet scrolls (the browser gate sees the violation).
 */
export function shareNonce(doc: Document): void {
  const nonce = doc.querySelector<HTMLScriptElement>('script[nonce]')?.nonce
  Object.assign(globalThis, { __webpack_nonce__: nonce })
}
