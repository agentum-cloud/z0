// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a page says before a button may still be on its way: a note, a name in place of an id. Each part that waits says so here, and the button takes no press until
// none does, so that nobody presses over a warning that is not there yet, nor on what has just moved under the finger. What could not be read has come, with
// what the page says of it.
import { type ReactNode, createContext, use, useId, useLayoutEffect, useState } from 'react'

const NOBODY_ASKS = () => undefined
const SayContext = createContext<(part: string, isComing: boolean) => void>(NOBODY_ASKS)
const ComingContext = createContext(false)

/** The parts in it, and the button that they stand before. */
export function Arriving({ children }: { children: ReactNode }) {
  const [parts, setParts] = useState<ReadonlySet<string>>(new Set())
  const [say] = useState(() => (part: string, isComing: boolean) => {
    setParts((before) => new Set(isComing ? [...before, part] : [...before].filter((one) => one !== part)))
  })
  return (
    <SayContext value={say}>
      <ComingContext value={parts.size > 0}>{children}</ComingContext>
    </SayContext>
  )
}

/** What stands behind the button, for which it does not wait. */
export const Behind = ({ children }: { children: ReactNode }) => <SayContext value={NOBODY_ASKS}>{children}</SayContext>

/** Says that a part of the page is still on its way. (Before anything is painted: a part that has come and one that begins behind it leave no moment between them.) */
export function useComing(isComing: boolean): void {
  const say = use(SayContext)
  const part = useId()
  useLayoutEffect(() => {
    if (!isComing) return undefined
    say(part, true)
    return () => {
      say(part, false)
    }
  }, [say, part, isComing])
}

/** Whether something before the button is still on its way. */
export const useIsComing = (): boolean => use(ComingContext)
/** The look of a button until then. */
export const COMING = 'aria-disabled:cursor-wait aria-disabled:opacity-50'
