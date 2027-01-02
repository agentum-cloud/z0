// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The page on which a person chooses who may use a resource: one of the ready-made rules (logic/templates.ts), whom it means, and what holds of each step. It puts
// nothing in force. It saves a version of a whole rule, as an AI or a program does, and leads to the page of that version, which has the table of what was saved.
import { FileQuestion } from 'lucide-react'
import { type ReactNode, use, useId, useMemo, useRef, useState } from 'react'
import { CopyButton } from '../components/copy-button'
import { Fault } from '../components/fault'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { PartsApart, decidedText, openText } from '../components/parts-apart'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { Alert, AlertDescription } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Field, FieldContent, FieldDescription, FieldLabel, FieldLegend, FieldSet, FieldTitle } from '../components/ui/field'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { RadioGroup, RadioGroupItem } from '../components/ui/radio-group'
import { Skeleton } from '../components/ui/skeleton'
import { Textarea } from '../components/ui/textarea'
import { listText, t } from '../i18n'
import { MeContext } from '../logic/actors'
import { manyOf, useCatalogue, useResources } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { FactsContext, type Own, allOf, manyIn, oneOf } from '../logic/facts'
import { fieldLabel, isEnum, member, spaced, textOf, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { handlersOf, writersOf } from '../logic/people'
import { mayBeEmpty } from '../logic/questions'
import { waitingOf } from '../logic/rule'
import { type ChoiceRead, RULE_VERSIONS, TRAIL, readChoice, readInForce } from '../logic/rule-read'
import { type Sent, type Trouble, runnerOf } from '../logic/run'
import { type Answer, type Choice, type People, type Step, TEMPLATES, type Template, type Whole, type View, answersTo, mayBeOthers, staysOpen, useTemplates } from '../logic/templates'
import { PrefixContext, navigate, toHref, useLocation } from '../router'
import type { FieldDoc } from '../sdk'
import { New } from './record-form'
import { Loading, Page } from './rule'

/** A new rule: that of the resource the address names, which is chosen; with none, the form of a table of values. */
export function RuleChoice(of: { plural: string; title: string; one: string }) {
  const resource = new URLSearchParams(useLocation().split('?')[1]).get('resource') ?? ''
  return resource === '' ? <New {...of} /> : <Choosing key={resource} resource={resource} />
}

function Choosing({ resource }: { resource: string }) {
  const { lists } = use(MeContext)
  const loaded = useLoad(`/decisions?${new URLSearchParams({ resource, limit: '1' }).toString()}${lists.has(TRAIL) ? '#trail' : ''}`, readChoice)
  const templates = useTemplates(resource)
  const catalogue = useCatalogue()
  if (loaded.state === 'failed') return <ProblemScreen problem={loaded.problem} again={loaded.again} />
  if (templates.state === 'failed') {
    return (
      <Notice icon={FileQuestion} title={t('page.missing')}>
        {t('page.missing-hint')}
      </Notice>
    )
  }
  if (loaded.state === 'loading' || templates.state === 'loading' || catalogue === undefined) return <Loading />
  return <Choose resource={resource} many={manyIn(use(FactsContext), resource, manyOf(catalogue, resource))} page={templates.data} read={loaded.data} />
}

/** One of several, as large as what it says, so that a finger meets it anywhere. */
export function Option({ value, title, children }: { value: string; title: string; children?: ReactNode }) {
  const id = useId()
  return (
    <FieldLabel htmlFor={id} className="has-focus-visible:ring-[3px] has-focus-visible:ring-ring/50">
      <Field orientation="horizontal">
        {/* (the name is the title alone, and what it means is read after it) */}
        <RadioGroupItem id={id} value={value} aria-labelledby={`${id}-name`} aria-describedby={children === undefined ? undefined : `${id}-about`} className="relative after:absolute after:-inset-1.5" />
        <FieldContent>
          <FieldTitle id={`${id}-name`} className="wrap-anywhere">
            {title}
          </FieldTitle>
          {children !== undefined && (
            <FieldDescription id={`${id}-about`} className="text-left wrap-anywhere">
              {children}
            </FieldDescription>
          )}
        </FieldContent>
      </Field>
    </FieldLabel>
  )
}

/** A question with a few answers, of which one is there from the first, or none. */
export function Asked({ question, value, titled = false, onPick, children }: { question: string; value: string; /** The question stands over it already. */ titled?: boolean; onPick: (value: string) => void; children: ReactNode }) {
  const id = useId()
  return (
    <FieldSet>
      <FieldLegend id={id} variant="label" className={titled ? 'sr-only' : undefined}>
        {question}
      </FieldLegend>
      <RadioGroup aria-labelledby={id} value={value} onValueChange={onPick}>
        {children}
      </RadioGroup>
    </FieldSet>
  )
}

/** Who is meant: everybody of a kind, or the people in a list. `people` is undefined while no list is chosen. */
interface Who {
  readonly by: 'all' | 'list'
  readonly people?: People | undefined
}
const ALL: Who = { by: 'all' }

function WhoIs({ of, resource, who, onPick }: { of: 'everybody' | 'owner'; resource: View; who: Who; onPick: (who: Who) => void }) {
  return (
    <div className="flex flex-col gap-3">
      <Asked question={t(`choice.${of}`)} value={who.by} onPick={(by) => { onPick({ by: by === 'list' ? 'list' : 'all' }) }}>
        <Option value="all" title={t(`choice.${of}-all`)} />
        <Option value="list" title={t(`choice.${of}-list`)} />
      </Asked>
      {who.by === 'list' && <ListOfPeople resource={resource} picked={who.people} onPick={(people) => { onPick({ by: 'list', people }) }} />}
    </div>
  )
}

/** A list that names a user in each record: the fields that do, those that hold one of a few words, and who may write it by the rule in force. */
interface Listed extends Own {
  readonly edges: readonly FieldDoc[]
  readonly kinds: readonly FieldDoc[]
  readonly writers: ReturnType<typeof writersOf>
}

/**
 * The lists of the app that may stand for people. One is offered only where its rule in force says plainly that nobody but an owner may write it: whoever may add
 * a record, or change one, lets in whom they like, and themselves first. Of the others it is said why they are not.
 */
function useLists(resource: View) {
  const facts = use(FactsContext)
  const others = useMemo(() => allOf(facts).filter((one) => one.signIn !== true && resource.people?.lists.some((list) => list.resource === one.resource)), [facts, resource])
  const pages = useResources(useMemo(() => others.map((one) => one.resource), [others]))
  const rules = useLoad('/decisions#in-force', readInForce)
  return useMemo(() => {
    if (rules.state === 'failed') return rules.problem
    if (rules.state === 'loading' || pages === undefined) return undefined
    return others.flatMap((one): Listed[] => {
      const page = pages.get(one.resource)
      const made = [...(page?.operations.values() ?? [])].find(({ name }) => name === 'create')?.fields ?? []
      const lists = resource.people?.lists.filter((list) => list.resource === one.resource) ?? []
      const edges = made.filter((field) => lists.some((list) => list.edge === field.name))
      if (page === undefined || edges.length === 0) return []
      return [{ ...one, edges, kinds: made.filter((field) => isEnum(field) && field.writeOnly !== true && lists.every((list) => list.only.some((kind) => kind.field === field.name))), writers: rules.data.has(one.resource) ? writersOf(page.ruled, member(rules.data.get(one.resource) ?? {}, 'table')) : 'closed' }]
    })
  }, [others, pages, resource, rules])
}

/** One of the lists of the app that may stand for people: `picked` is the one that is chosen. What is picked comes with the fields of it that may be empty. */
export function ListOfPeople({ resource, picked, onPick }: { resource: View; picked: People | undefined; onPick: (people: People | undefined, empty: readonly string[]) => void }) {
  const lists = useLists(resource)
  const [list, only] = [useId(), useId()]
  const at = picked === undefined ? '' : `${picked.resource} ${picked.edge}`
  const kind = picked?.only === undefined ? '' : `${picked.only.field} ${picked.only.value}`
  if (lists === undefined) return <Skeleton className="h-9 w-full" />
  if ('code' in lists) return <ProblemPanel problem={lists} />
  const offered = lists.filter(({ writers }) => writers === 'owners').flatMap((one) => one.edges.map((edge) => ({ ...one, edge, key: `${one.resource} ${edge.name}` })))
  const chosen = offered.find(({ key }) => key === at)
  const kinds = (chosen?.kinds ?? []).flatMap((field) => (Array.isArray(field.options) ? field.options : []).map((value) => ({ field, value: String(value), key: `${field.name} ${String(value)}` })))
  const pick = (key: string, word: string) => {
    const one = offered.find((other) => other.key === key)
    const narrowed = kinds.find((other) => other.key === word)
    onPick(one === undefined ? undefined : { resource: one.resource, edge: one.edge.name, ...(narrowed === undefined ? {} : { only: { field: narrowed.field.name, value: narrowed.value } }) }, [one?.edge, narrowed?.field].flatMap((field) => (field !== undefined && mayBeEmpty(field) ? [field.name] : [])))
  }
  return (
    <div className="flex flex-col gap-4 border-l-3 pl-4">
      {offered.length === 0 ? (
        <p className="text-sm">{t('choice.no-list')}</p>
      ) : (
        <>
          <Field>
            <FieldLabel htmlFor={list}>{t('choice.list')}</FieldLabel>
            <NativeSelect id={list} value={at} onChange={(event) => { pick(event.target.value, '') }}>
              <NativeSelectOption value="">{t('choice.list-none')}</NativeSelectOption>
              {offered.map(({ key, label, edge, edges }) => (
                <NativeSelectOption key={key} value={key}>
                  {edges.length === 1 ? label : t('choice.list-of', { list: label, field: fieldLabel(edge) })}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
          {kinds.length > 0 && (
            <Field>
              <FieldLabel htmlFor={only}>{t('choice.only')}</FieldLabel>
              <NativeSelect id={only} value={kind} onChange={(event) => { pick(at, event.target.value) }}>
                <NativeSelectOption value="">{t('choice.only-all')}</NativeSelectOption>
                {kinds.map(({ key, field, value }) => (
                  <NativeSelectOption key={key} value={key}>
                    {t('choice.only-one', { field: fieldLabel(field), value: words(value) })}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </Field>
          )}
          <p className="text-sm">{t('choice.trap')}</p>
        </>
      )}
      {lists
        .filter(({ writers }) => writers !== 'owners')
        .map(({ resource: name, label, writers }) => (
          <p key={name} className="text-sm wrap-anywhere text-muted-foreground">
            <bdi>{t(`choice.list-${writers}`, { list: label })}</bdi>
          </p>
        ))}
    </div>
  )
}

/** What is asked of one step: who may take it, where there is a choice, and whether the record may be changed after it. */
function StepAsked({ step, page, template, answer, onAnswer }: { step: Step; page: View; template: Template; answer: Answer; onAnswer: (answer: Answer) => void }) {
  const called = spaced(step.name)
  return (
    <>
      {mayBeOthers(step, template) ? (
        <Asked question={t('choice.step', { step: called })} value={answer.byOthers === true ? 'other' : 'owner'} onPick={(by) => { onAnswer({ ...answer, byOthers: by === 'other' }) }}>
          <Option value="owner" title={t('choice.step-owner')} />
          <Option value="other" title={t('choice.step-other')}>
            {t('choice.step-other-what')}
          </Option>
        </Asked>
      ) : (
        <p className="text-sm">{t('choice.step-only', { step: called })}</p>
      )}
      {step.changes_after !== undefined && (
        <Asked question={t('choice.stays', { state: spaced(step.state ?? '').toLocaleLowerCase() })} value={answer.open === true ? 'yes' : 'no'} onPick={(open) => { onAnswer({ ...answer, open: open === 'yes' }) }}>
          <Option value="no" title={t('choice.stays-no')}>
            {openText(staysOpen(page, step.changes_after))}
          </Option>
          <Option value="yes" title={t('choice.stays-yes')}>
            {answer.byOthers === true ? t('choice.stays-yes-what', { state: spaced(step.state ?? '').toLocaleLowerCase() }) : undefined}
          </Option>
        </Asked>
      )}
    </>
  )
}

/** What is asked of a part, of its whole: whether it may be changed once that is decided. */
function PartAsked({ whole, stays, isOpen, onAnswer }: { whole: Whole; stays: string | undefined; isOpen: boolean; onAnswer: (isOpen: boolean) => void }) {
  return (
    <Asked question={t('choice.part', { whole: oneOf(use(FactsContext), whole.whole), state: decidedText(whole) })} value={isOpen ? 'yes' : 'no'} onPick={(value) => { onAnswer(value === 'yes') }}>
      <Option value="no" title={t('choice.stays-no')}>
        {stays}
      </Option>
      <Option value="yes" title={t('choice.stays-yes')} />
    </Asked>
  )
}

/** What a person gives to their AI, to be copied: the place, the way, and that it stops before the rule counts. */
function ForAnAI({ resource, many, safe }: { resource: string; many: string; safe: boolean }) {
  const { name, docs } = use(FactsContext)
  const text = t('choice.ai-text', { app: name, address: window.location.origin, resource, many, how: `${docs}policy.md`, way: `${docs}mcp.md#an-ai-that-operates-an-application` })
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t('choice.ai-title')}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col items-start gap-4 text-sm">
        <p>{t('choice.ai-what')}</p>
        <p className="w-full rounded-md border bg-muted/50 p-3 whitespace-pre-line wrap-anywhere">
          <bdi>{text}</bdi>
        </p>
        <CopyButton text={text} of={t('choice.ai-copy')} />
        {safe && <p className="text-muted-foreground">{t('choice.ai-until')}</p>}
      </CardContent>
    </Card>
  )
}

/** What a new rule is called and what it is for, in the words of whoever makes it: the page writes neither. */
interface Said {
  readonly title: string
  readonly description: string
}
function WhatItIsCalled({ fields, said, onSay }: { fields: readonly FieldDoc[]; said: Said; onSay: (said: Said) => void }) {
  const id = useId()
  return (['title', 'description'] as const).map((name) => {
    const field = fields.find((one) => one.name === name)
    const Box = name === 'title' ? Input : Textarea
    return field === undefined ? null : (
      <Field key={name}>
        <FieldLabel htmlFor={`${id}-${name}`}>{t(name === 'title' ? 'choice.name' : 'choice.description')}</FieldLabel>
        <Box id={`${id}-${name}`} value={said[name]} maxLength={field.maxLength} autoComplete="off" onChange={(event: { currentTarget: { value: string } }) => { onSay({ ...said, [name]: event.currentTarget.value }) }} />
      </Field>
    )
  })
}

const isTemplate = (value: string | undefined): value is Template => TEMPLATES.some((one) => one === value)

function Choose({ resource, many, page, read }: { resource: string; many: string; page: View; read: ChoiceRead }) {
  const facts = use(FactsContext)
  const { unknown } = facts
  const mine = allOf(facts).find((one) => one.resource === resource)
  const [step] = page.steps
  // where nobody is known to be a person, a line that asks for one lets nobody in: what is left is the rule that has none
  const loose = page.steps.find((one) => one.name === page.left_out?.step)
  const offered = mine === undefined ? [] : page.templates.map(({ name }) => name).filter(isTemplate).filter((name) => !unknown || (step === undefined && name === 'owners'))
  const mayWrite = read.makeVersion !== undefined && (read.rule !== undefined || read.makeRule !== undefined)
  const [picked, setPicked] = useState<string | undefined>(offered.length === 0 ? 'ai' : undefined)
  const [everybody, setEverybody] = useState(ALL)
  const [owner, setOwner] = useState(ALL)
  const [answers, setAnswers] = useState<Readonly<Record<string, Answer>>>({})
  const [openParts, setOpenParts] = useState<readonly string[]>([])
  const [fault, setFault] = useState<string>()
  const [said, setSaid] = useState<Said>({ title: '', description: '' })
  const { busy, trouble, save } = useSave(page, mine, read, said)
  const { rule } = read
  const waits = rule !== undefined && waitingOf(rule.rule, (rule.versions ?? []).map(({ doc }) => doc), rule.left ?? new Set()).length > 0
  const handlers = handlersOf(rule?.active === undefined ? undefined : member(rule.active.doc, 'table'))
  const group = useId()

  const next = () => {
    if (!isTemplate(picked) || !offered.includes(picked)) {
      setFault(t('choice.none'))
      return
    }
    if ([...(picked === 'owners' ? [] : [everybody]), owner].some(({ by, people }) => by === 'list' && people === undefined)) {
      setFault(t('choice.none-list'))
      return
    }
    setFault(undefined)
    void save({ template: picked, ...(everybody.people === undefined || picked === 'owners' ? {} : { everybody: everybody.people }), ...(owner.people === undefined ? {} : { owners: owner.people }), answers, openParts })
  }
  const change = <T,>(set: (value: T) => void) => (value: T) => {
    setFault(undefined)
    set(value)
  }
  return (
    <Page name={t('choice.title', { many })} about={<p>{t('choice.first')}</p>}>
      <div className="flex w-full max-w-2xl flex-col gap-6">
        {waits && (
          <Alert role="note">
            <AlertDescription className="text-foreground">
              <p>
                {t('choice.waits')}{' '}
                <Link to={`/decisions/${textOf(rule.rule, 'id')}`} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
                  {t('choice.waits-see')}
                </Link>
              </p>
            </AlertDescription>
          </Alert>
        )}
        {rule?.active !== undefined && <p className="text-sm">{t('choice.instead')}</p>}
        {handlers.length > 0 && <p className="text-sm">{t('choice.handler', { names: listText(handlers.map((name) => `“${name}”`)) })}</p>}
        {!mayWrite && <p className="text-sm">{t('choice.may-not')}</p>}
        {page.templates.length === 0 && page.left_out?.why !== undefined
          ? <p className="text-sm">{page.left_out.why}</p>
          : mine === undefined && <p className="text-sm">{t('choice.not-own')}</p>}
        {mine !== undefined && unknown && <p className="text-sm">{step === undefined ? t('choice.unknown') : t('choice.unknown-steps', { step: spaced(step.name) })}</p>}
        {mine !== undefined && !unknown && loose !== undefined && <p className="text-sm">{t('choice.loose', { step: spaced(loose.name) })}</p>}
        {offered.length > 0 && (
          <RadioGroup id={group} aria-label={t('choice.title', { many })} aria-describedby={fault === undefined ? undefined : `${group}-fault`} value={picked ?? ''} onValueChange={change(setPicked)}>
            {offered.map((name) => (
              <Option key={name} value={name} title={t(`choice.name-${name}`)}>
                {t(`choice.what-${name}`)}
              </Option>
            ))}
            <Option value="ai" title={t('choice.name-ai')}>
              {t('choice.what-ai')}
            </Option>
          </RadioGroup>
        )}
        {picked === 'ai' && <ForAnAI resource={resource} many={many} safe={offered.length > 0} />}
        {isTemplate(picked) && (
          <>
            {picked !== 'owners' && <WhoIs of="everybody" resource={page} who={everybody} onPick={change(setEverybody)} />}
            <WhoIs of="owner" resource={page} who={owner} onPick={change(setOwner)} />
            {page.steps.map((one) => (
              <StepAsked key={one.name} step={one} page={page} template={picked} answer={answers[one.name] ?? {}} onAnswer={(answer) => { setAnswers({ ...answers, [one.name]: answer }) }} />
            ))}
            {page.parts.filter((whole) => whole.changes_after !== undefined).map((whole) => (
              <PartAsked key={whole.edge} whole={whole} stays={openText(staysOpen(page, whole.changes_after))} isOpen={openParts.includes(whole.edge)} onAnswer={(isOpen) => { setOpenParts(isOpen ? [...openParts, whole.edge] : openParts.filter((edge) => edge !== whole.edge)) }} />
            ))}
            {page.parts.filter(({ within = [] }) => within.length > 0).map(({ edge, whole, within = [] }) => (
              <p key={edge} className="text-sm">
                {t('choice.part-within', { whole: oneOf(facts, whole), outer: listText(within.map((one) => oneOf(facts, one))) })}
              </p>
            ))}
            <PartsApart resource={resource} />
            {rule === undefined && <WhatItIsCalled fields={read.fields} said={said} onSay={change(setSaid)} />}
            {step !== undefined && loose === undefined && <p className="text-sm text-muted-foreground">{t('choice.no-ai')}</p>}
            {loose !== undefined && <p className="text-sm">{t('choice.ai-by-hand', { step: spaced(loose.name) })}</p>}
          </>
        )}
        {trouble !== undefined && <ProblemPanel problem={trouble.problem} doubt={trouble.kind === 'unknown'} />}
        {fault !== undefined && <Fault id={`${group}-fault`}>{fault}</Fault>}
        {mayWrite && offered.length > 0 && picked !== 'ai' && (
          <div>
            <Button onClick={next} aria-disabled={busy}>
              {t('choice.next')}
            </Button>
          </div>
        )}
      </div>
    </Page>
  )
}

/** Saves what was chosen as a version of the rule, which it makes first where there is none, and leads to its page. A rule that was made is not made again by a second press. */
function useSave(page: View, mine: Own | undefined, { rule, makeRule, makeVersion }: ChoiceRead, said: Said) {
  const runner = runnerOf(useHypermedia())
  const prefix = use(PrefixContext)
  const { resource } = page
  const [busy, setBusy] = useState(false)
  const [trouble, setTrouble] = useState<Trouble>()
  const [ofRule, ofVersion, id] = [useRef<Sent>(undefined), useRef<Sent>(undefined), useRef(rule === undefined ? '' : textOf(rule.rule, 'id'))]
  const save = async (choice: Choice): Promise<void> => {
    if (busy || makeVersion === undefined) return
    setBusy(true)
    setTrouble(undefined)
    if (id.current === '' && makeRule !== undefined) {
      const made = await runner.write({ control: makeRule, body: { name: `who-may-use-${(mine?.path.slice(1) ?? resource).replaceAll('_', '-')}`, resource, ...(said.title.trim() === '' ? {} : { title: said.title.trim() }), ...(said.description.trim() === '' ? {} : { description: said.description.trim() }) }, sent: ofRule, confirmed: false })
      if (made.done) id.current = textOf(made.now ?? {}, 'id')
      else setTrouble(made.trouble)
    }
    if (id.current !== '') {
      const body = { decision_id: id.current, table: answersTo(page, choice) }
      const saved = await runner.write({ control: makeVersion, body, sent: ofVersion, confirmed: false })
      const href = saved.done ? toHref(prefix, `${RULE_VERSIONS}/${textOf(saved.now ?? {}, 'id')}`) : undefined
      if (href !== undefined) navigate(href)
      else if (!saved.done) setTrouble(saved.trouble)
    }
    setBusy(false)
  }
  return { busy, trouble, save }
}
