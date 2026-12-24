// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page remembers for as long as it is open, and never writes anywhere. It belongs to the client of the API, so it is the memory of one session:
// a sign-in is a load of the page.
import type { Hypermedia } from '../sdk'

/** One value, and who is told when there is another (`useSyncExternalStore`). */
export interface Store<T> {
  readonly get: () => T
  readonly set: (next: T) => void
  readonly subscribe: (listener: () => void) => () => void
}

export function createStore<T>(first: T): Store<T> {
  let value = first
  const listeners = new Set<() => void>()
  return {
    get: () => value,
    set(next) {
      value = next
      for (const listener of listeners) listener()
    },
    subscribe(listener) {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
  }
}

/** The one thing `make` makes for a client, made when it is first asked for. */
export function perClient<T extends object>(make: (hm: Hypermedia) => T): (hm: Hypermedia) => T {
  const memory = new WeakMap<Hypermedia, T>()
  return (hm) => {
    const known = memory.get(hm)
    if (known !== undefined) return known
    const made = make(hm)
    memory.set(hm, made)
    return made
  }
}
