// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './disable-needs-reason.js'
import z0 from './index.js'
import { tester } from './tester.js'

// The directives here suppress nothing (the rules they name are not on): the unused-directive check is not what these tests are about.
const linterOptions = { reportUnusedDisableDirectives: 'off' }
// The plugin is defined so that a comment can name its rules (an undefined rule is an error of its own).
const plugins = { z0 }
const ok = (code) => ({ code, filename: 'a.ts', linterOptions, plugins })
const bad = (code, column, line = 1, messageId = 'reason') => ({ code, filename: 'a.ts', linterOptions, plugins, errors: [{ messageId, line, column }] })

tester().run('disable-needs-reason', rule, {
  valid: [
    ok('// eslint-disable-next-line no-console -- the SDK owns it\nlocalStorage.x'),
    ok('localStorage.x // eslint-disable-line no-console -- measured: needed'),
    ok('/* eslint-disable no-console -- a log tool */'),
    ok('/* eslint-disable no-console, no-undef -- two rules, one reason */'),
    ok('// eslint z0/x: off is prose in a line comment'),
    ok('/* global fetch */'),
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
    bad('// header\n/* eslint-disable */', 1, 1, 'names'),
    bad('// header\n// eslint-disable-next-line', 1, 1, 'names'),
    // A reason alone does not name a rule: it turns every rule off all the same.
    bad('// header\n/* eslint-disable -- the registry copy needs it */', 1, 1, 'names'),
    bad('// header\n// eslint-disable-next-line -- why', 1, 1, 'names'),
    bad('// header\n/* oxlint-disable -- why */', 1, 1, 'names'),
    // A directive that turns this rule off turns the rest of the checks off.
    bad('// header\n/* eslint-disable z0/disable-needs-reason -- why */', 1, 1, 'self'),
    bad('// header\n// eslint-disable-next-line no-console, z0/disable-needs-reason -- why', 1, 1, 'self'),
    // A rule config comment turns a rule off with no directive.
    bad('/* eslint z0/no-web-storage: off */', 1, 1, 'config'),
    bad('// header\n/* eslint z0/no-web-storage: 0, z0/no-raw-network: "off" */', 1, 2, 'config'),
    bad('/*eslint no-console: [0]*/', 1, 1, 'config'),
    bad('/* eslint   z0/no-web-storage : off */', 1, 1, 'config'),
  ],
})
