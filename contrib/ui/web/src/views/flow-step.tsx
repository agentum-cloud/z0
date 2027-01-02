// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The form of what is chosen of a flow: what starts it, a step, or an arm of an "if". What is changed is in the definition at once, at its place; nothing is kept here. What the
// page has no form for is drawn, and changed as it is written.
import { Check, Plus, Trash2 } from 'lucide-react'
import { type ReactNode, type RefObject, use, useId, useMemo, useState } from 'react'
import { Several } from '../components/choices'
import { Notes } from '../components/drawn'
import { DurationInput } from '../components/duration-input'
import { Fault } from '../components/fault'
import { FormulaField } from '../components/formula-field'
import { pointer } from '../sdk'
import { Link } from '../components/link'
import { ChangingContext, useOwn } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOptGroup, NativeSelectOption } from '../components/ui/native-select'
import { listText, t } from '../i18n'
import { calledAction } from '../logic/approvals'
import type { Operation } from '../logic/catalogue'
import { FactsContext, allOf, oneOf, titleOf } from '../logic/facts'
import { fieldLabel, member, textOf, words } from '../logic/fields'
import { type Arm, type Edit, type Here, armsIn, heresIn, nameOfWords, readersOf, removeStep, setStep, setTrigger, setWhen, without } from '../logic/flow-edit'
import { LONGEST, bodyOf, givenOf, isCallable, isOfOne, kindOf, neverGiven } from '../logic/flow-faults'
import { type FlowName, idField, keeping, namesBefore, statesIn, statesOf, untilOf } from '../logic/flow-names'
import { isRefusedToFlow } from '../logic/flow-rights'
import { type Step, calledStep, flowPlace, startOf, startedBy, stepWords, stepsOf, triggerOf } from '../logic/flow-words'
import { useLoad } from '../logic/load'
import { heldOf, taken } from '../logic/rule-edit'
import { RULES, editOfRule, readChoice, unreadOf } from '../logic/rule-read'
import { calledDrawn, calledIn, isObject, rowsIn, treeOf } from '../logic/words'
import { type Makes, START, type Then, calledKey, doesOf, faultsAt, made, nameFor, useBuild } from './flow-build'
import { ConditionOf } from './flow-conditions'
import { KIND_NAMES } from './flow-steps'
import { FaultsOf, ValueField } from './flow-value'
import { AsWritten } from './flow-written'
import { Small } from './rule-parts'

type Json = Readonly<Record<string, unknown>>

/** A part of the form, under its heading. */
function Part({ title, at, children }: { title: string; at?: string; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} data-field={at} className="flex min-w-0 flex-col gap-2 border-t pt-4">
      <h3 id={id} className="font-medium">{title}</h3>
      {children}
    </section>
  )
}

// ---- What starts it

const BY_HAND = ''
const CLOCK = 'clock:'
const AS_WRITTEN = 'written:'
const CRON = /^(\d{1,2}) (\d{1,2}) \* \* (\*|[0-7](?:,[0-7])*)$/
const DAYS = [1, 2, 3, 4, 5, 6, 0]
const DAY_MS = 86_400_000
const SUNDAY = Date.UTC(2026, 0, 4)
const dayName = (day: number): string => new Intl.DateTimeFormat(undefined, { weekday: 'long', timeZone: 'UTC' }).format(SUNDAY + (day % 7) * DAY_MS)
const isClock = (trigger: unknown): boolean => {
  const schedule = isObject(trigger) && Object.keys(trigger).length === 1 ? trigger['schedule'] : undefined
  const [, minute = '60', hour = '24'] = isObject(schedule) && Object.keys(schedule).every((name) => name === 'cron' || name === 'tz') && typeof schedule['tz'] === 'string' ? (CRON.exec(String(schedule['cron'])) ?? []) : []
  return Number(minute) < 60 && Number(hour) < 24
}
const isEvent = (trigger: unknown): boolean => isObject(trigger) && typeof trigger['type'] === 'string' && Object.keys(trigger).every((name) => ['type', 'criteria', 'fields'].includes(name))

