// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the pages share on which a rule and a flow are changed (rule-edit.tsx, flow-edit.tsx): what comes of it is another version, which changes nothing until it is put in
// force on its own page. What was changed is kept in the tab until it is saved or thrown away (logic/drafts.ts), what somebody else has put in force meanwhile is told, and a
// save whose answer was lost is the same request again.
import { CircleAlert, LoaderCircle, Lock, Save, Undo2, Users } from 'lucide-react'
import { type ComponentType, type ReactNode, use, useEffect, useEffectEvent, useId, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Id } from '../components/actor'
import { Fault } from '../components/fault'
import { type FormNotice, NoticeOfForm, keepsWhatWasTyped } from '../components/form-notice'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemScreen } from '../components/problem'
import { Bars, DifferenceOf, useDifference } from '../components/rule'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import type { RuleChange } from '../logic/actions'
import { who } from '../logic/actors'
import { useHypermedia } from '../logic/client'
import { PersonContext, type RuleDraft, keepRuleDraft, ruleDraftOf } from '../logic/drafts'
import { isTold, member, textOf } from '../logic/fields'
import { type EditRead, type RuleRead, inForceNow, readEdit, unreadOf } from '../logic/rule-read'
import { useLoad } from '../logic/load'
import { STAYS, type Sent, isAgain, runnerOf } from '../logic/run'
import { PrefixContext, navigate, toHref } from '../router'
import type { Control, Doc, Problem, WriteMethod } from '../sdk'
import { useLeave } from './expression'
import { Loading, Page, titleOfVersion } from './rule'
import { Opens } from './rule-parts'

export interface EditableProps {
  data: EditRead
  /** The version that the address asks for; empty for the one in force. */
  from: string
  /** What was changed of it in this tab and not saved. */
  draft: RuleDraft | undefined
  again: () => void
}
/** Reads a rule, or a flow, with the versions that a change of it may have begun with, for the page `as`. */
export function ReadToEdit({ list, id, from, as: Editable }: { list: string; id: string; from: string; as: ComponentType<EditableProps> }) {
  const person = use(PersonContext)
  const [draft] = useState(() => ruleDraftOf(person, id))
  const loaded = useLoad(`${list}/${id}#${[from, draft?.from ?? '', draft?.inForce ?? ''].join(',')}`, readEdit)
  if (loaded.state === 'loading') return <Loading />
  if (loaded.state === 'failed') return <ProblemScreen problem={loaded.problem} again={loaded.again} />
  return <Editable data={loaded.data} from={from} draft={draft} again={loaded.again} />
}

/** Why what a version says is not to be changed by this person, or from this version. */
export function whyNot(read: RuleRead, from: string, start: Doc | undefined, mayBegin = false): string | undefined {
  const isFlow = read.holder.resource === 'flow'
  if (read.versions === undefined) return 'edit.unread'
  if (read.mayWrite !== true) return isFlow ? 'build.may-not' : 'edit.may-not'
  const unread = unreadOf(read)
  if (unread !== undefined) return `rule.${unread}`
  if (start !== undefined || (mayBegin && from === '')) return undefined
  return from === '' ? 'edit.none' : 'rule.unread-version'
}
export const NotToBeChanged = ({ read, name, why, again }: { read: RuleRead; name: string; why: string; again: () => void }) => (
  <Notice
    icon={Lock}
    title={t('edit.not', { name })}
    action={
      <div className="flex flex-wrap justify-center gap-2">
        {read.versions === undefined && <Button onClick={again}>{t('problem.again')}</Button>}
        <Button asChild variant="outline">
          <Link to={`${read.holder.list}/${textOf(read.rule, 'id')}`}>{t(read.holder.resource === 'flow' ? 'build.to-flow' : 'edit.to-rule')}</Link>
        </Button>
      </div>
    }
  >
    {t(why)}
  </Notice>
)

const idOf = (version: Doc | undefined): string => (version === undefined ? '' : textOf(version, 'id'))

interface Changed {
  read: RuleRead
  docs: ReadonlyMap<string, Doc>
  /** What was kept of it in this tab, where the page goes on with that. */
  draft: RuleDraft | undefined
  create: Control<WriteMethod>
  name: string
  /** The version that it began with; a first one has none. */
  from: Doc | undefined
  /** Something is changed that a save takes, and something at all, which is lost when the page goes. */
  dirty: boolean
  holds: boolean
  /** What there is to keep of it, for a page that goes without a word. */
  written: Omit<RuleDraft, 'from' | 'inForce' | 'reason' | 'sent' | 'name'>
  /** What is saved, but for the reason. */
  body: () => Readonly<Record<string, unknown>>
  /** Says what a refusal says of what was sent, at its place; whether it does. */
  onRefused: (problem: Problem) => boolean
}

