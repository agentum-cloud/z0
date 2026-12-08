// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { cn } from './cn'

describe('cn', () => {
  it('drops what is false and lets the last conflicting utility win', () => {
    expect(cn('p-2', false, undefined, 'p-4', { 'text-sm': true, 'text-lg': false })).toBe('p-4 text-sm')
  })
})
