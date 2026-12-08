// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the rules must not refuse: realistic units, the kind a screen and a registry copy are made of (a shadcn button with cva, Slot and
// a ref prop; a native dialog; a search field with catalogue text; effects that start and stop a timer or a listener; a Radix popover;
// shadowed names; a test that reads markup and types a fake `fetch`). Each rule reads each file and must report nothing. The rules that
// need the compiler's types (`masked-field-needs-undefined`, `no-response-promise-outside-sdk`) have their own tests.
import { readdirSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { describe } from 'vitest'
import rules from './index.js'
import { tester } from './tester.js'

const dir = path.join(import.meta.dirname, 'fixtures', 'units')
const units = readdirSync(dir, { recursive: true, encoding: 'utf8' })
  .filter((file) => file.endsWith('.tsx'))
  .sort()
  .map((file) => ({ name: file, code: readFileSync(path.join(dir, file), 'utf8'), filename: 'a.tsx' }))

describe('the units of the fixtures folder', () => {
  for (const name of ['disable-needs-reason', 'no-colour-literal', 'no-dangerous-html', 'no-inline-style', 'no-raw-network', 'no-web-storage']) {
    tester().run(name, rules.rules[name], { valid: units, invalid: [] })
  }
})
