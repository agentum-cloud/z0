// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A refused request is a problem (RFC 9457, docs/hypermedia.md section 7); a 401 also carries a challenge (RFC 6750, RFC 9470).
// The answer of a gateway or a proxy may be anything: what the SDK hands on is checked member by member, never cast.
import { isRecord } from './json.ts'

/** The codes of a problem document the service lists (the OpenAPI document of the service is their source: a test compares them). */
export const KNOWN_CODES = [
  'no_such_path', 'method_not_allowed', 'invalid_query', 'invalid_header', 'unsupported_media', 'body_too_large', 'not_acceptable', 'invalid_body',
  'invalid_record', 'invalid_batch', 'invalid_operation', 'not_found', 'forbidden', 'undetermined', 'insufficient_scope', 'precondition_failed',
  'precondition_required', 'unique_conflict', 'referenced', 'approval_refused', 'contention', 'outcome_unknown', 'timeout', 'too_many_parameters',
  'key_reused', 'unauthorized', 'insufficient_user_authentication', 'invalid_host', 'invalid_origin', 'hook_refused', 'database_refused',
  'internal_error', 'unknown_reference', 'not_shown', 'list_not_shown', 'in_use', 'action_refused', 'stale', 'last_owner',
] as const

/** The codes of one fault of `errors`: those of a field, then the codes of a problem (an operation of a batch). */
export const KNOWN_FIELD_CODES = [
  'required', 'wrong_type', 'unknown_field', 'too_short', 'too_long', 'not_in_enum', 'too_small', 'too_large', 'forbidden_character', 'invalid_id',
  'immutable', 'generated', 'too_deep',
  'not_read', 'unknown_fact', 'unknown_operation', 'no_target', 'no_input', 'in_past', 'request_closed', 'one_vote', ...KNOWN_CODES,
] as const

// A code is a string: a module of the app may add its own, and the known ones are only a hint to the editor.
type Hint<T extends string> = T | (string & Record<never, never>)
export type ProblemCode = Hint<(typeof KNOWN_CODES)[number] | 'unreadable'>
export type FieldCode = Hint<(typeof KNOWN_FIELD_CODES)[number]>

/** One fault of `errors`: of a field (`field` is its JSON Pointer), of an operation of a batch (`index`, `status`), or of the request. */
export interface FieldProblem {
  readonly code: FieldCode
  readonly detail: string
  readonly field?: string
  readonly index?: number
  readonly status?: number
}

/** The line of a rule that a refused request came nearest to, and the conditions of it that were not met: JSON Pointers into the table (`/rows/0/when/all/2`). */
export interface Near {
  readonly row: string
  readonly row_title?: string
  /** The version that the pointers are of; absent for a table that is not saved. */
  readonly version_id?: string
  readonly failed: readonly string[]
}

/** The member `near` of a refusal or of a trial; undefined for what is none. */
export function nearOf(value: unknown): Near | undefined {
  if (!isRecord(value) || typeof value.row !== 'string' || !Array.isArray(value.failed) || !value.failed.every((at) => typeof at === 'string')) return undefined
  const [title, version] = [text(value.row_title), text(value.version_id)]
  return { row: value.row, failed: value.failed, ...(title === undefined ? {} : { row_title: title }), ...(version === undefined ? {} : { version_id: version }) }
}

/**
 * The problem as the SDK hands it on: the codes of the document, `unreadable` for an answer that is no problem document (a proxy's page),
 * and the two members of a step-up problem (RFC 9470).
 */
export interface Problem {
  readonly code: ProblemCode
  readonly status: number
  readonly title: string
  readonly detail?: string
  readonly errors?: readonly FieldProblem[]
  readonly errors_truncated?: boolean
  /** With the code `forbidden` or `undetermined`: the decision table that refused, and the key of its row. */
  readonly decision?: string
  readonly row?: string
  /** The title of that row, for a person; absent where it has none. A program reads the key. */
  readonly row_title?: string
  /** The version of the table that has the row, where the problem names one. */
  readonly version_id?: string
  /** Of a refusal that no deny row made: the allow row nearest to the request, for whoever may read the table. */
  readonly near?: Near
  /**
   * Of a trial, as a JSON Pointer: the condition of the table that reads what this person may not see, or the member of the body. With `not_shown` it is a field, and
   * a record that is made up helps; with `list_not_shown` a list that they may not see whole, and none does.
   */
  readonly field?: string
  /** With them: the same request passes once others have approved it (`_approvable` of the document says the same). */
  readonly approvable?: true
  /** Of a trial that is `undetermined`: the fields that the table reads and the application fills in by itself, so the real request may be allowed. */
  readonly hook_set?: readonly string[]
  /** With `insufficient_scope`: the scopes the token lacks. */
  readonly scope?: string
  readonly acr_values?: string
  readonly max_age?: number
}

