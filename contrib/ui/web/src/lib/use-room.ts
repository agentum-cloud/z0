// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type RefObject, useEffectEvent, useLayoutEffect, useState } from 'react'

/** What a part of the page has room for: no table (a phone), a table with two columns less (a small tablet) or with one (a small laptop), or all of it. */
export type Room = 'none' | 'few' | 'some' | 'all'

const roomOf = (width: number): Room => (width < 640 ? 'none' : width < 800 ? 'few' : width < 1040 ? 'some' : 'all')

// What the last one had: a list one comes back to is drawn right the first time, so its scroll and its focus find their place.
let last: Room | undefined

/** Measures an element as it is, and each time it has another size. */
function useWidth(ref: RefObject<HTMLElement | null>, measure: (width: number) => void): void {
  const take = useEffectEvent(measure)
  useLayoutEffect(() => {
    const element = ref.current
    if (element === null) return undefined
    take(element.clientWidth)
    const observer = new ResizeObserver(() => { take(element.clientWidth) })
    observer.observe(element)
    return () => {
      observer.disconnect()
    }
  }, [ref])
}

/** Whether an element is as wide as so many letters of the page, which are larger for whoever has set them so. */
export function useIsWide(ref: RefObject<HTMLElement | null>, rems: number): boolean {
  const [wide, setWide] = useState(false)
  useWidth(ref, (width) => { setWide(width >= rems * Number.parseFloat(getComputedStyle(document.documentElement).fontSize || '16')) })
  return wide
}

/** The room an element has: the element, not the window, because the sidebar takes a part of a window and can be folded. */
export function useRoom(ref: RefObject<HTMLElement | null>): Room {
  const [room, setRoom] = useState(() => last ?? roomOf(window.innerWidth))
  useWidth(ref, (width) => {
    last = roomOf(width)
    setRoom(last)
  })
  return room
}
