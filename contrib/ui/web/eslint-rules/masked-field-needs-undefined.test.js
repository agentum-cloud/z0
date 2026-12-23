// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './masked-field-needs-undefined.js'
import { typedFile, typedTester } from './tester.js'

// The shapes of the SDK's types (packages/sdk/src/documents.ts): a record is `Order & { _links }` (every member but the stamps is optional, because a
// mask can hide it), a field description has optional members, a collection holds records.
const prefix = [
  'interface Order { id: string; note?: string; total?: number; lines?: { qty?: number }[]; closed: string | undefined }',
  'type Doc<R extends object = object> = R & { readonly _links: Readonly<Record<string, { readonly href: string }>> }',
  'interface FieldDoc { readonly name: string; readonly label?: string; readonly minimum?: number }',
  'interface CollectionDoc<R extends object = object> { readonly _items: readonly Doc<R>[] }',
  'declare const order: Order',
  'declare const d: Doc<Order>',
  'declare const field: FieldDoc',
  'declare const page: CollectionDoc<Order>',
  '',
].join('\n')
// The code starts on the line after the prefix.
const line = prefix.split('\n').length
const ok = (code) => ({ code: prefix + code, filename: typedFile })
const bad = (code, messageId, column) => ({ code: prefix + code, filename: typedFile, errors: [{ messageId, line, column }] })

typedTester().run('masked-field-needs-undefined', rule, {
  valid: [
    ok('const a = order.note ?? ""'),
    ok('const a = order.note?.length'),
    ok('if (order.note !== undefined) { const a: string = order.note }'),
    ok('const a = order.note as string | undefined'),
    ok('const a = order.note as string | void'), // void admits undefined
    ok('const a = order.note as unknown'),
    ok('const a = (d.note as unknown) as string | undefined'),
    ok('const a = order.id!'), // a stamp is always there (the other rules look at `!`)
    ok('const a = `${order.id}`'),
    ok('const a = `${order.note ?? ""}`'),
    ok('const a = order.total === undefined ? 0 : order.total'),
    ok('const a = order["id"] as string'),
    // The record types of the SDK, a read that is narrowed or handled, a name that is not optional.
    ok('const a = String(d.id)'),
    ok('const a = String(d.note ?? "")'),
    ok('if (d.note !== undefined) { const a = `${d.note}` }'),
    ok('const a = field.label ?? ""'),
    ok('const { note } = d; const a = note ?? ""'),
    ok('const { id } = d; const a = `${id}`'),
    ok('const { note } = d; if (note !== undefined) { const a = `${note}` }'),
    ok('const { note: n } = d; const a = n ?? ""'),
    ok('const a = String(order.lines?.length ?? 0)'),
    ok('const a = `${order.closed}`'), // a member that is required but admits undefined is not a masked field
    ok('declare const t: [string?] & { note?: string }; const [note] = t; const a = `${note}`'), // an array element is no field
    ok('const a = Boolean(d.note)'), // only `String` writes the word
    ok('const a = String("x", d.note)'), // only its first argument is written
  ],
  invalid: [
    bad('const a = order.note!', 'asserted', 11),
    bad('const a = order.total as number', 'asserted', 11),
    bad('const a = <string>order.note', 'asserted', 19),
    bad('const a = order["note"]!', 'asserted', 11),
    bad('const a = `${order.note}`', 'written', 14),
    bad('const a = `Total ${order.total} EUR`', 'written', 20),
    bad('const a = order.lines![0]', 'asserted', 11),
    // The ways that looked away on the SDK's types.
    bad('const a = String(d.note)', 'written', 18),
    bad('const a = (d.note as unknown) as string', 'asserted', 12),
    bad('const a = d.note as unknown as string', 'asserted', 11),
    bad('const a = `${d.note satisfies string | undefined}`', 'written', 14),
    bad('const a = (d.note satisfies string | undefined)!', 'asserted', 12),
    bad('const a = "x".concat(String(d.total))', 'written', 29),
    bad('const { note } = d; const a = `${note}`', 'written', 34),
    bad('const { note: n } = d; const a = n!', 'asserted', 34),
    bad('const { total } = d; const a = total as number', 'asserted', 32),
    bad('const a = `${field.label}`', 'written', 14),
    bad('const a = field.label!', 'asserted', 11),
    bad('const a = String(page._items[0]?.total)', 'written', 18),
  ],
})
