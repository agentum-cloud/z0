// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page asks, and what it has to say before it goes on: a title, what is the case, the button that does nothing, and the one that does something.
import { type ReactNode, useEffect, useState } from 'react'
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

interface QuestionProps {
  saying: Saying
  /** It is put away, by either button too. */
  onAway: () => void
  /** Gives the focus back, where the browser would not find the way. */
  onClosed?: () => void
}

export function Question({ saying: { title, body, away, next }, onAway, onClosed }: QuestionProps) {
  return (
    <AlertDialog open onOpenChange={onAway}>
      <AlertDialogContent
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
        {/* (in sight however long the question is, which scrolls behind it; the name of a record on a button may be longer than a phone is wide: it goes on in a second line) */}
        <AlertDialogFooter className="sticky bottom-0 -mx-6 min-w-0 rounded-b-lg bg-background px-6 pb-6 before:pointer-events-none before:absolute before:inset-x-0 before:bottom-full before:h-4 before:bg-linear-to-t before:from-background before:to-transparent *:h-auto *:min-h-9 *:min-w-0 *:wrap-anywhere *:whitespace-normal">
          <AlertDialogCancel>{away}</AlertDialogCancel>
          {next !== undefined && <Yes next={next} />}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
