// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A rule tried as somebody else, before it is in force: on the left who asks for what on which record, on the right what the rule in force says of it and what the changed
// one would. The service computes both and writes nothing. What a rule reads is not known here: the service names it, and the page asks for it then.
import { ArrowLeft, Ban, Check, CircleHelp, Lock, Users } from 'lucide-react'
import { type ReactNode, use, useEffect, useEffectEvent, useId, useMemo, useState } from 'react'
import { Actors, Id, useNamed } from '../components/actor'
import { Choices } from '../components/choices'
import { Fault } from '../components/fault'
import { DurationInput } from '../components/form-field'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { RefPicker } from '../components/ref-picker'
import { Line, rowId, useTerms } from '../components/rule'
import { useActorLists } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { Textarea } from '../components/ui/textarea'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { MeContext, who } from '../logic/actors'
import { useCatalogue, useResource } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { PersonContext, keepTrial, ruleDraftOf, trialOf } from '../logic/drafts'
import { FactsContext, oneOf, titleOfRule } from '../logic/facts'
import { UUID, fieldLabel, isTold, member, spaced, textOf, words } from '../logic/fields'
import type { Slot } from '../logic/form'
import { useLoad } from '../logic/load'
import { nameOfRecord } from '../logic/names'
import { literalAt, sameTable } from '../logic/rule-edit'
import { type EditRead, RULES, RULE_VERSIONS, editOfRule, readEdit } from '../logic/rule-read'
import { HOWS, MAKERS, NO_ASKS, QUESTIONS, type Asks, type Said, type Table, type Tried, actionsIn, beginningOf, findsNone, givenIn, isWhole, questionsIn, saidIn, sendsOf, slotFor, tryOut, wrongIn } from '../logic/trial'
import { type Terms, actionWords, conditionWords, isObject, plain, rowsIn } from '../logic/words'
import { useLocation } from '../router'
import { type Control, type Doc, type FieldDoc, type Hypermedia, type PermissionAnswer, type Problem, type ValueAnswer, type WriteMethod, canonicalJson, isWrite, parseJson } from '../sdk'
import { Loading, Page, titleOfVersion } from './rule'

export function TrialView({ id }: { id: string }) {
  const query = new URLSearchParams(useLocation().split('?')[1])
  const from = query.get('from') ?? ''
  const loaded = useLoad(`${RULES}/${id}#${from}`, readEdit)
  if (loaded.state === 'loading') return <Loading />
  if (loaded.state === 'failed') return <ProblemScreen problem={loaded.problem} again={loaded.again} />
  return <Trying read={loaded.data} from={from} isDraft={query.get('draft') !== null} record={query.get('record') ?? ''} />
}

/** One table that is asked, and where its lines stand. */
interface Side {
  readonly key: 'now' | 'mine'
  readonly title: string
  readonly table: unknown
  readonly asked: Table
  readonly page: string
}

function sidesOf({ read, from: docs }: EditRead, from: string, draft: unknown, nameOf: (doc: Doc) => string): readonly Side[] {
  const rule = textOf(read.rule, 'id')
  const active = read.active !== undefined && isTold(read.active.doc, 'table') ? read.active.doc : undefined
  const now: readonly Side[] = active === undefined ? [] : [{ key: 'now', title: t('rule.in-force'), table: member(active, 'table'), asked: {}, page: `${RULES}/${rule}` }]
  if (isObject(draft)) return active !== undefined && sameTable(draft, member(active, 'table')) ? now : [...now, { key: 'mine', title: t('try.change'), table: draft, asked: { table: draft }, page: editOfRule(rule, from === '' ? undefined : from) }]
  const version = from === '' || from === read.active?.id ? undefined : docs.get(from)
  return version === undefined ? now : [...now, { key: 'mine', title: nameOf(version), table: member(version, 'table'), asked: { version_id: from }, page: `${RULE_VERSIONS}/${from}` }]
}

function draftIn(text: string | undefined): unknown {
  try {
    return text === undefined ? undefined : parseJson(text)
  } catch {
    return undefined
  }
}

