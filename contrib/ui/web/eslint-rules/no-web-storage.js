// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { forbidGlobals } from './forbid-globals.js'

/** No draft, token or setting is kept in the browser: the server keeps state, so a second machine and a second tab see the same. */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No localStorage, sessionStorage, indexedDB, document.cookie, cookieStore, caches or navigator.storage (OPFS).' },
    messages: { storage: 'Keep it on the server: nothing is stored in the browser.' },
    schema: [],
  },
  create: forbidGlobals(['localStorage', 'sessionStorage', 'indexedDB', 'cookie', 'cookieStore', 'caches', 'storage'], 'storage'),
}
