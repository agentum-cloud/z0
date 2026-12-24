// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LoginContext } from '../logic/step-up'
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

  it.each([
    { asks: 'a newer sign-in', problem: { max_age: 0 }, why: /yours is too old/, query: '' },
    { asks: 'a second factor', problem: { acr_values: 'urn:x mfa' }, why: /a second factor.*set one up/, query: '&acr_values=urn%3Ax+mfa' },
  ])('says why $asks is needed and links the login, which comes back here; nothing is sent again', ({ problem, why, query }) => {
    window.history.replaceState(null, '', '/app/orders/7?tab=a&b=ú')
    const again = vi.fn()
    const stepUp: Problem = { code: 'insufficient_user_authentication', status: 401, title: 'Unauthorized', ...problem }
    render(
      <LoginContext value="/login">
        <ProblemScreen problem={stepUp} again={again} />
        <ProblemPanel problem={stepUp} />
      </LoginContext>,
    )
    const links = screen.getAllByRole('link', { name: 'Sign in again' })
    expect(links.map((link) => link.getAttribute('href'))).toEqual(Array(2).fill(`/login?return=%2Fapp%2Forders%2F7%3Ftab%3Da%26b%3D%25C3%25BA${query}`))
    expect(screen.getAllByText(why)).toHaveLength(2)
    expect(screen.getAllByText(/Nothing has been done/)).toHaveLength(2)
    expect(again).not.toHaveBeenCalled()
  })

  it('falls back to a load of the page when the app gave no login', () => {
    window.history.replaceState(null, '', '/app/orders')
    shown({ code: 'insufficient_user_authentication', status: 401, title: 'Unauthorized', max_age: 0 })
    expect(screen.getByRole('link', { name: 'Sign in' }).getAttribute('href')).toBe('/app/orders')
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
