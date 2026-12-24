// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A step-up (RFC 9470): the rules of the app let this person do it, after a newer sign-in or one with a second factor. The person is told why, goes to
// the login and comes back to the same page. What was asked is never sent again by itself: the person presses it again.
import { createContext, use } from 'react'
import type { Problem } from '../sdk'

/** The path of the login of the app, which `<App>` provides from the config; undefined when the app gave none that can be linked. */
export const LoginContext = createContext<string | undefined>(undefined)

export interface StepUp {
  /** The login, coming back to this page; the levels asked go with it, so that the login can tell a person with no second factor how to get one. */
  readonly href: string
  /** Why: a sign-in with a second factor is asked, not only a new one. */
  readonly factor: boolean
}

/** The address of a page of this app to come back to, for the login of the app at `login`. */
function stepUpHref(login: string, here: string, acr: string | undefined): string {
  const query = new URLSearchParams({ return: here, ...(acr === undefined ? {} : { acr_values: acr }) })
  return `${login}?${query.toString()}`
}

/** What a problem asks of the person's sign-in, or undefined when it is no step-up or the app has no login to link. */
export function useStepUp(problem: Problem): StepUp | undefined {
  const login = use(LoginContext)
  if (login === undefined || problem.code !== 'insufficient_user_authentication') return undefined
  return { href: stepUpHref(login, window.location.pathname + window.location.search, problem.acr_values), factor: problem.acr_values !== undefined }
}
