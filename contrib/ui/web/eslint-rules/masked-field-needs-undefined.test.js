import rule from './masked-field-needs-undefined.js'
import { typedFile, typedTester } from './tester.js'

// The shape of a record from the SDK's types: every member but the stamps is optional, because a mask can hide it.
const order = 'interface Order { id: string; note?: string; total?: number; lines?: { qty?: number }[] }\ndeclare const order: Order\n'
const ok = (code) => ({ code: order + code, filename: typedFile })
const bad = (code, messageId) => ({ code: order + code, filename: typedFile, errors: [{ messageId }] })

typedTester().run('masked-field-needs-undefined', rule, {
  valid: [
    ok('const a = order.note ?? ""'),
    ok('const a = order.note?.length'),
    ok('if (order.note !== undefined) { const a: string = order.note }'),
    ok('const a = order.note as string | undefined'),
    ok('const a = order.note as unknown'),
    ok('const a = order.id!'), // a stamp is always there (the other rules look at `!`)
    ok('const a = `${order.id}`'),
    ok('const a = `${order.note ?? ""}`'),
    ok('const a = order.total === undefined ? 0 : order.total'),
    ok('const a = order["id"] as string'),
  ],
  invalid: [
    bad('const a = order.note!', 'asserted'),
    bad('const a = order.total as number', 'asserted'),
    bad('const a = <string>order.note', 'asserted'),
    bad('const a = order["note"]!', 'asserted'),
    bad('const a = `${order.note}`', 'written'),
    bad('const a = `Total ${order.total} EUR`', 'written'),
    bad('const a = order.lines![0]', 'asserted'),
  ],
})
