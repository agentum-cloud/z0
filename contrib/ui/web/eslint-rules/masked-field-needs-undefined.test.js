import rule from './masked-field-needs-undefined.js'
import { typedFile, typedTester } from './tester.js'

// The shape of a record from the SDK's types: every member but the stamps is optional, because a mask can hide it.
const order = 'interface Order { id: string; note?: string; total?: number; lines?: { qty?: number }[] }\ndeclare const order: Order\n'
const ok = (code) => ({ code: order + code, filename: typedFile })
// The code starts on line 3, after the two lines of the prefix.
const bad = (code, messageId, column) => ({ code: order + code, filename: typedFile, errors: [{ messageId, line: 3, column }] })

typedTester().run('masked-field-needs-undefined', rule, {
  valid: [
    ok('const a = order.note ?? ""'),
    ok('const a = order.note?.length'),
    ok('if (order.note !== undefined) { const a: string = order.note }'),
    ok('const a = order.note as string | undefined'),
    ok('const a = order.note as string | void'), // void admits undefined
    ok('const a = order.note as unknown'),
    ok('const a = order.id!'), // a stamp is always there (the other rules look at `!`)
    ok('const a = `${order.id}`'),
    ok('const a = `${order.note ?? ""}`'),
    ok('const a = order.total === undefined ? 0 : order.total'),
    ok('const a = order["id"] as string'),
  ],
  invalid: [
    bad('const a = order.note!', 'asserted', 11),
    bad('const a = order.total as number', 'asserted', 11),
    bad('const a = <string>order.note', 'asserted', 19),
    bad('const a = order["note"]!', 'asserted', 11),
    bad('const a = `Total ${order.total} EUR`', 'written', 20),
    bad('const a = `${order.note}`', 'written', 14),
    bad('const a = order.lines![0]', 'asserted', 11),
  ],
})
