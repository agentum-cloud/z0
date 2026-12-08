import rule from './no-web-storage.js'
import { tester } from './tester.js'

const globals = { localStorage: 'readonly', sessionStorage: 'readonly', window: 'readonly' }
const at = (column, line = 1) => [{ messageId: 'storage', line, column }]
const bad = (code, column, line) => ({ code, filename: 'a.ts', errors: at(column, line) })

tester().run('no-web-storage', rule, {
  valid: [
    { code: 'const localStorage = new Map(); localStorage.get("a")', filename: 'a.ts', languageOptions: { globals } },
    { code: 'const x = window.location', filename: 'a.ts', languageOptions: { globals } },
    { code: 'cookieStore.get("a")', filename: 'a.ts' },
    { code: 'const window = { localStorage: 1 }; window.localStorage', filename: 'a.ts' }, // a name the file declares is not the global
    { code: 'function f(self: { sessionStorage: number }) { return self.sessionStorage }', filename: 'a.ts' },
    { code: 'const { localStorage } = cache', filename: 'a.ts' },
    { code: 'const { location } = window', filename: 'a.ts' },
    { code: 'const w = {}; const { navigator: n } = w; n.indexedDB', filename: 'a.ts' },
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
    bad('const w = window; w.localStorage', 19),
    bad('const { localStorage } = window', 9),
    bad('const { localStorage: s } = window', 9),
    bad('const { window: { sessionStorage } } = globalThis', 19),
    bad('const { navigator: { indexedDB } } = self', 22),
    bad('let s; ({ localStorage: s } = window)', 11),
    bad('const { ...rest } = window; rest.localStorage', 29),
  ],
})
