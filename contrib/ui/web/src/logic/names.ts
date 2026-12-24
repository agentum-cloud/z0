// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The names of records other records point at, as far as they were read: one memory for every part of the screen that says one, for as long as the page
// is open. It belongs to the client of the API, so it is the memory of one session: a sign-in is a load of the page.
import type { Hypermedia } from '../sdk'

/** What was read: target, id, name. A name is undefined when the target did not give that id (or no name of it). */
export type Labels = ReadonlyMap<string, ReadonlyMap<string, string | undefined>>

interface Names {
  readonly get: () => Labels
  readonly add: (fresh: Labels) => void
  readonly subscribe: (listener: () => void) => () => void
}

const memory = new WeakMap<Hypermedia, Names>()

export function namesOf(hm: Hypermedia): Names {
  const known = memory.get(hm)
  if (known !== undefined) return known
  let labels: Labels = new Map()
  const listeners = new Set<() => void>()
  const names: Names = {
    get: () => labels,
    add(fresh) {
      const next = new Map(labels)
      for (const [href, found] of fresh) next.set(href, new Map([...(labels.get(href) ?? []), ...found]))
      labels = next
      for (const listener of listeners) listener()
    },
    subscribe(listener) {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
  }
  memory.set(hm, names)
  return names
}
