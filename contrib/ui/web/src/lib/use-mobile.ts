// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The hook the shadcn sidebar asks whether the menu is a sheet. It is ours, not the registry's, because the registry writes 768 in the code and
// here the width is a parameter of the application (`config.breakpoint`). It also knows the answer at the first render: the registry's says "desk"
// first and corrects itself, so a phone drew the sidebar of a desk for a moment.
import { createContext, use, useCallback, useSyncExternalStore } from 'react'

/** Narrower than this many CSS pixels, the menu is a sheet. */
export const BreakpointContext = createContext(768)

export function useIsMobile(): boolean {
  const query = `(width < ${String(use(BreakpointContext))}px)`
  const subscribe = useCallback(
    (listener: () => void) => {
      const list = window.matchMedia(query)
      list.addEventListener('change', listener)
      return () => {
        list.removeEventListener('change', listener)
      }
    },
    [query],
  )
  return useSyncExternalStore(subscribe, () => window.matchMedia(query).matches)
}
