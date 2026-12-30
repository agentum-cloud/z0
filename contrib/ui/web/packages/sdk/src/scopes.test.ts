// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest'
import { scopeDescriptions } from './index.ts'

it('uses only unambiguous display hints within the supported set', () => {
  const supported = ['view', 'extra', 'old', 'broken', 'control', 'large']
  const view = { code: 'view', label: 'View person', description: '{me} <b>literal</b>', authority: true }
  const extra = { code: 'extra', description: '🌱'.repeat(500) }
  const scopes = [null, 3, view, view, extra, { code: 'admin', label: 'Unrequested' }, { code: 'broken', label: 12 },
    { code: 'control', description: 'line\nbreak' }, { code: 'large', description: '🌱'.repeat(501) },
    { code: 'old', label: 'A' }, { code: 'old', label: 'B' }, { code: 'old', label: 'A' }]
  expect([...scopeDescriptions({ scopes }, supported).values()]).toEqual([
    { code: 'view', label: view.label, description: view.description }, extra,
  ])
  for (const bad of [undefined, null, [], { scopes: 'view' }]) expect(scopeDescriptions(bad, supported).size).toBe(0)
})
