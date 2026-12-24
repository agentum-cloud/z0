// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import type { Problem } from '@agentum-cloud/z0-sdk'
import { afterEach, describe, expect, it } from 'vitest'
import { ProblemPanel } from './problem'

afterEach(cleanup)

describe('ProblemPanel', () => {
  it('shows the refusal of the API as an alert with its title, detail and status', () => {
    const problem: Problem = { code: 'forbidden', status: 403, title: 'Forbidden', detail: 'You may not list orders.' }
    render(<ProblemPanel problem={problem} />)
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toContain('Forbidden')
    expect(alert.textContent).toContain('You may not list orders.')
    expect(alert.textContent).toContain('Status 403')
  })

  it('draws the words of the server as text', () => {
    const problem: Problem = { code: 'forbidden', status: 403, title: '<img src=x onerror=alert(1)>' }
    const { container } = render(<ProblemPanel problem={problem} />)
    expect(container.querySelector('img')).toBeNull()
    expect(screen.getByRole('heading').textContent).toBe('<img src=x onerror=alert(1)>')
  })
})
