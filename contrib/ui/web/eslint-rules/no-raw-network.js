// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { forbidGlobals } from './forbid-globals.js'

/** Every request leaves through the SDK (`packages/sdk`): it adds the base, the headers, the key of the draft and the redirect rule. */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No fetch, XMLHttpRequest, EventSource, WebSocket, WebTransport, sendBeacon, BroadcastChannel or postMessage outside the SDK.' },
    messages: { network: 'Call the SDK (@agentum-cloud/z0-sdk): a request made here skips its base, its headers and its rules.' },
    schema: [],
  },
  create: forbidGlobals(['fetch', 'XMLHttpRequest', 'EventSource', 'WebSocket', 'WebTransport', 'sendBeacon', 'BroadcastChannel', 'postMessage'], 'network'),
}
