// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What of a record waits for a second person: the button that asks, that it was asked, and, once others have approved it, the button that does it. The document
// says what waits (`_approvable`); what was asked is read beside it, and whether the votes are enough is said by the record itself, read with the request.
import { UserCheck } from 'lucide-react'
import { type ReactNode, use, useMemo, useState } from 'react'
import { t } from '../i18n'
import { type Action, type RuleChange, actionsOf } from '../logic/actions'
import { MeContext } from '../logic/actors'
import { type Asked, REQUESTS, askAction, askedOf, createOf, isFor, isOpen, labelOfWaiting } from '../logic/approvals'
import { useHypermedia } from '../logic/client'
import { formatValue, textOf } from '../logic/fields'
import { useLoad } from '../logic/load'
import { type Target, runnerOf } from '../logic/run'
import { type Approvable, type Control, type Doc, type Hypermedia, type WriteMethod, isWrite, link } from '../sdk'
import { Link } from './link'
import { Alert, AlertDescription, AlertTitle } from './ui/alert'
import { Button } from './ui/button'

export const timeText = (at: string): string => formatValue({ name: '', type: 'time' }, at)

const readAsked = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.list(path, { pages: 1, signal })
/** The record as it is for the request that is named behind its path. */
async function readCited(hm: Hypermedia, path: string, signal: AbortSignal) {
  const [self = '', approval = ''] = path.split('#')
  return hm.get(self, { approval, signal })
}

interface OneProps {
  target: Target
  waits: Approvable
  /** What it is done with, when the screen knows (the version of a rule). */
  body?: unknown
  /** What the action is and says, once it may be done; without it, it is that of any record. */
  act?: ((control: Control<WriteMethod>) => Action) | undefined
}

function AskButton({ target, waits, body, create, again }: Omit<OneProps, 'act'> & { create: Control<WriteMethod>; again: () => void }) {
  const { press } = runnerOf(useHypermedia())
  const [now] = useState(() => Date.now())
  const action = askAction(waits, { create, doc: target.doc, body, then: again, now })
  return (
    <Button
      className="h-auto min-h-9 max-w-full whitespace-normal"
      onClick={(event) => {
        if (event.detail < 2) press(target, action, event.currentTarget)
      }}
    >
      <bdi>{action.asks ? t('action.asks', { action: action.label }) : action.label}</bdi>
    </Button>
  )
}

/** What is said of one change: how it stands, and what can be done. */
const Said = ({ title, children }: { title: string; children: ReactNode }) => (
  <Alert role="note">
    <UserCheck aria-hidden="true" />
    <AlertTitle className="line-clamp-none">
      <bdi>{title}</bdi>
    </AlertTitle>
    <AlertDescription className="gap-3 wrap-anywhere">{children}</AlertDescription>
  </Alert>
)

/** A request that is open:that it waits, or the button that does it, once the record offers it to whoever cites the request. */
function Requested({ target, waits, act, asked }: OneProps & { asked: Asked }) {
  const { press } = runnerOf(useHypermedia())
  const cited = useLoad(`${link(target.doc, 'self') ?? ''}#${asked.id}`, readCited)
  const control = cited.state === 'ready' ? cited.data._controls?.[waits.name] : undefined
  const see = (
    <Link to={`${REQUESTS}/${asked.id}`} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
      {t('waits.see')}
    </Link>
  )
  const label = labelOfWaiting(waits)
  if (cited.state !== 'ready' || control === undefined || !isWrite(control)) {
    return (
      <Said title={t('waits.title', { action: label })}>
        <p>
          {t('waits.asked', { at: timeText(asked.at), until: timeText(asked.until) })} {see}
        </p>
      </Said>
    )
  }
  const doc: Doc = cited.data
  const usual = actionsOf(doc).find((one) => one.name === waits.name)
  const given = Object.keys(asked.input).length === 0 ? undefined : asked.input
  const action: Action | undefined = act?.(control) ?? (usual === undefined ? undefined : { ...usual, fields: [], asks: true, body: given })
  return (
    <Said title={t('waits.approved', { action: label })}>
      <p>
        {t('waits.ready')} {see}
      </p>
      {action !== undefined && (
        <Button
          onClick={(event) => {
            if (event.detail < 2) press({ doc, fields: target.fields }, action, event.currentTarget)
          }}
        >
          <bdi>{t('action.asks', { action: action.label })}</bdi>
        </Button>
      )}
    </Said>
  )
}

