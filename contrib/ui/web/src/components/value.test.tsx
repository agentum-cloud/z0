// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import golden from '../../../testdata/config.golden.json'
import { serve } from '../__fixtures__/service'
import { HypermediaContext } from '../logic/client'
import { saidOf } from '../logic/names'
import { type Doc, type FieldDoc, createHypermedia } from '../sdk'
import { FieldValue } from './field-value'

afterEach(cleanup)

const STATUS: FieldDoc = { name: 'status', type: 'string', options: ['new', 'paid', 'lost', 'constructor'] }

/** The badge of a status of an order: its text and its classes. */
function badge(status: string, list = '/app/api/orders', tones?: Record<string, Record<string, string>>) {
  const hm = createHypermedia(serve(() => ({ body: {} })).transport)
  saidOf(hm).set('/orders', { ...golden.resources.purchase_order, ...(tones === undefined ? {} : { tones }) })
  const doc: Doc<{ status: string }> = { status, _links: { self: { href: `${list}/00000000-0000-4000-8000-000000000001` } } }
  const { container } = render(
    <HypermediaContext value={hm}>
      <FieldValue field={STATUS} doc={doc} labels={new Map()} />
    </HypermediaContext>,
  )
  const found = container.querySelector('[data-slot="badge"]')
  cleanup()
  return [found?.textContent, found?.className ?? ''] as const
}

describe('a word of a closed list', () => {
  it('has the tone the application gives it, beside the word, and none that it does not name', () => {
    expect(badge('new')).toEqual(['New', expect.stringContaining('bg-info/10')])
    expect(badge('paid')).toEqual(['Paid', expect.stringContaining('bg-success/10')])
    for (const status of ['lost', 'constructor']) expect(badge(status)[1]).toContain('bg-secondary')
    expect(badge('new', '/app/api/invoices')[1]).toContain('bg-secondary') // another list has its own
  })

  it('takes the tones there are, and is neutral for a word that is none', () => {
    const of = (tone: string) => badge('new', undefined, { status: { new: tone } })[1]
    expect([of('warning'), of('danger')]).toEqual([expect.stringContaining('bg-warning/10'), expect.stringContaining('bg-destructive/10')])
    for (const tone of ['neutral', 'red', 'constructor']) expect(of(tone), tone).toContain('bg-secondary')
  })
})
