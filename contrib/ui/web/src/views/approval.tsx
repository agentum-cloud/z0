// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The approvals, in place of the records they are kept as (`approval_request`, `approval`): what waits for this person, what they asked, and what is over; and
// one of them, in words: what will be true after the yes. Whoever approves has seconds and a phone, so the yes and the no stand at the foot of it; and where a yes would
// count for nothing there is none, and the reason is said.
import { UserCheck } from 'lucide-react'
import { use, useId, useMemo, useState, useSyncExternalStore } from 'react'
import { FOOT } from '../components/actions'
import { Actors, Maker, Named } from '../components/actor'
import { Arriving, COMING, useIsComing } from '../components/coming'
import { Exactly } from '../components/exact'
import { FieldValue } from '../components/field-value'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { PartsApart } from '../components/parts-apart'
import { PeopleLetIn } from '../components/people-let-in'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { Rows } from '../components/rows'
import { type Difference, DifferenceOf, headingOf, useDifference } from '../components/rule'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Input } from '../components/ui/input'
import { Skeleton } from '../components/ui/skeleton'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useIsMobile } from '../lib/use-mobile'
import { type Action, useConsequences } from '../logic/actions'
import { MeContext, makersOf, useNames } from '../logic/actors'
import { type Asked, OWN, REQUESTS, type Standing, VOTES, type Vote, askedOf, createOf, isActivate, isOfMyAgent, isOpen, overOf, questionOf, standingOf, thingOf, voteOf } from '../logic/approvals'
import { type Operation, useResource } from '../logic/catalogue'
import { changesOf, latest, versionOf } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { type Leaf, exactly, patched } from '../logic/exact'
import { type Name, SHORT, clip, exactValue, fieldLabel, fieldOf, hasMember, isEnum, isTold, member, recordSections, spaced, textOf, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { type Labels, nameOfReference } from '../logic/names'
import { labelOf, refOf, useLabels, useRefLabels } from '../logic/refs'
import { type ApprovalRead, type ApprovalsRead, changeOfVersion, holderOf, nameOf, readApproval, readApprovals, recordsOf } from '../logic/rule-read'
import { runnerOf } from '../logic/run'
import { aboutOf, declarationOf } from '../logic/settings'
import { PENDING, type Shown, type Side, blind, isUnfound, isVague, shownOf } from '../logic/shown'
import { useTitle } from '../logic/title'
import { type Doc, type FieldDoc, isWrite } from '../sdk'
import { Facts, Gone, NO_FIELDS } from './Record'
import { OfSetting, settingQuestion, useDeclared, useSettingRequest } from './setting-request'
import { reasonOf, titleOfVersion } from './rule'

const Bars = () => (
  <div className="flex flex-col gap-4">
    <output className="sr-only">{t('list.loading')}</output>
    <Skeleton className="h-8 w-1/3" />
    <Skeleton className="h-24 w-full rounded-xl" />
    <Skeleton className="h-24 w-full rounded-xl" />
  </div>
)

/** Who asked, when, and until when it is good, while it is. */
const AskedBy = ({ asked }: { asked: Asked }) => (
  <>
    {t('approval.asked-by')} <Maker of={asked.doc} always />
    {`, ${timeText(asked.at)}. `}
    {isOpen(asked) && t('approval.until', { until: timeText(asked.until) })}
  </>
)

/** What somebody wrote of it, under what it is of and whose words they are: it stands beside what would change, and never in its place. */
const Wrote = ({ of, title, reason }: { of: Doc; title: string; reason: string }) =>
  reason === '' ? null : (
    <figure data-wrote className="border-l-3 pl-3 text-sm wrap-anywhere">
      <figcaption className="text-muted-foreground">
        {title} · <Maker of={of} always />
      </figcaption>
      <blockquote className="whitespace-pre-line">
        <bdi>{`“${reason}”`}</bdi>
      </blockquote>
    </figure>
  )

/** The votes there are, each with who gave it. */
function Votes({ votes, open }: { votes: readonly Vote[]; open: boolean }) {
  const me = use(MeContext)
  if (votes.length === 0) return <p className="text-sm text-muted-foreground">{t('approval.no-votes')}</p>
  return (
    <ul className="flex flex-col gap-2 text-sm">
      {votes.map((vote) => (
        <li key={vote.by + vote.at} className="wrap-anywhere">
          <Maker of={vote.doc} start always /> {t(vote.approves ? 'approval.did-approve' : 'approval.did-reject')}
          {`, ${timeText(vote.at)}`}
          {vote.reason !== '' && (
            <>
              {': '}
              <bdi>{`“${vote.reason}”`}</bdi>
            </>
          )}
          {vote.by === me.id && open && (
            <>
              {' '}
              <Link to={`${VOTES}/${textOf(vote.doc, 'id')}`} className="inline-block min-h-7 py-1 underline underline-offset-4 hover:text-primary">
                {t('approval.your-vote')}
              </Link>
            </>
          )}
          {vote.ofAuthor && <span className="block text-muted-foreground">{t('approval.of-author')}</span>}
        </li>
      ))}
    </ul>
  )
}

/** One value that a request would send, and what the record holds in its place now. */
interface Value {
  readonly field: FieldDoc
  /** No answer has it: it is said to be a new one, and no more, or to be taken away. */
  readonly hidden: boolean
  /** Whether the record holds one now is not told. */
  readonly unsure: boolean
  readonly now: Side | undefined
  readonly after: Side
  readonly leaves: readonly Leaf[]
}

const NO_NAMES: ReadonlyMap<string, string> = new Map()
/** A value of a document as a person reads it: the name of the record of a Ref, or the value itself. */
function sideOfValue(field: FieldDoc, doc: Doc, labels: Labels): Side {
  const ref = refOf(field, doc)
  const value = member(doc, field.name)
  if (ref === undefined) return { text: value === null || value === undefined ? t('value.none') : isEnum(field) ? words(exactValue(field, value)) : exactValue(field, value), named: NO_NAMES, unseen: [], raw: false, pending: false }
  const label = labelOf(labels, ref.href, ref.id)
  const text = label.state === 'known' ? label.text : t('ref.unavailable')
  return { text, named: new Map([[ref.id, text]]), unseen: label.state === 'unavailable' ? [ref.id] : [], raw: false, pending: label.state === 'pending' }
}

/** The values that are not the same after it, but for the hidden ones, of which there is nothing to compare. */
const changing = (values: readonly Value[]): readonly Value[] => values.filter(({ hidden, leaves }) => !hidden && leaves.length > 0)

/** What a request of a write would send and do. */
interface Sends {
  readonly operation: Operation | undefined
  readonly values: readonly Value[]
  /** The field that the action sets, as the documents call it. */
  readonly sets: FieldDoc | undefined
  readonly sent: Doc
  readonly labels: Labels
  readonly shown: Shown
}

function useSends(asked: Asked, record: Doc | undefined): Sends {
  const resource = useResource(asked.resource)
  const known = resource === undefined || resource === 'failed' ? undefined : resource
  const operation = known?.operations.get(asked.operation)
  const fields = useMemo(() => [...(operation?.fields ?? []), ...(record?._fields ?? [])], [operation, record])
  const sent = useMemo(() => {
    // (an edit is merged into what a value of this type holds, and what it leaves out of it stays; where nobody can say what that is, it is shown as it is sent)
    const merged = operation?.name !== 'patch' || record === undefined ? [] : Object.entries(asked.input).flatMap(([name, value]) => (fieldOf(fields, name).type === 'json' && isTold(record, name) ? [[name, patched(member(record, name), value)] as const] : []))
    return { ...asked.input, ...Object.fromEntries(merged), _links: {} }
  }, [asked.input, operation, fields, record])
  const labels = useRefLabels(
    fields,
    useMemo(() => (record === undefined ? [sent] : [sent, record]), [sent, record]),
  )
  return useMemo(() => {
    // (a replace takes away what it leaves out, which its input does not say)
    // (but not what only an action changes, what is set once, what the service writes and a secret, which it leaves as they are)
    const left = operation?.name === 'update' ? operation.fields.filter(({ name, readOnly, writeOnly, immutable, strict }) => readOnly !== true && writeOnly !== true && immutable !== true && strict !== true && !Object.hasOwn(asked.input, name)) : []
    // (what makes a record finds none; of any other the record has to tell what is there, and one that this person may not read tells nothing)
    const makes = operation?.path.includes('{id}') === false
    const isSure = (name: string) => makes || (record !== undefined && isTold(record, name))
    const gone = left.filter(({ name }) => !isSure(name) || (record !== undefined && hasMember(record, name)))
    const values = [...Object.keys(asked.input), ...gone.map(({ name }) => name)].map((name): Value => {
      const [field, after] = [fieldOf(fields, name), member(sent, name)]
      const secret = field.writeOnly === true
      const sealed = secret ? after !== null : after === true && field.type !== 'bool' && field.type !== 'json'
      const unsure = !sealed && (secret || !isSure(name))
      const now = record === undefined ? undefined : member(record, name)
      const leaves: readonly Leaf[] = sealed ? [{ at: [name], sealed: true }] : unsure ? [{ at: [name], after, unsure: true }] : exactly(now, after, [name])
      return { field, hidden: secret || sealed, unsure, leaves, now: record === undefined || now === undefined ? undefined : sideOfValue(field, record, labels), after: sideOfValue(field, sent, labels) }
    })
    const untold = values.filter(({ hidden, unsure }) => unsure && !hidden).map(({ field }) => `“${fieldLabel(field)}”`)
    const shown = resource === undefined ? PENDING : operation === undefined ? blind('operation') : untold.length > 0 ? blind('untold', { fields: untold.join(', ') }) : shownOf(changing(values))
    return { operation, values, sets: operation?.sets === undefined ? undefined : fieldOf(known?.fields ?? [], operation.sets), sent, labels, shown }
  }, [asked.input, resource, known, operation, fields, record, sent, labels])
}

/** The values a request would send, each beside what the record holds now. */
function Values({ of: { values, sent, labels, shown }, record }: { of: Sends; record: Doc | undefined }) {
  if (values.length === 0) return null
  if (shown === PENDING) return <Skeleton className="h-16 w-full" /> // (which of them are hidden is not known yet)
  return (
    <>
      <dl className="flex flex-col gap-3 text-sm">
        {values.map(({ field, hidden, unsure, now, after }) => (
          <div key={field.name} className="flex min-w-0 flex-col gap-1 wrap-anywhere">
            <dt className="text-muted-foreground">
              <bdi>{fieldLabel(field)}</bdi>
            </dt>
            <dd>
              {hidden ? t(unsure ? 'approval.hidden-gone' : 'approval.hidden') : <ValueOf field={field} doc={sent} labels={labels} side={after} />}
              {!hidden && (unsure || now !== undefined) && (
                <span className="text-muted-foreground">
                  {` ${t('approval.instead-of')} `}
                  {record === undefined || now === undefined ? t('exact.unsure') : <ValueOf field={field} doc={record} labels={labels} side={now} />}
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
      <Exactly of={values.flatMap(({ leaves }) => leaves)} open={changing(values).some(isVague)} unfound={changing(values).some(isUnfound)} />
    </>
  )
}

/** A value as every record has it, but for an instant, which is said to the second here, and for one that is taken away. */
const ValueOf = ({ field, doc, labels, side }: { field: FieldDoc; doc: Doc; labels: Labels; side: Side }) => (field.type === 'time' || (member(doc, field.name) ?? null) === null ? <bdi>{side.text}</bdi> : <FieldValue field={field} doc={doc} labels={labels} />)

/** What will be true after the yes, beside the values: what the action says of itself, and which field it sets to what. */
function Says({ asked, of: { operation, sets }, record }: { asked: Asked; of: Sends; record: Doc | undefined }) {
  const name = nameOf(asked)
  const { to, comment } = operation ?? {}
  // (the same that is said to whoever does it, and what it sets)
  const control = comment === undefined || OWN.includes(name) ? {} : { description: comment }
  const lines = [...useConsequences({ name, control }, [], record ?? { _links: {} }), ...(sets !== undefined && to !== undefined ? [t('approval.sets', { field: fieldLabel(sets), value: words(to) })] : [])]
  return lines.map((line) => (
    <p key={line} className="text-sm wrap-anywhere">
      <bdi>{line}</bdi>
    </p>
  ))
}

/**
 * What a request would change, as this page draws it, and whether the person has been shown it: the one way to an Approve, for a request of any kind.
 * A version of a rule or of a flow has its difference, and every other write has its values.
 */
function useShown({ asked, record, version, rule }: ApprovalRead, beside: ReturnType<typeof makersOf>): { readonly difference: Difference | undefined; readonly unread: string | undefined; readonly sends: Sends; readonly shown: Shown } {
  const change = useMemo(() => (version === undefined || rule === undefined ? undefined : changeOfVersion(rule, version)), [version, rule])
  const difference = useDifference(typeof change === 'object' ? change : undefined, beside)
  const sends = useSends(asked, record)
  const shown = !isActivate(asked.resource, nameOf(asked)) ? sends.shown : (difference?.shown ?? PENDING)
  return { difference, unread: typeof change === 'string' ? change : undefined, sends, shown }
}

/** What the record holds now, so that nobody has to leave the page to know what they say yes to. */
function TheRecord({ record, one }: { record: Doc; one: string }) {
  const fields = record._fields ?? NO_FIELDS
  const labels = useRefLabels(
    fields,
    useMemo(() => [record], [record]),
  )
  return <Facts title={t('approval.record', { one })} entries={recordSections(fields, record).key} doc={record} labels={labels} />
}

/** Why this person has no Approve here; undefined when their yes counts. */
function whyNot({ asked, record, version, rule, votes }: ApprovalRead, me: string, operation: Operation | undefined): string | undefined {
  const over = overOf(asked)
  if (over !== undefined) return over
  if (asked.untold || (asked.record === undefined && operation?.path.includes('{id}') === true)) return t('approval.no-read')
  if (asked.record !== undefined) {
    if (record === undefined) return t('approval.no-read')
    if (asked.version !== undefined && versionOf(record) !== asked.version) return t('approval.no-changed')
  }
  if (isActivate(asked.resource, nameOf(asked))) {
    const change = version === undefined || rule === undefined ? 'unread-version' : changeOfVersion(rule, version)
    if (typeof change === 'string') return t(`approval.no-${change}`)
  }
  const ofMyAgent = isOfMyAgent(asked, me)
  if (asked.by === me && !ofMyAgent) return t('approval.no-yours')
  const own = votes?.items.map(voteOf).find((vote) => vote.by === me)
  if (own !== undefined) return t(own.approves ? 'approval.you-approved' : 'approval.you-rejected')
  if (!ofMyAgent && asked.authors.includes(me)) return t('approval.no-author')
  return votes === undefined || createOf(votes.controls) === undefined ? t('approval.no-right') : undefined
}

interface VerdictProps {
  read: ApprovalRead
  /** What the request asks for, and what it is about, as a sentence names them. */
  title: string
  thing: string
  /** There is a yes only for what was shown; a no can always be given. */
  shown: Shown['state']
  /** What the person should know before they press. */
  hint?: string | undefined
  again: () => void
}

/** The yes and the no. The yes takes no press until all that is said before it has come. */
function Verdict({ read, title, thing, shown, hint, again }: VerdictProps) {
  const { press } = runnerOf(useHypermedia())
  const phone = useIsMobile()
  const isComing = useIsComing()
  const id = useId()
  const [why, setWhy] = useState('')
  const { asked, votes } = read
  const create = votes === undefined ? undefined : createOf(votes.controls)
  if (create === undefined) return null
  const reason = votes?.fields.find(({ name }) => name === 'reason')
  const said = why.trim()
  const vote = (verdict: 'approve' | 'reject', fields: readonly FieldDoc[]): Action => {
    const wrap = (given: unknown) => ({ ...(typeof given === 'object' ? given : {}), approval_request_id: asked.id, verdict })
    return {
      name: verdict,
      label: t(`approval.${verdict}`),
      control: create,
      fields,
      asks: fields.length > 0,
      removes: false,
      ...(fields.length > 0 ? {} : { body: wrap(said === '' ? undefined : { reason: said }) }),
      says: { title: t(verdict === 'approve' ? 'approval.approve' : 'approval.reject-ask'), of: thing, yes: t(`approval.${verdict}`), done: t(verdict === 'approve' ? 'approval.approved' : 'approval.rejected', { name: title }), lines: [t('approval.reject-what')] },
      makes: { wrap },
      then: again,
    }
  }
  // (a form begins with what its record holds under the same name, and the reason of the request is the words of somebody else: the no begins with what was typed for the yes)
  const target = { doc: { ...asked.doc, reason: said }, fields: asked.doc._fields ?? [] }
  const all = [...(shown === 'shown' ? [vote('approve', [])] : []), vote('reject', reason === undefined ? [] : [reason])]
  return (
    <>
      {/* (in the page and not in the foot, which would leave no room to read in a low window) */}
      {shown === 'shown' && reason !== undefined && (
        <div className="flex max-w-xl flex-col gap-1 text-sm">
          <label htmlFor={id}>{t('approval.why-yes')}</label>
          <Input id={id} value={why} maxLength={reason.maxLength} autoComplete="off" onChange={(event) => { setWhy(event.currentTarget.value) }} />
        </div>
      )}
    <div data-over={phone} className={cn('flex flex-col gap-2', phone && ['mt-auto', FOOT])}>
      {hint !== undefined && <p className="text-sm text-muted-foreground">{hint}</p>}
      <div className="flex items-center gap-2">
        {all.map((action) => {
          const isEarly = isComing && action.name === 'approve'
          return <Button
            key={action.name}
            aria-disabled={isEarly}
            variant={action.name === 'approve' ? 'default' : 'outline'}
            size={phone ? 'lg' : 'default'}
            className={cn('min-w-28', COMING, phone && 'min-w-0 flex-1')}
            onClick={(event) => {
              if (event.detail < 2 && !isEarly) press(target, action, event.currentTarget)
            }}
          >
            {action.asks ? t('action.asks', { action: action.label }) : action.label}
          </Button>
        })}
      </div>
    </div>
    </>
  )
}

/** What whoever asked can do with it: go to the record, where the action is once others have approved it, or take the request back. */
function Yours({ read, thing, to }: { read: ApprovalRead; thing: string; to: string | undefined }) {
  const { press } = runnerOf(useHypermedia())
  const { asked } = read
  const cancel = asked.doc._controls?.['cancel']
  return (
    <div className="flex flex-wrap items-center gap-2">
      {to !== undefined && (
        <Button asChild>
          <Link to={to}>{t('approval.go')}</Link>
        </Button>
      )}
      {cancel !== undefined && isWrite(cancel) && (
        <Button
          variant="outline"
          onClick={(event) => {
            if (event.detail >= 2) return
            const action: Action = { name: 'cancel', label: t('approval.withdraw'), control: cancel, fields: [], asks: true, removes: false, says: { title: t('approval.withdraw-ask'), of: thing, yes: t('approval.withdraw'), done: t('approval.withdrawn'), lines: [t('approval.withdraw-what')] } }
            press({ doc: asked.doc, fields: asked.doc._fields ?? [] }, action, event.currentTarget)
          }}
        >
          {t('action.asks', { action: t('approval.withdraw') })}
        </Button>
      )}
    </div>
  )
}

/** Where a change is made once it is approved: the page of the version for a rule, else that of the record. */
function whereOf({ asked, record, version }: ApprovalRead): string | undefined {
  if (version !== undefined) return `${holderOf(asked.resource)?.versions ?? ''}/${textOf(version, 'id')}`
  const self = record?._links['self']
  if (self === undefined || 'length' in self) return undefined
  const [plural, id] = self.href.split('/').slice(-2)
  return asked.record === undefined ? undefined : `/${plural ?? ''}/${id ?? ''}`
}

function Whole({ read, title, again }: { read: ApprovalRead; title: string; again: () => void }) {
  const me = use(MeContext)
  const hm = useHypermedia()
  const changes = changesOf(hm)
  const doc = latest(useSyncExternalStore(changes.subscribe, changes.get), read.asked.doc)
  const now = doc === undefined || doc === read.asked.doc ? read : { ...read, asked: askedOf(doc) }
  const { asked, record, version, rule } = now
  const votes = (now.votes?.items ?? []).map(voteOf)
  const people = useMemo(() => makersOf([read.asked.doc, ...(read.votes?.items ?? []), ...(read.version === undefined ? [] : [read.version])]), [read])
  const names = useNames(people)
  const { difference, unread, sends, shown: found } = useShown(read, people)
  const setting = useSettingRequest(read.asked, read.record)
  const shown = setting?.shown ?? found
  const called = record === undefined ? undefined : nameOfReference(hm, record._fields ?? [], record)
  const versionName = version !== undefined && rule !== undefined && called !== undefined ? titleOfVersion(called.text, rule.versions?.find((one) => one.id === textOf(version, 'id'))) : undefined
  const question = setting !== undefined ? setting.question : versionName !== undefined ? t('approval.question-activate', { name: versionName }) : questionOf(asked, nameOf(asked), called)
  const thing = setting !== undefined ? setting.question.replace(/\?$/, '') : versionName !== undefined ? `“${versionName}”` : called === undefined ? spaced(asked.resource) : thingOf(asked.resource, called)
  useTitle(question)
  if (doc === undefined) return <Gone plural="approval_requests" title={title} />
  const none = whyNot(now, me.id, sends.operation)
  const why = none ?? (shown.state === 'blind' ? shown.why : undefined)
  const to = whereOf(now)
  const ofMyAgent = isOfMyAgent(asked, me.id)
  const yours = asked.by === me.id && !ofMyAgent && isOpen(asked)
  // (whether the vote of whoever wrote the record counts is the rule's to say, and no document says it of a vote that was not given yet)
  const wrote = record !== undefined && version === undefined && [textOf(record, 'created_by'), textOf(record, 'updated_by')].includes(me.id)
  const reason = version === undefined || called === undefined ? '' : reasonOf(version)
  return (
    <Named by={difference?.names ?? names}>
      <article data-home tabIndex={-1} className="flex w-full max-w-3xl min-w-0 flex-1 flex-col gap-4 outline-none">
        <div className="min-w-0">
          <p className="text-sm text-muted-foreground">{t(none === undefined ? 'approval.for-you' : yours ? 'approval.yours' : 'approval.one')}</p>
          <h1 className="text-2xl font-semibold tracking-tight wrap-anywhere">
            <bdi>{question}</bdi>
          </h1>
          <p className="mt-1 text-sm text-muted-foreground">
            <AskedBy asked={asked} />
          </p>
        </div>
        <Wrote of={asked.doc} title={t('approval.why-asked')} reason={asked.reason} />
        {asked.isWhyOpen && <p className="text-sm text-muted-foreground">{t('approval.why-untold')}</p>}
        {version !== undefined && <Wrote of={version} title={t('approval.why-version')} reason={reason} />}
        {why !== undefined && (
          <Alert role="note">
            <UserCheck aria-hidden="true" />
            <AlertTitle className="line-clamp-none">{why}</AlertTitle>
            {yours && <AlertDescription>{t('approval.yours-what')}</AlertDescription>}
          </Alert>
        )}
        {/* (whose yes this is reads the same as whoever puts a version in force themselves) */}
        {version !== undefined && rule !== undefined && isOpen(asked) && textOf(rule.rule, 'resource') !== '' && (
          <>
            <PeopleLetIn table={member(version, 'table')} resource={textOf(rule.rule, 'resource')} />
            <PartsApart resource={textOf(rule.rule, 'resource')} />
          </>
        )}
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{version === undefined ? t('approval.what') : headingOf(difference)}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            {setting !== undefined ? (
              <OfSetting of={setting} />
            ) : version === undefined || rule === undefined ? (
              <>
                <Says asked={asked} of={sends} record={record} />
                <Values of={sends} record={record} />
              </>
            ) : typeof unread === 'string' ? (
              <p className="text-sm text-muted-foreground">{t(`rule.${unread}`)}</p>
            ) : difference === undefined ? (
              <Skeleton className="h-24 w-full" />
            ) : (
              <DifferenceOf of={difference} />
            )}
            {to !== undefined && !yours && (
              <p className="text-sm">
                <Link to={to} className="inline-block min-h-7 py-1 underline underline-offset-4 hover:text-primary">
                  {t(version === undefined ? 'approval.see' : 'approval.see-version', { one: spaced(asked.resource) })}
                </Link>
              </p>
            )}
            {to === undefined && asked.record !== undefined && <p className="text-sm text-muted-foreground">{t('approval.unseen')}</p>}
          </CardContent>
        </Card>
        {record !== undefined && version === undefined && setting === undefined && <TheRecord record={record} one={spaced(asked.resource)} />}
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{t('approval.votes')}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent>{now.votes === undefined ? <p className="text-sm text-muted-foreground">{t('approval.votes-unread')}</p> : <Votes votes={votes} open={isOpen(asked)} />}</CardContent>
        </Card>
        {yours && <Yours read={now} thing={thing} to={to} />}
        {none === undefined && shown.state !== 'pending' && <Verdict read={now} title={question.replace(/\?$/, '')} thing={thing} shown={shown.state} hint={ofMyAgent ? t('approval.your-agent') : wrote ? t('approval.wrote', { one: spaced(asked.resource) }) : undefined} again={again} />}
      </article>
    </Named>
  )
}

/** One request, in words. */
export function ApprovalView({ plural, id, title }: { plural: string; id: string; title: string }) {
  const loaded = useLoad(`/${plural}/${id}`, readApproval)
  switch (loaded.state) {
    case 'loading':
      return <Bars />
    case 'failed':
      return <ProblemScreen problem={loaded.problem} again={loaded.again} />
    case 'ready':
      return <Arriving><Whole read={loaded.data} title={title} again={loaded.again} /></Arriving>
  }
}

/** A request in a list: what it asks, and how it stands. */
interface Line {
  readonly asked: Asked
  readonly question: string
  /** What a setting is for; empty for a request about anything else. */
  readonly about: string
  /** Why the version it is about was made. */
  readonly reason: string
  readonly state: string
}

/** The requests of a part of the list. */
function Part({ title, empty, lines, more = false }: { title: string; empty: string; lines: readonly Line[]; more?: boolean }) {
  return (
    <section className="flex flex-col gap-3">
      <h2 className="text-lg font-semibold">{title}</h2>
      {lines.length === 0 ? (
        <p className="text-sm text-muted-foreground">{empty}</p>
      ) : (
        <Rows
          label={title}
          rows={lines.map(({ asked, question, about, reason, state }) => ({
            id: asked.id,
            to: `${REQUESTS}/${asked.id}`,
            title: question,
            about: (
              <>
                {about !== '' && (
                  <span className="block text-foreground">
                    <bdi>{about}</bdi>
                  </span>
                )}
                {([['approval.why-asked', clip(asked.reason)], ['approval.why-version', reason]] as const).map(([key, text]) => text !== '' && (
                  <span key={key} className="block text-foreground">
                    {t(key)}: <bdi>{`“${text}”`}</bdi>
                  </span>
                ))}
                <AskedBy asked={asked} /> {state}
              </>
            ),
          }))}
        />
      )}
      {more && <p className="text-sm text-muted-foreground">{t('approval.more')}</p>}
    </section>
  )
}

function Parts({ read: { open, over, votes, mayVote, paths, versions, more } }: { read: ApprovalsRead }) {
  const me = use(MeContext)
  const everybody = useMemo(() => makersOf([...open, ...over].map((asked) => asked.doc)), [open, over])
  const wanted = useMemo(() => recordsOf([...open, ...over], paths, me.lists), [open, over, paths, me.lists])
  const labels = useLabels(wanted)
  const declared = useDeclared([...open, ...over].some(({ resource }) => resource === 'setting'))
  const labelFor = ({ resource, record }: Asked) => (record === undefined ? undefined : labelOf(labels, paths.get(resource) ?? '', record))
  const called = (asked: Asked): Name | undefined => {
    const label = labelFor(asked)
    if (label?.state !== 'known' || asked.record === undefined) return undefined
    if (holderOf(asked.resource) !== undefined) return { text: label.text }
    const short = asked.record.slice(0, SHORT)
    if (label.text.endsWith(` ${short}`)) return { text: label.text.slice(0, -short.length - 1), short } // (it has no name)
    return { text: label.text }
  }
  /** The key of the setting that a request is about, as far as this person may see it. */
  const keyOf = (asked: Asked): string | undefined => {
    if (asked.resource !== 'setting') return undefined
    const [label, given] = [labelFor(asked), asked.input['key']]
    // (one that does not tell its key is called by its id)
    return label?.state === 'known' ? (label.text.endsWith(` ${asked.record?.slice(0, SHORT) ?? ''}`) ? undefined : label.text) : asked.record === undefined && typeof given === 'string' ? given : undefined
  }
  /** The version of a rule that a request would put in force, as its line says it: which one, and why it was made. */
  const lineOf = (asked: Asked): Pick<Line, 'question' | 'about' | 'reason'> => {
    const key = keyOf(asked)
    if (key !== undefined) {
      const read = declared === 'failed' ? undefined : declared
      const own = read === undefined ? undefined : declarationOf(read, key)
      return { question: settingQuestion(asked.operation, key, read), about: own === undefined ? '' : aboutOf(own), reason: '' }
    }
    const [name, id] = [called(asked), asked.input['active_version_id']]
    const found = name !== undefined && isActivate(asked.resource, nameOf(asked)) && typeof id === 'string' ? versions.get(id) : undefined
    const version = found?.parent === asked.record ? found : undefined
    const question = version === undefined || name === undefined ? questionOf(asked, nameOf(asked), name) : t('approval.question-activate', { name: titleOfVersion(name.text, version) })
    return { question, about: '', reason: clip(version?.reason ?? '') }
  }
  const of = (asked: Asked) => votes.filter((vote) => textOf(vote, 'approval_request_id') === asked.id).map(voteOf)
  /** What a list says of a request beside who asked it. */
  const stateOf = (asked: Asked): string | undefined => {
    const [ended, all] = [overOf(asked), of(asked)]
    const own = all.find((vote) => vote.by === me.id)
    if (ended !== undefined) return ended
    if (own !== undefined) return t(own.approves ? 'approval.you-approved' : 'approval.you-rejected')
    return all.length === 0 ? undefined : t('approval.tally', { yes: all.filter((vote) => vote.approves).length, no: all.filter((vote) => !vote.approves).length })
  }
  const placeOf = (asked: Asked): Standing => standingOf(asked, me.id, { votes: of(asked), mayVote, isUnseen: labelFor(asked)?.state === 'unavailable' })
  const lines = [...open, ...over].toSorted((a, b) => b.at.localeCompare(a.at)).map((asked) => ({ asked, place: placeOf(asked), ...lineOf(asked), state: stateOf(asked) ?? '' }))
  const at = (place: ReturnType<typeof placeOf>) => lines.filter((line) => line.place === place)
  return (
    <Actors ids={everybody}>
      <Part title={t('approval.for-you')} empty={t('approval.none-for-you')} lines={at('forYou')} more={more.open} />
      <Part title={t('approval.yours')} empty={t('approval.none-yours')} lines={at('yours')} />
      {at('others').length > 0 && <Part title={t('approval.others')} empty="" lines={at('others')} />}
      <Part title={t('approval.done')} empty={t('approval.none-done')} lines={at('done')} more={more.over} />
    </Actors>
  )
}

/** The approvals of a person: what waits for them first. */
export function ApprovalsView({ plural, title }: { plural: string; title: string }) {
  useTitle(title)
  const { lists } = use(MeContext)
  const loaded = useLoad(`/${plural}${lists.has('/decisions') || lists.has('/flows') ? '#rules' : ''}`, readApprovals)
  const nothing = loaded.state === 'ready' && loaded.data.open.length + loaded.data.over.length === 0
  return (
    <div data-home tabIndex={-1} className="flex w-full max-w-3xl min-w-0 flex-1 flex-col gap-6 outline-none">
      <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
      {loaded.state === 'loading' && <Bars />}
      {loaded.state === 'failed' && <ProblemPanel problem={loaded.problem} />}
      {nothing && (
        <Notice icon={UserCheck} title={t('approval.none')} level={2}>
          {t('approval.none-hint')}
        </Notice>
      )}
      {loaded.state === 'ready' && !nothing && <Parts read={loaded.data} />}
    </div>
  )
}