/** One change that others have to approve first. */
function One({ mine, create, again, ...one }: OneProps & { mine: readonly Asked[]; create: Control<WriteMethod> | undefined; again: () => void }) {
  const { target, waits, body } = one
  const asked = mine.find((request) => isFor(request, waits, target.doc, body))
  const stale = asked === undefined && mine.some((request) => request.operation === waits.operation && request.version !== undefined && !isFor(request, waits, target.doc))
  if (asked !== undefined) return <Requested {...one} asked={asked} />
  return (
    <Said title={t('waits.title', { action: labelOfWaiting(waits) })}>
      <p>{t(create === undefined ? 'waits.may-not-ask' : stale ? 'waits.stale' : 'waits.how')}</p>
      {create !== undefined && <AskButton {...one} create={create} again={again} />}
    </Said>
  )
}

/** What this person has asked of the record is read when the record says that something waits, and not before. */
function Some({ all }: { all: readonly OneProps[] }) {
  const me = use(MeContext)
  const [target] = all.map((one) => one.target)
  const loaded = useLoad(`${REQUESTS}?${new URLSearchParams({ record_id: textOf(target?.doc ?? {}, 'id'), status: 'open', limit: '50', sort: '-created_at' }).toString()}`, readAsked)
  const mine = useMemo(() => (loaded.state === 'ready' ? loaded.data.items.map(askedOf).filter((asked) => asked.by === me.id && isOpen(asked)) : []), [loaded, me.id])
  if (loaded.state === 'loading') return <output className="sr-only">{t('record.loading')}</output>
  const create = loaded.state === 'ready' ? createOf(loaded.data.controls) : undefined
  return all.map((one) => <One key={one.waits.name} {...one} mine={mine} create={create} again={loaded.again} />)
}

/** Without a list of the requests that this person may open, they can neither ask nor see what they asked. */
function MayNot({ all }: { all: readonly OneProps[] }) {
  return all.map((one) => <One key={one.waits.name} {...one} mine={[]} create={undefined} again={() => undefined} />)
}

export function WaitsFor({ all }: { all: readonly OneProps[] }) {
  const { lists } = use(MeContext)
  if (all.length === 0) return null
  return lists.has(REQUESTS) ? <Some all={all} /> : <MayNot all={all} />
}

/** An edit is asked for by no screen yet, so that it waits is not said: nothing could be done about it here. */
const EDITS: ReadonlySet<string> = new Set(['patch', 'update'])

/** What of a record of any resource waits for a second person. */
export function RecordWaits({ target, but = [] }: { target: Target; but?: readonly string[] }) {
  return <WaitsFor all={(target.doc._approvable ?? []).filter(({ name }) => !EDITS.has(name) && !but.includes(name)).map((waits) => ({ target, waits }))} />
}

/** The action that puts a version of a rule in force, or goes back to one, as it is asked. */
export function activateAction(control: Control<WriteMethod>, { version, title, back, change, then }: { version: string; title: string; back: boolean; /** Undefined when this person may not read the version in force. */ change: RuleChange | undefined; then: () => void }): Action {
  return {
    name: 'activate',
    label: t(back ? 'rule.go-back' : 'rule.activate'),
    control,
    fields: [],
    asks: true,
    removes: false,
    body: { active_version_id: version },
    says: { title: t(back ? 'rule.ask-back' : 'rule.ask-activate', { name: title }), yes: t(back ? 'rule.go-back' : 'rule.activate'), done: t('rule.activated', { name: title }), lines: [t('rule.ask-what'), ...(change === undefined ? [t('rule.unread')] : [])], ...(change === undefined ? {} : { change }) },
    then,
  }
}
