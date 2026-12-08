// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-response-promise-outside-sdk.js'
import { typedFile, typedTester } from './tester.js'

const ok = (code) => ({ code, filename: typedFile })
const bad = (code, column) => ({ code, filename: typedFile, errors: [{ messageId: 'response', line: 1, column }] })

typedTester().run('no-response-promise-outside-sdk', rule, {
  valid: [
    ok('declare function get(): Promise<string>; get()'),
    ok('declare function h(r: Response): void; h(new Response("x"))'),
    ok('declare const p: Promise<Response>; export { p }'), // a value that is never called is not a call
    ok('declare function get(): Promise<Response[]>; get()'),
    ok('declare function get(): Response; get()'),
    ok('declare function get(): Set<Response>; get()'), // only a Promise of a Response is the raw network
  ],
  invalid: [
    bad('fetch("/a")', 1),
    bad('const f = fetch; f("/a")', 18), // renamed
    bad('declare function get(): Promise<Response>; get()', 44),
    bad('async function go(): Promise<Response> { return new Response() } go()', 66),
    bad('(async () => { await fetch("/a") })()', 22),
    bad('new Promise<Response>(() => undefined)', 1),
  ],
})
