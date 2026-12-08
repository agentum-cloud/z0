// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './disable-needs-reason.js'
import { tester } from './tester.js'

// The directives here suppress nothing (the rules they name are not on): the unused-directive check is not what these tests are about.
const linterOptions = { reportUnusedDisableDirectives: 'off' }
const ok = (code) => ({ code, filename: 'a.ts', linterOptions })
const bad = (code, column, line = 1) => ({ code, filename: 'a.ts', linterOptions, errors: [{ messageId: 'reason', line, column }] })

tester().run('disable-needs-reason', rule, {
  valid: [
    ok('// eslint-disable-next-line no-console -- the SDK owns it\nlocalStorage.x'),
    ok('localStorage.x // eslint-disable-line no-console -- measured: needed'),
    ok('/* eslint-disable no-console -- a log tool */'),
    ok('/* eslint-disable -- the whole file is generated */'),
    ok('/* oxlint-disable-next-line no-console -- why */'),
    ok('/* eslint-enable no-console */'),
    ok('// eslint-disabled is a word, not a directive'),
    ok('// a comment about eslint-disable-next-line in prose'),
  ],
  invalid: [
    bad('// eslint-disable-next-line no-console\nlocalStorage.x', 1),
    bad('a() // eslint-disable-line no-console', 5),
    bad('/* eslint-disable no-console */', 1),
    bad('// oxlint-disable-next-line no-console', 1),
    bad('// eslint-disable-next-line no-console -- ', 1),
    bad('const a = 1\n/* eslint-disable no-console */', 1, 2),
    // A directive with no rule names also silences this rule: it is reported at the start of the file.
    bad('// header\n/* eslint-disable */', 1),
    bad('// header\n// eslint-disable-next-line', 1),
  ],
})
