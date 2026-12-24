// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The names of records other records point at, as far as they were read: one memory for every part of the screen that says one.
import { createStore, perClient } from './store'

/** What was read: target, id, name. A name is undefined when the target did not give that id (or no name of it). */
export type Labels = ReadonlyMap<string, ReadonlyMap<string, string | undefined>>

export const namesOf = perClient(() => {
  const { get, set, subscribe } = createStore<Labels>(new Map())
  return {
    get,
    subscribe,
    add(fresh: Labels) {
      const next = new Map(get())
      for (const [href, found] of fresh) next.set(href, new Map([...(next.get(href) ?? []), ...found]))
      set(next)
    },
  }
})
