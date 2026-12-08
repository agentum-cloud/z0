import rule from './no-raw-network.js'
import { tester } from './tester.js'

const globals = { fetch: 'readonly', XMLHttpRequest: 'readonly', EventSource: 'readonly', WebSocket: 'readonly', window: 'readonly', globalThis: 'readonly' }

tester().run('no-raw-network', rule, {
  valid: [
    { code: 'import { fetch } from "./sdk"; fetch("/a")', filename: 'a.ts', languageOptions: { globals } },
    { code: 'function f(fetch) { return fetch("/a") }', filename: 'a.ts', languageOptions: { globals } },
    { code: 'const x = window.location', filename: 'a.ts', languageOptions: { globals } },
    { code: 'type F = typeof globalThis.fetch', filename: 'a.ts', languageOptions: { globals } },
  ],
  invalid: [
    { code: 'fetch("/a")', filename: 'a.ts', languageOptions: { globals }, errors: [{ messageId: 'network' }] },
    { code: 'fetch("/a")', filename: 'a.ts', errors: [{ messageId: 'network' }] },
    { code: 'new XMLHttpRequest()', filename: 'a.ts', languageOptions: { globals }, errors: [{ messageId: 'network' }] },
    { code: 'new EventSource("/e")', filename: 'a.ts', errors: [{ messageId: 'network' }] },
    { code: 'new WebSocket("/w")', filename: 'a.ts', errors: [{ messageId: 'network' }] },
    { code: 'window.fetch("/a")', filename: 'a.ts', languageOptions: { globals }, errors: [{ messageId: 'network' }] },
    { code: 'globalThis.fetch("/a")', filename: 'a.ts', languageOptions: { globals }, errors: [{ messageId: 'network' }] },
    { code: 'navigator.sendBeacon("/a")', filename: 'a.ts', errors: [{ messageId: 'network' }] },
  ],
})
