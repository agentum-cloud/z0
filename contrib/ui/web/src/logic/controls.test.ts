// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import type { Controls } from '../sdk'
import { actionsOf, executorOf } from './controls'

const href = '/app/api/orders/1'

describe('executorOf', () => {
  // The table of today: no control has an executor, so no screen draws an action. A story that builds an executor adds its row here.
  it.each(['update', 'patch', 'delete', 'restore', 'approve', 'constructor', '__proto__', 'toString', ''])('has none for the control %j', (name) => {
    expect(executorOf(name)).toBeUndefined()
  })
})

describe('actionsOf', () => {
  it('is empty for every control the document grants while the UI has no executor for it', () => {
    const controls: Controls = { patch: { method: 'PATCH', href }, delete: { method: 'DELETE', href }, approve: { method: 'POST', href } }
    expect(actionsOf(controls)).toEqual([])
    expect(actionsOf(undefined)).toEqual([])
    expect(actionsOf({})).toEqual([])
  })
})