function StartForm() {
  const { definition, app, onEdit } = useBuild()
  const facts = use(FactsContext)
  const trigger = isObject(definition) ? definition['trigger'] : undefined
  const [resource, event = ''] = triggerOf(definition).split('.')
  const starting = [...app.catalogue.operations.values()].filter(({ flow, resource: of }) => flow.includes('start') && app.catalogue.resources.has(of))
  const resources = [...new Set(starting.map((one) => one.resource))].toSorted((a, b) => Number(facts.called.has(b)) - Number(facts.called.has(a)) || words(a).localeCompare(words(b)))
  const own = resources.filter((name) => allOf(facts).some((one) => one.resource === name))
  const is = trigger === undefined ? BY_HAND : isClock(trigger) ? CLOCK : isEvent(trigger) ? (resource ?? '') : AS_WRITTEN
  const put = (next: unknown, then?: Then) => { onEdit({ definition: setTrigger(definition, next) }, then) }
  const eventsOf = (name: string) => starting.filter((one) => one.resource === name).toSorted((a, b) => Number(b.name === 'create') - Number(a.name === 'create'))
  const group = (label: string, some: readonly string[]) => some.length > 0 && <NativeSelectOptGroup label={label}>{some.map((name) => <NativeSelectOption key={name} value={name}>{words(name)}</NativeSelectOption>)}</NativeSelectOptGroup>
  const id = useId()
  return (
    <>
      <div data-field="/trigger" className="flex min-w-0 flex-col gap-2">
        <label htmlFor={id} className="font-medium">{t('build.started-by')}</label>
        <NativeSelect
          id={id}
          value={is}
          onChange={({ target: { value } }) => {
            if (value === BY_HAND) put(undefined)
            else if (value === CLOCK) put({ schedule: { cron: '0 9 * * *', tz: Intl.DateTimeFormat().resolvedOptions().timeZone } })
            else put({ type: `${value}.${eventsOf(value)[0]?.name ?? ''}` })
          }}
        >
          <NativeSelectOption value={BY_HAND}>{t('build.by-hand')}</NativeSelectOption>
          <NativeSelectOption value={CLOCK}>{t('build.by-clock')}</NativeSelectOption>
          {is === AS_WRITTEN && <NativeSelectOption value={AS_WRITTEN}>{t('build.otherwise')}</NativeSelectOption>}
          {group(t('build.records'), own)}
          {group(t(own.length === 0 ? 'build.records' : 'build.records-else'), resources.filter((name) => !own.includes(name)))}
          {isEvent(trigger) && !resources.includes(is) && <NativeSelectOption value={is}>{words(is)}</NativeSelectOption>}
        </NativeSelect>
        {is === BY_HAND && <Small>{t('build.by-hand-what')}</Small>}
      </div>
      {is === CLOCK && <ClockForm schedule={(trigger as Json)['schedule'] as Json} onPut={(schedule) => { put({ schedule }) }} />}
      {isEvent(trigger) && (
        <>
          <label className="flex min-w-0 flex-col gap-2 font-medium">
            {t('build.what-happens')}
            <NativeSelect className="font-normal" value={event} onChange={({ target: { value } }) => { const { fields, ...more } = trigger as Json; put({ ...more, type: `${is}.${value}`, ...(fields !== undefined && (value === 'update' || value === 'patch') ? { fields } : {}) }) }}>
              {!eventsOf(is).some((one) => one.name === event) && <NativeSelectOption value={event}>{words(event)}</NativeSelectOption>}
              {eventsOf(is).map(({ name }) => <NativeSelectOption key={name} value={name}>{['create', 'update', 'patch', 'delete', 'restore'].includes(name) ? t(`build.event-${name}`) : t('build.event-action', { action: calledAction(name) })}</NativeSelectOption>)}
            </NativeSelect>
          </label>
          <Small>{t('build.input-what', { one: oneOf(facts, is) })}</Small>
          {(trigger as Json)['fields'] !== undefined && <Kept notes={startOf(definition, app.terms).notes.filter(({ name }) => name.trim() === 'fields')} />}
          <Part title={t('flow.only-when')}>
            <ConditionOf target={CRITERIA} at="/trigger/criteria" none={t('build.always-starts')} taken={() => { put(without(trigger as Json, 'criteria'), { aim: { to: 'place', at: '/trigger/criteria' } }) }} />
          </Part>
        </>
      )}
      {is === AS_WRITTEN && <Kept notes={startOf(definition, app.terms).notes} />}
      {trigger !== undefined && <AsWritten at="/trigger" label={t('build.written-start')} />}
    </>
  )
}
const CRITERIA = { to: 'criteria' } as const

function ClockForm({ schedule, onPut }: { schedule: Json; onPut: (schedule: Json) => void }) {
  const [, minute = '0', hour = '9', on = '*'] = CRON.exec(String(schedule['cron'])) ?? []
  const zone = String(schedule['tz'])
  const days = on === '*' ? [] : [...new Set(on.split(',').map((day) => Number(day) % 7))]
  const zones = useMemo(() => [...new Set(['UTC', ...Intl.supportedValuesOf('timeZone'), zone])].toSorted(), [zone])
  const cron = (time: string, some: readonly number[]) => { const [h = 9, m = 0] = time.split(':').map(Number); return `${String(m)} ${String(h)} * * ${some.length === 0 || some.length === DAYS.length ? '*' : some.toSorted((a, b) => a - b).join(',')}` }
  const time = `${hour.padStart(2, '0')}:${minute.padStart(2, '0')}`
  return (
    <>
      <div className="flex min-w-0 flex-col gap-2">
        <p className="font-medium">{t('build.on-days')}</p>
        <Several label={t('build.on-days')} chosen={days.map(String)} choices={DAYS.map((day) => ({ value: String(day), label: dayName(day) }))} onPick={(day, isOn) => { onPut({ ...schedule, cron: cron(time, isOn ? [...days, Number(day)] : days.filter((one) => one !== Number(day))) }) }} />
        {days.length === 0 && <Small>{t('flow.every-day')}</Small>}
      </div>
      <div className="flex flex-wrap gap-4">
        <label className="flex flex-col gap-2 font-medium">{t('build.at-time')}<Input type="time" required value={time} className="w-36 font-normal" onChange={(event) => { if (event.currentTarget.value !== '') onPut({ ...schedule, cron: cron(event.currentTarget.value, days) }) }} /></label>
        <label className="flex min-w-0 flex-col gap-2 font-medium">{t('flow.zone')}<NativeSelect className="font-normal" value={zone} onChange={(event) => { onPut({ ...schedule, tz: event.target.value }) }}>{zones.map((one) => <NativeSelectOption key={one} value={one}>{one.replaceAll('_', ' ')}</NativeSelectOption>)}</NativeSelect></label>
      </div>
      <Small>{t('review.clock')}</Small>
    </>
  )
}

