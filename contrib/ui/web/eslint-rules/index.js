// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The local ESLint plugin `z0`: what the conventions of the app UI forbid and a generic rule cannot say. One file per rule, one test file per rule.
import disableNeedsReason from './disable-needs-reason.js'
import maskedFieldNeedsUndefined from './masked-field-needs-undefined.js'
import noColourLiteral from './no-colour-literal.js'
import noDangerousHtml from './no-dangerous-html.js'
import noInlineStyle from './no-inline-style.js'
import noRawNetwork from './no-raw-network.js'
import noResponsePromiseOutsideSdk from './no-response-promise-outside-sdk.js'
import noWebStorage from './no-web-storage.js'

export default {
  meta: { name: 'z0' },
  rules: {
    'disable-needs-reason': disableNeedsReason,
    'masked-field-needs-undefined': maskedFieldNeedsUndefined,
    'no-colour-literal': noColourLiteral,
    'no-dangerous-html': noDangerousHtml,
    'no-inline-style': noInlineStyle,
    'no-raw-network': noRawNetwork,
    'no-response-promise-outside-sdk': noResponsePromiseOutsideSdk,
    'no-web-storage': noWebStorage,
  },
}