function Trying({ read: all, from, isDraft, record }: { read: EditRead; from: string; isDraft: boolean; record: string }) {
  const { read } = all
  const person = use(PersonContext)
  const facts = use(FactsContext)
  const rule = textOf(read.rule, 'id')
  const resource = textOf(read.rule, 'resource')
  const name = titleOfRule(read.rule, facts)
  const [draft] = useState(() => (isDraft ? draftIn(ruleDraftOf(person, rule)?.table) : undefined))
  const sides = useMemo(() => sidesOf(all, from, draft, (doc) => titleOfVersion(name, read.versions?.find(({ id }) => id === textOf(doc, 'id')))), [all, from, draft, name, read.versions])
  const control = read.rule._controls?.['evaluate']
  const hash = window.location.hash
  const back = `${isDraft ? editOfRule(rule, from === '' ? undefined : from) : from === '' ? `${RULES}/${rule}` : `${RULE_VERSIONS}/${from}`}${hash}`
  const button = (
    <Button asChild variant="outline">
      <Link to={back}>
        <ArrowLeft aria-hidden="true" />
        {t('try.back')}
      </Link>
    </Button>
  )
  if (control === undefined || !isWrite(control) || sides.length === 0) {
    return (
      <Notice icon={Lock} title={t('try.not', { name })} action={button}>
        {t(control === undefined ? 'try.may-not' : 'try.none')}
      </Notice>
    )
  }
  return (
    <Page name={t('try.title', { name })} about={<p>{t('try.about')}</p>} buttons={button}>
      <Whole rule={rule} resource={resource === '' ? undefined : resource} control={control} sides={sides} record={record} />
    </Page>
  )
}

interface WholeProps {
  rule: string
  /** Undefined for a table of values. */
  resource: string | undefined
  control: Control<WriteMethod>
  sides: readonly Side[]
  /** The record that the address names. */
  record: string
}

function Whole({ rule, resource, control, sides, record }: WholeProps) {
  const person = use(PersonContext)
  const me = use(MeContext).id
  const page = useResource(resource)
  const catalogue = useCatalogue()
  const [said, setSaid] = useState<Said>(() => {
    const kept = saidIn(trialOf(person, rule) ?? '') ?? beginningOf(me)
    return record === '' || record === kept.record ? kept : { ...kept, made: false, record }
  })
  useEffect(() => {
    keepTrial(person, rule, JSON.stringify(said))
  }, [person, rule, said])
  const say = (next: Partial<Said>) => {
    setSaid((one) => ({ ...one, ...next }))
  }
  if (resource !== undefined && (page === undefined || catalogue === undefined)) return <Loading />
  const known = page === undefined || page === 'failed' ? undefined : page
  const actions = known === undefined ? [] : actionsIn(known)
  const now: Said = resource === undefined ? said : { ...said, action: actions.includes(said.action) ? said.action : (actions[0] ?? 'get'), ...(findsNone(said.action) ? { made: true } : {}) }
  const slots = known === undefined ? [] : sendsOf(known, now.action)
  const path = resource === undefined || catalogue === undefined || catalogue === 'failed' ? undefined : catalogue.resources.get(resource)?.path
  return (
    <Actors ids={[who(now.who), who(me)]}>
      <Columns said={now} say={say} me={me} control={control} sides={sides} resource={resource} slots={slots} fields={known?.fields ?? NO_FIELDS} actions={actions} path={path} />
    </Actors>
  )
}
const NO_FIELDS: readonly FieldDoc[] = []

type Asked = Pick<WholeProps, 'control' | 'sides' | 'resource'> & { said: Said; me: string; slots: readonly Slot[]; fields: readonly FieldDoc[] }
type Answers = ReadonlyMap<Side['key'], Tried>

/** How long nothing has to be typed before the service is asked. */
const PAUSE = 350

