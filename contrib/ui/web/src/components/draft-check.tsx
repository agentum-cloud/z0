// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useState } from 'react'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { read, type Slot } from '../logic/form'
import { isObject } from '../logic/words'
import { inspectCondition, inspectFlowDraft, keepsNumbers, parseJson } from '../sdk'
import { Button } from './ui/button'
import { Input } from './ui/input'
import { NativeSelect, NativeSelectOption } from './ui/native-select'

type Probe = NonNullable<ReturnType<typeof inspectCondition>>
type Review = NonNullable<ReturnType<typeof inspectFlowDraft>>

function keepLocal(event: React.KeyboardEvent<HTMLInputElement>) {
  if (event.key === 'Enter') event.preventDefault()
}

function Trial({ probe, flow }: { probe: Probe; flow: boolean }) {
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
      <p>{t(flow ? 'trial.sample' : 'trial.policy')}</p>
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
      <output className="block">{result !== undefined && t(result === 'invalid' && !flow ? 'trial.number' : 'trial.' + result)}</output>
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

function Checks({ flow, text, slot, change }: { flow: boolean; text: string; slot: Slot; change: (text: string) => void }) {
  const [undo, setUndo] = useState<{ before: string; after: string }>()
  if (!keepsNumbers || text.length > 65536) return null
  const draft = read(slot, text).value
  if (!isObject(draft)) return null
  const rows: unknown = flow ? draft['steps'] : draft['rows']
  if (!Array.isArray(rows)) return null
  const review = flow ? inspectFlowDraft(text) : undefined
  if (flow ? !review : !Array.isArray(draft['inputs'])) return null
  const trials = rows.flatMap((row: unknown, index) => {
    if (!isObject(row) || row['when'] === undefined) return []
    const probe = inspectCondition(row['when'], flow ? undefined : draft['inputs'])
    return probe ? [{ at: (flow ? '/steps/' : '/rows/') + String(index) + '/when', probe }] : []
  })
  if (!review && trials.length === 0) return null
  return (
    <details className="space-y-3 text-sm wrap-anywhere">
      <summary className="cursor-pointer font-medium">{t('trial.summary')}</summary>
      <p>{t('trial.local')}</p>
      {review && <Rename key={text} review={review} apply={after => { setUndo({ before: text, after }); change(after) }} />}
      {undo?.after === text && <Button type="button" variant="outline" onClick={() => { change(undo.before); setUndo(undefined) }}>{t('trial.undo')}</Button>}
      <div key={text} className="space-y-2">
        {trials.map(({ at, probe }) => (
          <details key={at}>
            <summary className="cursor-pointer">{at}</summary>
            <Trial flow={flow} probe={probe} />
          </details>
        ))}
      </div>
    </details>
  )
}

export function DraftCheck({ collection, slot, text, change }: { collection: string; slot: Slot; text: string; change: (text: string) => void }) {
  const me = use(MeContext)
  const flow = collection.endsWith('/flow_versions') && slot.field.name === 'definition'
  if (!flow && !(collection.endsWith('/decision_versions') && slot.field.name === 'table')) return null
  return <Checks key={me.id} flow={flow} slot={slot} text={text} change={change} />
}
