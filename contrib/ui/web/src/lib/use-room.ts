// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type RefObject, useLayoutEffect, useState } from 'react'

/** What a part of the page has room for: no table (a phone), a table with two columns less (a small tablet) or with one (a small laptop), or all of it. */
export type Room = 'none' | 'few' | 'some' | 'all'

const roomOf = (width: number): Room => (width < 640 ? 'none' : width < 800 ? 'few' : width < 1040 ? 'some' : 'all')

// What the last one had: a list one comes back to is drawn right the first time, so its scroll and its focus find their place.
let last: Room | undefined

/** Whether an element is as wide as so many letters of the page, which are larger for whoever has set them so. */
export function useIsWide(ref: RefObject<HTMLElement | null>, rems: number): boolean {
  const [wide, setWide] = useState(false)
  useLayoutEffect(() => {
    const element = ref.current
    if (element === null) return undefined
    const measure = () => { setWide(element.clientWidth >= rems * Number.parseFloat(getComputedStyle(document.documentElement).fontSize || '16')) }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => {
      observer.disconnect()
    }
  }, [ref, rems])
  return wide
}

/** The room an element has: the element, not the window, because the sidebar takes a part of a window and can be folded. */
export function useRoom(ref: RefObject<HTMLElement | null>): Room {
  const [room, setRoom] = useState(() => last ?? roomOf(window.innerWidth))
  useLayoutEffect(() => {
    const element = ref.current
    if (element === null) return undefined
    const measure = () => {
      last = roomOf(element.clientWidth)
      setRoom(last)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => {
      observer.disconnect()
    }
  }, [ref])
  return room
}