/** What each table says of what is chosen now. An answer to what was asked before is none, however late it comes. */
function useAnswers({ said, me, control, sides, resource, slots, fields }: Asked): Answers | undefined {
  const hm = useHypermedia()
  const [done, setDone] = useState<{ readonly key: string; readonly answers: Answers }>()
  const whole = resource === undefined ? said.who.trim() !== '' : isWhole(said, slots)
  /** All of what is asked, as one text. */
  const key = canonicalJson([said, sides.map(({ asked }) => asked)])
  const askAll = useEffectEvent((signal: AbortSignal) => Promise.all(sides.map(async ({ key: side, asked, table }) => [side, await tryOut(hm, control, { table: asked, said, me, slots, fields, ...(resource === undefined ? { values: table } : {}) }, signal)] as const)))
  useEffect(() => {
    if (!whole) return undefined
    const going = new AbortController()
    const timer = setTimeout(() => {
      void askAll(going.signal).then((all) => {
        if (!going.signal.aborted) setDone({ key, answers: new Map(all) })
      })
    }, PAUSE)
    return () => {
      clearTimeout(timer)
      going.abort()
    }
  }, [whole, key])
  return done?.key === key ? done.answers : undefined
}

const EMPTY: Answers = new Map()
const allAsks = (answers: Answers): Asks => {
  const all = [...answers.values()].map(({ asks }) => asks)
  return { facts: [...new Set(all.flatMap(({ facts }) => facts))], record: [...new Set(all.flatMap(({ record }) => record))] }
}

function Columns({ actions, path, say, ...asked }: Asked & { say: (next: Partial<Said>) => void; actions: readonly string[]; path: string | undefined }) {
  const { said, sides, resource, fields } = asked
  const answers = useAnswers(asked)
  // (what was asked for stays while its answer is typed, until it is known what is asked for now)
  const [last, setLast] = useState<{ readonly answers: Answers | undefined; readonly asks: Asks }>({ answers: undefined, asks: NO_ASKS })
  if (answers !== undefined && answers !== last.answers) setLast({ answers, asks: allAsks(answers) })
  const tables = useMemo(() => sides.map(({ table }) => table), [sides])
  const terms = useTerms(resource, tables)
  return (
    <div className="@container min-w-0">
      <div className="grid min-w-0 items-start gap-4 @3xl:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
        <Card className="min-w-0">
          <CardHeader>
            <CardTitle>
              <h2>{t('try.what')}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent className="flex min-w-0 flex-col gap-5 text-sm">
            <Who said={said} say={say} />
            {resource === undefined ? <Inputs said={said} say={say} tables={tables} /> : <Request {...asked} say={say} actions={actions} path={path} asks={last.asks} />}
            <Questions said={said} say={say} asks={last.asks} />
          </CardContent>
        </Card>
        <section aria-label={t('try.answer')} aria-live="polite" className="flex min-w-0 flex-col gap-4">
          {answers === undefined && <p className="text-sm text-muted-foreground">{t(resource === undefined || isWhole(said, asked.slots) ? 'try.asking' : 'try.choose')}</p>}
          {sides.map((side) => (
            <Verdict key={side.key} side={side} of={(answers ?? EMPTY).get(side.key)} said={said} resource={resource} fields={fields} terms={terms} onMake={() => { say({ made: true }) }} />
          ))}
          {resource !== undefined && [...(answers ?? EMPTY).values()].some(({ outcome }) => outcome.state === 'said' && 'effect' in outcome.answer && outcome.answer.effect === 'allow') && <p className="text-sm text-muted-foreground">{t('try.no-more')}</p>}
        </section>
      </div>
    </div>
  )
}

// ---- The left: what is tried

function Labelled({ label, children }: { label: string; children: (id: string) => ReactNode }) {
  const id = useId()
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="font-medium wrap-anywhere">
        {label}
      </label>
      {children(id)}
    </div>
  )
}

type Saying = { said: Said; say: (next: Partial<Said>) => void }

const [MYSELF, ELSEWHERE] = ['me', 'elsewhere']