/** What is drawn and not changed here. */
const Kept = ({ notes }: { notes: Parameters<typeof Notes>[0]['of'] }) => (notes.length === 0 ? null : <div className="flex min-w-0 flex-col gap-2 rounded-lg bg-muted/50 p-3 wrap-anywhere"><ChangingContext value={undefined}><Notes of={notes} /></ChangingContext><Small>{t('build.kept')}</Small></div>)

// ---- A step

/** The name of a step, which every place follows that reads the step. */
function NameOf({ id }: { id: string }) {
  const { onRename, draft } = useBuild()
  const box = useId()
  const [held, setHeld] = useState(words(id))
  const [was, setWas] = useState(id)
  if (was !== id) {
    setWas(id)
    setHeld(words(id))
  }
  const name = nameOfWords(held)
  const isOther = name !== id
  const fault = name === '' ? t('build.name-none') : isOther && draft.steps.includes(name) ? t('build.name-taken') : isOther && draft.rename(id, name) === undefined ? t('build.name-not') : undefined
  const take = () => { if (isOther && fault === undefined) onRename(id, name) }
  return (
    <div data-field="stepId" className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={box} className="font-medium">{t('build.name')}</label>
      <Input id={box} value={held} maxLength={80} autoComplete="off" aria-invalid={fault !== undefined} aria-describedby={`${box}-about`} onBlur={take} onKeyDown={(event) => { if (event.key === 'Enter') { event.preventDefault(); take() } }} onChange={(event) => { setHeld(event.currentTarget.value) }} />
      {fault === undefined ? <Small id={`${box}-about`}>{t('build.name-kept', { name: name })}</Small> : <Fault id={`${box}-about`}>{fault}</Fault>}
    </div>
  )
}

interface StepProps {
  here: Here
  /** The place of the step in the definition. */
  at: string
  names: readonly FlowName[]
  /** The definition as it would be were all of them kept, by which each is called what it is. */
  named: unknown
  /** Puts another step in its place. */
  onPut: (step: Json, then?: Then) => void
}

/** What is chosen of a step: what it does, when, and under what name. */
function StepForm({ here }: { here: Here }) {
  const { definition, app, draft, faults, onEdit } = useBuild()
  const { index, step, arm } = here
  const at = `/steps/${String(index)}`
  const kind = kindOf(step, app)
  const names = useMemo(() => namesBefore(app, definition, draft, index, step['when']), [app, definition, draft, index, step])
  const onPut = (next: Json, then: Then = {}) => { onEdit({ definition: setStep(definition, index, next) }, { names, ...then }) }
  const isNamed = !here.key.startsWith('#')
  const isFirst = arm?.index === index
  const said = useMemo(() => stepWords(definition, stepsOf(definition)[index] as Step, app.terms), [definition, index, app.terms])
  // (the lines of a rule that are expected are pressed below; any other refusal that is normal is kept)
  const notes = kind === undefined ? said.notes : said.notes.filter(({ name, is }) => / (undo|end|more|compensate more)$/.test(name) || (kind === 'call' && / expects \d+$/.test(name) && !isRow(is)))
  const named = useMemo(() => keeping(definition, names, () => true), [definition, names])
  const props = { here, at, names, named, onPut }
  return (
    <>
      {isNamed && <NameOf id={here.key} />}
      <FaultsOf of={faults.filter((one) => one.at === at)} />
      {kind === undefined && <Small>{t('build.not-known')}</Small>}
      {kind === 'open' && <Becomes here={here} />}
      {kind === 'compute' && <ComputeForm {...props} />}
      {kind === 'call' && <CallForm {...props} />}
      {kind === 'wait' && <WaitForm {...props} />}
      {kind === 'delay' && <Span label={t('build.how-long')} at={`${at}/delay`} value={String(step['delay'])} onTake={(delay) => { onPut({ ...step, delay }, { typed: `${at}/delay` }) }} />}
      {kind !== undefined && (
        <Part title={t(arm === undefined ? 'flow.only-when' : 'build.only-beside')}>
          {isFirst ? <Small>{t('build.first-of-arm')}</Small> : (
            <>
              <ConditionOf target={{ to: 'when', key: here.key }} at={`${at}/when`} none={t(arm === undefined ? 'build.always' : 'build.always-in-arm')} taken={() => { onEdit(setWhen(definition, index, undefined), { aim: { to: 'place', at: `${at}/when` } }) }} />
              {here.when === undefined && <Ends here={here} />}
            </>
          )}
          <FaultsOf of={faultsAt(faults, `${at}/when`)} />
        </Part>
      )}
      <Kept notes={notes} />
      {said.steps.map((one) => (
        <section key={one.id} aria-label={one.name} className="flex min-w-0 flex-col gap-2 rounded-lg bg-muted/50 p-3 wrap-anywhere">
          <p><bdi className="font-medium">{one.name}</bdi> <bdi className="text-muted-foreground">{one.title}</bdi></p>
          <ChangingContext value={undefined}><Notes of={one.notes} /></ChangingContext>
        </section>
      ))}
      <AsWritten at={at} label={t('build.written-step', { name: calledKey(here.key) })} />
    </>
  )
}

