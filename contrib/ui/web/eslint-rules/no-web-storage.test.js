import rule from './no-web-storage.js'
import { tester } from './tester.js'

const globals = { localStorage: 'readonly', sessionStorage: 'readonly', window: 'readonly' }

tester().run('no-web-storage', rule, {
  valid: [
    { code: 'const localStorage = new Map(); localStorage.get("a")', filename: 'a.ts', languageOptions: { globals } },
    { code: 'const x = window.location', filename: 'a.ts', languageOptions: { globals } },
    { code: 'cookieStore.get("a")', filename: 'a.ts' },
  ],
  invalid: [
    { code: 'localStorage.setItem("a", "b")', filename: 'a.ts', languageOptions: { globals }, errors: [{ messageId: 'storage' }] },
    { code: 'sessionStorage.getItem("a")', filename: 'a.ts', errors: [{ messageId: 'storage' }] },
    { code: 'window.localStorage.clear()', filename: 'a.ts', languageOptions: { globals }, errors: [{ messageId: 'storage' }] },
    { code: 'indexedDB.open("a")', filename: 'a.ts', errors: [{ messageId: 'storage' }] },
  ],
})
