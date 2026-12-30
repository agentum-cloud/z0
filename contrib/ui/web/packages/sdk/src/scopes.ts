// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/** Optional display text from Identity for a single, exact scope code. */
export interface ScopeDescription {
  readonly code: string
  readonly label?: string
  readonly description?: string
}

function literal(value: unknown): value is string {
  return typeof value === 'string' && value.trim() !== '' && !/[\p{Cc}\p{Cs}]/u.test(value)
}

/** Decode display hints against the issuer's existing list. Unknown, malformed
 * and conflicting entries provide no text. Never infer permissions from a hint. */
export function scopeDescriptions(data: unknown, supported: readonly string[]): ReadonlyMap<string, ScopeDescription> {
  const rows = new Map<string, ScopeDescription>()
  if (typeof data !== 'object' || data === null || !('scopes' in data) || !Array.isArray(data.scopes)) return rows
  const allowed = new Set(supported)
  for (const raw of data.scopes as unknown[]) {
    if (typeof raw !== 'object' || raw === null || !('code' in raw)) continue
    const { code } = raw
    if (typeof code !== 'string' || !allowed.has(code)) continue
    const label = 'label' in raw ? raw.label : undefined
    const description = 'description' in raw ? raw.description : undefined
    if ((label !== undefined && !literal(label)) || (description !== undefined && (!literal(description) || !/^.{1,500}$/su.test(description)))) continue
    const prior = rows.get(code)
    if (prior !== undefined && (prior.label !== label || prior.description !== description)) {
      allowed.delete(code)
      rows.delete(code)
      continue
    }
    rows.set(code, { code, ...(label === undefined ? {} : { label }), ...(description === undefined ? {} : { description }) })
  }
  return rows
}