/** That an earlier step ran out of time, or was refused, by one press. */
function Ends({ here }: { here: Here }) {
  const { definition, app, draft, onEdit } = useBuild()
  const names = namesBefore(app, definition, draft, here.index, here.arm?.holds).filter(({ field, computed }) => computed !== true && field.endsWith('.code'))
  const place = flowPlace(definition, app.terms, startedBy(triggerOf(definition)))
  if (names.length === 0) return null
  return (
    <div className="flex flex-wrap gap-2">
      {names.flatMap(({ field }) => [{ field, ne: null }, { field, eq: null }]).map((when) => (
        <Button key={JSON.stringify(when)} type="button" variant="outline" size="sm" className="h-auto min-h-8 max-w-full text-left whitespace-normal" onClick={() => { onEdit(setWhen(definition, here.index, when), { aim: { to: 'place', at: `/steps/${String(here.index)}/when` } }) }}>
          <Plus aria-hidden="true" />
          {calledDrawn(treeOf(place, when))}
        </Button>
      ))}
    </div>
  )
}

/** What a step that does nothing yet is made. */
function Becomes({ here: { index, step } }: { here: Here }) {
  const { definition, app, onEdit } = useBuild()
  const turn = (kind: Makes) => {
    const next = { ...step, ...made(definition, kind) }
    const stepId = nameFor(definition, step, next, app.terms)
    onEdit({ definition: setStep(definition, index, { ...next, stepId }) }, { chosen: stepId, aim: { to: 'form' } })
  }
  return (
    <fieldset aria-label={t('build.choose-what')} className="flex flex-wrap gap-2">
      {KIND_NAMES.map((kind) => <Button key={kind} type="button" variant="outline" onClick={() => { turn(kind) }}>{t(kind === 'compute' ? 'compute.add' : `build.add-${kind}`)}</Button>)}
    </fieldset>
  )
}

const SPAN = { at: '', is: 'span' } as const
/** A length of time of the definition. */
function Span({ label, at, value, most, onTake }: { label: string; at: string; value: string; most?: number; onTake: (value: string) => void }) {
  const { faults } = useBuild()
  const [turn, gives] = useOwn(value)
  const mine = faultsAt(faults, at)
  return (
    <fieldset data-field={at} className="flex min-w-0 flex-col gap-2">
      <legend className="pb-2 font-medium">{label}</legend>
      <DurationInput key={turn} field={{ name: 'span', type: 'duration', minimum: 1000, maximum: most ?? LONGEST }} held={heldOf(SPAN, value)} onChange={(next) => { const got = taken(SPAN, next, '24h'); const text = 'fault' in got ? '' : String(got.value); gives(text); onTake(text) }} onBlur={() => undefined} inputRef={null} invalid={mine.length > 0} needed />
      <FaultsOf of={mine} />
    </fieldset>
  )
}

// ---- A wait

function WaitForm({ here, at, names, named, onPut }: StepProps) {
  const { definition, app, faults } = useBuild()
  const { step } = here
  const wait = step['wait'] as Json
  const record = isObject(wait['record']) ? wait['record'] : {}
  const resource = typeof record['resource'] === 'string' ? record['resource'] : ''
  const put = (next: Json, then?: Then) => { onPut({ ...step, wait: { ...wait, ...next } }, then) }
  const ids = names.filter(({ kind, list, field }) => kind === 'ref' && list !== undefined && app.terms.at(list) !== undefined && !/\.(created|updated)_by$/.test(field)).toSorted((a, b) => Number(b.field.endsWith('.id')) - Number(a.field.endsWith('.id')))
  const given = givenOf(record['id'])
  const about = given.is === 'name' ? ids.find(({ field }) => field === given.name) : undefined
  const isAbout = about !== undefined && app.terms.at(about.list ?? '') === resource
  const page = app.pages.get(resource)
  const fields = page === undefined ? [] : statesIn(page)
  const waited = statesOf(wait['until'])
  const isOfState = waited !== undefined && (waited.field === '' || fields.some(({ name, ends }) => name === waited.field && waited.states.every((state) => ends.includes(state))))
  const isOn = Array.isArray(step['expect']) && step['expect'].includes('wait_timeout')
  const id = useId()
  const place = flowPlace(named, app.terms, resource)
  return (
    <>
      <div data-field={`${at}/wait/record`} className="flex min-w-0 flex-col gap-2">
        <label htmlFor={id} className="font-medium">{t('build.which-record')}</label>
        <NativeSelect id={id} value={isAbout ? about.field : ''} onChange={({ target: { value } }) => {
          const name = ids.find((one) => one.field === value)
          const next = app.terms.at(name?.list ?? '')
          if (next !== undefined) put({ record: { resource: next, id: value }, ...(next === resource ? {} : { until: undefined }) })
        }}>
          {!isAbout && <NativeSelectOption value="">{given.is === 'name' && about === undefined ? given.name : t('form.choose')}</NativeSelectOption>}
          {ids.map((name) => <NativeSelectOption key={name.field} value={name.field}>{place.flow?.named(name.field.slice(0, name.field.lastIndexOf('.')), name.field.slice(name.field.lastIndexOf('.') + 1))?.said ?? name.field}</NativeSelectOption>)}
        </NativeSelect>
        {ids.length === 0 && <Small>{t('build.no-records')}</Small>}
        <FaultsOf of={faultsAt(faults, `${at}/wait/record`)} />
      </div>
      {resource !== '' && (
        <Part title={t('flow.until')} at={`${at}/wait/until`}>
          {isOfState && fields.map(({ name, label, ends }) => (
            <div key={name} className="flex min-w-0 flex-col gap-2">
              {fields.length > 1 && <p>{label}</p>}
              <Several label={fields.length > 1 ? `${t('flow.until')}: ${label}` : t('flow.until')} chosen={waited.field === name ? waited.states : []} choices={ends.map((value) => ({ value, label: words(value) }))} onPick={(state, on) => { const some = waited.field === name ? waited.states : []; put({ until: untilOf(name, ends.filter((one) => (one === state ? on : some.includes(one)))) }) }} />
            </div>
          ))}
          <ConditionOf target={{ to: 'until', key: here.key }} at={`${at}/wait/until`} none={t(isOfState && fields.length > 0 ? 'build.until-state' : 'build.choose-until')} />
          <FaultsOf of={faultsAt(faults, `${at}/wait/until`)} />
          <Small>{t('build.until-what')}</Small>
        </Part>
      )}
      {wait['deadline'] === undefined ? (
        <Span label={t('flow.at-most')} at={`${at}/wait/timeout`} value={typeof wait['timeout'] === 'string' ? wait['timeout'] : ''} most={LONGEST} onTake={(timeout) => { put({ timeout }, { typed: `${at}/wait/timeout` }) }} />
      ) : <Kept notes={stepWords(definition, stepsOf(definition)[here.index] as Step, app.terms).notes.filter(({ name }) => name.endsWith(' at-most'))} />}
      {wait['deadline'] === undefined && wait['timeout'] === undefined && <Small>{t('flow.as-set')}</Small>}
      <Part title={t('build.when-over')} at={`${at}/expect`}>
        <Several label={t('build.when-over')} chosen={[isOn ? 'on' : 'stop']} choices={[{ value: 'on', label: t('build.goes-on') }, { value: 'stop', label: t('build.stops') }]} onPick={(value) => { if ((value === 'on') !== isOn) onPut(value === 'on' ? { ...step, expect: ['wait_timeout'] } : { ...step, expect: undefined }) }} />
        <Small>{t(isOn ? 'build.goes-on-what' : 'build.stops-what')}</Small>
      </Part>
      {resource !== '' && <OfTheRule key={resource} resource={resource} needed={ONLY_SEEN} />}
    </>
  )
}

