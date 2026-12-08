// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-web-storage.js'
import { tester } from './tester.js'

const globals = { localStorage: 'readonly', sessionStorage: 'readonly', window: 'readonly' }
const at = (column, line = 1) => [{ messageId: 'storage', line, column }]
const bad = (code, column, line) => ({ code, filename: 'a.ts', errors: at(column, line) })

tester().run('no-web-storage', rule, {
  valid: [
    { code: 'const localStorage = new Map(); localStorage.get("a")', filename: 'a.ts', languageOptions: { globals } },
    { code: 'const x = window.location', filename: 'a.ts', languageOptions: { globals } },
    { code: 'const cookieStore = new Map(); cookieStore.get("a")', filename: 'a.ts' },
    { code: 'const window = { localStorage: 1 }; window.localStorage', filename: 'a.ts' }, // a name the file declares is not the global
    { code: 'function f(self: { sessionStorage: number }) { return self.sessionStorage }', filename: 'a.ts' },
    { code: 'const { localStorage } = cache', filename: 'a.ts' },
    { code: 'const { location } = window', filename: 'a.ts' },
    { code: 'const w = {}; const { navigator: n } = w; n.indexedDB', filename: 'a.ts' },
    { code: 'var localStorage = new Map(); localStorage.get("a")', filename: 'a.js', languageOptions: { sourceType: 'script' } }, // declared in the global scope
    { code: 'const localStorage = "a"; window[localStorage]', filename: 'a.ts' }, // a key computed from a value is not read
    { code: 'const { cache: c } = window; c.localStorage', filename: 'a.ts' },
    { code: 'const { cache: { localStorage } } = window', filename: 'a.ts' },
    { code: 'other.defaultView.localStorage', filename: 'a.ts' },
    { code: 'window.cache.localStorage', filename: 'a.ts' }, // only a global object leads on to another
    { code: 'const document = {}; document.defaultView.localStorage', filename: 'a.ts' },
    { code: 'for (const { localStorage } of stores) use(localStorage)', filename: 'a.ts' },
    { code: 'for (const w of ws) w.localStorage', filename: 'a.ts' },
    { code: 'const a = b; const b = a; a.localStorage', filename: 'a.ts' }, // two names that hold each other end the search
  ],
  invalid: [
    { code: 'localStorage.setItem("a", "b")', filename: 'a.ts', languageOptions: { globals }, errors: at(1) },
    bad('sessionStorage.getItem("a")', 1),
    { code: 'window.localStorage.clear()', filename: 'a.ts', languageOptions: { globals }, errors: at(1) },
    bad('indexedDB.open("a")', 1),
    bad('const a = 1\nindexedDB.open("a")', 1, 2),
    // The same names reached another way.
    bad('window["localStorage"]', 1),
    bad('self[`sessionStorage`].clear()', 1),
    bad('globalThis.self.window.indexedDB', 1),
    bad('(window as Window)["localStorage"]', 1),
    bad('document.defaultView?.localStorage', 1),
    bad('window!.localStorage', 1),
    bad('(window satisfies Window).localStorage', 1),
    bad('(<Window>window).localStorage', 1),
    bad('(window?.self).localStorage', 1),
    bad('const { window: w = other } = globalThis; w.localStorage', 43),
    bad('const w = window; w.localStorage', 19),
    bad('const { localStorage } = window', 9),
    bad('const { localStorage: s } = window', 9),
    bad('const { window: { sessionStorage } } = globalThis', 19),
    bad('const { navigator: { indexedDB } } = self', 22),
    bad('let s; ({ localStorage: s } = window)', 11),
    bad('const { ...rest } = window; rest.localStorage', 29),
  ],
})
