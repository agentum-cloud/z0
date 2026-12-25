// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The approvals, in place of the records they are kept as (`approval_request`, `approval`): what waits for this person, what they asked, and what is over; and
// one of them, in words: what will be true after the yes. Whoever approves has seconds and a phone, so the yes and the no stand at the foot of it; and where a yes would
// count for nothing there is none, and the reason is said.
import { UserCheck } from 'lucide-react'
import { use, useMemo, useSyncExternalStore } from 'react'
import { FOOT } from '../components/actions'
import { Actors, Who } from '../components/actor'
import { FieldValue } from '../components/field-value'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { Rows } from '../components/rows'
import { RuleDifference } from '../components/rule'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useIsMobile } from '../lib/use-mobile'
import type { Action } from '../logic/actions'
import { MeContext } from '../logic/actors'
import { type Asked, REQUESTS, VOTES, type Vote, askedOf, createOf, isActivate, isOpen, overOf, questionOf, voteOf } from '../logic/approvals'
import { useResource } from '../logic/catalogue'
import { changesOf, latest, versionOf } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { fieldLabel, fieldOf, hasMember, member, recordName, recordSections, spaced, textOf, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { labelOf, useLabels, useRefLabels } from '../logic/refs'
import { type ApprovalRead, type ApprovalsRead, isUnread, nameOf, readApproval, readApprovals } from '../logic/rule-read'
import { runnerOf } from '../logic/run'
import { useTitle } from '../logic/title'
import { type Doc, type FieldDoc, isWrite } from '../sdk'
import { Facts, Gone, NO_FIELDS } from './Record'
import { reasonOf, titleOfRule, titleOfVersion } from './rule'

/** A record as a sentence names it: "quote 15"; its name alone when nobody can say what it is. */
function calledIn(record: Doc | undefined): string {
  if (record === undefined) return ''
  const name = recordName(record._fields ?? [], record)
  return name.short === undefined ? name.text : name.short
}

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
    {t('approval.asked-by')} <Who id={asked.by} />
    {`, ${timeText(asked.at)}. `}
    {isOpen(asked) && t('approval.until', { until: timeText(asked.until) })}
  </>
)