const ONLY_SEEN = ['get']

// ---- A call

function CallForm({ here, at, names, named, onPut }: StepProps) {
  const { definition, app, faults, onEdit } = useBuild()
  const facts = use(FactsContext)
  const { step } = here
  const id = String(step['operationId'])
  const known = app.catalogue.operations.get(id)
  const operation = known === undefined ? undefined : app.pages.get(known.resource)?.operations.get(id)
  const trigger = triggerOf(definition)
  const isOffered = (one: Operation) => isCallable(one) && `${one.resource}.${one.name}` !== trigger && app.terms.listOf(one.resource) !== undefined
  const all = [...app.catalogue.operations.values()].filter(isOffered)
  // (the record that started the flow first, then the application's own, and then what every app has)
  const rank = (resource: string): number => (resource === startedBy(trigger) ? 0 : allOf(facts).some((one) => one.resource === resource) ? 1 : 2)
  const resources = [...new Set(all.map(({ resource }) => resource))].toSorted((a, b) => rank(a) - rank(b) || words(a).localeCompare(words(b)))
  const order = (one: Operation): number => ['get', 'create', 'patch', 'update', 'delete', 'restore', 'erase'].indexOf(one.name)
  const place = useMemo(() => flowPlace(named, app.terms, known?.resource ?? ''), [named, app.terms, known])
  const isHeld = step['compensate'] !== undefined
  const box = useId()
  const choose = (picked: string) => {
    const operationOf = app.catalogue.operations.get(picked)
    if (operationOf === undefined) return
    const { stepId, when, end } = step
    const onRecord = isOfOne(operationOf) ? { parameters: { id: operationOf.resource === startedBy(trigger) ? '$input.id' : operationOf.resource === known?.resource && isObject(step['parameters']) ? step['parameters']['id'] : {} } } : {}
    const outputs = operationOf.resource === known?.resource && step['outputs'] !== undefined && !['delete', 'erase'].includes(operationOf.name) ? { outputs: step['outputs'] } : {}
    // (a refusal by a line is one of the rule that this action had)
    const expect = Array.isArray(step['expect']) ? (step['expect'] as unknown[]).filter((one) => !isRow(one)) : []
    const next = { stepId, ...(when === undefined ? {} : { when }), operationId: picked, ...onRecord, ...outputs, ...(expect.length === 0 ? {} : { expect }), ...(end === undefined ? {} : { end }) }
    const name = nameFor(definition, step, next, app.terms)
    onEdit({ definition: setStep(definition, here.index, next) }, { ...(name === stepId ? {} : { renamed: [String(stepId), name] }), chosen: name, aim: { to: 'place', at: `${at}/operationId` } })
  }
  const isNever = (one: Operation): boolean => { const whole = app.pages.get(one.resource)?.operations.get(one.id); return whole !== undefined && neverGiven(whole).length > 0 }
  return (
    <>
      <div data-field={`${at}/operationId`} className="flex min-w-0 flex-col gap-2">
        <label htmlFor={box} className="font-medium">{t('build.action')}</label>
        <NativeSelect id={box} value={id} disabled={isHeld} aria-describedby={isHeld ? `${box}-held` : undefined} onChange={(event) => { choose(event.target.value) }}>
          {!all.some((one) => one.id === id) && <NativeSelectOption value={id}>{id === '' ? t('form.choose') : calledStep(id, app.terms)}</NativeSelectOption>}
          {resources.map((resource) => (
            <NativeSelectOptGroup key={resource} label={titleOf(facts, resource)}>
              {all.filter((one) => one.resource === resource).toSorted((a, b) => order(a) - order(b)).map((one) => <NativeSelectOption key={one.id} value={one.id} disabled={isNever(one)}>{calledStep(one.id, app.terms)}</NativeSelectOption>)}
            </NativeSelectOptGroup>
          ))}
        </NativeSelect>
        {isHeld && <Small id={`${box}-held`}>{t('build.has-undo')}</Small>}
        <FaultsOf of={faultsAt(faults, `${at}/operationId`)} />
      </div>
      {operation !== undefined && <Sends here={here} at={at} names={names} named={named} onPut={onPut} operation={operation} place={place} />}
      {operation !== undefined && <StateLeft here={here} operation={operation} />}
      {operation !== undefined && <OfTheRule key={`${operation.resource} ${operation.name}`} resource={operation.resource} needed={operation.name !== 'get' && isOfOne(operation) ? ['get', operation.name] : [operation.name]} refusals={{ step, at, onPut }} />}
    </>
  )
}

