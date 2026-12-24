// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The actions of a record, as buttons and as a menu. Which there are is said by its document (logic/actions.ts), how each runs by logic/run.ts, and what is
// asked and said on the way by the one dialog of the page (action-dialog.tsx).
import { Ellipsis, LoaderCircle } from 'lucide-react'
import { Fragment, type KeyboardEvent, useRef, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Action, actionsOf } from '../logic/actions'
import { useHypermedia } from '../logic/client'
import { type Job, type Target, runnerOf } from '../logic/run'
import { link } from '../sdk'
import { Button } from './ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from './ui/dropdown-menu'

/** The words of a button: the three points say that something is asked before anything is done. */
const words = (action: Action): string => (action.asks ? t('action.asks', { action: action.label }) : action.label)

/** The action that is on its way for a record, if one is. */
function useRunning({ doc }: Target): Job | undefined {
  const { jobs } = runnerOf(useHypermedia())
  const job = useSyncExternalStore(jobs.subscribe, jobs.get).get(link(doc, 'self') ?? '')
  return job?.phase === 'run' ? job : undefined
}

/** Not `disabled` while an action runs: a focused button that becomes disabled loses the focus. The runner passes a press over then. */
const WAITING = 'aria-disabled:cursor-default aria-disabled:opacity-60'

// A key that is held down presses a button again and again, and a double click presses the button that the answer to the first click has put in its place.
const notHeld = (event: KeyboardEvent) => {
  if (event.repeat) event.preventDefault()
}

interface ActionMenuProps {
  target: Target
  actions: readonly Action[]
  running: Job | undefined
  /** What the button is called: it shows three points. */
  label: string
  size: 'icon' | 'icon-sm' | 'icon-lg'
  variant: 'outline' | 'ghost'
  className: string | undefined
}

/** The menu of the actions that have no button of their own. What takes the record away is the last, behind a line. */
function ActionMenu({ target, actions, running, label, size, variant, className }: ActionMenuProps) {
  const { press } = runnerOf(useHypermedia())
  const button = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  const own = running !== undefined && actions.some(({ name }) => name === running.action.name)
  return (
    <DropdownMenu
      open={open}
      onOpenChange={(next) => {
        setOpen(next && running === undefined)
      }}
    >
      <DropdownMenuTrigger asChild>
        <Button ref={button} variant={variant} size={size} aria-disabled={running !== undefined} aria-label={own ? t('action.running') : label} className={cn(WAITING, className)}>
          {own ? <LoaderCircle aria-hidden="true" className="animate-spin" /> : <Ellipsis aria-hidden="true" />}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="max-w-[calc(100vw-2rem)] min-w-40">
        {actions.map((action, i) => (
          <Fragment key={action.name}>
            {action.removes && i > 0 && actions[i - 1]?.removes === false && <DropdownMenuSeparator />}
            <DropdownMenuItem
              variant={action.removes ? 'destructive' : 'default'}
              onSelect={() => {
                press(target, action, button.current ?? undefined)
              }}
            >
              <bdi>{words(action)}</bdi>
            </DropdownMenuItem>
          </Fragment>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** The most actions that have a button of their own on a record; what takes the record away never has one. */
const BUTTONS = 2

/** The actions of a record: the first two as buttons, the others in a menu. With `bar`, a phone's, they stand at the foot of the window, where a thumb is. */
export function RecordActions({ target, bar }: { target: Target; bar: boolean }) {
  const { press } = runnerOf(useHypermedia())
  const running = useRunning(target)
  const actions = actionsOf(target.doc)
  if (actions.length === 0) return null
  const first = actions.filter((action) => !action.removes).slice(0, BUTTONS)
  const rest = actions.filter((action) => !first.includes(action))
  return (
    <div data-over={bar} className={cn('flex items-center gap-2', bar && 'sticky bottom-0 z-10 -mx-4 mt-auto -mb-4 border-t bg-background px-4 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] md:-mx-6 md:-mb-6 md:px-6')}>
      {first.map((action, i) => {
        const own = running?.action.name === action.name
        return (
          <Button
            key={action.name}
            variant={i === 0 && !action.asks ? 'default' : 'outline'}
            size={bar ? 'lg' : 'default'}
            aria-disabled={running !== undefined}
            className={cn(WAITING, 'min-w-24', bar && 'min-w-0 flex-1')}
            onKeyDown={notHeld}
            onClick={(event) => {
              if (event.detail < 2) press(target, action, event.currentTarget)
            }}
          >
            {own && <LoaderCircle aria-hidden="true" className="animate-spin" />}
            <bdi className="truncate">{own ? t('action.running') : words(action)}</bdi>
          </Button>
        )
      })}
      {rest.length > 0 && <ActionMenu target={target} actions={rest} running={running} label={t('action.more')} size={bar ? 'icon-lg' : 'icon'} variant="outline" className={bar ? 'ml-auto' : undefined} />}
    </div>
  )
}

/** The actions of a row of a list, all in one menu. It lies over the link of the row. */
export function RowActions({ target, name }: { target: Target; name: string }) {
  const running = useRunning(target)
  const actions = actionsOf(target.doc)
  if (actions.length === 0) return null
  return <ActionMenu target={target} actions={actions} running={running} label={t('action.row', { name })} size="icon-sm" variant="ghost" className="relative z-1 text-muted-foreground" />
}
