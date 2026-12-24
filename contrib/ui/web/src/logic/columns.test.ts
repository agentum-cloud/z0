// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { type Doc, type FieldDoc, createHypermedia, createTransport } from '../sdk'
import { replayFetch } from '../../packages/sdk/src/__fixtures__/replay'
import { MAX_COLUMNS, listColumns } from './columns'

const BASE = 'http://app.test' // a service at the root: the hrefs of its documents have no prefix

/** The first page of a recorded list, read the way the screen reads it: through the SDK. */
async function page(name: string) {
  const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch: replayFetch(BASE, [name]).fetch }))
  const r = await hm.list('/orders?limit=2&sort=created_at', { pages: 1 })
  if (!r.ok) throw new Error('list failed')
  return r.data
}

const names = (fields: readonly FieldDoc[]) => fields.map((f) => f.name)
const row = (members: Record<string, unknown>): Doc => ({ ...members, _links: {} })

describe('listColumns', () => {
  it('draws the declared fields that the rows hold, what the record names after its own name, then the declared order, and updated_at last', async () => {
    const { fields, items } = await page('list-page-1')
    // `paid`, `placed_at`, `phone`, `website` and `domain` are declared and no row has a value for them.
    expect(names(listColumns(fields, items))).toEqual(['number', 'customer_id', 'status', 'total', 'contact', 'updated_at'])
  })

  it('puts the title field first whatever its place in the declaration', async () => {
    const { fields, items } = await page('list-page-1')
    const titled = fields.map((f) => (f.name === 'contact' ? { ...f, title: true } : f))
    expect(names(listColumns(titled, items))).toEqual(['contact', 'customer_id', 'number', 'status', 'total', 'updated_at'])
  })

  it('leaves out a field the viewer is masked from, though _fields still lists it', async () => {
    const { fields, items } = await page('masked-list')
    expect(fields.map((f) => f.name)).toContain('customer_id')
    expect(names(listColumns(fields, items))).toEqual(['number', 'status', 'updated_at'])
  })

  it('leaves out a masked title field and a column no row holds, and a long text, a JSON value, a file and a write-only field', () => {
    const field = (name: string, type: string, more: Partial<FieldDoc> = {}): FieldDoc => ({ name, type, ...more })
    const fields = [field('name', 'string', { title: true }), field('body', 'text'), field('meta', 'json'), field('doc', 'file'), field('secret', 'string', { writeOnly: true }), field('code', 'string')]
    const rows = [row({ name: 'a', body: 'b', meta: {}, doc: {}, secret: 'x', code: 'c' })]
    expect(names(listColumns(fields, rows))).toEqual(['name', 'code'])
    expect(names(listColumns(fields, [row({ code: 'c' })]))).toEqual(['code'])
  })

  it('draws at most MAX_COLUMNS of the fields of the resource, the title field among them', () => {
    const fields = Array.from({ length: 9 }, (_, i): FieldDoc => ({ name: `f${String(i)}`, type: 'string', ...(i === 8 ? { title: true } : {}) }))
    const columns = names(listColumns(fields, [row(Object.fromEntries(fields.map((f) => [f.name, 'v'])))]))
    expect(columns).toHaveLength(MAX_COLUMNS)
    expect(columns[0]).toBe('f8')
    expect(columns).toEqual(['f8', 'f0', 'f1', 'f2', 'f3', 'f4'])
  })

  it('leads with the first declared field the rows hold when no field is marked as the title', async () => {
    const { fields, items } = await page('list-page-1')
    expect(fields.some((f) => f.title === true)).toBe(false) // the example schema marks none
    expect(names(listColumns(fields, items))[0]).toBe(fields[0]?.name)
    const noName = items.map((item) => ({ ...item, [fields[0]?.name ?? '']: undefined }))
    expect(names(listColumns(fields, noName))[0]).toBe(fields[1]?.name) // the first field is masked: the next one leads
  })

  it('never leads with a Ref or a time, which name no record: the first field that can, even if the title is a Ref', () => {
    const field = (name: string, type: string, more: Partial<FieldDoc> = {}): FieldDoc => ({ name, type, ...more })
    const fields = [field('order_id', 'ref'), field('placed_at', 'time'), field('sku', 'string')]
    const rows = [row({ order_id: 'x', placed_at: 't', sku: 'A1' })]
    expect(names(listColumns(fields, rows))).toEqual(['sku', 'order_id', 'placed_at'])
    expect(names(listColumns([field('order_id', 'ref', { title: true }), ...fields.slice(1)], rows))).toEqual(['sku', 'order_id', 'placed_at'])
  })

  it('has no column when there is no row', async () => {
    const { fields } = await page('list-page-1')
    expect(listColumns(fields, [])).toEqual([])
  })
})
