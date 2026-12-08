// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// How a global object is reached in ways the other tests do not spell: a name assigned later, a default, a comma expression, the frames of a
// window, the call forms that read a member, the names a browser keeps data in or sends data by; and, with the compiler's types, a value
// whose type is a global object's whatever the expression.
import network from './no-raw-network.js'
import { tester, typedFile, typedTester } from './tester.js'
import storage from './no-web-storage.js'

const bad = (code, messageId, filename = 'a.ts') => ({ code, filename, errors: [{ messageId }] })
const store = (code) => bad(code, 'storage')
const net = (code) => bad(code, 'network')

tester().run('no-web-storage: more ways to reach and more names', storage, {
  valid: [
    { code: 'const o = { cookie: 1 }; o.cookie', filename: 'a.ts' },
    { code: 'const { cookie } = jar', filename: 'a.ts' },
    { code: 'let w = {}; w = other; w.localStorage', filename: 'a.ts' },
    { code: 'const f = (w = other) => w.localStorage', filename: 'a.ts' },
    // A template key with an expression in it is a key computed from a value.
    { code: 'const x = "local"; window[`${x}Storage`]', filename: 'a.ts' },
    { code: 'const x = "Storage"; window[`local${x}`]', filename: 'a.ts' },
    { code: 'const x = "a"; window[`localStorage${x}`]; window[`${x}localStorage`]', filename: 'a.ts' },
    { code: 'type T = typeof document.cookie', filename: 'a.ts' },
  ],
  invalid: [
    store('document.cookie = "a=b"'),
    store('const c = window.document.cookie'),
    store('const { cookie } = document'),
    store('cookieStore.set("a", "b")'),
    store('caches.open("a")'),
    store('navigator.storage.getDirectory()'),
    store('const { storage } = navigator'),
    store('let w; w = window; w.localStorage'),
    store('let w = other; w = self; w.sessionStorage'),
    store('const f = (w = window) => w.localStorage'),
    store('function d(w = window) { return w.localStorage }'),
    store('(0, window).localStorage'),
    store('window.top?.localStorage'),
    store('window.parent.sessionStorage'),
    store('Reflect.get(window, "localStorage")'),
    store('Object.getOwnPropertyDescriptor(window, "localStorage")'),
    // A nested pattern with a default (`= {}`): the default is not the object.
    store('const { window: { localStorage } = {} } = globalThis'),
    store('const { window: { localStorage: s } = other } = self'),
  ],
})

tester().run('no-raw-network: more names', network, {
  valid: [{ code: 'worker.postMessage(m); channel.postMessage(m)', filename: 'a.ts' }],
  invalid: [
    net('new WebTransport(u)'),
    net('new BroadcastChannel("a")'),
    net('window.postMessage(m, "*")'),
    net('postMessage(m)'),
    net('top.postMessage(m, "*")'),
    net('window.parent.postMessage(m, "*")'),
    net('const { postMessage } = window'),
  ],
})

// The compiler's types: the file is `typedFile` (strict, DOM) and the code is the text below.
const typed = (code, messageId) => ({ code, filename: typedFile, errors: [{ messageId }] })
const ok = (code) => ({ code, filename: typedFile })

typedTester().run('no-web-storage: by type', storage, {
  valid: [
    ok('declare const cache: { localStorage: number }; cache.localStorage'),
    ok('declare const el: HTMLElement; el.dataset'),
    // The app's own types named like the DOM's (an ERP document, a time window) are not the DOM's: only a library declaration is.
    ok('export interface Document { storage: string; caches: number; cookie: string }\ndeclare const d: Document; d.storage; d.caches; d.cookie'),
    ok('export interface Window { localStorage: string }\ndeclare const w: Window; w.localStorage'),
  ],
  invalid: [
    typed('declare const get: () => Window; get().localStorage', 'storage'),
    typed('function d(w: Window = window) { return w.localStorage }', 'storage'),
    typed('declare const el: HTMLElement; el.ownerDocument.defaultView?.localStorage', 'storage'),
    typed('declare const f: HTMLIFrameElement; f.contentWindow?.sessionStorage', 'storage'),
    typed('declare const d: Document; d.cookie', 'storage'),
    typed('declare const w: Window | null; w?.indexedDB', 'storage'),
    typed('declare const w: Window & typeof globalThis; const { localStorage } = w', 'storage'),
  ],
})

typedTester().run('no-raw-network: by type', network, {
  valid: [
    ok('declare const o: { sendBeacon: number }; o.sendBeacon'),
    ok('export interface Window { postMessage: string }\ndeclare const w: Window; w.postMessage'),
    ok('export interface Navigator { sendBeacon: string }\ndeclare const n: Navigator; n.sendBeacon'),
  ],
  invalid: [typed('Navigator.prototype.sendBeacon.call(navigator, u)', 'network'), typed('declare const n: Navigator; n.sendBeacon("/a")', 'network')],
})
