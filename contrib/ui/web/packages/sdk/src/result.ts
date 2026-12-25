// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a call gives back: a value, never a thrown error for what the server may answer (a refusal, a stale version, a step-up).
// A network failure still throws (the transport's own error), and so does a call that breaks a rule of the SDK (a foreign href, a changed draft).
import { type Challenge, type FieldProblem, type Problem, fieldProblems, nonNegativeInt, parseChallenge, parseProblem } from './problem.ts'

export interface Success<T> {
  readonly ok: true
  readonly status: number
  readonly data: T
  /** The entity-tag of the answer, for a record. */
  readonly etag?: string
  /** `Location` of a create: a path of the service, to give to `get`. */
  readonly location?: string
  /** True when the server answered a resent key with the first answer (`Idempotent-Replayed`). */
  readonly replayed: boolean
}

interface Refused {
  readonly ok: false
  readonly status: number
  readonly problem: Problem
  /** The field faults by JSON Pointer (`pointer('total')`). */
  readonly fields: ReadonlyMap<string, readonly FieldProblem[]>
}

/** 412: the record changed since the version the caller saw. The answer holds no record: read it again from its `self` and merge. */
export interface Conflict extends Refused {
  readonly kind: 'conflict'
}

/** 401 `insufficient_user_authentication` (RFC 9470): the person must sign in again, at most `maxAge` seconds ago, with `acrValues`. */
export interface StepUp extends Refused {
  readonly kind: 'step-up'
  readonly challenge: Challenge
  readonly acrValues?: string
  readonly maxAge?: number
}

/** Any other 401: no session, or a session that ended. */
export interface Unauthorized extends Refused {
  readonly kind: 'unauthorized'
  readonly challenge?: Challenge
}

/** Every other refusal: branch on `problem.code`. */
export interface Rejected extends Refused {
  readonly kind: 'problem'
}

export type Failure = Conflict | StepUp | Unauthorized | Rejected
export type Result<T> = Success<T> | Failure

/** A redirect the client did not follow (`redirect: 'manual'`): a browser hides its status (`opaqueredirect`), a server-side fetch shows a 3xx. */
function isRedirect(response: Response): boolean {
  return response.type === 'opaqueredirect' || (response.status >= 300 && response.status < 400)
}

const isHtml = (response: Response): boolean => /\btext\/html\b/i.test(response.headers.get('Content-Type') ?? '')

/** Something in front of the service answered instead of it: a redirect, or a page of HTML where JSON was owed (the sign-in of the person). */
export function isSignInResponse(response: Response): boolean {
  return isRedirect(response) || (response.ok && isHtml(response))
}

/** The service did not answer: a page or a redirect of something in front of it, usually the sign-in of the person. */
function notSignedIn(response: Response): Unauthorized {
  const problem: Problem = { code: 'unreadable', status: response.status, title: response.statusText }
  return { ok: false, status: response.status, problem, fields: new Map(), kind: 'unauthorized' }
}

/** A refusal: `response` is not a success, `text` is its body. */
export function failure(response: Response, text: string): Failure {
  if (isRedirect(response)) return notSignedIn(response)
  const problem = parseProblem(response.status, response.statusText, response.headers.get('Content-Type'), text)
  const base = { ok: false, status: response.status, problem, fields: fieldProblems(problem) } as const
  if (response.status === 412) return { ...base, kind: 'conflict' }
  if (response.status === 401) {
    const challenge = parseChallenge(response.headers.get('WWW-Authenticate'))
    const bearer = challenge?.scheme.toLowerCase() === 'bearer' ? challenge : undefined // only a Bearer challenge speaks of a step-up (RFC 9470)
    if (problem.code === 'insufficient_user_authentication' || bearer?.params.error === 'insufficient_user_authentication') {
      const acrValues = problem.acr_values ?? bearer?.params.acr_values
      const maxAge = problem.max_age ?? nonNegativeInt(bearer?.params.max_age)
      return {
        ...base,
        kind: 'step-up',
        challenge: bearer ?? { scheme: 'Bearer', params: {} },
        ...(acrValues === undefined ? {} : { acrValues }),
        ...(maxAge === undefined ? {} : { maxAge }),
      }
    }
    return { ...base, kind: 'unauthorized', ...(challenge === undefined ? {} : { challenge }) }
  }
  return { ...base, kind: 'problem' }
}

/**
 * Whether a refusal of a write says that it was not done: the service itself refused it (a 4xx with a code of its own). Every other answer says nothing
 * of the write: a 5xx, a 408, and a 4xx with no code, which is of something in front of the service (a proxy, a gateway) that may have passed it on.
 */
export function wasNotDone({ status, problem: { code } }: Failure): boolean {
  return status >= 400 && status < 500 && status !== 408 && code !== 'unreadable'
}

/** A success status with a body that is no document of the service: a page of HTML is a sign-in page, anything else is unreadable. */
export function unreadable(response: Response): Failure {
  return isHtml(response) ? notSignedIn(response) : failure(response, '')
}

export function success<T>(response: Response, data: T): Success<T> {
  const etag = response.headers.get('ETag')
  const location = response.headers.get('Location')
  return {
    ok: true,
    status: response.status,
    data,
    replayed: response.headers.get('Idempotent-Replayed') === 'true',
    ...(etag === null ? {} : { etag }),
    ...(location === null ? {} : { location }),
  }
}
