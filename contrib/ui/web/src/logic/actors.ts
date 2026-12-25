// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who an id is. `created_by`, the authors of a request and the ids in a rule are ids of people, of flows, of keys: of the resources whose records act, which the
// catalogue names. Their names are read from the lists this person may open, as those of any record that is named (refs.ts); an id that none of them gives is
// somebody they may not see, and is never shown.
import { createContext, use, useMemo } from 'react'
import { useCatalogue } from './catalogue'
import { type Label, UUID, labelOf, pathOf, useLabels } from './refs'

/** The person of this page: their id, and the paths of the lists they may open, which are those of the menu. */
export interface Me {
  readonly id: string
  readonly lists: ReadonlySet<string>
}
export const MeContext = createContext<Me>({ id: '', lists: new Set() })

/** Who somebody is, as far as this person may know. */
export type Actor = { readonly state: 'me' } | (Label & { /** The page of their record. */ readonly to?: string })

const NOBODY: ReadonlySet<string> = new Set()

/** The names of these ids, all asked for together. */
export function useActors(ids: ReadonlySet<string>): (id: string) => Actor {
  const me = use(MeContext)
  const others = useMemo(() => new Set([...ids].filter((id) => id !== me.id && UUID.test(id))), [ids, me.id])
  const catalogue = useCatalogue(others.size > 0)
  const paths = useMemo(() => (catalogue === undefined || catalogue === 'failed' ? [] : [...catalogue.resources.values()].filter(({ actor, path }) => actor && me.lists.has(path)).map(({ path }) => path)), [catalogue, me.lists])
  const labels = useLabels(useMemo(() => new Map(paths.map((path) => [path, others.size === 0 ? NOBODY : others])), [paths, others]))
  return useMemo(
    () => (id) => {
      if (id === me.id) return { state: 'me' }
      const found = paths.map((path) => ({ path, label: labelOf(labels, path, id) }))
      const known = found.find(({ label }) => label.state === 'known')
      if (known !== undefined) return { ...known.label, to: pathOf({ href: known.path, id }) }
      return { state: others.has(id) && (catalogue === undefined || found.some(({ label }) => label.state === 'pending')) ? 'pending' : 'unavailable' }
    },
    [me.id, others, paths, labels, catalogue],
  )
}
