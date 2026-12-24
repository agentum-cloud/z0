// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PrefixContext } from '../router'
import type { Problem } from '../sdk'
import { ProblemPanel, ProblemScreen } from './problem'

afterEach(cleanup)

const shown = (problem: Problem, again = vi.fn()) =>
  render(
    <PrefixContext value="/app">
      <ProblemScreen problem={problem} again={again} />
    </PrefixContext>,
  )

describe('ProblemPanel', () => {
  it('shows the refusal of the API as an alert with its title, detail and status, as text', () => {
    render(<ProblemPanel problem={{ code: 'forbidden', status: 403, title: '<img src=x onerror=alert(1)>', detail: 'You may not list orders.' }} />)
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toContain('<img src=x onerror=alert(1)>')
    expect(alert.textContent).toContain('You may not list orders.')
    expect(alert.textContent).toContain('Status 403')
    expect(alert.querySelector('img')).toBeNull()
  })
})

describe('ProblemScreen', () => {
  it.each([
    { status: 502, title: '', want: 'The service failed' }, // a proxy's page, not a problem document
    { status: 404, title: '  ', want: 'Nothing was found here' },
    { status: 0, title: '​', want: 'The service could not be reached' },
    { status: 400, title: '', want: 'The request failed' },
    { status: 403, title: 'Forbidden', want: 'Forbidden' },
  ])('never draws an empty heading: status $status with the title "$title" is headed "$want"', ({ status, title, want }) => {
    shown({ code: 'unreadable', status, title })
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe(want)
  })

  it('has one way out for each kind of problem: sign in by a page load, leave, or read again', () => {
    window.history.replaceState(null, '', '/app/orders?sort=number')
    shown({ code: 'unauthorized', status: 401, title: 'Unauthorized' })
    expect(screen.getByRole('link', { name: 'Sign in' }).getAttribute('href')).toBe('/app/orders?sort=number')
    cleanup()
    for (const status of [403, 404]) {
      shown({ code: 'x', status, title: 'x' })
      expect(screen.getByRole('link', { name: 'Go to the first page' }).getAttribute('href')).toBe('/app/')
      cleanup()
    }
    const again = vi.fn()
    shown({ code: 'unreadable', status: 0, title: 'x' }, again)
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(again).toHaveBeenCalledOnce()
    expect(screen.queryByText(/Status/)).toBeNull() // the service said none
  })
})