/** The version that is being made of a rule or of a flow. */
export function useVersion({ read, docs, draft, create, name, from, dirty, holds, written: own, body, onRefused }: Changed) {
  const hm = useHypermedia()
  const runner = runnerOf(hm)
  const prefix = use(PrefixContext)
  const person = use(PersonContext)
  const { holder } = read
  const id = textOf(read.rule, 'id')
  const [reason, setReason] = useState(draft?.reason ?? '')
  /** What is in force as far as this person has been told, and what it is by now when that is another. */
  const [told, setTold] = useState<Doc | undefined>(read.active?.doc)
  const [other, setOther] = useState<{ readonly rule: Doc; readonly version: Doc; readonly was: Doc | undefined } | undefined>(() =>
    draft === undefined || read.active === undefined || draft.inForce === read.active.id ? undefined : { rule: read.rule, version: read.active.doc, was: docs.get(draft.inForce) },
  )
  const sent = useRef<Sent | undefined>(draft?.sent)
  const [saving, setSaving] = useState(false)
  const [notice, setNotice] = useState<FormNotice>()
  const [fault, setFault] = useState<string>()
  /** Whether the storage of the tab has taken it, which it may refuse. */
  const keptRef = useRef(true)
  const { question, over: overRef } = useLeave(holds, () => keptRef.current)
  const bodyNow = () => ({ [holder.key]: id, ...body(), ...(reason.trim() === '' ? {} : { reason: reason.trim() }) })
  const [opened] = useState<FormNotice | undefined>(() => (draft === undefined || draft.made !== undefined ? undefined : { kind: 'draft', left: [], lost: draft.sent?.doubt !== true ? undefined : isAgain(draft.sent, create, bodyNow) ? 'safe' : 'look' }))
  const [seen, setSeen] = useState(false)

  const written = useMemo((): RuleDraft => ({ ...own, name, from: idOf(from), inForce: idOf(other === undefined ? told : other.was), reason }), [own, name, from, other, told, reason])
  const saved = useRef(false)
  const keep = (now: RuleDraft) => {
    if (saved.current) return
    keptRef.current = keepRuleDraft(person, id, holds || sent.current?.doubt === true ? { ...now, ...(sent.current === undefined ? {} : { sent: sent.current }) } : undefined)
  }
  const keepNow = useEffectEvent(keep)
  useEffect(() => {
    keepNow(written)
  }, [written])

  /** Whether another version was put in force since: then it is said, and nothing is sent over it. */
  const look = async (): Promise<boolean> => {
    const found = await inForceNow(hm, holder, id, idOf(other?.version ?? told))
    if (found !== undefined) setOther({ ...found, was: other === undefined ? told : other.was })
    return found !== undefined
  }
  const lookNow = useEffectEvent(() => { void look() })
  useEffect(() => {
    const back = () => {
      if (document.visibilityState === 'visible') lookNow()
    }
    document.addEventListener('visibilitychange', back)
    return () => {
      document.removeEventListener('visibilitychange', back)
    }
  }, [])

  const needs = read.reason?.required === true || (read.reason?.minLength ?? 0) > 0
  const reasonBox = useRef<HTMLInputElement>(null)
  /** The person has left the page while a save was on its way: it is said where they are now. */
  const away = useRef(false)
  useEffect(() => {
    away.current = false
    return () => {
      away.current = true
    }
  }, [])
  async function save() {
    if (saving || saved.current) return
    if (needs && reason.trim() === '') {
      setFault(t('check.required'))
      reasonBox.current?.focus()
      return
    }
    setSaving(true)
    setNotice(undefined)
    try {
      // (one whose end nobody knows is the same request again, whatever is in force by now; one that was changed since is another)
      const isSame = sent.current?.doubt === true && isAgain(sent.current, create, bodyNow)
      if (!isSame && (await look())) return
      const writing = runner.write({ control: create, body: bodyNow(), sent, confirmed: true })
      keep(written)
      const ending = await writing
      if (ending.done) {
        const made = textOf(ending.now ?? {}, 'id')
        overRef.current = true
        saved.current = true
        keepRuleDraft(person, id, undefined)
        if (away.current) {
          toast.success(t('form.done-away', { name }))
          return
        }
        navigate(toHref(prefix, made === '' ? `${holder.list}/${id}` : `${holder.versions}/${made}`) ?? prefix, { replace: true })
        return
      }
      const { trouble } = ending
      if (away.current) {
        toast.error(t(trouble.kind === 'unknown' || trouble.kind === 'lost' ? 'form.unknown-away' : 'form.not-done-away', { name }), STAYS)
        return
      }
      if (trouble.kind !== 'refused' || !onRefused(trouble.problem)) setNotice({ kind: 'trouble', trouble, rest: [] })
      keep(written)
    } finally {
      setSaving(false)
    }
  }
  /** What is in force by now, where it tells what it holds. */
  const inForce = [other?.version, told].find((one) => one !== undefined && isTold(one, holder.holds))
  return {
    read, docs, name, from, dirty, draft, saving, other, inForce, question, keptRef, overRef, notice: notice ?? (seen ? undefined : opened), seen, reason, fault, reasonBox,
    save: () => { void save() },
    /** Something was changed: what was said of it before is over. */
    touch: () => { setNotice(undefined); setSeen(true) },
    /** Nothing that was sent is spoken of any more. */
    forget: () => { setReason(''); sent.current = undefined },
    goOn: () => { if (other !== undefined) { setTold(other.version); setOther(undefined) } },
    onReason: (next: string) => { setFault(undefined); setReason(next) },
    versionName: (doc: Doc) => titleOfVersion(name, read.versions?.find((version) => version.id === idOf(doc))),
    /** To another page of this app; what was changed here is kept in the tab, or asked about. */
    leaveFor: (to: string) => {
      overRef.current = keptRef.current
      navigate(toHref(prefix, to) ?? prefix)
    },
  }
}
export type VersionEdit = ReturnType<typeof useVersion>

