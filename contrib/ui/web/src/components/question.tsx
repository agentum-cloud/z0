// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page asks, and what it has to say before it goes on: a title, what is the case, the button that does nothing, and the one that does something.
import { ChevronDown } from 'lucide-react'
import { type ReactNode, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from './ui/alert-dialog'

export interface Saying {
  readonly title: string
  readonly body: ReactNode
  /** The word of the button that does nothing. */
  readonly away: string
  /** The button that does something, when there is something to do. */
  readonly next?: Next
}

interface Next {
  readonly label: string
  readonly removes: boolean
  /** What it does is still on its way to the page. */
  readonly waits?: boolean
  readonly run: () => void
}

/** How long the button that does something takes no press: a dialog opens under the finger, and the second tap of a double tap comes within it. */
const UNREAD_MS = 500

/** Whether what has just opened can have been read. */
export function useCanBeRead(): boolean {
  const [ready, setReady] = useState(false)
  useEffect(() => {
    const timer = setTimeout(() => {
      setReady(true)
    }, UNREAD_MS)
    return () => {
      clearTimeout(timer)
    }
  }, [])
  return ready
}

/** The look of a button that takes no press yet. */
export const UNREAD = 'transition-opacity aria-disabled:cursor-wait aria-disabled:opacity-40'

/** The button that does something. It is there at once, and pale until the person can have seen what it does. */
function Yes({ next }: { next: Next }) {
  const read = useCanBeRead()
  const ready = read && next.waits !== true
  return (
    <AlertDialogAction
      variant={next.removes ? 'destructive' : 'default'}
      aria-disabled={!ready}
      className={UNREAD}
      onClick={(event) => {
        if (ready) next.run()
        else event.preventDefault() // (which keeps the dialog open)
      }}
    >
      <bdi>{next.label}</bdi>
    </AlertDialogAction>
  )
}

/**
 * Whether more of a box lies below what a person sees of it, however it is scrolled and whatever comes into it. Its foot covers a part of it, so the box is told how
 * high that is: a page down then leaves no line out, and what takes the focus comes to stand above it.
 */
function useMore() {
  const box = useRef<HTMLDivElement>(null)
  const [more, setMore] = useState(false)
  const [long, setLong] = useState(false)
  const [foot, setFoot] = useState(0)
  useLayoutEffect(() => {
    const element = box.current
    if (element === null) return undefined
    const measure = () => {
      setLong(element.scrollHeight - element.clientHeight > 1)
      setMore(element.scrollHeight - element.scrollTop - element.clientHeight > 1)
      setFoot(element.querySelector<HTMLElement>('[data-slot="alert-dialog-footer"]')?.offsetHeight ?? 0)
    }
    measure()
    const observer = new ResizeObserver(measure)
    for (const one of [element, ...element.children]) observer.observe(one)
    element.addEventListener('scroll', measure, { passive: true })
    return () => {
      observer.disconnect()
      element.removeEventListener('scroll', measure)
    }
  }, [])
  return { box, long, more, foot }
}

interface QuestionProps {
  saying: Saying
  /** It is put away, by either button too. */
  onAway: () => void
  /** Gives the focus back, where the browser would not find the way. */
  onClosed?: () => void
}

export function Question({ saying: { title, body, away, next }, onAway, onClosed }: QuestionProps) {
  const { box, long, more, foot } = useMore()
  return (
    <AlertDialog open onOpenChange={onAway}>
      <AlertDialogContent
        ref={box}
        style={{ scrollPaddingBottom: foot }}
        className="max-h-[calc(100dvh-2rem)] overflow-y-auto pb-0"
        onCloseAutoFocus={(event) => {
          if (onClosed === undefined) return
          event.preventDefault()
          onClosed()
        }}
      >
        <AlertDialogHeader className="min-w-0 place-items-start text-left">
          <AlertDialogTitle className="min-w-0 wrap-anywhere">
            <bdi>{title}</bdi>
          </AlertDialogTitle>
          <AlertDialogDescription asChild>
            <div className="flex w-full min-w-0 flex-col gap-3 wrap-anywhere">{body}</div>
          </AlertDialogDescription>
        </AlertDialogHeader>
        {/* (in sight however long the question is, which scrolls behind it, and it says so until the end is in sight: whoever presses the yes knows what they have not read.
            One pixel lower than the box, for a line of the question is seen in the part of one that a browser leaves. The name of a record on a button may be longer than a
            phone is wide: it goes on in a second line) */}
        <AlertDialogFooter className={cn('sticky -bottom-px -mx-6 min-w-0 items-stretch rounded-b-lg border-t border-transparent bg-background px-6 pt-2 pb-6 sm:items-center *:[button]:h-auto *:[button]:min-h-9 *:[button]:min-w-0 *:[button]:wrap-anywhere *:[button]:whitespace-normal', more && 'border-border')}>
          <AlertDialogCancel>{away}</AlertDialogCancel>
          {next !== undefined && <Yes next={next} />}
          {/* (its place is kept at the end too: a foot that grows would lie over what has just taken the focus) */}
          {long && (
            <p aria-hidden="true" className={cn('flex items-center gap-1 text-xs text-muted-foreground sm:order-first sm:mr-auto', !more && 'invisible')}>
              <ChevronDown className="size-3.5" />
              {t('question.more')}
            </p>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
