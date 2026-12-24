// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one client of the API the screens read through: `<App>` makes it from the config and provides it, a screen asks for it here.
import { createContext, use } from 'react'
import type { Hypermedia, Transport } from '../sdk'

/** The header that says whom this page was given to, and the code of the refusal when somebody else has signed in since (contrib/ui/pages.go). */
const PERSON = 'Z0-Person'
export const ANOTHER_PERSON = 'another_person'

/**
 * The transport with the mark of the person of this page on every call, a read and a write. The browser has one session for all its tabs: when somebody
 * else signs in from another tab, the next call of this page would be theirs. The server refuses it instead, before the API sees it.
 */
export function markedAs(mark: string, transport: Transport): Transport {
  return {
    baseUrl: transport.baseUrl,
    fetch: (input, init) => {
      const headers = new Headers(init?.headers)
      headers.set(PERSON, mark)
      return transport.fetch(input, { ...init, headers })
    },
  }
}

export const HypermediaContext = createContext<Hypermedia | undefined>(undefined)

export function useHypermedia(): Hypermedia {
  const hm = use(HypermediaContext)
  if (hm === undefined) throw new Error('a screen was drawn outside <App>: it has no client of the API')
  return hm
}
