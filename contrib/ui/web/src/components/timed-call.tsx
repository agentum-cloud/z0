// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Compose a wait and its timeout action in the same definition as the version form.
// The catalogue supplies the state transitions. Only the author can grant the flow permission.
import { useId, useState } from 'react'
import { t } from '../i18n'
import { useCatalogue, useResource } from '../logic/catalogue'
import { member, textOf, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { readChoice, RULES } from '../logic/rule-read'
import { isObject, rowsIn } from '../logic/words'
import { type Hypermedia, type TimedCall, inspectTimedCall, timedCallDefinition } from '../sdk'
import { RefPicker } from './ref-picker'
import { Button } from './ui/button'
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from './ui/dialog'
import { Input } from './ui/input'
import { NativeSelect, NativeSelectOption } from './ui/native-select'

const empty: TimedCall = { resource: '', field: '', until: '', timeout: '72h', operation: '', refusal: '', waitId: 'waiting', callId: 'on_timeout' }
const read = (hm: Hypermedia, path: string, signal: AbortSignal) => hm.get(path, { signal })

function Sample({ path, plan }: { path: string; plan: TimedCall }) {
  const record = useLoad(path, read)
  const state = record.state === 'ready' ? member(record.data, plan.field) : undefined
  return (
    <output className="block rounded-lg bg-muted p-3 text-sm">
      {record.state === 'loading' ? t('record.loading') : typeof state !== 'string' ? t('timed.hidden') :
        state === plan.until ? t('timed.already') : t('timed.pending', { state: words(state), duration: plan.timeout })}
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

function Refusal({ plan, choose }: { plan: TimedCall; choose: (key: string) => void }) {
  const rule = useLoad(RULES + '?' + new URLSearchParams({ resource: plan.resource, limit: '1' }).toString(), readChoice)
  const active = rule.state === 'ready' ? rule.data.rule?.active?.doc : undefined
  const rows = rowsIn(active && member(active, 'table')).filter(row => isObject(row['then']) && row['then']['effect'] === 'deny' && textOf(row, 'key') !== '')
  const missing = plan.refusal !== '' && !rows.some(row => row['key'] === plan.refusal)
  if (!missing && rows.length === 0) return null
  const choices = rows.map(row => ({ key: textOf(row, 'key'), title: textOf(row, 'title') }))
  return (
    <label className="grid gap-2">{t('timed.row')}
      <NativeSelect value={plan.refusal} onChange={e => { choose(e.currentTarget.value) }}>
        <NativeSelectOption value="">{t('timed.unexpected')}</NativeSelectOption>
        {missing && <NativeSelectOption value={plan.refusal}>{t('timed.unknown', { key: plan.refusal })}</NativeSelectOption>}
        {choices.map(({ key, title }) => <NativeSelectOption key={key} value={key}>{title ? title + ' (' + key + ')' : key}</NativeSelectOption>)}
      </NativeSelect>
    </label>
  )
}

function Builder({ initial, apply }: { initial: TimedCall; apply: (plan: TimedCall) => void }) {
  const [plan, set] = useState(initial)
  const [at, select] = useState(0)
  const catalogue = useCatalogue()
  const details = useResource(plan.resource || undefined)
  const all = catalogue && catalogue !== 'failed' ? [...catalogue.operations.values()] : []
  const creates = all.filter(op => op.name === 'create' && all.some(a => a.resource === op.resource && a.to !== undefined))
  const actions = details && details !== 'failed' ? [...details.operations.values()].filter(op => op.sets && op.to && op.op === 'patch') : []
  const wait = actions.find(a => a.sets === plan.field && a.to === plan.until)
  const calls = actions.filter(a => a.takes.length === 0 && a.fields.length === 0 && (a.sets !== plan.field || a.to !== plan.until))
  const call = calls.find(a => a.id === plan.operation)
  const list = catalogue && catalogue !== 'failed' ? catalogue.resources.get(plan.resource)?.path : undefined
  const valid = /^[1-9][0-9]{0,3}h$/.test(plan.timeout) && Number(plan.timeout.slice(0, -1)) <= 2160
  const ready = Boolean(wait && call && list && valid && creates.some(op => op.resource === plan.resource))
  const titles = [t('timed.create'), t('timed.wait'), t('timed.after')]
  const labels = [plan.resource && words(plan.resource), wait && words(plan.until) + ' · ' + plan.timeout, call && words(call.name)]
  return (
    <>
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
        <div className="min-w-0 space-y-4 p-2">
          {((plan.resource && catalogue && !creates.some(op => op.resource === plan.resource)) ||
            (details && ((plan.field && !wait) || (plan.operation && !call)))) && <p role="alert">{t('timed.stale')}</p>}
          {at === 0 && <>
            <label className="grid gap-2 font-medium">{t('timed.resource')}
              <NativeSelect value={plan.resource} onChange={e => { set({ ...empty, resource: e.currentTarget.value, waitId: plan.waitId, callId: plan.callId }) }}>
                <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
                {creates.map(op => <NativeSelectOption key={op.id} value={op.resource}>{words(op.resource)}</NativeSelectOption>)}
              </NativeSelect>
            </label>
            <p>{catalogue === 'failed' ? t('timed.unavailable') : catalogue === undefined ? t('record.loading') : creates.length === 0 ? t('timed.none') : t('timed.snapshot')}</p>
            <Button type="button" variant="outline" disabled={!list} onClick={() => { select(1) }}>{t('timed.wait')}</Button>
          </>}
          {at !== 0 && !list ? <p>{t('timed.pick')}</p> : at !== 0 && !actions.length ? <p>{details === undefined ? t('record.loading') : t('timed.unavailable')}</p> : null}
          {at === 1 && actions.length > 0 && <>
            <label className="grid gap-2 font-medium">{t('timed.until')}
              <NativeSelect value={wait?.id ?? ''} onChange={e => {
                const choice = actions.find(a => a.id === e.currentTarget.value)
                set({ ...plan, field: choice?.sets ?? '', until: choice?.to ?? '', operation: '', refusal: '' })
              }}>
                <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
                {actions.map(op => <NativeSelectOption key={op.id} value={op.id}>{words(op.sets ?? '')} · {words(op.to ?? '')}</NativeSelectOption>)}
              </NativeSelect>
            </label>
            <label className="grid gap-2 font-medium">{t('timed.hours')}
              <Input inputMode="numeric" value={plan.timeout.slice(0, -1)} aria-invalid={!valid} onChange={e => { set({ ...plan, timeout: e.currentTarget.value + 'h' }) }} />
            </label>
            {!valid && <p role="alert">{t('timed.duration')}</p>}
            <p>{t('timed.stop')}</p>
            <Button type="button" variant="outline" disabled={!wait || !valid} onClick={() => { select(2) }}>{t('timed.after')}</Button>
          </>}
          {at === 2 && actions.length > 0 && (!wait ? <p>{t('timed.choose-state')}</p> : <>
            <label className="grid gap-2 font-medium">{t('timed.action')}
              <NativeSelect value={call?.id ?? ''} onChange={e => { set({ ...plan, operation: e.currentTarget.value, refusal: '' }) }}>
                <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
                {calls.map(op => <NativeSelectOption key={op.id} value={op.id}>{words(op.name)}</NativeSelectOption>)}
              </NativeSelect>
            </label>
            {calls.length === 0 && <p>{t('timed.none')}</p>}
            <p>{t('timed.permission')}</p>
            {call && <Refusal plan={plan} choose={refusal => { set({ ...plan, refusal }) }} />}
            {ready && list && <Preview plan={plan} list={list} />}
          </>)}
        </div>
      </div>
      <DialogFooter>
        <DialogClose asChild><Button type="button" variant="outline">{t('timed.leave')}</Button></DialogClose>
        <Button type="button" disabled={!ready} onClick={() => { apply(plan) }}>{t('timed.use')}</Button>
      </DialogFooter>
    </>
  )
}

export function TimedCallBox({ text, change }: { text: string; change: (value: string) => void }) {
  const [open, show] = useState(false)
  const initial = text.trim() === '' ? empty : inspectTimedCall(text)
  if (!initial || !/^[1-9][0-9]{0,3}h$/.test(initial.timeout)) return null
  return (
    <Dialog open={open} onOpenChange={show}>
      <DialogTrigger asChild><Button type="button" variant="outline">{t(initial === empty ? 'timed.build' : 'timed.edit')}</Button></DialogTrigger>
      <DialogContent showCloseButton={false} className="max-h-[90dvh] overflow-y-auto sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>{t('timed.title')}</DialogTitle>
          <DialogDescription>{t('timed.about')}</DialogDescription>
        </DialogHeader>
        <Builder initial={initial} apply={plan => { change(JSON.stringify(timedCallDefinition(plan))); show(false) }} />
      </DialogContent>
    </Dialog>
  )
}