/** The votes there are, each with who gave it. */
function Votes({ votes, open }: { votes: readonly Vote[]; open: boolean }) {
  const me = use(MeContext)
  if (votes.length === 0) return <p className="text-sm text-muted-foreground">{t('approval.no-votes')}</p>
  return (
    <ul className="flex flex-col gap-2 text-sm">
      {votes.map((vote) => (
        <li key={vote.by + vote.at} className="wrap-anywhere">
          <Who id={vote.by} start /> {t(vote.approves ? 'approval.did-approve' : 'approval.did-reject')}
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
              <Link to={`${VOTES}/${textOf(vote.doc, 'id')}`} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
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

/** The values a request would send, each beside what the record holds now. A value nobody may see again is said to be a new one, and no more. */
function Values({ asked, record }: { asked: Asked; record: Doc | undefined }) {
  const resource = useResource(asked.resource)
  const names = Object.keys(asked.input)
  const fields = useMemo(() => [...(resource === undefined || resource === 'failed' ? [] : (resource.operations.get(asked.operation)?.fields ?? [])), ...(record?._fields ?? [])], [resource, asked.operation, record])
  const sent = useMemo(() => ({ ...asked.input, _links: {} }), [asked.input])
  const labels = useRefLabels(
    fields,
    useMemo(() => (record === undefined ? [sent] : [sent, record]), [sent, record]),
  )
  if (names.length === 0) return null
  if (resource === undefined) return <Skeleton className="h-16 w-full" /> // (which of them are hidden is not known yet)
  const hidden = (field: FieldDoc) => field.writeOnly === true || (member(asked.input, field.name) === true && field.type !== 'bool' && field.type !== 'json')
  return (
    <dl className="flex flex-col gap-3 text-sm">
      {names.map((name) => {
        const field = fieldOf(fields, name)
        const now = record !== undefined && hasMember(record, name)
        return (
          <div key={name} className="flex min-w-0 flex-col gap-1 wrap-anywhere">
            <dt className="text-muted-foreground">
              <bdi>{fieldLabel(field)}</bdi>
            </dt>
            <dd>
              {hidden(field) ? t('approval.hidden') : member(asked.input, name) === null ? t('value.none') : <FieldValue field={field} doc={sent} labels={labels} />}
              {now && !hidden(field) && (
                <span className="text-muted-foreground">
                  {` ${t('approval.instead-of')} `}
                  <FieldValue field={field} doc={record} labels={labels} />
                </span>
              )}
            </dd>
          </div>
        )
      })}
    </dl>
  )
}

/** What will be true after the yes, beside the values: what the action says of itself, and which field it sets to what. */
function Says({ asked }: { asked: Asked }) {
  const resource = useResource(asked.resource)
  const name = nameOf(asked)
  const operation = resource === undefined || resource === 'failed' ? undefined : resource.operations.get(asked.operation)
  const { sets, to, comment } = operation ?? {}
  const lines = [
    ...(name === 'delete' || name === 'erase' ? [t(`action.what-${name}`)] : []),
    ...(comment !== undefined && sets !== undefined ? [comment] : []),
    ...(sets !== undefined && to !== undefined ? [t('approval.sets', { field: fieldLabel(fieldOf(resource === undefined || resource === 'failed' ? [] : resource.fields, sets)), value: words(to) })] : []),
  ]
  return lines.map((line) => (
    <p key={line} className="text-sm wrap-anywhere">
      <bdi>{line}</bdi>
    </p>
  ))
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
function whyNot({ asked, record, version, rule, votes }: ApprovalRead, me: string): string | undefined {
  const over = overOf(asked)
  if (over !== undefined) return over
  if (asked.record !== undefined) {
    if (record === undefined) return t('approval.no-read')
    if (asked.version !== undefined && versionOf(record) !== asked.version) return t('approval.no-changed')
  }
  if (asked.resource === 'decision' && isActivate(asked.resource, nameOf(asked)) && (version === undefined || rule === undefined || isUnread(rule))) return t(version === undefined ? 'approval.no-read' : 'approval.no-read-now')
  if (asked.by === me) return t('approval.no-yours')
  const own = votes?.items.map(voteOf).find((vote) => vote.by === me)
  if (own !== undefined) return t(own.approves ? 'approval.you-approved' : 'approval.you-rejected')
  if (asked.authors.includes(me)) return t('approval.no-author')
  return votes === undefined || createOf(votes.controls) === undefined ? t('approval.no-right') : undefined
}

/** The yes and the no. */
function Verdict({ read, title, again }: { read: ApprovalRead; title: string; again: () => void }) {
  const { press } = runnerOf(useHypermedia())
  const phone = useIsMobile()
  const { asked, votes } = read
  const create = votes === undefined ? undefined : createOf(votes.controls)
  if (create === undefined) return null
  const reason = votes?.fields.find(({ name }) => name === 'reason')
  const vote = (verdict: 'approve' | 'reject', fields: readonly FieldDoc[]): Action => {
    const wrap = (given: unknown) => ({ ...(typeof given === 'object' ? given : {}), approval_request_id: asked.id, verdict })
    return {
      name: verdict,
      label: t(`approval.${verdict}`),
      control: create,
      fields,
      asks: fields.length > 0,
      removes: false,
      ...(fields.length > 0 ? {} : { body: wrap(undefined) }),
      says: { title: t(verdict === 'approve' ? 'approval.approve' : 'approval.reject-ask'), yes: t(`approval.${verdict}`), done: t(verdict === 'approve' ? 'approval.approved' : 'approval.rejected', { name: title }), lines: [t('approval.reject-what')] },
      makes: { wrap },
      then: again,
    }
  }
  const target = { doc: asked.doc, fields: asked.doc._fields ?? [] }
  return (
    <div data-over={phone} className={cn('flex items-center gap-2', phone && ['mt-auto', FOOT])}>
      {([vote('approve', []), vote('reject', reason === undefined ? [] : [reason])] as const).map((action, i) => (
        <Button
          key={action.name}
          variant={i === 0 ? 'default' : 'outline'}
          size={phone ? 'lg' : 'default'}
          className={cn('min-w-28', phone && 'min-w-0 flex-1')}
          onClick={(event) => {
            if (event.detail < 2) press(target, action, event.currentTarget)
          }}
        >
          {action.asks ? t('action.asks', { action: action.label }) : action.label}
        </Button>
      ))}
    </div>
  )
}

/** What whoever asked can do with it: go to the record, where the action is once others have approved it, or take the request back. */
function Yours({ read, to }: { read: ApprovalRead; to: string | undefined }) {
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
            const action: Action = { name: 'cancel', label: t('approval.withdraw'), control: cancel, fields: [], asks: true, removes: false, says: { title: t('approval.withdraw-ask'), yes: t('approval.withdraw'), done: t('approval.withdrawn'), lines: [t('approval.withdraw-what')] } }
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
  if (version !== undefined) return `/decision_versions/${textOf(version, 'id')}`
  const self = record?._links['self']
  if (self === undefined || 'length' in self) return undefined
  const [plural, id] = self.href.split('/').slice(-2)
  return asked.record === undefined ? undefined : `/${plural ?? ''}/${id ?? ''}`
}

function Whole({ read, title, again }: { read: ApprovalRead; title: string; again: () => void }) {
  const me = use(MeContext)
  const changes = changesOf(useHypermedia())
  const doc = latest(useSyncExternalStore(changes.subscribe, changes.get), read.asked.doc)
  const now = doc === undefined || doc === read.asked.doc ? read : { ...read, asked: askedOf(doc) }
  const { asked, record, version, rule } = now
  const votes = (now.votes?.items ?? []).map(voteOf)
  const ids = useMemo(() => new Set([read.asked.by, ...(read.votes?.items ?? []).map((vote) => textOf(vote, 'created_by'))]), [read])
  const question = version !== undefined && rule !== undefined ? t('approval.question-activate', { name: titleOfVersion(titleOfRule(rule.rule), rule.versions?.find((one) => one.id === textOf(version, 'id'))) }) : questionOf(asked, nameOf(asked), calledIn(record))
  useTitle(question)
  if (doc === undefined) return <Gone plural="approval_requests" title={title} />
  const why = whyNot(now, me.id)
  const to = whereOf(now)
  const yours = asked.by === me.id && isOpen(asked)
  // (whether the vote of whoever wrote the record counts is the rule's to say, and no document says it of a vote that was not given yet)
  const wrote = record !== undefined && version === undefined && [textOf(record, 'created_by'), textOf(record, 'updated_by')].includes(me.id)
  const reason = version === undefined ? '' : reasonOf(version)
  return (
    <Actors ids={ids}>
      <article data-home tabIndex={-1} className="flex w-full max-w-3xl min-w-0 flex-1 flex-col gap-4 outline-none">
        <div className="min-w-0">
          <p className="text-sm text-muted-foreground">{t(why === undefined ? 'approval.for-you' : yours ? 'approval.yours' : 'approval.one')}</p>
          <h1 className="text-2xl font-semibold tracking-tight wrap-anywhere">
            <bdi>{question}</bdi>
          </h1>
          <p className="mt-1 text-sm text-muted-foreground">
            <AskedBy asked={asked} />
          </p>
          {reason !== '' && (
            <p className="text-sm text-muted-foreground wrap-anywhere">
              <bdi>{`“${reason}”`}</bdi>
            </p>
          )}
        </div>
        {(why !== undefined || wrote) && (
          <Alert role="note">
            <UserCheck aria-hidden="true" />
            <AlertTitle className="line-clamp-none">{why ?? t('approval.wrote', { one: spaced(asked.resource) })}</AlertTitle>
            {yours && <AlertDescription>{t('approval.yours-what')}</AlertDescription>}
          </Alert>
        )}
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{t(version === undefined ? 'approval.what' : 'rule.difference')}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            {version !== undefined && rule !== undefined ? isUnread(rule) ? <p className="text-sm text-muted-foreground">{t('rule.unread')}</p> : (
              <RuleDifference resource={textOf(rule.rule, 'resource') === '' ? undefined : textOf(rule.rule, 'resource')} before={rule.active === undefined ? undefined : member(rule.active.doc, 'table')} after={member(version, 'table')} />
            ) : (
              <>
                <Says asked={asked} />
                <Values asked={asked} record={record} />
              </>
            )}
            {to !== undefined && !yours && (
              <p className="text-sm">
                <Link to={to} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
                  {t(version === undefined ? 'approval.see' : 'approval.see-version', { one: spaced(asked.resource) })}
                </Link>
              </p>
            )}
            {to === undefined && asked.record !== undefined && <p className="text-sm text-muted-foreground">{t('approval.unseen')}</p>}
          </CardContent>
        </Card>
        {record !== undefined && version === undefined && <TheRecord record={record} one={spaced(asked.resource)} />}
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{t('approval.votes')}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent>{now.votes === undefined ? <p className="text-sm text-muted-foreground">{t('approval.votes-unread')}</p> : <Votes votes={votes} open={isOpen(asked)} />}</CardContent>
        </Card>
        {yours && <Yours read={now} to={to} />}
        {why === undefined && <Verdict read={now} title={question.replace(/\?$/, '')} again={again} />}
      </article>
    </Actors>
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
      return <Whole read={loaded.data} title={title} again={loaded.again} />
  }
}

/** A request in a list: what it asks, and how it stands. */
interface Line {
  readonly asked: Asked
  readonly question: string
  readonly state?: string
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
          rows={lines.map(({ asked, question, state }) => ({
            id: asked.id,
            to: `${REQUESTS}/${asked.id}`,
            title: question,
            about: (
              <>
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

/** The name of a rule that has no title is that of its table: "vendor_bill", "needs-approval". */
const ofTable = /^[a-z\d]+(?:[-_][a-z\d]+)*$/

function Parts({ read: { open, over, votes, mayVote, paths, more } }: { read: ApprovalsRead }) {
  const me = use(MeContext)
  const everybody = useMemo(() => new Set([...open, ...over].map((asked) => asked.by)), [open, over])
  const wanted = useMemo(() => {
    const ids = new Map<string, Set<string>>()
    for (const { resource, record } of [...open, ...over]) {
      const path = paths.get(resource)
      if (path === undefined || record === undefined || !me.lists.has(path)) continue
      ids.set(path, (ids.get(path) ?? new Set<string>()).add(record))
    }
    return ids
  }, [open, over, paths, me.lists])
  const labels = useLabels(wanted)
  const labelFor = ({ resource, record }: Asked) => (record === undefined ? undefined : labelOf(labels, paths.get(resource) ?? '', record))
  const called = (asked: Asked): string => {
    const label = labelFor(asked)
    if (label?.state !== 'known') return ''
    return asked.resource === 'decision' && ofTable.test(label.text) ? words(label.text.replaceAll('-', '_')) : label.text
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
  const placeOf = (asked: Asked): 'forYou' | 'yours' | 'others' | 'done' => {
    if (!isOpen(asked)) return 'done'
    if (asked.by === me.id || asked.authors.includes(me.id)) return 'yours'
    if (of(asked).some((vote) => vote.by === me.id)) return 'done'
    return mayVote && labelFor(asked)?.state !== 'unavailable' ? 'forYou' : 'others' // (a record they may not read is not theirs to approve: its page says so)
  }
  const lines = [...open, ...over].toSorted((a, b) => b.at.localeCompare(a.at)).map((asked) => ({ asked, place: placeOf(asked), question: questionOf(asked, nameOf(asked), called(asked)), state: stateOf(asked) ?? '' }))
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
  const loaded = useLoad(`/${plural}`, readApprovals)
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