/** A number of seconds, a count or an index: a whole number from 0, in a number or in a string of digits; anything else is not one. */
export function nonNegativeInt(value: unknown): number | undefined {
  if (typeof value === 'number') return Number.isSafeInteger(value) && value >= 0 ? value : undefined
  return typeof value === 'string' && /^\d{1,15}$/.test(value) ? Number(value) : undefined
}

function text(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined
}

function fault(value: unknown): FieldProblem | undefined {
  if (!isRecord(value)) return undefined
  const code = text(value.code)
  if (code === undefined) return undefined
  const field = text(value.field)
  const index = typeof value.index === 'number' ? nonNegativeInt(value.index) : undefined
  const status = typeof value.status === 'number' ? nonNegativeInt(value.status) : undefined
  return {
    code,
    detail: text(value.detail) ?? '',
    ...(field === undefined ? {} : { field }),
    ...(index === undefined ? {} : { index }),
    ...(status === undefined ? {} : { status }),
  }
}

export function parseProblem(status: number, statusText: string, contentType: string | null, body: string): Problem {
  if (contentType !== null && /\bjson\b|\+json\b/.test(contentType)) {
    try {
      const parsed: unknown = JSON.parse(body)
      const code = isRecord(parsed) ? text(parsed.code) : undefined
      if (isRecord(parsed) && code !== undefined) {
        const errors = Array.isArray(parsed.errors) ? parsed.errors.map(fault).filter((e) => e !== undefined) : undefined
        const detail = text(parsed.detail)
        const decision = text(parsed.decision)
        const row = text(parsed.row)
        const rowTitle = text(parsed.row_title)
        const version = text(parsed.version_id)
        const near = nearOf(parsed.near)
        const field = text(parsed.field)
        const hookSet = Array.isArray(parsed.hook_set) ? parsed.hook_set.filter((name) => typeof name === 'string') : undefined
        const scope = text(parsed.scope)
        const acrValues = text(parsed.acr_values)
        const maxAge = nonNegativeInt(parsed.max_age)
        return {
          code,
          status: typeof parsed.status === 'number' && Number.isInteger(parsed.status) ? parsed.status : status,
          title: text(parsed.title) ?? statusText,
          ...(detail === undefined ? {} : { detail }),
          ...(errors === undefined ? {} : { errors }),
          ...(typeof parsed.errors_truncated === 'boolean' ? { errors_truncated: parsed.errors_truncated } : {}),
          ...(decision === undefined ? {} : { decision }),
          ...(row === undefined ? {} : { row }),
          ...(rowTitle === undefined ? {} : { row_title: rowTitle }),
          ...(version === undefined ? {} : { version_id: version }),
          ...(near === undefined ? {} : { near }),
          ...(field === undefined ? {} : { field }),
          ...(parsed.approvable === true ? { approvable: true as const } : {}),
          ...(hookSet === undefined ? {} : { hook_set: hookSet }),
          ...(scope === undefined ? {} : { scope }),
          ...(acrValues === undefined ? {} : { acr_values: acrValues }),
          ...(maxAge === undefined ? {} : { max_age: maxAge }),
        }
      }
    } catch {
      // not JSON after all
    }
  }
  return { code: 'unreadable', status, title: statusText }
}

/** The field faults of a problem by the JSON Pointer of the field (`/total`); a fault with no field (a request's, a batch's) is only in `errors`. */
export function fieldProblems(problem: Problem): ReadonlyMap<string, readonly FieldProblem[]> {
  const out = new Map<string, FieldProblem[]>()
  for (const e of problem.errors ?? []) {
    if (e.field === undefined) continue
    const list = out.get(e.field)
    if (list === undefined) out.set(e.field, [e])
    else list.push(e)
  }
  return out
}

export interface Challenge {
  readonly scheme: string
  readonly params: Readonly<Record<string, string>>
}

// (the spaces before a comma and those with none are two ways that never share a space: with `\s*,?\s*` a long run of them takes the square of its length)
const param = /(?:\s*,\s*|\s*)([!#$%&'*+.^_`|~0-9A-Za-z-]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|([^\s,]+))/y

/** The first challenge of a `WWW-Authenticate` header: its scheme and its parameters, quoted strings unescaped. */
export function parseChallenge(header: string | null): Challenge | undefined {
  if (header === null) return undefined
  const m = /^\s*([!#$%&'*+.^_`|~0-9A-Za-z-]+)/.exec(header)
  if (m?.[1] === undefined) return undefined
  const params: Record<string, string> = {}
  param.lastIndex = m[0].length
  for (let p = param.exec(header); p !== null; p = param.exec(header)) {
    const name = p[1]
    if (name === undefined) break
    params[name.toLowerCase()] = p[2] !== undefined ? p[2].replace(/\\(.)/g, '$1') : (p[3] ?? '')
  }
  return { scheme: m[1], params }
}
