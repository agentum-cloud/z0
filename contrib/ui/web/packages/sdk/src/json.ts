// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the SDK needs to look at a JSON value it was given and has not yet checked, and what keeps a value as it was written: a number that
// JavaScript cannot hold, and a change inside a value.

// The two parts of the language the types of this TypeScript do not have yet (ECMAScript 2026: Node 22, and the browsers of 2025).
const native = JSON as unknown as {
  /** The context is not there before Safari 18.4 and Firefox 135. */
  readonly parse: (text: string, reviver: (this: unknown, key: string, value: unknown, context?: { readonly source?: string }) => unknown) => unknown
  readonly rawJSON?: (text: string) => object
  readonly isRawJSON?: (value: unknown) => boolean
}

/** Whether this JavaScript can keep a number of a JSON text that is no number of its own (`JSON.rawJSON`). */
export const keepsNumbers: boolean = native.rawJSON !== undefined && native.parse('1', (_key, _value, context) => context?.source) === '1'

/** The digits of a number and where its point is, so that two texts that say one number are the same text: `12.50`, `1250e-2`. */
function digits(source: string): string {
  const [, sign = '', whole = '', part = '', power = '0'] = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(source) ?? []
  const all = (whole + part).replace(/^0+/, '')
  const kept = all.replace(/0+$/, '')
  return kept === '' ? '0' : `${sign}${kept}e${String(Number(power) - part.length + all.length - kept.length)}`
}

// Before the typed client decodes with JSON.parse, check the number tokens against
// their decimal round trip. Skip entire strings, including escaped quotes and keys.
export function wouldRound(text: string): boolean {
  for (const [token] of text.matchAll(/"(?:[^"\\]|\\.)*"|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/g)) {
    if (token.startsWith('"')) continue
    const n = Number(token)
    if (!Number.isFinite(n) || (token !== String(n) && digits(token) !== digits(String(n)))) return true
  }
  return false
}

/**
 * Reads a JSON text and keeps its numbers exact: one that JavaScript would change (`9007199254740993` becomes ...992) is kept as its text, which
 * `JSON.stringify` writes back as it was. Such a number is an object and not a `number`; every other value is what `JSON.parse` gives.
 */
export function parseJson(text: string): unknown {
  if (!keepsNumbers && wouldRound(text)) throw new RangeError('This runtime cannot keep a JSON number exact.')
  return native.parse(text, (_key, value, context) => {
    const source = context?.source
    return typeof value === 'number' && source !== undefined && native.rawJSON !== undefined && digits(source) !== digits(String(value)) ? native.rawJSON(source) : value
  })
}

/** A JSON object: not null, not an array, not a number that was kept as its text. */
export function isRecord(value: unknown): value is Readonly<Record<string, unknown>> {
  return typeof value === 'object' && value !== null && !Array.isArray(value) && native.isRawJSON?.(value) !== true
}

/**
 * JSON with the keys of every object in order, so two bodies that say the same thing are the same text whatever order they were built in
 * (the server compares a body under one key the same way).
 */
export function canonicalJson(value: unknown): string {
  return JSON.stringify(value, (_key, member: unknown) =>
    isRecord(member) ? Object.fromEntries(Object.entries(member).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))) : member,
  )
}

/** A JSON Pointer (RFC 6901) to a member of the body: where `errors` names a field. */
export function pointer(...names: readonly string[]): string {
  return names.map((n) => '/' + n.replaceAll('~', '~0').replaceAll('/', '~1')).join('')
}

/** A merge patch cannot give a member the value null: there null takes the member away. `at` is the member, as a JSON Pointer. */
export class NullMemberError extends Error {
  constructor(readonly at: string) {
    super(`a merge patch cannot set ${at} to null`)
    this.name = 'NullMemberError'
  }
}

/**
 * The merge patch (RFC 7396) that makes `after` of `before`, for a `json` field: the server merges a `PATCH` inside the value, so a member that is
 * only left out stays. It holds what is different, with null for a member that is gone. A null that is new in `after` throws `NullMemberError`.
 */
export function mergePatch(before: unknown, after: unknown, at = ''): unknown {
  if (!isRecord(after)) return after
  const was = isRecord(before) ? before : {}
  const out: [string, unknown][] = Object.keys(was).flatMap((name) => (Object.hasOwn(after, name) ? [] : [[name, null]]))
  for (const [name, value] of Object.entries(after)) {
    const known = Object.hasOwn(was, name)
    if (known && canonicalJson(was[name]) === canonicalJson(value)) continue
    const here = at + pointer(name)
    if (value === null) throw new NullMemberError(here)
    out.push([name, mergePatch(known ? was[name] : undefined, value, here)])
  }
  return Object.fromEntries(out)
}
