// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule and its versions, in place of the records they are kept as (`decision`, `decision_version`): what the rule in force says, in sentences; the
// versions there have been; and of one version what it would change, before it is put in force. A flow is held as a rule is (`flow`, `flow_version`), so its
// pages are these too, with its steps where a rule has its lines.
import { FlowReview, Replacement } from './version-review'
import { ChevronRight, CircleAlert, FileClock, Pencil } from 'lucide-react'
import { Fragment, type ReactNode, use, useMemo, useSyncExternalStore } from 'react'
import { RecordActions } from '../components/actions'
import { Actors, Maker } from '../components/actor'
import { Arriving, Behind, COMING, useComing, useIsComing } from '../components/coming'
import { Link } from '../components/link'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { Rows } from '../components/rows'
import { Flow } from '../components/flow'
import { PartsApart } from '../components/parts-apart'
import { PeopleLetIn } from '../components/people-let-in'
import { DifferenceOf, Rule, headingOf, rowId, useDifference } from '../components/rule'
import { TryIt, mayTry, trialOfRule } from '../components/try-it'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
import { Skeleton } from '../components/ui/skeleton'
import { WaitsFor, activateAction, timeText } from '../components/waits'
import { t } from '../i18n'
import { useIsMobile } from '../lib/use-mobile'
import { type RuleChange, editOf } from '../logic/actions'
import { MeContext, isOfTheApp, makersOf } from '../logic/actors'
import { ACTIVATE } from '../logic/approvals'
import { changesOf, latest } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { FactsContext, allOf, choiceOfRule, oneOf, ruleName, titleOfRule } from '../logic/facts'
import { clip, isTold, member, textOf, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { reveal } from '../logic/looks'
import { nameOfTable } from '../logic/people'
import { type Version, type Warning, waitingOf, warningsOf } from '../logic/rule'
import { type Holder, RULE_VERSIONS, type RuleRead, TRAIL, changeOfVersion, editOfRule, holderOf, mayEdit, readRule, readVersion, unreadOf, waitingRules } from '../logic/rule-read'
import { runnerOf } from '../logic/run'
import { useTitle } from '../logic/title'
import { type Phrase, isNeutral, joined, phrase, rowsIn } from '../logic/words'
import { type Control, type Doc, type Hypermedia, type WriteMethod, isWrite } from '../sdk'
import { Results, TableReview } from './expression'
import { OwnersAlone, StillWaiting } from './rule-yes'
import { Gone } from './Record'

export interface ViewProps {
  readonly plural: string
  readonly id: string
  /** What the menu calls the list of the rules. */
  readonly title: string
}

export const Loading = () => (
  <div className="flex flex-col gap-4">
    <output className="sr-only">{t('record.loading')}</output>
    <Skeleton className="h-8 w-1/3" />
    <Skeleton className="h-48 w-full rounded-xl" />
  </div>
)

/** The name that whoever wrote a rule gave it, beside a title that does not say it: an AI speaks of its rule by that. */
function nameOfRule(rule: Doc): string | undefined {
  const [resource, name] = [textOf(rule, 'resource'), textOf(rule, 'name')]
  return resource === '' || name === '' || name.replaceAll('-', '_') === resource ? undefined : ruleName(rule)
}

const Named = ({ rule }: { rule: Doc }) => {
  const name = nameOfRule(rule)
  return name === undefined ? null : (
    <p>
      <bdi>{t('rule.named', { name })}</bdi>
    </p>
  )
}

export const titleOfVersion = (name: string, version: Pick<Version, 'number'> | undefined): string => (version?.number === undefined ? t('rule.a-version', { name }) : t('rule.version', { name, number: version.number }))

const ruled = (rule: Doc): string | undefined => {
  const resource = textOf(rule, 'resource')
  return resource === '' ? undefined : resource
}

/** What a version holds, as a page draws it. */
function Held({ holder, version, resource }: { holder: Holder; version: Doc; resource: string | undefined }) {
  const held = member(version, holder.holds)
  return holder.holds === 'definition' ? <Flow definition={held} /> : <Rule table={held} resource={resource} />
}

const madeOn = (doc: Doc): string => timeText(textOf(doc, 'created_at'))
/** How the reason begins that the start of the app gives a version it puts in force itself (seedReason of internal/decision); the digits behind it tell a person nothing. */
const OF_THE_START = 'put in force by the start'
/** Why a version was made, as whoever made it says: a person may begin so too, whom a mask hides, and then it stands as it is. */
export const reasonOf = (version: Doc): string => {
  const reason = textOf(version, 'reason')
  return isOfTheApp(version) && reason.startsWith(OF_THE_START) ? t('rule.of-the-start') : clip(reason)
}

/** The frame of both: a name, what it is, what can be done with it, and the parts. */
export function Page({ name, about, buttons, foot, children }: { name: string; about: ReactNode; buttons?: ReactNode; foot?: ReactNode; children: ReactNode }) {
  useTitle(name)
  return (
    <article data-home tabIndex={-1} className="flex min-w-0 flex-1 flex-col gap-4 outline-none">
      <div className="flex min-h-9 flex-wrap items-start justify-between gap-x-6 gap-y-3">
        <div className="min-w-60 flex-1">
          <h1 className="text-2xl font-semibold tracking-tight wrap-anywhere">
            <bdi>{name}</bdi>
          </h1>
          <div className="text-sm text-muted-foreground wrap-anywhere">{about}</div>
        </div>
        {buttons !== undefined && <div className="flex flex-wrap items-center gap-2">{buttons}</div>}
      </div>
      {children}
      {foot}
    </article>
  )
}

/**
 * The rules, and which of them have a version that waits: as many as an app has, one for each resource, and its tables of values. `#versions` behind the path says
 * that this person may read the versions, and `#versions,trail` that they may read the trail too.
 */
async function readRules(hm: Hypermedia, address: string, signal: AbortSignal) {
  const [path = '', versions] = address.split('#')
  const [read, waiting] = await Promise.all([hm.list(`${path}?limit=200`, { pages: 10, signal }), versions === undefined ? undefined : waitingRules(hm, versions.endsWith('trail'))])
  return read.ok ? { ...read, data: { ...read.data, waiting: waiting ?? new Set<string>() } } : read
}

/** The rules of one kind, by what they are called. */
function Kind({ title, rules, mark }: { title: string; rules: readonly Doc[]; mark?: string }) {
  const facts = use(FactsContext)
  if (rules.length === 0) return null
  const state = (rule: Doc): string => (!isTold(rule, 'active_version_id') ? t('rule.unsure') : textOf(rule, 'active_version_id') === '' ? t(ruled(rule) === undefined ? 'rule.none-values' : 'rule.none') : clip(textOf(rule, 'description')))
  const about = (rule: Doc): string => [nameOfRule(rule) ?? '', state(rule)].filter((one) => one !== '').join(' · ')
  return (
    <section className="flex flex-col gap-3">
      <h2 className="text-lg font-semibold">{title}</h2>
      <Rows label={title} rows={rules.map((rule) => ({ id: textOf(rule, 'id'), to: `/decisions/${textOf(rule, 'id')}`, title: titleOfRule(rule, facts), ...(mark === undefined ? {} : { mark }), ...(about(rule) === '' ? {} : { about: <bdi>{about(rule)}</bdi> }) })).toSorted((a, b) => a.title.localeCompare(b.title))} />
    </section>
  )
}

const NO_RULES = { items: [] as readonly Doc[], waiting: new Set<string>() as ReadonlySet<string> }

/** What nobody may use yet, before the rules there are: a line for each, which leads to its choice, or to the version that is there and waits. */
function NotOpenYet({ rules, waiting }: { rules: readonly Doc[]; waiting: ReadonlySet<string> }) {
  const { closed } = use(FactsContext)
  if (closed.length === 0) return null
  const title = t('closed.count', { count: closed.length })
  return (
    <section className="flex flex-col gap-3">
      <div>
        <h2 className="text-lg font-semibold">{title}</h2>
        <p className="text-sm text-muted-foreground">{t('closed.count-what')}</p>
      </div>
      <Rows
        label={title}
        rows={closed.map((own) => ({ ...own, rule: rules.find((one) => ruled(one) === own.resource && waiting.has(textOf(one, 'id'))) })).toSorted((a, b) => Number(b.rule !== undefined) - Number(a.rule !== undefined)).map(({ resource, label, rule }) => {
          return { id: resource, to: rule === undefined ? choiceOfRule(resource) : `/decisions/${textOf(rule, 'id')}`, title: label, about: rule === undefined ? t('closed.each') : <bdi>{[nameOfRule(rule) ?? '', t('rule.waits')].filter((one) => one !== '').join(' · ')}</bdi> }
        })}
      />
    </section>
  )
}

/**
 * Every rule of the app: what waits for whoever puts it in force first, then who may do what with each resource of the application's own, then with the others, those of
 * z0 and its modules, and the tables of values.
 */
export function RulesView({ plural, title }: { plural: string; title: string }) {
  useTitle(title)
  const { lists } = use(MeContext)
  const facts = use(FactsContext)
  const isClosed = (rule: Doc) => facts.closed.some(({ resource }) => resource === ruled(rule))
  const isOwn = (rule: Doc) => allOf(facts).some(({ resource }) => resource === ruled(rule))
  const loaded = useLoad(`/${plural}${!lists.has(RULE_VERSIONS) ? '' : lists.has(TRAIL) ? '#versions,trail' : '#versions'}`, readRules)
  const { items, waiting } = loaded.state === 'ready' ? loaded.data : NO_RULES
  const waits = (rule: Doc) => waiting.has(textOf(rule, 'id'))
  const open = items.filter((rule) => !isClosed(rule))
  const ofRecords = open.filter((rule) => ruled(rule) !== undefined && !waits(rule))
  const own = ofRecords.filter(isOwn)
  return (
    <div data-home tabIndex={-1} className="flex w-full max-w-3xl min-w-0 flex-1 flex-col gap-6 outline-none">
      <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
      {loaded.state === 'loading' && <Loading />}
      {loaded.state === 'failed' && <ProblemPanel problem={loaded.problem} />}
      {loaded.state === 'ready' && items.length === 0 && <p className="text-sm text-muted-foreground">{t('rule.no-rules')}</p>}
      <Kind title={t('rule.of-waiting')} rules={open.filter(waits)} mark={t('rule.waits')} />
      <NotOpenYet rules={items} waiting={waiting} />
      <Kind title={t('rule.of-records')} rules={own} />
      <Kind title={t(own.length === 0 ? 'rule.of-records' : 'rule.of-rest')} rules={ofRecords.filter((rule) => !isOwn(rule))} />
      <Kind title={t('rule.of-values')} rules={open.filter((rule) => ruled(rule) === undefined && !waits(rule))} />
      {loaded.state === 'ready' && loaded.data.more !== undefined && <p className="text-sm text-muted-foreground">{t('approval.more')}</p>}
    </div>
  )
}

/** What a table is called that is one of the ready-made rules of this resource, by its stored choice. */
const readyMadeOf = (resource: string | undefined, version: Doc | undefined): string | undefined => (resource === undefined || version === undefined ? undefined : nameOfTable(member(version, 'template')))

/** The versions of a rule, the newest first. */
function Versions({ versions, active, waiting, holder }: { versions: readonly Version[]; active: Version | undefined; waiting: readonly Version[]; holder: Holder }) {
  return (
    <Card id="versions" className="scroll-mt-20">
      <CardHeader>
        <CardTitle>
          <h2>{t('rule.versions')}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <ul aria-label={t('rule.versions')} className="flex flex-col divide-y text-sm">
          {versions.map((version) => (
            <li key={version.id} className="flex min-w-0 flex-col gap-1 py-3 first:pt-0 last:pb-0">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <Link to={`${holder.versions}/${version.id}`} className="py-0.5 font-medium underline underline-offset-4 hover:text-primary">
                  {version.number === undefined ? madeOn(version.doc) : t('rule.number', { number: version.number })}
                </Link>
                {version.id === active?.id && <Badge variant="secondary">{t('rule.in-force')}</Badge>}
                {waiting.includes(version) && <Badge variant="outline">{t('rule.not-in-force')}</Badge>}
                <span className="text-muted-foreground">
                  <Written version={version.doc} />
                </span>
              </div>
              {reasonOf(version.doc) !== '' && (
                <p className="wrap-anywhere">
                  <bdi>{reasonOf(version.doc)}</bdi>
                </p>
              )}
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  )
}

/** Who wrote a version, and when: "you, 25 Dec 2026, 10:12". */
const Written = ({ version }: { version: Doc }) => (
  <>
    <Maker of={version} />
    {`, ${madeOn(version)}`}
  </>
)

const rowNames = (keys: readonly string[], called: (key: string) => string): Phrase => joined(keys.map((key): Phrase => [{ kind: 'input', text: called(key), name: key }]), 'or')
/** What a line is called by its key, for a note of the save: by its title, where it has one. */
const calledIn = (table: unknown) => (key: string): string => {
  const title = textOf(rowsIn(table).find((row) => row['key'] === key) ?? {}, 'title')
  return title !== '' ? reveal(title) : isNeutral(key) ? t('rule.no-name') : words(key.replaceAll('-', '_'))
}

/** Why a line opens nothing: "“Small” opens nothing: “A person decides” refuses it." */
function whyIdle({ row = '', idle: { denied, allowed } = { denied: [], allowed: [] } }: Warning, called: (key: string) => string): Phrase {
  const places = { row: rowNames([row], called), denied: rowNames(denied, called), allowed: rowNames(allowed, called) }
  if (denied.length > 0) return allowed.length > 0 ? phrase('rule.idle-both', places) : phrase('rule.idle-refused', places)
  return allowed.length > 0 ? phrase('rule.idle-allowed', places) : phrase('rule.idle-never', places)
}

/** The lines that allow something and open nothing, each with the lines that are why: whoever wrote one has to know before it is put in force. */
export function Idle({ all, table }: { all: readonly Warning[]; table: unknown }) {
  const called = calledIn(table)
  return (
    <Alert role="note">
      <CircleAlert aria-hidden="true" />
      <AlertTitle className="line-clamp-none">{t('rule.idle', { count: all.length })}</AlertTitle>
      <AlertDescription className="wrap-anywhere">
        <ul className="flex flex-col gap-1">
          {all.map((one) => (
            <li key={one.row}>
              {whyIdle(one, called).map((part, i) =>
                typeof part === 'string' ? part : part.kind !== 'input' ? part.text : (
                  <a key={`${part.name} ${String(i)}`} href={`#${encodeURIComponent(rowId(part.name))}`} className="inline-block py-0.5 font-medium underline underline-offset-4">
                    <bdi>{`“${part.text}”`}</bdi>
                  </a>
                ),
              )}
            </li>
          ))}
        </ul>
      </AlertDescription>
    </Alert>
  )
}

/**
 * What the save found in the table, which it kept all the same: a line that opens nothing in the open, and the rest, for whoever writes the rule, in the service's own
 * words and closed until they open it.
 */
export function Warnings({ version, only }: { version: object; /** The lines that open nothing, or the rest; both without it. */ only?: 'idle' | 'rest' }) {
  const found = warningsOf(version)
  const idle = found.filter((one) => one.idle !== undefined)
  return (
    <>
      {only !== 'rest' && idle.length > 0 && <Idle all={idle} table={member(version, 'table')} />}
      {only !== 'idle' && <Notes all={found.filter((one) => one.idle === undefined)} table={member(version, 'table')} />}
    </>
  )
}

function Notes({ all, table }: { all: readonly Warning[]; table: unknown }) {
  if (all.length === 0) return null
  return (
    <Collapsible className="flex flex-col items-start gap-2 text-sm">
      <p className="text-muted-foreground">{t('rule.warnings', { count: all.length })}</p>
      <CollapsibleTrigger asChild>
        <Button variant="outline" size="sm" className="group/warnings">
          {t('rule.warnings-for')}
          <ChevronRight aria-hidden="true" className="transition-transform group-data-[state=open]/warnings:rotate-90" />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent>
        <ul className="flex flex-col gap-2">
          {all.map(({ row, detail }) => (
            <li key={`${row ?? ''} ${detail}`} className="wrap-anywhere">
              {row !== undefined && (
                <a href={`#${encodeURIComponent(rowId(row))}`} className="mr-2 inline-block py-0.5 font-medium underline underline-offset-4">
                  <bdi>{calledIn(table)(row)}</bdi>
                </a>
              )}
              <bdi className="text-muted-foreground">{detail}</bdi>
            </li>
          ))}
        </ul>
      </CollapsibleContent>
    </Collapsible>
  )
}

interface WholeProps {
  readonly read: RuleRead
  readonly holder: Holder
  readonly title: string
  /** What stands on the page of a flow behind it: its runs. */
  readonly children?: ReactNode
}

function WholeRule({ read, holder, title, children }: WholeProps) {
  const { rule: first, versions, active } = read
  const known = useKnown(first)
  const phone = useIsMobile()
  const facts = use(FactsContext)
  const ids = useMemo(() => makersOf(versions?.map(({ doc }) => doc) ?? (active === undefined ? [] : [active.doc])), [versions, active])
  const isFlow = holder.resource === 'flow'
  if (known === undefined) return <Gone plural={holder.list.slice(1)} title={title} />
  const resource = ruled(known)
  const readyMade = readyMadeOf(isFlow ? undefined : resource, active?.doc)
  const mayChoose = read.mayWrite === true && allOf(facts).some((one) => one.resource === resource)
  const [name, description] = [titleOfRule(known, facts), textOf(known, 'description')]
  // which version is in force is chosen among them, on the page of each, and not by its name in a list
  const controls = Object.entries(known._controls ?? {}).filter(([one]) => one !== ACTIVATE)
  const target = { doc: { ...known, _controls: Object.fromEntries(controls) }, fields: known._fields ?? [], called: name }
  const unread = unreadOf({ ...read, rule: known })
  const docs = waitingOf(known, (versions ?? []).map(({ doc }) => doc), read.left ?? new Set())
  const waiting = (versions ?? []).filter(({ doc }) => docs.includes(doc))
  const [newest] = waiting
  return (
    <Actors ids={ids}>
      <Page
        name={name}
        about={
          <>
            <Named rule={known} />
            <p>
              {readyMade !== undefined && `${t('choice.ready-made', { name: readyMade })} · `}
              {unread === 'unsure' ? '' : isFlow ? t('flow.about') : resource === undefined ? t('rule.about-values') : t('rule.about', { one: oneOf(facts, resource) })}
              {active !== undefined && (
                <>
                  {` · ${t('rule.in-force-by')} `}
                  <Written version={active.doc} />
                </>
              )}
            </p>
          </>
        }
        buttons={
          <>
            {mayChoose && resource !== undefined && (
              <Button asChild variant={active === undefined ? 'default' : 'outline'}>
                <Link to={choiceOfRule(resource)}>{t(active === undefined ? 'closed.choose' : 'rule.choose')}</Link>
              </Button>
            )}
            {mayEdit({ ...read, rule: known }) && (
              <Button asChild variant="outline">
                <Link to={editOfRule(textOf(known, 'id'))}>
                  <Pencil aria-hidden="true" />
                  {t('edit.rule')}
                </Link>
              </Button>
            )}
            {!isFlow && active !== undefined && unread === undefined && mayTry(known) && <TryIt to={trialOfRule(textOf(known, 'id'))} />}
            {/* (the lines of a table of values are written there; its values are changed beside them) */}
            {read.mayWrite === true && (isFlow || resource === undefined) && (
              <Button asChild variant="outline">
                <Link to={`${holder.versions}/new`}>{t('review.new-version')}</Link>
              </Button>
            )}
            {versions !== undefined && versions.length > 0 && (
              <Button asChild variant="outline">
                <a href="#versions">{t('rule.versions-count', { count: versions.length })}</a>
              </Button>
            )}
            {editOf(known) !== undefined && (
              <Button asChild variant="outline">
                <Link to={`${holder.list}/${textOf(known, 'id')}/edit`}>
                  <Pencil aria-hidden="true" />
                  {t('rule.edit')}
                </Link>
              </Button>
            )}
            {!phone && <RecordActions target={target} bar={false} />}
          </>
        }
        foot={phone && <RecordActions target={target} bar />}
      >
        {description !== '' && (
          <p className="text-sm whitespace-pre-line wrap-anywhere">
            <bdi>{description}</bdi>
          </p>
        )}
        {newest !== undefined && (
          <Alert role="note">
            <FileClock aria-hidden="true" />
            <AlertTitle>{t(newest.number === undefined ? 'rule.waits' : 'rule.waits-number', { number: newest.number ?? '' })}</AlertTitle>
            <AlertDescription>
              <p>
                {t('rule.waits-what')}{' '}
                <Link to={`${holder.versions}/${newest.id}`} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
                  {t('rule.waits-see')}
                </Link>
              </p>
            </AlertDescription>
          </Alert>
        )}
        {active === undefined || unread !== undefined ? (
          <p className="text-sm">{t(unread !== undefined ? `rule.${unread}` : isFlow ? 'flow.none' : resource === undefined ? 'rule.none-values' : 'rule.none')}</p>
        ) : (
          <>
            {!isFlow && resource === undefined && <Results read={{ ...read, rule: known }} version={active.doc} />}
            <Held holder={holder} version={active.doc} resource={resource} />
            <Warnings version={active.doc} />
          </>
        )}
        {versions !== undefined && versions.length > 0 && <Versions versions={versions} active={active} waiting={waiting} holder={holder} />}
        {children}
      </Page>
    </Actors>
  )
}

/** A record as it is known now, after what was done to it on this page; undefined when it is not there any more. */
function useKnown(doc: Doc): Doc | undefined {
  const changes = changesOf(useHypermedia())
  return latest(useSyncExternalStore(changes.subscribe, changes.get), doc)
}

/** The rule of a resource, a table of values, or a flow: what is in force now. */
export function RuleView(props: ViewProps & Pick<WholeProps, 'children'>) {
  return <TableReview key={props.id}><ReadRule {...props} /></TableReview>
}

function ReadRule({ plural, id, title, children }: ViewProps & Pick<WholeProps, 'children'>) {
  const loaded = useLoad(`/${plural}/${id}${use(MeContext).lists.has(TRAIL) ? '#trail' : ''}`, readRule)
  switch (loaded.state) {
    case 'loading':
      return <Loading />
    case 'failed':
      return <ProblemScreen problem={loaded.problem} again={loaded.again} />
    case 'ready':
      return (
        <WholeRule read={loaded.data} holder={holderAt(plural)} title={title}>
          {children}
        </WholeRule>
      )
  }
}

const holderAt = (plural: string): Holder => holderOf(plural.startsWith('flow') ? 'flow' : 'decision') as Holder

const isOlder = (a: Doc, b: Doc): boolean => textOf(a, 'created_at') < textOf(b, 'created_at')

/** What can be done with a version: put it in force, or ask others to approve that, or neither, with the reason. */
function Activation({ version, of, holder, name, again, current }: { current?: (() => Promise<boolean>) | undefined; version: Doc; of: RuleRead; holder: Holder; name: string; again: () => void }) {
  const runner = runnerOf(useHypermedia())
  const { active } = of
  const rule = useKnown(of.rule)
  const { own, closed, shut } = use(FactsContext)
  const id = textOf(version, 'id')
  const isComing = useIsComing()
  if (rule === undefined) return null
  if (textOf(rule, 'active_version_id') === id) {
    const list = own.find(({ resource }) => resource === ruled(rule))
    return (
      <p className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
        {t('rule.is-in-force')}
        {list !== undefined && (
          <Button asChild variant="outline" size="sm">
            <Link to={list.path}>{t('closed.open', { title: list.label })}</Link>
          </Button>
        )}
      </p>
    )
  }
  // the first rule of a resource opens it, and so does one in the place of a rule that let this person do nothing: the menu, and what the app says of its list, come with the page
  const isFirst = [...closed, ...shut].some(({ resource }) => resource === ruled(rule))
  const then = isFirst
    ? () => {
        window.location.reload()
      }
    : again
  const back = active !== undefined && isOlder(version, active.doc)
  const change = changeOfVersion({ ...of, rule }, version)
  const act = (control: Control<WriteMethod>) => ({ ...activateAction(control, { version: id, title: name, back, flow: holder.resource === 'flow', change, then }), current, onFailure: again })
  const control = rule._controls?.[ACTIVATE]
  const waits = rule._approvable?.find((one) => one.name === ACTIVATE)
  const target = { doc: rule, fields: rule._fields ?? [], called: name }
  if (control !== undefined && isWrite(control)) {
    return (
      <div>
        <Button
          aria-disabled={isComing}
          className={COMING}
          onClick={(event) => {
            if (event.detail < 2 && !isComing) runner.press(target, act(control), event.currentTarget)
          }}
        >
          {t('action.asks', { action: t(back ? 'rule.go-back' : 'rule.activate') })}
        </Button>
      </div>
    )
  }
  if (waits !== undefined) return <WaitsFor all={[{ target, waits, body: { active_version_id: id }, act }]} />
  return <p className="text-sm text-muted-foreground">{t('rule.may-not')}</p>
}

/** What the version would change, under how much that is. */
function Changes(change: RuleChange) {
  const of = useDifference(change)
  useComing(of === undefined || of.shown.state === 'pending')
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{headingOf(of)}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-5">{of === undefined ? <Loading /> : <DifferenceOf of={of} />}</CardContent>
    </Card>
  )
}

interface VersionProps {
  readonly version: Doc
  readonly of: RuleRead | undefined
  readonly holder: Holder
  readonly title: string
  readonly again: () => void
}

/** A version, whose button takes no press until all that is said before it has come. */
const WholeVersion = (props: VersionProps) => (
  <Arriving>
    <VersionPage {...props} />
  </Arriving>
)

function VersionPage({ version: first, of, holder, title, again }: VersionProps) {
  const hm = useHypermedia()
  const version = useKnown(first)
  const phone = useIsMobile()
  const ids = useMemo(() => makersOf([first]), [first])
  const facts = use(FactsContext)
  if (version === undefined) return <Gone plural={holder.list.slice(1)} title={title} />
  const id = textOf(version, 'id')
  const name = titleOfVersion(of === undefined ? t(`${holder.resource === 'flow' ? 'flow' : 'rule'}.one`) : titleOfRule(of.rule, facts), of?.versions?.find((one) => one.id === id))
  const reason = reasonOf(version)
  const resource = of === undefined ? undefined : ruled(of.rule)
  const active = of?.active
  const change = of === undefined ? undefined : changeOfVersion(of, version)
  const readyMade = readyMadeOf(holder.resource === 'flow' ? undefined : resource, version)
  const said = isTold(version, holder.holds) && (change !== 'unsure' || resource !== undefined)
  const target = { doc: version, fields: version._fields ?? [], called: name }
  /** It is known which version is in force, and it is not this one. */
  const isOut = of !== undefined && isTold(of.rule, 'active_version_id') && active?.id !== id
  const activate = (current?: () => Promise<boolean>) => of !== undefined && <Activation version={version} of={of} holder={holder} name={name} again={again} current={current} />
  const before = member(version, '_replacement')
  /** It takes the place of another rule: whom that touches and the button stand after the difference, before the whole of it, which is long. */
  const isJudged = holder.resource === 'decision' && typeof change === 'object' && active !== undefined && active.id !== id
  /** The whole of it stands behind the button where it is judged by its difference, and else before it. */
  const Whole = isJudged ? Behind : Fragment
  const current = async () => {
    const reloaded = await hm.get(`${holder.versions}/${id}`)
    return reloaded.ok && JSON.stringify(member(reloaded.data, '_replacement')) === JSON.stringify(before)
  }
  return (
    <Actors ids={ids}>
      <Page
        name={name}
        about={
          <>
            {of !== undefined && <Named rule={of.rule} />}
            <p>
              {t('rule.written-by')} <Written version={version} />
            </p>
            {readyMade !== undefined && <p>{t('choice.ready-made', { name: readyMade })}</p>}
            {reason !== '' && (
              <p>
                <bdi>{`“${reason}”`}</bdi>
              </p>
            )}
          </>
        }
        buttons={
          <>
            {isOut && typeof change === 'object' && holder.resource === 'decision' && of.mayWrite === true && (
              <Button asChild variant="outline">
                <Link to={editOfRule(textOf(of.rule, 'id'), id)}>
                  <Pencil aria-hidden="true" />
                  {t('edit.from-this')}
                </Link>
              </Button>
            )}
            {holder.resource === 'decision' && of !== undefined && isTold(version, 'table') && mayTry(of.rule) && <TryIt to={trialOfRule(textOf(of.rule, 'id'), { from: id })} />}
            {!phone && <RecordActions target={target} bar={false} />}
          </>
        }
        foot={phone && <RecordActions target={target} bar />}
      >
        {isOut && (
          <Badge variant="outline" className="self-start">
            {t('rule.not-in-force')}
          </Badge>
        )}
        {isOut && said && resource !== undefined && <PeopleLetIn table={member(version, 'table')} resource={resource} />}
        {isOut && resource !== undefined && <PartsApart resource={resource} />}
        {of !== undefined && holder.resource === 'decision' && <StillWaiting rule={textOf(of.rule, 'id')} />}
        {said && resource !== undefined && <OwnersAlone table={member(version, 'table')} resource={resource} />}

        {typeof change === 'string' && <p className="text-sm">{t(`rule.${change}`)}</p>}
        {typeof change === 'object' && active !== undefined && active.id !== id && <Changes {...change} />}
        {isJudged && (
          <>
            <Replacement version={version} resource={resource} />
            <Warnings version={version} only="idle" />
            {activate(before === undefined ? undefined : current)}
          </>
        )}
        <Whole>
          <Warnings version={version} {...(isJudged ? { only: 'rest' } : {})} />
          {said && (
            <>
              <h2 className="mt-2 text-lg font-semibold">{t('rule.whole')}</h2>
              {of !== undefined && resource === undefined && <Results read={of} version={version} />}
              <Held holder={holder} version={version} resource={resource} />
            </>
          )}
        </Whole>
        {holder.resource === 'flow' ? <FlowReview version={version} active={active === undefined || of === undefined ? undefined : { id: active.id, title: titleOfVersion(titleOfRule(of.rule, facts), active) }} again={again} activate={activate} /> : !isJudged && (
          <>
            <Replacement version={version} resource={resource} />
            {activate(before === undefined ? undefined : current)}
          </>
        )}
      </Page>
    </Actors>
  )
}

/** One version of a rule or of a flow: what it would change, and putting it in force. */
export function RuleVersionView(props: ViewProps) {
  return <TableReview key={props.id}><ReadVersion {...props} /></TableReview>
}

function ReadVersion({ plural, id, title }: ViewProps) {
  const loaded = useLoad(`/${plural}/${id}`, readVersion)
  switch (loaded.state) {
    case 'loading':
      return <Loading />
    case 'failed':
      return <ProblemScreen problem={loaded.problem} again={loaded.again} />
    case 'ready':
      return <WholeVersion version={loaded.data.version} of={loaded.data.of} holder={holderAt(plural)} title={title} again={loaded.again} />
  }
}
