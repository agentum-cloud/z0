// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

export const tools = [
  { name: 'Claude Code', host: 'localhost' },
  { name: 'Codex CLI', host: '127.0.0.1' },
  { name: 'OpenCode v2', host: '127.0.0.1' },
] as const

const origins = { localhost: 'http://localhost', '127.0.0.1': 'http://127.0.0.1' } as const

/** Compare only the port as variable, just like Identity. Preserve existing JSON on errors. */
export function callbackFor(current: string, host: keyof typeof origins): { text: string; present: boolean; other: boolean } | undefined {
  let raw: unknown
  try {
    raw = current.trim() === '' ? [] : JSON.parse(current)
  } catch {
    return undefined
  }
  if (!Array.isArray(raw) || !raw.every((v): v is string => typeof v === 'string')) return undefined
  const matches = (uri: string, at: keyof typeof origins) => {
    const prefix = origins[at]
    if (!uri.startsWith(prefix)) return false
    const rest = uri.slice(prefix.length)
    return rest === '/callback' || (/^:\d{1,5}\/callback$/.test(rest) && Number(rest.slice(1, -9)) <= 65535)
  }
  const present = raw.some((uri) => matches(uri, host))
  const other = raw.some((uri) => !tools.some((tool) => matches(uri, tool.host)))
  return { text: present ? current : JSON.stringify([...raw, origins[host] + '/callback']), present, other }
}

export const preset = {
  token_endpoint_auth_method: 'none',
  signup_mode: 'closed',
  pkce_required: 'true',
  trusted: 'false',
  kind_ceiling: 'agent',
}