/** What the call is about and what it sends: what it needs is there, and the rest is added field by field. */
function Sends({ here: { step }, at, names, onPut, operation, place }: StepProps & { operation: Operation; place: ReturnType<typeof flowPlace> }) {
  const { app } = useBuild()
  const body = isObject(step['requestBody']) ? step['requestBody'] : {}
  const list = app.terms.listOf(operation.resource)
  const fields = bodyOf(operation)
  const shown = fields.filter(({ name, required }) => required === true || Object.hasOwn(body, name))
  const more = fields.filter((field) => !shown.includes(field))
  const never = neverGiven(operation)
  const send = (name: string, value: unknown, then?: Then) => {
    const next = Object.fromEntries(Object.entries({ ...body, [name]: value }).filter(([, one]) => one !== undefined))
    onPut({ ...step, requestBody: Object.keys(next).length === 0 ? undefined : next }, then)
  }
  const placeAt = (name: string) => `${at}/requestBody/${name}`
  const unknown = Object.keys(body).filter((name) => !fields.some((field) => field.name === name))
  return (
    <>
      {isOfOne(operation) && list !== undefined && (
        <ValueField field={idField(list, t('build.which-record'))} at={`${at}/parameters/id`} value={isObject(step['parameters']) ? step['parameters']['id'] : undefined} names={names} place={place} onTake={(value, isTyped) => { onPut({ ...step, parameters: { id: value } }, isTyped === true ? { typed: `${at}/parameters/id` } : {}) }} />
      )}
      {shown.length > 0 && (
        <Part title={t('build.sends')}>
          <div className="flex min-w-0 flex-col gap-4">
            {shown.map((field) => (
              <ValueField key={field.name} field={field} at={placeAt(field.name)} value={body[field.name]} names={names} place={place} onTake={(value, isTyped) => { send(field.name, value, isTyped === true ? { typed: placeAt(field.name) } : {}) }} onRemove={field.required === true ? undefined : () => { send(field.name, undefined, { aim: { to: 'place', at: `${at}/requestBody` } }) }} />
            ))}
          </div>
        </Part>
      )}
      {unknown.length > 0 && <FaultsOf of={unknown.map((name) => ({ at: placeAt(name), detail: t('build.not-taken', { action: calledAction(operation.name), field: words(name) }), is: 'wrong' as const }))} />}
      {more.length > 0 && (
 <div data-field={`${at}/requestBody`}><NativeSelect aria-label={t('build.add-field')} value="" onChange={(event) => { if (event.target.value !== '') send(event.target.value, {}) }}>
          <NativeSelectOption value="">{t('build.add-field')}</NativeSelectOption>
          {more.map((field) => <NativeSelectOption key={field.name} value={field.name}>{fieldLabel(field)}</NativeSelectOption>)}
        </NativeSelect></div>
      )}
      {never.length === 0 && operation.fields.some(({ writeOnly }) => writeOnly === true) && <Small>{t('build.no-secrets')}</Small>}
    </>
  )
}

/** The states that a record may be in when a wait for it is over, and from which the action does not start: with the press by which the wait ends there as well. */
function StateLeft({ here, operation }: { here: Here; operation: Operation }) {
  const { definition, app, items, onEdit } = useBuild()
  const when = JSON.stringify(here.step['when'] ?? null)
  const waits = heresIn(items).filter(({ index, step }) => index < here.index && isObject(step['wait']) && when.includes(`{"field":"$steps.${String(step['stepId'])}.code","ne":null}`))
  const mine = waits.find(({ step }) => { const record = (step['wait'] as Json)['record']; return isObject(record) && record['resource'] === operation.resource && isObject(here.step['parameters']) && record['id'] === here.step['parameters']['id'] })
  const wait = mine?.step['wait'] as Json | undefined
  const until = statesOf(wait?.['until'])
  const page = app.pages.get(operation.resource)
  const field = page === undefined ? undefined : statesIn(page).find(({ name }) => name === until?.field && name === operation.sets)
  if (mine === undefined || until === undefined || field === undefined || operation.from === undefined) return null
  const left = field.states.filter((state) => !until.states.includes(state) && operation.from?.includes(state) !== true)
  const more = left.filter((state) => field.ends.includes(state))
  if (left.length === 0) return null
  return (
    <div role="note" className="flex min-w-0 flex-col items-start gap-2 rounded-lg border border-warning/50 bg-warning/10 p-3 wrap-anywhere">
      <p>{t('build.left', { action: calledAction(operation.name), states: listText(left.map(words), 'or') })}</p>
      {more.length > 0 && <Button type="button" variant="outline" size="sm" className="h-auto min-h-8 bg-background whitespace-normal" onClick={() => { onEdit({ definition: setStep(definition, mine.index, { ...mine.step, wait: { ...wait, until: untilOf(field.name, field.ends.filter((state) => until.states.includes(state) || more.includes(state))) } }) }, { aim: { to: 'form' }, said: t('build.wait-changed') }) }}>{t('build.end-there', { states: listText(more.map(words)) })}</Button>}
    </div>
  )
}

