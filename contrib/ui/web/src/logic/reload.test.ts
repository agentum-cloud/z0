// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RELOAD_WINDOW_MS, reloadGuarded, reloadToSignIn } from './reload'

afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
  window.sessionStorage.clear()
})

/** A storage that is a map, and a reload that counts. */
function fake() {
  const kept = new Map<string, string>()
  const store = { getItem: (key: string) => kept.get(key) ?? null, setItem: (key: string, value: string) => void kept.set(key, value) }
  const reload = vi.fn()
  return { store, reload }
}

describe('reloadGuarded', () => {
  it('reloads the first time, then not again inside the window, then again after it', () => {
    const { store, reload } = fake()
    expect(reloadGuarded(store, 1_000_000, reload)).toBe(true)
    expect(reloadGuarded(store, 1_000_000 + RELOAD_WINDOW_MS - 1, reload)).toBe(false)
    expect(reloadGuarded(store, 1_000_000 + 1, reload)).toBe(false)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(reloadGuarded(store, 1_000_000 + RELOAD_WINDOW_MS, reload)).toBe(true)
    expect(reload).toHaveBeenCalledTimes(2)
  })

  it('does not reload when the stored time is ahead of the clock', () => {
    const { store, reload } = fake()
    store.setItem('z0.reloaded', String(5_000_000))
    expect(reloadGuarded(store, 1_000_000, reload)).toBe(false)
    expect(reload).not.toHaveBeenCalled()
  })

  it('writes the time before it reloads, so a page that comes back with a 401 finds it', () => {
    const { store } = fake()
    let seen: string | null = null
    reloadGuarded(store, 42_000, () => {
      seen = store.getItem('z0.reloaded')
    })
    expect(seen).toBe('42000')
  })
})

describe('reloadToSignIn', () => {
  it('keeps the time in sessionStorage: one reload, then the 401 is left to the screen', () => {
    vi.useFakeTimers({ now: 2_000_000 })
    const reload = vi.fn()
    expect(reloadToSignIn(reload)).toBe(true)
    expect(reloadToSignIn(reload)).toBe(false)
    vi.setSystemTime(2_000_000 + RELOAD_WINDOW_MS - 1)
    expect(reloadToSignIn(reload)).toBe(false)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(window.sessionStorage.getItem('z0.reloaded')).toBe('2000000')
    vi.setSystemTime(2_000_000 + RELOAD_WINDOW_MS)
    expect(reloadToSignIn(reload)).toBe(true)
    expect(reload).toHaveBeenCalledTimes(2)
  })

  it('does not reload when the browser refuses its storage: it cannot tell a loop from a first time', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('refused', 'SecurityError')
    })
    const reload = vi.fn()
    expect(reloadToSignIn(reload)).toBe(false)
    expect(reload).not.toHaveBeenCalled()
  })
})
