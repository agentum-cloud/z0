// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { ChevronDown } from 'lucide-react'
import { type ReactNode, useLayoutEffect, useRef, useState } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { clip } from '../logic/fields'
import { Button } from './ui/button'
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover'

/** A text of at most this many characters stays on one line: the number of an order is not broken at its hyphens so that a longer column is wider. */
const ONE_LINE = 24
/** A text of at most this many is a name, which has the three lines it may need in a narrow column; a longer one is prose, of which two lines are enough to know it by. */
const A_NAME = 80

const linesOf = (text: string) => (text.length <= ONE_LINE ? 'whitespace-nowrap' : text.length <= A_NAME ? 'line-clamp-3 whitespace-normal' : 'line-clamp-2 whitespace-normal')

/**
 * A text in a list, on a few lines at most. When it is cut, and only then, a button beside it shows the whole: a `title` alone is read by a mouse and
 * by nobody else, and the link of a row lies over the text. The button has a picture of its own, for the three points beside it are the menu of
 * the row. On paper the text is whole. `children` draws the text it is given, when it is more than a text (the link of the row).
 * `one`: it has one line however long it is, for the place of a name that was still to be read has one, and nothing moves when the name comes.
 */
export function Cut({ text, one = false, children }: { text: string; one?: boolean; children?: (text: ReactNode) => ReactNode }) {
  const short = clip(text)
  const drawn = short === text ? text : <><span className="print:hidden">{short}</span><span className="hidden print:inline">{text}</span></>
  const box = useRef<HTMLSpanElement>(null)
  const [over, setOver] = useState(false)
  useLayoutEffect(() => {
    const element = box.current
    if (element === null) return undefined
    const measure = () => {
      setOver(one ? element.scrollWidth > element.clientWidth : element.scrollHeight > element.clientHeight + 1)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => {
      observer.disconnect()
    }
  }, [one])
  return (
    <span className="flex min-w-0 items-start gap-1">
      <span ref={box} className={cn('min-w-0 print:line-clamp-none', one ? 'truncate print:whitespace-normal' : ['max-w-96 wrap-break-word', linesOf(text)])}>
        {children === undefined ? <bdi>{drawn}</bdi> : children(drawn)}
      </span>
      {(over || short !== text) && (
        <Popover>
          <PopoverTrigger asChild>
            <Button variant="ghost" size="icon-xs" className="relative z-1 -my-1 size-7 shrink-0 text-muted-foreground pointer-coarse:after:absolute pointer-coarse:after:-inset-2" aria-label={t('value.whole-of', { text: clip(text, 40) })}>
              <ChevronDown aria-hidden="true" className="size-4" />
            </Button>
          </PopoverTrigger>
          <PopoverContent aria-label={t('value.whole')} align="end" className="max-h-60 w-80 max-w-[calc(100vw-2rem)] overflow-y-auto text-sm wrap-anywhere whitespace-pre-wrap">
            <bdi>{text}</bdi>
          </PopoverContent>
        </Popover>
      )}
    </span>
  )
}
