// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { render } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { List } from './list'

test('list renders a row', () => {
  const { container } = render(<List rows={[{ id: '1', name: 'A' }]} empty="none" />)
  expect(container.innerHTML).toContain('A')
})
test('a fake fetch', () => {
  const fake = vi.fn<typeof fetch>()
  expect(fake).not.toHaveBeenCalled()
})
