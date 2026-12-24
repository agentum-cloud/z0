// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { applyMode, readMode, setMode, watchDevice } from './mode'

/** A cookie jar that is one string and a list of what was written to it (jsdom shows no attribute of a cookie). */
function fakeJar(initial = '') {
  const jar = { value: initial, writes: [] as string[] }
  Object.defineProperty(document, 'cookie', {
    configurable: true,
    get: () => jar.value,
    set: (written: string) => {
      jar.writes.push(written)
      jar.value = written.split(';')[0] ?? ''
    },
  })
  return jar
}

/** A device whose colour preference is `dark` and that can change it, and the listeners left on it. */
function fakeDevice(dark: boolean) {
  const listeners = new Set<() => void>()
  const query = {
    matches: dark,
    addEventListener: (_type: string, listener: () => void) => void listeners.add(listener),
    removeEventListener: (_type: string, listener: () => void) => void listeners.delete(listener),
  }
  vi.stubGlobal('matchMedia', () => query)
  return {
    listeners,
    change(next: boolean) {
      query.matches = next
      for (const listener of listeners) listener()
    },
  }
}

beforeEach(() => {
  document.documentElement.className = ''
})

afterEach(() => {
  Reflect.deleteProperty(document, 'cookie')
  vi.unstubAllGlobals()
})

describe('readMode', () => {
  it('is the mode in the cookie, and system for no cookie and for any other value', () => {
    const cases: Record<string, string> = {
      '': 'system',
      'z0_mode=dark': 'dark',
      'a=b; z0_mode=light': 'light',
      'z0_mode=system': 'system',
      'z0_mode=Dark': 'system',
      'z0_mode=evil': 'system',
      'z0_mode=': 'system',
      'z0_mode="><script>': 'system',
      [`z0_mode=${'dark'.repeat(2000)}`]: 'system',
      'other_z0_mode=dark': 'system',
    }
    for (const [jar, want] of Object.entries(cases)) {
      fakeJar(jar)
      expect(readMode(), jar.slice(0, 40)).toBe(want)
    }
  })
})

describe('setMode', () => {
  it('writes the cookie for a year under the prefix, SameSite=Lax, and sets the class without a reload', () => {
    const jar = fakeJar()
    fakeDevice(false)
    setMode('dark', '/app')
    expect(jar.writes).toEqual(['z0_mode=dark; Path=/app; Max-Age=31536000; SameSite=Lax'])
    expect(document.documentElement.className).toBe('dark')
    setMode('light', '/app')
    expect(jar.writes.at(-1)).toBe('z0_mode=light; Path=/app; Max-Age=31536000; SameSite=Lax')
    expect(document.documentElement.className).toBe('light')
  })

  it('in system takes the class of the device, and the cookie says system', () => {
    const jar = fakeJar()
    fakeDevice(true)
    setMode('system', '/app')
    expect(jar.writes.at(-1)).toBe('z0_mode=system; Path=/app; Max-Age=31536000; SameSite=Lax')
    expect(document.documentElement.className).toBe('dark')
    fakeDevice(false)
    setMode('system', '/app')
    expect(document.documentElement.className).toBe('light')
  })

  it('writes Secure on https only', () => {
    const jar = fakeJar()
    fakeDevice(false)
    vi.stubGlobal('location', { protocol: 'https:' })
    setMode('dark', '/app')
    expect(jar.writes).toEqual(['z0_mode=dark; Path=/app; Max-Age=31536000; SameSite=Lax; Secure'])
  })
})

describe('applyMode', () => {
  it('leaves the other classes of the root alone', () => {
    fakeDevice(false)
    document.documentElement.className = 'x dark'
    applyMode('light')
    expect(document.documentElement.className.split(' ').sort()).toEqual(['light', 'x'])
  })
})

describe('watchDevice', () => {
  it('follows the device in the mode system and in no other', () => {
    const device = fakeDevice(false)
    fakeJar('z0_mode=system')
    const stop = watchDevice()
    device.change(true)
    expect(document.documentElement.className).toBe('dark')
    device.change(false)
    expect(document.documentElement.className).toBe('light')

    fakeJar('z0_mode=light')
    device.change(true)
    expect(document.documentElement.className).toBe('light')
    fakeJar('z0_mode=dark')
    device.change(false)
    expect(document.documentElement.className).toBe('light')

    stop()
    expect(device.listeners.size).toBe(0)
  })

  it('follows the device when there is no cookie at all', () => {
    const device = fakeDevice(false)
    fakeJar('')
    watchDevice()
    device.change(true)
    expect(document.documentElement.className).toBe('dark')
  })
})
