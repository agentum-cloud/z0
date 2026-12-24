// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useRef } from 'react'

/** How long a person stops typing before what they typed is asked for. */
const PAUSE_MS = 300

/** Runs the last function it was given after a pause (at once with `now`), and none once the component is gone. */
export function useLater(): (run: () => void, now?: boolean) => void {
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(
    () => () => {
      clearTimeout(timer.current)
    },
    [],
  )
  return useCallback((run, now = false) => {
    clearTimeout(timer.current)
    if (now) run()
    else timer.current = setTimeout(run, PAUSE_MS)
  }, [])
}
