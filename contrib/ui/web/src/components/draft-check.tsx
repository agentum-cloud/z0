// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useState } from 'react'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { read, type Slot } from '../logic/form'
import { isObject } from '../logic/words'
import { inspectCondition, inspectFlowDraft, keepsNumbers, parseJson } from '../sdk'
import { TimedCallBox } from './timed-call'
import { Button } from './ui/button'
import { Input } from './ui/input'
import { NativeSelect, NativeSelectOption } from './ui/native-select'

type Probe = NonNullable<ReturnType<typeof inspectCondition>>
type Review = NonNullable<ReturnType<typeof inspectFlowDraft>>

function keepLocal(event: React.KeyboardEvent<HTMLInputElement>) {
  if (event.key === 'Enter') event.preventDefault()
}

function Trial({ probe }: { probe: Probe }) {
  const [samples, setSamples] = useState<Record<string, string>>({})
  const [result, setResult] = useState<ReturnType<Probe['trySample']>>()
  const run = () => {
    try {
      setResult(probe.trySample(Object.fromEntries(probe.sources.map(key => [key, parseJson(samples[key] ?? '')]))))
    } catch {
      setResult('invalid')
    }
  }
  return (
    <div className="space-y-2">
      <p>{t('trial.sample')}</p>
      {probe.sources.map(key => (
        <label key={key} className="block wrap-anywhere">
          <code>{key}</code>
          <Input onKeyDown={keepLocal} value={samples[key] ?? ''} onChange={event => {
            setSamples({ ...samples, [key]: event.currentTarget.value })
            setResult(undefined)
          }} />
        </label>
      ))}
      <Button type="button" variant="outline" onClick={run}>{t('trial.run')}</Button>
      <output className="block">{result !== undefined && t('trial.' + result)}</output>
    </div>
  )
}

function Rename({ review, apply }: { review: Review; apply: (value: string) => void }) {
  const [from, setFrom] = useState(review.steps[0] ?? '')
  const [to, setTo] = useState('')
  const plan = review.rename(from, to)
  return (
    <div className="space-y-2">
      <p>{t('trial.reads')}</p>
      <ul>{review.reads.map(site => <li key={site.pointer}><code>{site.pointer} → {site.name}</code></li>)}</ul>
      <label className="block">
        {t('trial.step')}
        <NativeSelect value={from} onChange={e => { setFrom(e.currentTarget.value) }}>
          {review.steps.map(id => <NativeSelectOption value={id} key={id}>{id}</NativeSelectOption>)}
        </NativeSelect>
      </label>
      <label className="block">
        {t('trial.new')}
        <Input onKeyDown={keepLocal} autoComplete="off" value={to} onChange={e => { setTo(e.currentTarget.value) }} />
      </label>
      {to !== '' && <div aria-live="polite">{plan === undefined ? t('trial.name') : (
        <ul>{plan.edits.map(edit => <li key={edit.pointer}><code>{edit.pointer} · {edit.before} → {edit.after}</code></li>)}</ul>
      )}</div>}
      {plan && <Button type="button" variant="outline" onClick={() => { apply(plan.text) }}>{t('trial.apply')}</Button>}
    </div>
  )
}

function Checks({ text, slot, change }: { text: string; slot: Slot; change: (text: string) => void }) {
  const [undo, setUndo] = useState<{ before: string; after: string }>()
  if (!keepsNumbers || text.length > 65536) return null
  const draft = read(slot, text).value
  const review = inspectFlowDraft(text)
  if (!isObject(draft) || !Array.isArray(draft['steps']) || !review) return null
  const trials = draft['steps'].flatMap((step: unknown, index) => {
    if (!isObject(step) || step['when'] === undefined) return []
    const probe = inspectCondition(step['when'])
    return probe ? [{ at: '/steps/' + String(index) + '/when', probe }] : []
  })
  return (
    <details className="space-y-3 text-sm wrap-anywhere">
      <summary className="cursor-pointer font-medium">{t('trial.summary')}</summary>
      <p>{t('trial.local')}</p>
      <Rename key={text} review={review} apply={after => { setUndo({ before: text, after }); change(after) }} />
      {undo?.after === text && <Button type="button" variant="outline" onClick={() => { change(undo.before); setUndo(undefined) }}>{t('trial.undo')}</Button>}
      <div key={text} className="space-y-2">
        {trials.map(({ at, probe }) => (
          <details key={at}>
            <summary className="cursor-pointer">{at}</summary>
            <Trial probe={probe} />
          </details>
        ))}
      </div>
    </details>
  )
}

interface DraftProps { collection: string; slot: Slot; text: string; change: (text: string) => void }
const isOfFlow = ({ collection, slot }: DraftProps) => collection.endsWith('/flow_versions') && slot.field.name === 'definition'

/** What builds the draft of a flow, before the box of its text. */
export function DraftBuild(props: DraftProps) {
  const me = use(MeContext)
  return isOfFlow(props) ? <TimedCallBox key={me.id} text={props.text} change={props.change} /> : null
}

/** The draft of a flow, looked at where it is typed. (A rule is tried by the service, on its page.) */
export function DraftCheck(props: DraftProps) {
  const me = use(MeContext)
  return isOfFlow(props) ? <Checks key={me.id} slot={props.slot} text={props.text} change={props.change} /> : null
}
