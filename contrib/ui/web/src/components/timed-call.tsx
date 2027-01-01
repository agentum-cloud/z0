// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Compose a wait and its timeout action in the same definition as the version form.
// The catalogue supplies the state transitions and says what a flow may do. Only the author can grant the flow permission.
import { useId, useMemo, useRef, useState } from 'react'
import { t } from '../i18n'
import { calledAction } from '../logic/approvals'
import { type Catalogue, type ResourcePage, useAskAgain, useCatalogue, useResource } from '../logic/catalogue'
import { durationText } from '../logic/duration'
import { fieldLabel, member, textOf, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { heldOf, taken } from '../logic/rule-edit'
import { RULES, readChoice, unreadOf } from '../logic/rule-read'
import { calledIn, duration, isObject, joined, plain, rowsIn } from '../logic/words'
import { type Hypermedia, type TimedCall, canonicalJson, inspectTimedCall, timedCallDefinition } from '../sdk'
import { Several } from './choices'
import { DurationInput } from './duration-input'
import { Fault } from './fault'
import { Question } from './question'
import { RefPicker } from './ref-picker'
import { Button } from './ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from './ui/dialog'
import { NativeSelect, NativeSelectOption } from './ui/native-select'

const EMPTY: TimedCall = { resource: '', field: '', until: [], timeout: '72h', operation: '', refusal: '', waitId: 'waiting', callId: 'on_timeout' }
const SPAN = { at: '', is: 'span' } as const
/** The longest that the engine waits (MaxWait of internal/flow). */
const LONGEST = 90 * 86_400_000
const read = (hm: Hypermedia, path: string, signal: AbortSignal) => hm.get(path, { signal })
const either = (names: readonly string[]): string => plain(joined(names.map((name) => [name]), 'or'))

/** What is wrong with how long it waits, and the milliseconds where nothing is. */
function waitOf(timeout: string): { readonly ms: number; readonly fault?: string } {
  const ms = duration(timeout) === undefined ? 0 : Number(heldOf(SPAN, timeout))
  return ms <= 0 ? { ms, fault: t('edit.fault-span') } : ms > LONGEST ? { ms, fault: t('check.too-large', { max: durationText(LONGEST) }) } : { ms }
}

/** The resources whose new records start a flow and have an action to call. */
const startsIn = ({ operations, resources }: Catalogue): readonly string[] => {
  const all = [...operations.values()]
  return all.filter(({ name, flow, resource }) => name === 'create' && flow.includes('start') && resources.has(resource) && all.some((one) => one.resource === resource && one.to !== undefined && one.flow.includes('step'))).map(({ resource }) => resource)
}

/** The fields that an action changes, each once with its states, and the actions that need nothing but the record. */
function choicesIn({ fields, operations }: ResourcePage) {
  const moves = [...operations.values()].flatMap((one) => (one.sets === undefined || one.to === undefined ? [] : [{ ...one, sets: one.sets, to: one.to }]))
  return {
    fields: [...new Set(moves.map(({ sets }) => sets))].map((name) => {
      const field = fields.find((one) => one.name === name)
      const among = field?.options
      const states = Array.isArray(among) ? (among as readonly unknown[]).map(String) : [...new Set(moves.filter(({ sets }) => sets === name).flatMap(({ from = [], to }) => [...from, to]))]
      // (a wait for the state that a new record has would be over as it begins)
      return { name, label: field === undefined ? words(name) : fieldLabel(field), states, ends: states.filter((state) => state !== field?.default) }
    }),
    calls: moves.filter(({ op, flow, fields: asks }) => op === 'patch' && flow.includes('step') && !asks.some(({ required }) => required === true)),
  }
}

/** Whether the form can show the whole of a definition: each of its choices is one that the form offers. */
function isShown(plan: TimedCall, page: ResourcePage): boolean {
  const { fields, calls } = choicesIn(page)
  const ends = fields.find(({ name }) => name === plan.field)?.ends ?? []
  return plan.until.length > 0 && plan.until.every((state) => ends.includes(state)) && calls.some(({ id }) => id === plan.operation) && waitOf(plan.timeout).fault === undefined
}

function Unread({ says, again }: { says: string; again: () => void }) {
  return (
    <div className="space-y-2">
      <p role="alert">{says}</p>
      {/* (the button goes with what it is about, and the part around it takes the focus) */}
      <Button type="button" variant="outline" size="sm" onClick={(event) => { event.currentTarget.parentElement?.closest<HTMLElement>('[tabindex="-1"]')?.focus(); again() }}>{t('problem.again')}</Button>
    </div>
  )
}

function Sample({ path, plan }: { path: string; plan: TimedCall }) {
  const record = useLoad(path, read)
  const state = record.state === 'ready' ? member(record.data, plan.field) : undefined
  return (
    <output className="block rounded-lg bg-muted p-3 text-sm">
      {record.state === 'loading' ? t('record.loading') : typeof state !== 'string' ? t('timed.hidden') :
        plan.until.includes(state) ? t('timed.already') : t('timed.pending', { state: words(state), duration: durationText(waitOf(plan.timeout).ms) })}
    </output>
  )
}

function Preview({ list, plan }: { list: string; plan: TimedCall }) {
  const [id, setId] = useState('')
  const picker = useId()
  return (
    <div className="space-y-2">
      <label htmlFor={picker} className="font-medium">{t('timed.sample')}</label>
      <p className="text-muted-foreground">{t('timed.viewer')}</p>
      <RefPicker id={picker} field={{ name: 'id', type: 'ref', options: { href: list, value: 'id' } }} value={id} onChange={setId} empty />
      {id !== '' && <Sample path={list + '/' + encodeURIComponent(id)} plan={plan} />}
    </div>
  )
}

function Refusal({ plan: { resource, refusal }, choose }: { plan: TimedCall; choose: (key: string) => void }) {
  const loaded = useLoad(RULES + '?' + new URLSearchParams({ resource, limit: '1' }).toString(), readChoice)
  if (loaded.state === 'loading') return <output>{t('record.loading')}</output>
  const rule = loaded.state === 'ready' ? loaded.data.rule : undefined
  if (loaded.state === 'failed' ? [401, 403, 404].includes(loaded.problem.status) : rule !== undefined && unreadOf(rule) !== undefined) return <p>{t(refusal === '' ? 'timed.rule-hidden' : 'timed.rule-kept', { key: refusal })}</p>
  if (loaded.state === 'failed') return <Unread says={t('timed.rule-unread')} again={loaded.again} />
  const table = rule?.active === undefined ? undefined : member(rule.active.doc, 'table')
  const called = calledIn(table)
  const rows = rowsIn(table).filter((row) => isObject(row['then']) && row['then']['effect'] === 'deny' && textOf(row, 'key') !== '').map((row) => ({ key: textOf(row, 'key'), name: called(textOf(row, 'key')) }))
  const isGone = refusal !== '' && !rows.some(({ key }) => key === refusal)
  if (!isGone && rows.length === 0) return null
  return (
    <div className="space-y-2">
      <label className="grid gap-2 font-medium">{t('timed.row')}
        <NativeSelect value={refusal} onChange={(event) => { choose(event.currentTarget.value) }}>
          <NativeSelectOption value="">{t('timed.unexpected')}</NativeSelectOption>
          {isGone && <NativeSelectOption value={refusal}>{t('timed.unknown', { key: refusal })}</NativeSelectOption>}
          {rows.map(({ key, name }) => <NativeSelectOption key={key} value={key}>{rows.some((other) => other.key !== key && other.name === name) ? `${name} (${key})` : name}</NativeSelectOption>)}
        </NativeSelect>
      </label>
      {isGone && <p role="alert">{t('timed.gone', { key: refusal })}</p>}
    </div>
  )
}

function Builder({ plan, set }: { plan: TimedCall; set: (plan: TimedCall) => void }) {
  const [at, select] = useState(0)
  const catalogue = useCatalogue()
  const details = useResource(plan.resource || undefined)
  const again = useAskAgain()
  const part = useRef<HTMLDivElement>(null)
  const how = useId()
  const starts = catalogue === undefined || catalogue === 'failed' ? [] : startsIn(catalogue)
  const list = catalogue === undefined || catalogue === 'failed' ? undefined : catalogue.resources.get(plan.resource)?.path
  const { fields, calls } = details === undefined || details === 'failed' ? { fields: [], calls: [] } : choicesIn(details)
  const field = fields.find(({ name }) => name === plan.field) ?? (fields.length === 1 ? fields[0] : undefined)
  const call = calls.find(({ id }) => id === plan.operation)
  const wait = waitOf(plan.timeout)
  const ends = field !== undefined && plan.until.length > 0
  /** The states in which a record may still be when the time is up, and from which the action does not start. */
  const left = field === undefined || call?.from === undefined || call.sets !== field.name ? [] : field.states.filter((state) => !plan.until.includes(state) && call.from?.includes(state) !== true)
  const more = left.filter((state) => field?.ends.includes(state))
  const endsAt = (until: readonly string[]) => { set({ ...plan, field: field?.name ?? '', until: field?.ends.filter((state) => until.includes(state)) ?? [] }) }
  const titles = [t('timed.create'), t('timed.wait'), t('timed.after')]
  const labels = [plan.resource && words(plan.resource), ends && wait.fault === undefined && either(plan.until.map(words)) + ' · ' + durationText(wait.ms), call && calledAction(call.name)]
  return (
    <div className="grid min-w-0 gap-4 text-sm sm:grid-cols-[2fr_3fr]">
      <ol className="min-w-0 rounded-xl bg-muted/50 p-4">
        {titles.map((title, i) => (
          <li key={title}>
            {i > 0 && <div className="ml-6 h-5 border-l-2" />}
            <button type="button" aria-current={at === i ? 'step' : undefined} onClick={() => { select(i) }} className="flex w-full items-start gap-3 rounded-lg border bg-background p-3 text-left shadow-xs hover:bg-accent aria-current:border-primary">
              <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-muted text-xs">{i+1}</span>
              <span className="min-w-0 wrap-anywhere"><span className="block font-medium">{title}</span><span className="text-muted-foreground">{labels[i] || t('form.choose')}</span></span>
            </button>
          </li>
        ))}
      </ol>
      <div ref={part} tabIndex={-1} className="min-w-0 space-y-4 rounded-lg p-2 outline-none focus-visible:ring-2 focus-visible:ring-ring">
        {catalogue === 'failed' || details === 'failed' ? <Unread says={t('timed.unread')} again={again} /> : catalogue === undefined ? <p>{t('record.loading')}</p> : at === 0 ? (
          <>
            <label className="grid gap-2 font-medium">{t('timed.resource')}
              <NativeSelect value={plan.resource} onChange={(event) => { set({ ...EMPTY, timeout: plan.timeout, resource: event.currentTarget.value, waitId: plan.waitId, callId: plan.callId }) }}>
                <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
                {starts.map((resource) => <NativeSelectOption key={resource} value={resource}>{words(resource)}</NativeSelectOption>)}
              </NativeSelect>
            </label>
            <p>{t(starts.length === 0 ? 'timed.no-start' : 'timed.snapshot')}</p>
            <Button type="button" variant="outline" disabled={!list} onClick={() => { select(1) }}>{t('timed.wait')}</Button>
          </>
        ) : !list ? <p>{t('timed.pick')}</p> : details === undefined ? <p>{t('record.loading')}</p> : at === 1 ? (
          <>
            {fields.length > 1 && (
              <label className="grid gap-2 font-medium">{t('timed.field')}
                <NativeSelect value={field?.name ?? ''} onChange={(event) => { set({ ...plan, field: event.currentTarget.value, until: [] }) }}>
                  <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
                  {fields.map(({ name, label }) => <NativeSelectOption key={name} value={name}>{label}</NativeSelectOption>)}
                </NativeSelect>
              </label>
            )}
            {field !== undefined && (
              <div className="space-y-2">
                <p className="font-medium">{t('timed.until')} · {field.label}</p>
                <Several label={t('timed.until')} chosen={plan.until} choices={field.ends.map((value) => ({ value, label: words(value) }))} onPick={(state, on) => { endsAt(on ? [...plan.until, state] : plan.until.filter((one) => one !== state)) }} />
              </div>
            )}
            <fieldset aria-describedby={wait.fault === undefined ? undefined : how} className="space-y-2">
              <legend className="font-medium">{t('timed.hours')}</legend>
              <DurationInput field={{ name: 'timeout', type: 'duration', minimum: 1000, maximum: LONGEST }} held={heldOf(SPAN, plan.timeout)} onChange={(next) => { const got = taken(SPAN, next, EMPTY.timeout); set({ ...plan, timeout: 'fault' in got ? '' : String(got.value) }) }} onBlur={() => undefined} inputRef={null} invalid={wait.fault !== undefined} needed />
              {wait.fault !== undefined && <Fault id={how}>{wait.fault}</Fault>}
            </fieldset>
            <p>{t('timed.stop')}</p>
            <Button type="button" variant="outline" disabled={!ends || wait.fault !== undefined} onClick={() => { select(2) }}>{t('timed.after')}</Button>
          </>
        ) : !ends ? <p>{t('timed.choose-state')}</p> : (
          <>
            <label className="grid gap-2 font-medium">{t('timed.action')}
              <NativeSelect value={call?.id ?? ''} onChange={(event) => { set({ ...plan, operation: event.currentTarget.value, refusal: '' }) }}>
                <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
                {calls.map(({ id, name }) => <NativeSelectOption key={id} value={id}>{calledAction(name)}</NativeSelectOption>)}
              </NativeSelect>
            </label>
            {calls.length === 0 && <p>{t('timed.none')}</p>}
            {call !== undefined && left.length > 0 && (
              <div role="note" className="space-y-2 rounded-lg border border-warning/50 bg-warning/10 p-3">
                <p>{t('timed.left', { action: calledAction(call.name), states: either(left.map(words)) })}</p>
                {more.length > 0 && <Button type="button" variant="outline" size="sm" className="h-auto min-h-8 bg-background whitespace-normal" onClick={() => { part.current?.focus(); endsAt([...plan.until, ...more]) }}>{t('timed.add', { states: plain(joined(more.map((state) => [words(state)]), 'and')) })}</Button>}
              </div>
            )}
            <p>{t('timed.permission')}</p>
            {call !== undefined && <Refusal plan={plan} choose={(refusal) => { set({ ...plan, refusal }) }} />}
            {call !== undefined && wait.fault === undefined && <Preview plan={plan} list={list} />}
          </>
        )}
      </div>
    </div>
  )
}

export function TimedCallBox({ text, change }: { text: string; change: (value: string) => void }) {
  const [plan, set] = useState<TimedCall>()
  const [asking, setAsking] = useState(false)
  const isNew = text.trim() === ''
  const saved = useMemo(() => (isNew ? undefined : inspectTimedCall(text)), [isNew, text])
  const catalogue = useCatalogue(saved !== undefined)
  const isThere = saved !== undefined && catalogue !== undefined && catalogue !== 'failed' && startsIn(catalogue).includes(saved.resource)
  const details = useResource(isThere ? saved.resource : undefined)
  const again = useAskAgain()
  const initial = saved ?? EMPTY
  const isChanged = plan !== undefined && canonicalJson(plan) !== canonicalJson(initial)
  const leave = () => { set(undefined) }
  // (what is open stays, whatever the page reads meanwhile)
  if (!isNew && plan === undefined) {
    if (saved === undefined) return null
    if (catalogue === 'failed' || details === 'failed') return <div tabIndex={-1} className="text-sm outline-none"><Unread says={t('timed.unread')} again={again} /></div>
    if (details === undefined || !isShown(saved, details)) return null
  }
  const ready = plan !== undefined && plan.operation !== '' && plan.until.length > 0 && waitOf(plan.timeout).fault === undefined
  return (
    <>
      <Dialog open={plan !== undefined} onOpenChange={(next) => { if (next) set(initial); else if (isChanged) setAsking(true); else leave() }}>
        <DialogTrigger asChild><Button type="button" variant="outline" className="self-start">{t(isNew ? 'timed.build' : 'timed.edit')}</Button></DialogTrigger>
        <DialogContent showCloseButton={false} className="max-h-[90dvh] overflow-y-auto sm:max-w-3xl">
          <DialogHeader>
            <DialogTitle>{t('timed.title')}</DialogTitle>
            <DialogDescription>{t('timed.about')}</DialogDescription>
          </DialogHeader>
          {plan !== undefined && <Builder plan={plan} set={set} />}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={leave}>{t('timed.leave')}</Button>
            <Button type="button" disabled={!ready} onClick={() => {
              if (plan !== undefined && isChanged) change(JSON.stringify(timedCallDefinition(plan), null, 2))
              leave()
            }}>{t('timed.use')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      {asking && <Question saying={{ title: t('box.leave'), body: t('timed.leave-what'), away: t('expr.stay'), next: { label: t('box.leave-yes'), removes: true, run: leave } }} onAway={() => { setAsking(false) }} />}
    </>
  )
}
