// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { type Doc, type FieldDoc, createHypermedia, createTransport } from '../sdk'
import { replayFetch } from '../../packages/sdk/src/__fixtures__/replay'
import { type Column, MAX_COLUMNS, listColumns } from './columns'

const BASE = 'http://app.test' // a service at the root: the hrefs of its documents have no prefix

/** The first page of a recorded list, read the way the screen reads it: through the SDK. */
async function page(name: string) {
  const hm = createHypermedia(createTransport({ baseUrl: BASE, fetch: replayFetch(BASE, [name]).fetch }))
  const r = await hm.list('/orders?limit=2&sort=created_at', { pages: 1 })
  if (!r.ok) throw new Error('list failed')
  return r.data
}

const held = (items: readonly Doc[]) => new Set(items.flatMap((item) => Object.keys(item)))
const names = (columns: readonly Column[]) => columns.map((column) => column.field.name)
const drawn = (columns: readonly Column[]) => names(columns.filter((column) => column.shown))
const field = (name: string, type: string, more: Partial<FieldDoc> = {}): FieldDoc => ({ name, type, ...more })

describe('listColumns', () => {
  it('draws the declared fields that the rows hold, what the record names after its own name, then the declared order, and updated_at last', async () => {
    const { fields, items } = await page('list-page-1')
    // `paid`, `placed_at`, `phone`, `website` and `domain` are declared and no row has a value for them.
    expect(drawn(listColumns(fields, held(items)))).toEqual(['number', 'customer_id', 'status', 'total', 'contact', 'updated_at'])
  })

  it('puts the title field first whatever its place in the declaration', async () => {
    const { fields, items } = await page('list-page-1')
    const titled = fields.map((f) => ({ ...f, title: f.name === 'contact' }))
    expect(drawn(listColumns(titled, held(items)))).toEqual(['contact', 'customer_id', 'number', 'status', 'total', 'updated_at'])
  })

  it('leaves out a field the viewer is masked from, though _fields still lists it', async () => {
    const { fields, items } = await page('masked-list')
    expect(fields.map((f) => f.name)).toContain('customer_id')
    expect(names(listColumns(fields, held(items)))).toEqual(['number', 'status', 'updated_at', 'created_at'])
  })

  it('leaves out a masked title field and a column no row holds, and a long text, a JSON value, a file and a write-only field', () => {
    const fields = [field('name', 'string', { title: true }), field('body', 'text'), field('meta', 'json'), field('doc', 'file'), field('secret', 'string', { writeOnly: true }), field('code', 'string')]
    expect(names(listColumns(fields, new Set(['name', 'body', 'meta', 'doc', 'secret', 'code'])))).toEqual(['name', 'code'])
    expect(names(listColumns(fields, new Set(['code'])))).toEqual(['code'])
  })

  it('draws at most MAX_COLUMNS of the fields of the resource, the title field among them, and offers the others', () => {
    const fields = Array.from({ length: 9 }, (_, i): FieldDoc => field(`f${String(i)}`, 'string', i === 8 ? { title: true } : {}))
    const columns = listColumns(fields, new Set([...fields.map((f) => f.name), 'updated_at', 'created_at']))
    expect(drawn(columns)).toEqual(['f8', 'f0', 'f1', 'f2', 'f3', 'f4', 'updated_at'])
    expect(MAX_COLUMNS).toBe(6)
    expect(drawn(listColumns(fields, new Set(fields.map((f) => f.name)), undefined, 3))).toEqual(['f8', 'f0', 'f1']) // where there is less room
    expect(names(columns)).toEqual(['f8', 'f0', 'f1', 'f2', 'f3', 'f4', 'f5', 'f6', 'f7', 'updated_at', 'created_at'])
  })

  it('leads with the first declared field the rows hold when no field is marked as the title', () => {
    const fields = [field('a', 'string'), field('b', 'string')]
    expect(names(listColumns(fields, new Set(['a', 'b'])))[0]).toBe('a')
    expect(names(listColumns(fields, new Set(['b'])))[0]).toBe('b') // the first field is masked: the next one leads
  })

  it('never leads with a Ref or a time, which name no record: the first field that can, even if the title is a Ref', () => {
    const fields = [field('order_id', 'ref'), field('placed_at', 'time'), field('sku', 'string')]
    const rows = new Set(['order_id', 'placed_at', 'sku'])
    expect(names(listColumns(fields, rows))).toEqual(['sku', 'order_id', 'placed_at'])
    expect(names(listColumns([field('order_id', 'ref', { title: true }), ...fields.slice(1)], rows))).toEqual(['sku', 'order_id', 'placed_at'])
  })

  it('keeps its order and what it draws when a later page holds more: the new field is offered at its place, and moves nothing', () => {
    const fields = [field('note', 'string'), field('name', 'string', { title: true }), field('phone', 'phone'), field('town', 'string')]
    const first = new Set(['name', 'town'])
    expect(names(listColumns(fields, first))).toEqual(['name', 'town'])
    const later = listColumns(fields, first, new Set(['name', 'town', 'phone', 'note']))
    expect(names(later)).toEqual(['name', 'note', 'phone', 'town'])
    expect(drawn(later)).toEqual(['name', 'town'])
  })

  it('has no column when there is no row', async () => {
    const { fields } = await page('list-page-1')
    expect(listColumns(fields, new Set())).toEqual([])
  })
})