const isRow = (one: unknown): boolean => isObject(one) && typeof one['row'] === 'string'
interface RefusalsProps {
  step: Json
  at: string
  onPut: StepProps['onPut']
}
/** What the rule in force says of it: that the flow may not, and of a call the lines by which a refusal is one that the flow goes on after. */
function OfTheRule({ resource, needed, refusals }: { resource: string; needed: readonly string[]; refusals?: RefusalsProps }) {
  const { flow, onAway } = useBuild()
  const facts = use(FactsContext)
  const loaded = useLoad(`${RULES}?${new URLSearchParams({ resource, limit: '1' }).toString()}`, readChoice)
  if (loaded.state === 'loading') return <output className="text-muted-foreground">{t('record.loading')}</output>
  const rule = loaded.state === 'ready' ? loaded.data.rule : undefined
  const isHidden = loaded.state === 'failed' ? [401, 403, 404].includes(loaded.problem.status) : rule !== undefined && unreadOf(rule) !== undefined
  if (loaded.state === 'failed' && !isHidden) return <div className="flex flex-col items-start gap-2"><p role="alert">{t('build.rule-unread')}</p><Button type="button" variant="outline" size="sm" onClick={loaded.again}>{t('problem.again')}</Button></div>
  const table = isHidden || rule?.active === undefined ? undefined : member(rule.active.doc, 'table')
  const refused = isHidden ? [] : needed.filter((action) => table === undefined || isRefusedToFlow(table, flow, action))
  const title = titleOf(facts, resource)
  const to = rule === undefined || rule.active === undefined ? undefined : editOfRule(textOf(rule.rule, 'id'))
  return (
    <>
      <Part title={t('build.may-it')}>
        {isHidden ? <Small>{t('build.rule-hidden')}</Small> : refused.length === 0 ? <Small>{t('build.may-maybe')}</Small> : (
          <div role="alert" className="flex min-w-0 flex-col items-start gap-1 rounded-lg border border-warning/50 bg-warning/10 p-3 wrap-anywhere">
            <p>{t('build.may-not-now', { actions: listText(refused.map((one) => (one === 'get' ? t('cell.see') : calledAction(one)))), title })}</p>
            {to !== undefined && <Link to={to} className="inline-block py-1 underline underline-offset-4" onClick={(event) => { if (!event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) { event.preventDefault(); onAway(to) } }}>{t('review.edit', { title })}</Link>}
          </div>
        )}
      </Part>
      {refusals !== undefined && <Refusals {...refusals} table={table} isHidden={isHidden} />}
    </>
  )
}
function Refusals({ step, at, onPut, table, isHidden }: RefusalsProps & { table: unknown; isHidden: boolean }) {
  const expect = Array.isArray(step['expect']) ? (step['expect'] as unknown[]) : []
  const expected = expect.flatMap((one) => (isObject(one) && typeof one['row'] === 'string' ? [one['row']] : []))
  const called = calledIn(table)
  const lines = rowsIn(table).filter((row) => isObject(row['then']) && row['then']['effect'] === 'deny' && textOf(row, 'key') !== '').map((row) => textOf(row, 'key'))
  const all = [...lines, ...expected.filter((key) => !lines.includes(key))]
  const nameOf = (key: string): string => (!lines.includes(key) ? (isHidden ? key : t('build.line-gone', { key })) : all.some((other) => other !== key && lines.includes(other) && called(other) === called(key)) ? `${called(key)} (${key})` : called(key))
  if (all.length === 0) return null
  return (
    <Part title={t('build.refusals')} at={`${at}/expect`}>
      <Small>{t('build.refusals-what')}</Small>
      <Several label={t('build.refusals')} chosen={expected} choices={all.map((key) => ({ value: key, label: nameOf(key) }))} onPick={(key, on) => { const next = on ? [...expect, { row: key }] : expect.filter((one) => !(isObject(one) && one['row'] === key)); onPut({ ...step, expect: next.length === 0 ? undefined : next }) }} />
      {!isHidden && expected.some((key) => !lines.includes(key)) && <p role="alert">{t('build.lines-gone')}</p>}
    </Part>
  )
}

// ---- An arm

function ArmForm({ arm }: { arm: Arm }) {
  const { faults } = useBuild()
  return (
    <>
      <p className="text-muted-foreground">{t(`build.arm-${arm.is}-what`)}</p>
      {arm.is !== 'else' && <ConditionOf target={{ to: 'case', key: arm.key }} at={`/steps/${String(arm.index)}/when`} none={t('box.unsaid')} />}
      <FaultsOf of={faultsAt(faults, `/steps/${String(arm.index)}/when`)} />
      {arm.is !== 'else' && <Small>{t('build.arm-unknown')}</Small>}
    </>
  )
}

