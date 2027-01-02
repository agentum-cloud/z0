// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Test support: what a browser has and jsdom has not, for the parts that measure themselves and scroll. An element is as wide as the window, so a test
// that wants a phone sets `window.innerWidth`.
import { act, fireEvent } from '@testing-library/react'
import { vi } from 'vitest'

class NoObserver implements ResizeObserver {
  observe() {
    // jsdom lays nothing out, so nothing changes its size
  }
  unobserve() {
    // as above
  }
  disconnect() {
    // as above
  }
}

export function standInForABrowser(): void {
  vi.stubGlobal('ResizeObserver', NoObserver)
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: window.innerWidth < Number(/width < (\d+)px/.exec(query)?.[1] ?? 0), addEventListener: () => undefined, removeEventListener: () => undefined }))
  Element.prototype.scrollIntoView = () => undefined
  window.scrollTo = () => undefined
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => window.innerWidth })
}

// Send each change to the field that still has focus after the previous key.
export function typeIn(box: HTMLInputElement | HTMLTextAreaElement, text: string, append = false) {
  act(() => { box.focus() })
  const change = (value: string) => { fireEvent.change(document.activeElement ?? document.body, { target: { value } }) }
  if (!append) change('')
  for (const key of text) change(box.value + key)
}
