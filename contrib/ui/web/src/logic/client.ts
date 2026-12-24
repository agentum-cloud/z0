// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one client of the API the screens read through: `<App>` makes it from the config and provides it, a screen asks for it here.
import { createContext, use } from 'react'
import type { Hypermedia } from '../sdk'

export const HypermediaContext = createContext<Hypermedia | undefined>(undefined)

export function useHypermedia(): Hypermedia {
  const hm = use(HypermediaContext)
  if (hm === undefined) throw new Error('a screen was drawn outside <App>: it has no client of the API')
  return hm
}
