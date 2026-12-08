// What a call gives back: a value, never a thrown error for what the server may answer (a refusal, a stale version, a step-up).
// A network failure still throws (the transport's own error), and so does a call that breaks a rule of the SDK (a foreign href, a changed draft).
import { type Challenge, type FieldProblem, type Problem, fieldProblems, parseChallenge, parseProblem } from './problem'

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

export function failure(response: Response, text: string): Failure {
  const problem = parseProblem(response.status, response.statusText, response.headers.get('Content-Type'), text)
  const base = { ok: false, status: response.status, problem, fields: fieldProblems(problem) } as const
  if (response.status === 412) return { ...base, kind: 'conflict' }
  if (response.status === 401) {
    const challenge = parseChallenge(response.headers.get('WWW-Authenticate'))
    if (problem.code === 'insufficient_user_authentication' || challenge?.params.error === 'insufficient_user_authentication') {
      const acrValues = problem.acr_values ?? challenge?.params.acr_values
      const maxAge = problem.max_age ?? (challenge?.params.max_age === undefined ? undefined : Number(challenge.params.max_age))
      return {
        ...base,
        kind: 'step-up',
        challenge: challenge ?? { scheme: 'Bearer', params: {} },
        ...(acrValues === undefined ? {} : { acrValues }),
        ...(maxAge === undefined || Number.isNaN(maxAge) ? {} : { maxAge }),
      }
    }
    return { ...base, kind: 'unauthorized', ...(challenge === undefined ? {} : { challenge }) }
  }
  return { ...base, kind: 'problem' }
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
