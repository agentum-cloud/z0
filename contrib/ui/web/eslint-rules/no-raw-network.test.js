// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-raw-network.js'
import { tester } from './tester.js'

const globals = { fetch: 'readonly', XMLHttpRequest: 'readonly', EventSource: 'readonly', WebSocket: 'readonly', window: 'readonly', globalThis: 'readonly' }
const at = (column, line = 1) => [{ messageId: 'network', line, column }]
const bad = (code, column, line) => ({ code, filename: 'a.ts', errors: at(column, line) })

tester().run('no-raw-network', rule, {
  valid: [
    { code: 'import { fetch } from "./sdk"; fetch("/a")', filename: 'a.ts', languageOptions: { globals } },
    { code: 'function f(fetch) { return fetch("/a") }', filename: 'a.ts', languageOptions: { globals } },
    { code: 'const x = window.location', filename: 'a.ts', languageOptions: { globals } },
    { code: 'type F = typeof globalThis.fetch', filename: 'a.ts', languageOptions: { globals } },
    { code: 'const self = { fetch: 1 }; self.fetch', filename: 'a.ts' }, // a name the file declares is not the global object
    { code: 'const { fetch } = sdk; fetch("/a")', filename: 'a.ts' },
    { code: 'const { onLine } = navigator', filename: 'a.ts' },
    // A name in a type reaches nothing.
    { code: 'export type Socket = WebSocket | null', filename: 'a.ts' },
    { code: 'const fake = vi.fn<typeof fetch>()', filename: 'a.ts' },
    { code: 'let x: XMLHttpRequest | undefined', filename: 'a.ts' },
  ],
  invalid: [
    { code: 'fetch("/a")', filename: 'a.ts', languageOptions: { globals }, errors: at(1) },
    bad('fetch("/a")', 1),
    bad('const a = 1\nfetch("/a")', 1, 2),
    { code: 'new XMLHttpRequest()', filename: 'a.ts', languageOptions: { globals }, errors: at(5) },
    bad('new EventSource("/e")', 5),
    bad('new WebSocket("/w")', 5),
    { code: 'window.fetch("/a")', filename: 'a.ts', languageOptions: { globals }, errors: at(1) },
    { code: 'globalThis.fetch("/a")', filename: 'a.ts', languageOptions: { globals }, errors: at(1) },
    bad('navigator.sendBeacon("/a")', 1),
    // The same names reached another way.
    bad('window["fetch"]("/a")', 1),
    bad('self["fetch"]("/a")', 1),
    bad('new self["XMLHttpRequest"]()', 5),
    bad('new self["WebSocket"](u)', 5),
    bad('new self[`EventSource`](u)', 5),
    bad('navigator["sendBeacon"](u)', 1),
    bad('window.window.fetch("/a")', 1),
    bad('window.navigator.sendBeacon(u)', 1),
    bad('(window as Window)["fetch"]("/a")', 1),
    bad('const f = fetch', 11),
    bad('const w = window; const g = w["fetch"]', 29),
    bad('const nav = navigator; nav.sendBeacon(u)', 24),
    bad('const { XMLHttpRequest: X } = window; new X()', 9),
    bad('const { sendBeacon } = navigator', 9),
    bad('const { navigator: n } = window; n.sendBeacon(u)', 34),
    bad('const { navigator } = window; navigator.sendBeacon(u)', 31),
    bad('const { window: { navigator: n } } = globalThis; n.sendBeacon(u)', 50),
    bad('let f; ({ fetch: f } = globalThis)', 11),
  ],
})
