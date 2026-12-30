// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useEffect, useMemo, useState } from 'react'
import { type ScopeDescription, scopeDescriptions } from '../sdk'
import { HypermediaContext } from './client'
import { PersonContext } from './drafts'
import { FactsContext } from './facts'
import { reloadToSignIn } from './reload'

/** One optional read per form, never shared across pages or people. */
export function useScopeDescriptions(enabled: boolean) {
  const client = use(HypermediaContext)
  const viewer = use(PersonContext)
  const { server } = use(FactsContext)
  const path = server?.scopeDescriptions
  const provider = server?.provider
  const supported = server?.scopes
  const request = useMemo(() => {
    if (!enabled || client === undefined || path === undefined || provider === undefined || supported === undefined) return undefined
    return { client, viewer, provider, path, supported }
  }, [client, viewer, provider, path, supported, enabled])
  const [loaded, setLoaded] = useState<{ request: typeof request; rows: ReadonlyMap<string, ScopeDescription> }>()
  useEffect(() => {
    if (request === undefined) return
    const control = new AbortController()
    const { signal } = control
    void request.client.json(request.path, { signal }).then((response) => {
      if (signal.aborted) return
      if (!response.ok) {
        if (response.kind === 'unauthorized') reloadToSignIn()
        return
      }
      setLoaded({ request, rows: scopeDescriptions(response.data, request.supported) })
    }).catch(() => { /* Exact codes remain usable when offline. */ })
    return () => { control.abort() }
  }, [request])
  const rows = loaded !== undefined && loaded.request === request ? loaded.rows : undefined
  return (code: string) => {
    const row = rows?.get(code)
    const words = [row?.label, row?.description].filter(Boolean).join(' — ')
    return words ? words + ' (' + code + ')' : code
  }
}