/** The look of a button that does nothing now. */
const IDLE = 'aria-disabled:cursor-default aria-disabled:opacity-50'

interface VersionPageProps {
  of: VersionEdit
  /** What there is to say of how far it is, behind the version it began with. */
  says: readonly string[]
  resource?: string | undefined
  /** The version that the address asks for, where what was kept began with another. */
  asked: Doc | undefined
  hasPast: boolean
  /** What is there is another thing than what is in force. */
  isOther: boolean
  isChecking: boolean
  /** Everything is said, as far as this page knows. */
  isWhole: boolean
  onUndo: () => void
  onCheck: () => void
  /** All of it goes, and the page begins with this version, or with nothing. */
  onBegin: (from: Doc | undefined) => void
  buttons?: ReactNode
  children: ReactNode
}

/** The frame of both pages: the name, the buttons, and what is said over what is changed. */
export function VersionPage({ of, says, resource, asked, hasPast, isOther, isChecking, isWhole, onUndo, onCheck, onBegin, buttons, children }: VersionPageProps) {
  const { read, name, from, dirty, draft, saving, other, inForce, notice, seen, question, overRef } = of
  const why = useId()
  const maySave = dirty && other === undefined && !saving && isWhole
  const begin = (version: Doc | undefined) => {
    if (saving) return
    onBegin(version)
    of.forget()
  }
  const back = () => {
    if (inForce === undefined || saving) return
    begin(inForce)
    if (other !== undefined && inForce === other.version) of.goOn()
  }
  return (
    <>
      <Page
        name={t('edit.title', { name })}
        about={<p id={why}>{[from === undefined ? t('build.first') : t('edit.from', { version: of.versionName(from) }), ...says].join(' · ')}</p>}
        buttons={
          <>
            {/* (one that does nothing now keeps its place, and is reached by the keyboard: beside it stands why) */}
            <Button variant="ghost" aria-disabled={!hasPast || saving} aria-describedby={why} className={IDLE} onClick={onUndo}>
              <Undo2 aria-hidden="true" />
              {t('expr.undo')}
            </Button>
            {inForce !== undefined && isOther && (
              <Button variant="ghost" aria-disabled={saving} className={IDLE} onClick={back}>
                {t('edit.back')}
              </Button>
            )}
            {buttons}
            <Button variant="outline" aria-disabled={isChecking} className={IDLE} onClick={() => { if (!isChecking) onCheck() }}>
              {t('edit.check')}
            </Button>
            <Button aria-disabled={!maySave} aria-describedby={other === undefined ? why : `${why}-other`} className={IDLE} onClick={(event) => { if (event.detail < 2) { if (maySave) of.save(); else if (!isWhole && !isChecking && !saving) onCheck() } }}>
              {saving ? <LoaderCircle aria-hidden="true" className="animate-spin" /> : <Save aria-hidden="true" />}
              {t('edit.save')}
            </Button>
          </>
        }
      >
        {dirty && (read.reason !== undefined || read.holder.resource === 'decision') && <Reason of={of} max={read.reason?.maxLength} />}
        {notice !== undefined && (
          <div onClickCapture={(event) => { if (event.target instanceof Element && event.target.closest('a[href]') !== null && keepsWhatWasTyped(notice)) overRef.current = true }}>
            <NoticeOfForm notice={notice} name={name} word={t('edit.save')} step={undefined} isNew doc={undefined} shown={[]} labelOf={(one) => one} onStartOver={() => { begin(from) }} onField={() => undefined} />
          </div>
        )}
        {draft !== undefined && !seen && asked !== undefined && from !== undefined && idOf(asked) !== idOf(from) && idOf(asked) !== idOf(read.active?.doc) && (
          <Alert role="note">
            <CircleAlert aria-hidden="true" />
            <AlertTitle className="line-clamp-none">{t('edit.other-start', { version: of.versionName(from) })}</AlertTitle>
            <AlertDescription>
              <Button variant="outline" size="sm" onClick={() => { onBegin(asked) }}>
                {t('edit.start-from', { version: of.versionName(asked) })}
              </Button>
            </AlertDescription>
          </Alert>
        )}
        {other !== undefined && <PutInForce {...other} id={`${why}-other`} name={of.versionName(other.version)} holds={read.holder.holds} resource={resource} onGoOn={of.goOn} onAnew={isTold(other.version, read.holder.holds) ? back : undefined} />}
        {children}
      </Page>
      {question}
    </>
  )
}

