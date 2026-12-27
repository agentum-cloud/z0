// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The actions of a record, as buttons and as a menu. Which there are is said by its document (logic/actions.ts), how each runs by logic/run.ts, and what is
// asked and said on the way by the one dialog of the page (action-dialog.tsx).
import { Ellipsis, LoaderCircle } from 'lucide-react'
import { Fragment, useRef, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Action, actionsOf, editOf } from '../logic/actions'
import { waitsOf } from '../logic/approvals'
import { useHypermedia } from '../logic/client'
import { type Job, type Target, runnerOf } from '../logic/run'
import { type Doc, link } from '../sdk'
import { Link } from './link'
import { Button } from './ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from './ui/dropdown-menu'

/** The words of a button: the three points say that something is asked before anything is done. */
const words = (action: Action): string => (action.asks ? t('action.asks', { action: action.label }) : action.label)

/** The action that is on its way for a record, if one is. */
export function useRunning({ doc }: Target): Job | undefined {
  const { jobs } = runnerOf(useHypermedia())
  const job = useSyncExternalStore(jobs.subscribe, jobs.get).get(link(doc, 'self') ?? '')
  return job?.phase === 'run' ? job : undefined
}

/** Not `disabled` while an action runs: a focused button that becomes disabled loses the focus. The runner passes a press over then. */
const WAITING = 'aria-disabled:cursor-default aria-disabled:opacity-60'

interface ActionMenuProps {
  target: Target
  actions: readonly Action[]
  /** The page with the form of the record, when the person may change it and there is no other way to it here. */
  edit?: string | undefined
  running: Job | undefined
  /** What the button is called: it shows three points. */
  label: string
  size: 'icon' | 'icon-sm' | 'icon-lg'
  variant: 'outline' | 'ghost'
  className: string | undefined
}

/** The menu of the actions that have no button of their own. What takes the record away is the last, behind a line. */
export function ActionMenu({ target, actions, edit, running, label, size, variant, className }: ActionMenuProps) {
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
        {edit !== undefined && (
          <DropdownMenuItem asChild>
            <Link to={edit}>{t('action.edit')}</Link>
          </DropdownMenuItem>
        )}
        {actions.map((action, i) => (
          <Fragment key={action.name}>
            {action.removes && (i > 0 ? actions[i - 1]?.removes === false : edit !== undefined) && <DropdownMenuSeparator />}
            <DropdownMenuItem
              variant={action.removes ? 'destructive' : 'default'}
              onSelect={() => {
                // a menu that fades away still takes a click, and the answer to the first press may have put another action under the pointer
                if (open) press(target, action, button.current ?? undefined)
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

/** The bar of a phone: at the foot of the window, where a thumb is, over the page that goes under it. */
export const FOOT = 'sticky bottom-0 z-10 -mx-4 -mb-4 border-t bg-background px-4 pt-[calc(0.75rem+var(--told))] pb-[max(0.75rem,env(safe-area-inset-bottom))] md:-mx-6 md:-mb-6 md:px-6'

/** The most actions that have a button of their own on a record; what takes the record away never has one. */
const BUTTONS = 2

interface ActionButtonProps {
  target: Target
  action: Action
  running: Job | undefined
  size: 'sm' | 'default' | 'lg'
  variant: 'default' | 'outline'
  className: string
}

/** The least a button is high; it grows with a long name, which goes on in a second line: a button that is cut would run what nobody could read. */
const HIGH = { sm: 'min-h-8 py-1.5', default: 'min-h-9 py-2', lg: 'min-h-10 px-3 py-2' } as const

/** An action that has a button of its own. */
function ActionButton({ target, action, running, size, variant, className }: ActionButtonProps) {
  const { press } = runnerOf(useHypermedia())
  const own = running?.action.name === action.name
  return (
    <Button
      variant={variant}
      size={size}
      aria-disabled={running !== undefined}
      className={cn(WAITING, 'h-auto shrink whitespace-normal', HIGH[size], className)}
      onClick={(event) => {
        // (a double click presses the button that the answer to the first click has put in its place)
        if (event.detail < 2) press(target, action, event.currentTarget)
      }}
    >
      {own && <LoaderCircle aria-hidden="true" className="animate-spin" />}
      <bdi className="max-w-full wrap-break-word">{own ? t('action.running') : words(action)}</bdi>
    </Button>
  )
}

/** The actions of a record: the first two as buttons, the others in a menu. With `bar`, a phone's, they stand at the foot of the window, where a thumb is. */
export function RecordActions({ target, bar }: { target: Target; bar: boolean }) {
  const running = useRunning(target)
  const actions = actionsOf(target.doc)
  if (actions.length === 0) return null
  const first = actions.filter((action) => !action.removes).slice(0, BUTTONS)
  const rest = actions.filter((action) => !first.includes(action))
  const waits = waitsOf(target.doc).length > 0 // (what the record is there for is to be asked for first: no other action takes its place)
  return (
    <div data-over={bar} className={cn('flex items-center gap-2', bar && [FOOT, 'mt-auto flex-wrap items-stretch'])}>
      {first.map((action, i) => (
        <ActionButton
          key={action.name}
          target={target}
          action={action}
          running={running}
          variant={i === 0 && !action.asks && !waits ? 'default' : 'outline'}
          size={bar ? 'lg' : 'default'}
          className={cn('min-w-24', bar && 'min-w-auto flex-1')}
        />
      ))}
      {rest.length > 0 && <ActionMenu target={target} actions={rest} running={running} label={t('action.more')} size={bar ? 'icon-lg' : 'icon'} variant="outline" className={bar ? 'ml-auto self-center' : undefined} />}
    </div>
  )
}

/** The actions of a record that is one of many beside each other: the first as a button, and the edit and the others in the menu a row has. */
export function CardActions({ target, name, path }: { target: Target; name: string; path: string }) {
  const running = useRunning(target)
  const actions = actionsOf(target.doc)
  const first = actions.find((action) => !action.removes)
  const rest = actions.filter((action) => action !== first)
  const edit = editOf(target.doc) === undefined ? undefined : `${path}/edit`
  if (first === undefined && rest.length === 0 && edit === undefined) return null
  return (
    // (it has the focus when the button of an action went with the action: lib/focus.ts)
    <fieldset aria-label={t('action.row', { name })} data-record={link(target.doc, 'self')} tabIndex={-1} className="flex items-center justify-between gap-2 rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring">
      {first === undefined ? <span /> : <ActionButton key={first.name} target={target} action={first} running={running} variant="outline" size="sm" className="min-w-auto" />}
      {(rest.length > 0 || edit !== undefined) && <ActionMenu target={target} actions={rest} edit={edit} running={running} label={t('action.row', { name })} size="icon-sm" variant="ghost" className="text-muted-foreground" />}
    </fieldset>
  )
}

/** Whether anything can be done to the record of a row. */
export const hasRowActions = (doc: Doc): boolean => editOf(doc) !== undefined || actionsOf(doc).length > 0

/** The edit and the actions of a row of a list, all in one menu. It lies over the link of the row. `path` is the page of the record. */
export function RowActions({ target, name, path }: { target: Target; name: string; path: string }) {
  const running = useRunning(target)
  if (!hasRowActions(target.doc)) return null
  const edit = editOf(target.doc) === undefined ? undefined : `${path}/edit`
  return <ActionMenu target={target} actions={actionsOf(target.doc)} edit={edit} running={running} label={t('action.row', { name })} size="icon-sm" variant="ghost" className="relative z-1 text-muted-foreground pointer-coarse:after:absolute pointer-coarse:after:-inset-1.5" />
}