function Who({ said, say }: Saying) {
  const me = use(MeContext).id
  const names = useNamed()
  const lists = useActorLists()
  const [picked, setPicked] = useState<string>()
  if (lists === undefined) return <output className="text-muted-foreground">{t('list.loading')}</output>
  const list = picked ?? (said.who === me ? MYSELF : UUID.test(said.who) ? (lists[0]?.path ?? ELSEWHERE) : ELSEWHERE)
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <Labelled label={t('try.who')}>
        {(id) => (
          <NativeSelect
            id={id}
            value={list}
            onChange={(event) => {
              setPicked(event.target.value)
              say({ who: event.target.value === MYSELF ? me : '' })
            }}
          >
            <NativeSelectOption value={MYSELF}>{t('try.me')}</NativeSelectOption>
            {lists.map(({ path, title }) => (
              <NativeSelectOption key={path} value={path}>
                {t('try.of-list', { list: title })}
              </NativeSelectOption>
            ))}
            <NativeSelectOption value={ELSEWHERE}>{t('try.elsewhere')}</NativeSelectOption>
          </NativeSelect>
        )}
      </Labelled>
      {list === ELSEWHERE && <Labelled label={t('try.id')}>{(id) => <Input id={id} value={said.who} autoComplete="off" autoCapitalize="none" spellCheck={false} onChange={(event) => { say({ who: event.currentTarget.value }) }} />}</Labelled>}
      {list !== ELSEWHERE && list !== MYSELF && <Labelled label={t('try.name')}>{(id) => <RefPicker id={id} field={{ name: 'who', type: 'ref', label: t('try.name'), options: { href: list, value: 'id' } }} value={said.who} empty={false} onChange={(next) => { say({ who: next }) }} />}</Labelled>}
      <Choices label={said.who === '' ? t('try.how-any') : t('try.how', { name: names(who(said.who)).text })} value={said.how} onPick={(how) => { say({ how: HOWS.find((one) => one === how) ?? said.how }) }} choices={HOWS.map((value) => ({ value, label: t(`try.how-${value}`) }))} />
    </div>
  )
}