/** The form of what is chosen. Its heading has the focus when it opens. */
export function Form({ box }: { box: RefObject<HTMLElement | null> }) {
  const build = useBuild()
  const { chosen, items, definition, onChoose, onAsk, onEdit } = build
  const here = heresIn(items).find(({ key }) => key === chosen)
  const arm = armsIn(items).find(({ key }) => key === chosen)
  const title = here !== undefined ? calledKey(here.key) : arm !== undefined ? t(`build.arm-${arm.is}`) : t('flow.starts')
  const isOnly = here?.arm !== undefined && kindOf(here.step, build.app) === 'open' && heresIn(items).filter((one) => one.arm?.key === here.arm?.key).length === 1
  const take = (edit: Edit) => { onEdit(edit, { chosen: START, aim: { to: 'card' }, said: t('build.step-gone', { name: title }) }) }
  const askToTake = () => {
    if (here === undefined) return
    const readers = readersOf(definition, [String(here.step['stepId'])])
    if (readers.length === 0) take(removeStep(definition, here.index))
    else onAsk({ title: t('build.take-step', { name: title }), body: [t('build.read-by', { names: readers.map((id) => `“${calledKey(id)}”`).join(', ') })], yes: t('build.take-away'), run: () => { take(removeStep(definition, here.index)) } })
  }
  return (
    <section ref={box} data-form tabIndex={-1} aria-label={t('build.form-of', { name: title })} className="@container flex min-w-0 scroll-mt-24 flex-col gap-4 rounded-xl border bg-card p-4 text-sm shadow-xs outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="text-xs text-muted-foreground">{here === undefined ? '' : t('build.step-number', { n: here.index + 1 })}</p>
          <h2 className="text-lg font-semibold wrap-anywhere"><bdi>{title}</bdi></h2>
          {here !== undefined && doesOf(here.step, build.app.terms) !== title && <p className="text-muted-foreground wrap-anywhere">{doesOf(here.step, build.app.terms)}</p>}
        </div>
      </div>
      {here !== undefined ? <StepForm key={here.index} here={here} /> : arm !== undefined ? <ArmForm arm={arm} /> : <StartForm />}
      <div className="flex flex-wrap gap-2 border-t pt-4">
        <Button type="button" size="sm" onClick={() => { onChoose(chosen, { to: 'card' }) }}><Check aria-hidden="true" />{t('box.close')}</Button>
        {here !== undefined && !isOnly && <Button type="button" variant="outline" size="sm" onClick={(event) => { if (event.detail < 2) askToTake() }}><Trash2 aria-hidden="true" />{t('build.take-step-away')}</Button>}
      </div>
    </section>
  )
}

function ComputeForm({ here: { step }, at, names, named, onPut }: StepProps) {
  const { app, draft, faults, onText } = useBuild()
  const [blocked, setBlocked] = useState<string>()
  const cells = step['compute'] as Json
  const id = String(step['stepId'])
  const place = flowPlace(named, app.terms, '')
  const base = at + '/compute'
  const add = () => {
    let name = 'result'
    for (let i = 2; Object.hasOwn(cells, name); i++) name = 'result_' + String(i)
    onPut({ ...step, compute: { ...cells, [name]: {} } }, { aim: { to: 'place', at: base + pointer(name) } })
  }
  return (
    <Part title={t('flow.compute')} at={base}>
      <Small>{t('compute.before')}</Small>
      <FaultsOf of={faults.filter(one => one.at === base)} />
      {Object.entries(cells).map(([name, value]) => {
        const field = base + pointer(name)
        const read = draft.reads.some(site => site.name === `$steps.${id}.${name}`)
        return (
          <div key={name} data-field={field} className="flex min-w-0 flex-col gap-2 rounded-lg border p-3">
            <div className="flex items-start gap-1">
              <CellName name={name} rename={next => draft.renameCell(id, name, next)} take={(text, focus) => { onText(text, focus ? { aim: { to: 'place', at: base + pointer(focus) } } : {}) }} />
              <Button type="button" variant="ghost" size="icon" aria-label={t('compute.remove', { name })} onClick={() => { if (read) { setBlocked(name); return } onPut({ ...step, compute: without(cells, name) }, { aim: { to: 'place', at: base } }) }}><Trash2 aria-hidden="true" /></Button>
            </div>
            {read && blocked === name && <Small>{t('compute.used', { name })}</Small>}
            <FormulaField label={name} names={names} place={place} value={value} onTake={next => { onPut({ ...step, compute: { ...cells, [name]: next } }) }} />
            <FaultsOf of={faultsAt(faults, field)} />
          </div>
        )
      })}
      <Button type="button" variant="outline" disabled={Object.keys(cells).length >= 32} onClick={add}><Plus aria-hidden="true" />{t('compute.new')}</Button>
    </Part>
  )
}

function CellName({ name, rename, take }: { name: string; rename: (next: string) => string | undefined; take: (text: string, focus?: string) => void }) {
  const [held, setHeld] = useState(name)
  const id = useId()
  const next = held === name ? undefined : rename(held)
  const error = held !== name && !next
  return (
    <div className="min-w-0 flex-1">
      <Input aria-label={t('compute.name')} aria-describedby={error ? id : undefined} aria-invalid={error} autoCapitalize="none" value={held}
        onChange={event => { setHeld(event.target.value) }} onBlur={() => { if (next) take(next); else setHeld(name) }}
        onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); if (next) take(next, held) } else if (event.key === 'Escape') setHeld(name) }} />
      {error && <Fault id={id}>{t(/^[a-z][a-z0-9_]{0,39}$/.test(held) ? 'build.name-not' : 'compute.bad')}</Fault>}
    </div>
  )
}
