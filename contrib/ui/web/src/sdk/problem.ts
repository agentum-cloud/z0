// A refused request is a problem (RFC 9457, docs/hypermedia.md section 7); a 401 also carries a challenge (RFC 6750, RFC 9470).
import type { components } from './api'

export type WireProblem = components['schemas']['problem']
export type FieldProblem = NonNullable<WireProblem['errors']>[number]

/**
 * The problem as the SDK hands it on: the codes of the document, `unreadable` for an answer that is no problem document (a proxy's page),
 * and the two members of a step-up problem (RFC 9470).
 */
export type Problem = Omit<WireProblem, 'code'> & {
  readonly code: WireProblem['code'] | 'unreadable'
  readonly acr_values?: string
  readonly max_age?: number
}

export function parseProblem(status: number, statusText: string, contentType: string | null, text: string): Problem {
  if (contentType !== null && /\bjson\b|\+json\b/.test(contentType)) {
    try {
      // The boundary: a problem document is trusted for its shape the way every answer is; a body that is not an object falls through.
      const body = JSON.parse(text) as Partial<Problem> | null
      if (body !== null && typeof body === 'object' && typeof body.code === 'string') {
        return { ...body, code: body.code, status: body.status ?? status, title: body.title ?? statusText }
      }
    } catch {
      // not JSON after all
    }
  }
  return { code: 'unreadable', status, title: statusText }
}

/** A JSON Pointer (RFC 6901) to a member of the body: where `errors` names a field. */
export function pointer(...names: readonly string[]): string {
  return names.map((n) => '/' + n.replaceAll('~', '~0').replaceAll('/', '~1')).join('')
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

const param = /\s*,?\s*([!#$%&'*+.^_`|~0-9A-Za-z-]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|([^\s,]+))/y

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