function Request({ said, say, actions, slots, fields, path, asks }: Saying & Pick<Asked, 'slots' | 'fields'> & { actions: readonly string[]; path: string | undefined; asks: Asks }) {
  const isNew = said.action === 'create'
  const made = asks.record.flatMap((name) => {
    const slot = slotFor(name, fields)
    return slot === undefined ? [] : [slot]
  })
  return (
    <>
      <Labelled label={t('try.does')}>
        {(id) => (
          <NativeSelect id={id} value={said.action} onChange={(event) => { say({ action: event.target.value, sends: {} }) }}>
            {actions.map((name) => (
              <NativeSelectOption key={name} value={name}>
                {words(plain(actionWords([name])[0] ?? [name]))}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        )}
      </Labelled>
      {!isNew && (
        <div className="flex min-w-0 flex-col gap-3">
          {!findsNone(said.action) && path !== undefined && (
            <Choices label={t('try.which')} value={said.made ? 'made' : 'there'} onPick={(next) => { say({ made: next === undefined ? said.made : next === 'made' }) }} choices={[{ value: 'there', label: t('try.there') }, { value: 'made', label: t('try.made') }]} />
          )}
          {!said.made && path !== undefined && <Stored path={path} said={said} say={say} />}
          {said.made && (
            <fieldset className="flex min-w-0 flex-col gap-3">
              <legend className="pb-2 font-medium">{t('try.as-it-is')}</legend>
              {made.length === 0 && <p className="text-muted-foreground">{t('try.reads-nothing')}</p>}
              {made.map((slot) => (
                <Value key={slot.field.name} slot={slot} held={said.is[slot.field.name]} none={said.is[slot.field.name] === ''} onNone={(none) => { say({ is: none ? { ...said.is, [slot.field.name]: '' } : without(said.is, slot.field.name) }) }} onHold={(held) => { say({ is: { ...said.is, [slot.field.name]: held } }) }} />
              ))}
              <p className="text-xs text-muted-foreground">{t('try.not-counted')}</p>
            </fieldset>
          )}
        </div>
      )}
      {slots.length > 0 && (
        <fieldset className="flex min-w-0 flex-col gap-3">
          <legend className="pb-2 font-medium">{t(isNew ? 'try.new-record' : 'try.sends')}</legend>
          <p className="text-xs text-muted-foreground">{t(said.action === 'update' ? 'try.empties' : isNew ? 'try.left-empty' : 'try.keeps')}</p>
          {slots.map((slot) => (
            <Value key={slot.field.name} slot={slot} held={said.sends[slot.field.name]} onHold={(held) => { say({ sends: { ...said.sends, [slot.field.name]: held } }) }} />
          ))}
        </fieldset>
      )}
    </>
  )
}
const without = (of: Readonly<Record<string, string>>, name: string) => Object.fromEntries(Object.entries(of).filter(([one]) => one !== name))

/** The most records of a list that one is chosen from, the newest first. */
const NEWEST = 50

/** The path is that of the list, with the record that is chosen behind a `#`, which may be an older one. */
async function readNewest(hm: Hypermedia, address: string, signal: AbortSignal) {
  const [path = '', id = ''] = address.split('#')
  const read = await hm.list(`${path}?${new URLSearchParams({ sort: '-created_at', limit: String(NEWEST) }).toString()}`, { pages: 1, signal })
  if (!read.ok || id === '' || read.data.items.some((doc) => textOf(doc, 'id') === id)) return read
  const one = await hm.get(`${path}/${encodeURIComponent(id)}`, { signal })
  return one.ok ? { ...read, data: { ...read.data, items: [one.data, ...read.data.items] } } : read
}

function Stored({ path, said, say }: Saying & { path: string }) {
  const [first] = useState(said.record)
  const loaded = useLoad(`${path}#${first}`, readNewest)
  const docs = loaded.state === 'ready' ? loaded.data.items : NO_DOCS
  const makers = useMemo(() => docs.map((doc) => who(textOf(doc, 'created_by'))), [docs])
  if (loaded.state === 'loading') return <output className="text-muted-foreground">{t('list.loading')}</output>
  if (loaded.state === 'failed') return <ProblemPanel problem={loaded.problem} />
  if (docs.length === 0) return <p>{t('try.no-records')}</p>
  return (
    <Actors ids={makers}>
      <Records docs={docs} fields={loaded.data.fields} said={said} say={say} />
    </Actors>
  )
}
const NO_DOCS: readonly Doc[] = []

function Records({ docs, fields, said, say }: Saying & { docs: readonly Doc[]; fields: readonly FieldDoc[] }) {
  const hm = useHypermedia()
  const names = useNamed()
  return (
    <Labelled label={t('try.record')}>
      {(id) => (
        <NativeSelect id={id} value={docs.some((doc) => textOf(doc, 'id') === said.record) ? said.record : ''} onChange={(event) => { say({ record: event.target.value }) }}>
          <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
          {docs.map((doc) => (
            <NativeSelectOption key={textOf(doc, 'id')} value={textOf(doc, 'id')}>
              {t('try.made-by', { record: nameOfRecord(hm, fields, doc).text, name: names(who(textOf(doc, 'created_by'))).text })}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      )}
    </Labelled>
  )
}

/** One value that is said: of the record that is made up, of what is sent, of an input. `none`: whether it is said to have no value, which is asked where that matters. */
function Value({ slot, held, onHold, none, onNone }: { slot: Slot; held: string | undefined; onHold: (held: string) => void; none?: boolean; onNone?: (none: boolean) => void }) {
  const { field, kind } = slot
  const id = useId()
  const names = useNamed()
  const label = fieldLabel(field)
  const wrong = wrongIn(slot, held)
  const said = { id, 'aria-invalid': wrong !== undefined, ...(wrong === undefined ? {} : { 'aria-describedby': `${id}-fault` }) }
  const now = held ?? ''
  const options = MAKERS.has(field.name) ? ['yes', 'no'] : kind === 'bool' ? ['true', 'false'] : Array.isArray(field.options) ? (field.options as readonly unknown[]).map(String) : undefined
  const sayOption = (one: string): string => MAKERS.has(field.name) ? (one === 'yes' ? t('try.maker-they') : t('try.maker-else')) : kind === 'bool' ? t(one === 'true' ? 'value.yes' : 'value.no') : words(one)
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="wrap-anywhere">
        <bdi>{MAKERS.has(field.name) ? t(`try.${field.name === 'created_by' ? 'maker' : 'changer'}`, { name: names(who('')).text }) : label}</bdi>
      </label>
      {options !== undefined ? (
        <NativeSelect {...said} value={now} onChange={(event) => { onHold(event.target.value) }}>
          <NativeSelectOption value="">{t(none === true ? 'value.none' : 'form.choose')}</NativeSelectOption>
          {options.map((one) => (
            <NativeSelectOption key={one} value={one}>
              {sayOption(one)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      ) : kind === 'ref' && typeof field.options === 'object' && 'href' in field.options ? (
        <RefPicker {...said} field={field} value={now} empty onChange={onHold} />
      ) : kind === 'duration' ? (
        <DurationInput field={field} held={now} onChange={(next) => { onHold(typeof next === 'string' ? next : '') }} onBlur={() => undefined} inputRef={null} invalid={wrong !== undefined} needed={false} />
      ) : kind === 'long' || kind === 'json' ? (
        <Textarea {...said} value={now} onChange={(event) => { onHold(event.currentTarget.value) }} />
      ) : (
        <Input {...said} type={kind === 'date' ? 'date' : kind === 'time' ? 'datetime-local' : 'text'} inputMode={kind === 'int' || kind === 'decimal' ? 'decimal' : undefined} autoComplete="off" value={now} onChange={(event) => { onHold(event.currentTarget.value) }} />
      )}
      {wrong !== undefined && <Fault id={`${id}-fault`}>{wrong}</Fault>}
      {onNone !== undefined && options === undefined && (
        <label className="flex items-center gap-2 text-muted-foreground">
          <input type="checkbox" checked={none === true} onChange={(event) => { onNone(event.currentTarget.checked) }} />
          {t('try.none-of-it')}
        </label>
      )}
    </div>
  )
}

/** What the rules read of who it is, and nobody but whoever tries it can say: each as a question that begins without an answer. */
function Questions({ said, say, asks }: Saying & { asks: Asks }) {
  const names = useNamed()
  const all = questionsIn(asks)
  if (all.length === 0) return null
  const name = names(who(said.who)).text
  const hold = (one: string, held: string | undefined) => { say({ facts: held === undefined ? without(said.facts, one) : { ...said.facts, [one]: held } }) }
  return (
    <fieldset className="flex min-w-0 flex-col gap-4 rounded-md border p-3">
      <legend className="w-fit px-1 font-medium">{t('try.suppose')}</legend>
      {all.map((one) => {
        const question = t(`try.ask-${(one.split('.')[1] ?? '').replaceAll('_', '-')}`, { name })
        return Object.hasOwn(QUESTIONS, one) && QUESTIONS[one] === 'yes' ? (
          <div key={one} className="flex min-w-0 flex-col gap-2">
            <p className="wrap-anywhere">{question}</p>
            <Choices label={question} value={said.facts[one]} onPick={(held) => { hold(one, held) }} choices={[{ value: 'yes', label: t('value.yes') }, { value: 'no', label: t('value.no') }]} />
          </div>
        ) : (
          <Labelled key={one} label={question}>
            {(id) => <Input id={id} inputMode={QUESTIONS[one] === 'minutes' ? 'numeric' : undefined} autoComplete="off" value={said.facts[one] ?? ''} onChange={(event) => { hold(one, event.currentTarget.value) }} />}
          </Labelled>
        )
      })}
    </fieldset>
  )
}

function Inputs({ said, say, tables }: Saying & { tables: readonly unknown[] }) {
  const slots = [...new Map(tables.flatMap(givenIn).map((slot) => [slot.field.name, slot])).values()]
  return slots.map((slot) => <Value key={slot.field.name} slot={slot} held={said.inputs[slot.field.name]} onHold={(held) => { say({ inputs: { ...said.inputs, [slot.field.name]: held } }) }} />)
}

// ---- The right: what each table says

interface VerdictProps {
  side: Side
  of: Tried | undefined
  said: Said
  resource: string | undefined
  fields: readonly FieldDoc[]
  terms: Terms | undefined
  onMake: () => void
}

function Verdict({ of, ...props }: VerdictProps) {
  const { side } = props
  const id = useId()
  if (of === undefined) return null
  return (
    <Card className="min-w-0">
      <section aria-labelledby={id}>
        <CardHeader>
          <CardTitle>
            <h2 id={id} className="wrap-anywhere">
              <bdi>{side.title}</bdi>
            </h2>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex min-w-0 flex-col gap-3 pt-3 text-sm wrap-anywhere">
          {of.outcome.state === 'asks' ? <p className="text-muted-foreground">{t('try.asks')}</p> : of.outcome.state === 'refused' ? <NoAnswer {...props} problem={of.outcome.problem} /> : 'effect' in of.outcome.answer ? <Said {...props} asks={of.asks} answer={of.outcome.answer} /> : <Gives {...props} answer={of.outcome.answer} />}
        </CardContent>
      </section>
    </Card>
  )
}

function Word({ icon: Icon, className, children }: { icon: typeof Check; className?: string; children: ReactNode }) {
  return (
    <p className="flex items-center gap-2 text-base font-semibold">
      <Icon aria-hidden="true" className={cn('size-5 shrink-0', className)} />
      {children}
    </p>
  )
}

/** A line by its name, and the way to it. */
function ToLine({ side: { table, page }, row, title }: { side: Side; row: string; title: string | undefined }) {
  const isThere = rowsIn(table).some((one) => one['key'] === row)
  const name = title ?? words(row.replaceAll('-', '_'))
  return isThere ? (
    <Link to={`${page}#${encodeURIComponent(rowId(row))}`} className="inline-block py-0.5 font-medium underline underline-offset-4 hover:text-primary">
      <bdi>{name}</bdi>
    </Link>
  ) : <bdi>{name}</bdi>
}

function Said({ side, answer, asks, said, resource, fields, terms }: Omit<VerdictProps, 'of'> & { answer: PermissionAnswer; asks: Asks }) {
  const facts = use(FactsContext)
  const waits = answer.effect === 'deny' && answer.approvable === true
  const { near, state } = answer
  const labels = answer.fields.map((name) => fields.find((one) => one.name === name)).filter((one) => one !== undefined).map(fieldLabel)
  return (
    <>
      {answer.effect === 'allow' ? <Word icon={Check} className="text-success">{t('try.allowed')}</Word> : waits ? <Word icon={Users}>{t('try.waits')}</Word> : <Word icon={Ban} className="text-destructive">{t('try.refused')}</Word>}
      {state !== undefined && <p>{t('try.state', { field: labelOf(fields, state.field), value: state.value === null ? t('value.none') : words(state.value), from: state.from.map(words).join(', ') })}</p>}
      {answer.row === 'default' ? <p>{t('try.by-none')}</p> : <p>{t('try.by')} <ToLine side={side} row={answer.row} title={answer.row_title} /></p>}
      {answer.effect === 'deny' && !waits && asks.facts.includes('$request.approval_request') && <p>{t('try.waits-unsaid')}</p>}
      {near !== undefined && (
        <div className="flex flex-col gap-1">
          <p>{t('try.nearest')} <ToLine side={side} row={near.row} title={near.row_title} /></p>
          {near.failed.length > 0 && (
            <>
              <p className="text-muted-foreground">{t('try.not-met')}</p>
              <ul className="flex list-disc flex-col gap-1 pl-5">
                {near.failed.map((at) => (
                  <li key={at}>
                    <Condition at={at} table={side.table} resource={resource} terms={terms} />
                  </li>
                ))}
              </ul>
            </>
          )}
        </div>
      )}
      {said.action !== 'delete' && said.action !== 'erase' && (
        <p className="text-muted-foreground">
          <Id part={who(said.who)} start /> {labels.length === 0 ? t('try.sees-nothing', { one: resource === undefined ? '' : oneOf(facts, resource) }) : t('try.sees', { fields: labels.join(', ') })}
        </p>
      )}
    </>
  )
}
const labelOf = (fields: readonly FieldDoc[], name: string): string => {
  const field = fields.find((one) => one.name === name)
  return field === undefined ? words(name) : fieldLabel(field)
}

/** A condition of the table by its place, as a sentence. */
function Condition({ at, table, resource, terms }: { at: string; table: unknown; resource: string | undefined; terms: Terms | undefined }) {
  const node = literalAt(table, at)
  return terms === undefined || node === undefined ? null : <Line of={conditionWords(table, node, resource, terms)} />
}

function Gives({ side, answer }: Omit<VerdictProps, 'of'> & { answer: ValueAnswer }) {
  return (
    <>
      <dl className="flex flex-col gap-2">
        {Object.entries(answer.outputs).map(([name, value]) => (
          <div key={name} className="flex flex-wrap gap-x-3">
            <dt className="text-muted-foreground">
              <bdi>{words(name)}</bdi>
            </dt>
            <dd className="font-semibold">
              <bdi>{typeof value === 'string' ? value : JSON.stringify(value)}</bdi>
            </dd>
          </div>
        ))}
      </dl>
      <p>{answer.row === 'default' ? t('try.gives-default') : <>{t('try.by')} <ToLine side={side} row={answer.row} title={answer.row_title} /></>}</p>
    </>
  )
}

/** Why nothing is said: the request itself would be refused, or this person may not see what a condition reads, or what they gave is none. */
function NoAnswer({ side, problem, said, resource, terms, onMake }: Omit<VerdictProps, 'of'> & { problem: Problem }) {
  const make = !said.made && said.action !== 'create' && resource !== undefined && (
    <div>
      <Button type="button" variant="outline" size="sm" onClick={onMake}>
        {t('try.make-one')}
      </Button>
    </div>
  )
  switch (problem.code) {
    case 'undetermined':
      return (
        <>
          <Word icon={CircleHelp}>{t(resource === undefined ? 'try.no-value' : 'try.cannot-tell')}</Word>
          {problem.row !== undefined && problem.row !== 'default' && <p>{t('try.because')} <ToLine side={side} row={problem.row} title={problem.row_title} /></p>}
        </>
      )
    case 'not_shown':
      return (
        <>
          <Word icon={Lock}>{t('try.hidden')}</Word>
          {problem.field?.startsWith('/rows/') === true ? <Condition at={problem.field} table={side.table} resource={resource} terms={terms} /> : <p>{t('try.hidden-sent', { field: spaced(problem.field?.split('/')[2] ?? '') })}</p>}
          {make}
        </>
      )
    case 'not_found':
      return (
        <>
          <p>{t(problem.field === '/facts/$actor.id' ? 'try.nobody' : 'trouble.gone')}</p>
          {make}
        </>
      )
    case 'hook_refused':
      return (
        <>
          <p className="font-medium">{t('edit.cannot-be-saved')}</p>
          <ul className="flex list-disc flex-col gap-1 pl-5">
            {(problem.errors ?? [{ detail: problem.detail ?? '' }]).map(({ detail }) => <li key={detail}>{detail}</li>)}
          </ul>
        </>
      )
    default:
      return problem.errors === undefined || problem.errors.length === 0 ? <ProblemPanel problem={problem} /> : (
        <>
          <p className="font-medium">{t('try.not-taken')}</p>
          <ul className="flex list-disc flex-col gap-1 pl-5">
            {problem.errors.map(({ field = '', detail }) => <li key={`${field} ${detail}`}>{detail}</li>)}
          </ul>
        </>
      )
  }
}
