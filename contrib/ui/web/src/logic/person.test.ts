// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'

const mark = (value: string | undefined) => {
  document.cookie = `z0_person=${value ?? ''}; path=/${value === undefined ? '; max-age=0' : ''}`
}

/** A page that is loaded now, and what it says of whoever has signed in since. */
async function page() {
  vi.resetModules()
  const { anotherPerson } = await import('./person')
  const reload = vi.fn()
  return { reload, another: () => anotherPerson(reload) }
}

describe('anotherPerson', () => {
  afterEach(() => {
    mark(undefined)
  })

  it('loads the page again when the browser was given the page of somebody else since', async () => {
    mark('a1')
    const { another, reload } = await page()
    expect(another()).toBe(false)
    mark('a1') // the same person, in another tab
    expect(another()).toBe(false)
    expect(reload).not.toHaveBeenCalled()
    mark('b2')
    expect(another()).toBe(true)
    expect(reload).toHaveBeenCalledOnce()
  })

  it('says nothing without a mark: a session that ended answers for itself, and a service may give none', async () => {
    mark('a1')
    const marked = await page()
    mark(undefined)
    expect(marked.another()).toBe(false)
    const plain = await page()
    mark('b2')
    expect(plain.another()).toBe(false)
  })
})
