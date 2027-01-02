// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The box in which a part of a rule is written: what there is to choose from on the left, what is made of it in the middle, and what it comes to on the right. Where there
// is no room for three it is one column, which scrolls between its head and its foot.
import { Undo2 } from 'lucide-react'
import { type ReactNode, type RefObject, useLayoutEffect, useRef, useState } from 'react'
import { Question } from '../components/question'
import { Button } from '../components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '../components/ui/dialog'
import { t } from '../i18n'
import { cn } from '../lib/cn'

interface Column {
  readonly title: string
  readonly body: ReactNode
}
interface ThreeProps {
  content: RefObject<HTMLDivElement | null>
  title: string
  about: string
  left: Column
  /** Its heading is its own. */
  middle: Column
  /** What it comes to, where that can be asked. */
  right?: Column | undefined
  /** What stands in the foot beside the buttons. */
  says: ReactNode
  /** The button that puts it where it belongs. */
  put: ReactNode
  /** Undefined where there is nothing to take back. */
  onUndo: (() => void) | undefined
  /** Something was changed, which is lost when it is left: what then stays is said in `leaves`. */
  isChanged: boolean
  leaves: string
  onLeave: () => void
  onOpened: () => void
  /** Gives the focus back. */
  onClosed: () => void
  /** Another box of its size that is open over it, which is then the one thing to see and to reach. */
  over?: ReactNode
}

export function ThreeColumns({ content, title, about, left, middle, right, says, put, onUndo, isChanged, leaves, onLeave, onOpened, onClosed, over }: ThreeProps) {
  const [asking, setAsking] = useState(false)
  const leave = () => {
    if (isChanged) setAsking(true)
    else onLeave()
  }
  // (what is under another is closed: two that are open at once hide each other from a screen reader)
  const isUnder = over !== undefined
  const under = useRef(isUnder)
  useLayoutEffect(() => { under.current = isUnder }, [isUnder])
  return (
    <>
      <Dialog open={!isUnder} onOpenChange={leave}>
        <DialogContent
          ref={content}
          showCloseButton={false}
          className="flex h-[calc(100dvh-2rem)] w-full flex-col gap-0 overflow-hidden p-0 text-sm sm:max-w-[min(90rem,calc(100%-2rem))]"
          onOpenAutoFocus={(event) => { event.preventDefault(); onOpened() }}
          onCloseAutoFocus={(event) => { event.preventDefault(); if (!under.current) onClosed() }}
          onInteractOutside={(event) => { event.preventDefault() }}
        >
          <div className="flex items-start justify-between gap-3 border-b px-5 py-3">
            <div className="min-w-0">
              <DialogTitle className="leading-snug wrap-anywhere">{title}</DialogTitle>
              <DialogDescription>{about}</DialogDescription>
            </div>
            <Button type="button" variant="outline" size="sm" aria-disabled={onUndo === undefined} className="aria-disabled:cursor-default aria-disabled:opacity-50" onClick={onUndo}>
              <Undo2 aria-hidden="true" />
              {t('expr.undo')}
            </Button>
          </div>
          <div className="@container min-h-0 flex-1">
            {/* (what is hidden from the eye is placed in what scrolls, and not in the box around it, which would scroll with its head and its foot) */}
            <div className={cn('relative h-full scroll-pt-28 overflow-y-auto @4xl:grid @4xl:divide-x @4xl:overflow-hidden', right === undefined ? '@4xl:grid-cols-[minmax(0,18rem)_minmax(0,1fr)]' : '@4xl:grid-cols-[minmax(0,15rem)_minmax(0,1fr)_minmax(0,19rem)]')}>
              <section aria-label={left.title} className="relative max-h-64 overflow-y-auto border-b p-4 @4xl:max-h-none @4xl:border-b-0">
                <h3 className="pb-3 font-semibold">{left.title}</h3>
                {left.body}
              </section>
              <section aria-label={middle.title} className="relative p-4 @4xl:overflow-y-auto">
                {middle.body}
              </section>
              {right !== undefined && (
                <section aria-label={right.title} className="relative border-t p-4 @4xl:flex @4xl:min-h-0 @4xl:flex-col @4xl:border-t-0 @4xl:px-0 @4xl:pb-0">
                  <h3 className="pb-3 font-semibold @4xl:px-4">{right.title}</h3>
                  {right.body}
                </section>
              )}
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 border-t px-5 py-3">
            {says}
            <div className="ml-auto flex gap-2">
              <Button type="button" variant="outline" onClick={leave}>
                {t('edit.leave-it')}
              </Button>
              {put}
            </div>
          </div>
        </DialogContent>
      </Dialog>
      {asking && <Question saying={{ title: t('box.leave'), body: leaves, away: t('expr.stay'), next: { label: t('box.leave-yes'), removes: true, run: onLeave } }} onAway={() => { setAsking(false) }} />}
      {over}
    </>
  )
}

/** What is said for one person and one record: it stays in sight while its questions are answered, over them in a column of its own, and at the top of what scrolls where all is one column. */
export function Verdict({ title, children, ref }: { title: string; children: ReactNode; /** It takes the focus of a button in it that goes with what was said. */ ref?: RefObject<HTMLDivElement | null> }) {
  return (
    <div ref={ref} tabIndex={-1} aria-live="polite" className="outline-none focus-visible:ring-2 focus-visible:ring-ring sticky top-0 z-10 flex min-w-0 shrink-0 flex-col gap-1 rounded-lg border bg-card p-3 shadow-sm wrap-anywhere @4xl:static @4xl:mx-4">
      <p className="text-xs text-muted-foreground">{title}</p>
      {children}
    </div>
  )
}
/** The questions under it. */
export const Under = ({ verdict, children }: { verdict: ReactNode; children: ReactNode }) => (
  <div className="flex min-w-0 flex-col gap-4 @4xl:min-h-0 @4xl:flex-1 @4xl:gap-0">
    {verdict}
    <div className="relative flex min-w-0 flex-col gap-4 @4xl:min-h-0 @4xl:flex-1 @4xl:overflow-y-auto @4xl:p-4">{children}</div>
  </div>
)