function Reason({ of: { saving, reason, reasonBox, fault, onReason }, max }: { of: VersionEdit; max: number | undefined }) {
  const id = useId()
  return (
    <div inert={saving} className="flex max-w-2xl flex-col gap-1 text-sm">
      <label htmlFor={id} className="font-medium">
        {t('edit.reason')}
      </label>
      <Input id={id} ref={reasonBox} value={reason} maxLength={max} autoComplete="off" aria-invalid={fault !== undefined} aria-describedby={fault === undefined ? undefined : `${id}-fault`} onChange={(event) => { onReason(event.currentTarget.value) }} />
      {fault !== undefined && <Fault id={`${id}-fault`}>{fault}</Fault>}
    </div>
  )
}

/** Somebody put another version in force while this one was changed: who, when, what is different, and the two ways on. */
function PutInForce({ id, rule, version, was, name, holds, resource, onGoOn, onAnew }: { id: string; rule: Doc; version: Doc; was: Doc | undefined; name: string; holds: RuleRead['holder']['holds']; resource: string | undefined; onGoOn: () => void; /** Undefined where the version does not tell what it holds. */ onAnew: (() => void) | undefined }) {
  const by = useMemo(() => who(textOf(rule, 'updated_by')), [rule])
  const at = timeText(textOf(rule, 'updated_at'))
  const isFlow = holds === 'definition'
  const change = useMemo((): RuleChange | undefined => (was !== undefined && isTold(was, holds) && isTold(version, holds) ? { before: member(was, holds), after: member(version, holds), resource, ...(isFlow ? { flow: true } : {}) } : undefined), [was, version, holds, resource, isFlow])
  return (
    <Alert role="alert">
      <Users aria-hidden="true" />
      <AlertTitle id={id} className="line-clamp-none">{t('edit.in-force-now', { version: name })}</AlertTitle>
      <AlertDescription className="wrap-anywhere">
        {textOf(rule, 'updated_by') !== '' && (
          <p>
            {t(isFlow ? 'build.flow-changed' : 'edit.rule-changed')} <Id part={by} />
            {`, ${at}.`}
          </p>
        )}
        <p>{t('edit.go-on-what')}</p>
        {change !== undefined && <WhatIsDifferent of={change} />}
        <div className="flex flex-wrap gap-2 pt-1">
          <Button variant="outline" size="sm" onClick={onGoOn}>
            {t('edit.go-on')}
          </Button>
          {onAnew !== undefined && (
            <Button variant="outline" size="sm" onClick={onAnew}>
              {t('edit.start-from', { version: name })}
            </Button>
          )}
        </div>
      </AlertDescription>
    </Alert>
  )
}

function WhatIsDifferent({ of: change }: { of: RuleChange }) {
  const of = useDifference(change)
  return <Opens label={t('edit.see-difference')}>{of === undefined ? <Bars /> : <DifferenceOf of={of} />}</Opens>
}
