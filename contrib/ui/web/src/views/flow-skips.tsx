// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useCallback, useId, useState } from 'react'
import { Link } from '../components/link'
import { RefPicker } from '../components/ref-picker'
import { NativeSelect } from '../components/ui/native-select'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { FactsContext, resourceAt } from '../logic/facts'
import { member, textOf } from '../logic/fields'
import { startedBy, triggerOf } from '../logic/flow-words'
import { useLoad } from '../logic/load'
import { readRule } from '../logic/rule-read'
import type { Doc, Hypermedia } from '../sdk'

function Choose({ list, label, value, change }: { list: string; label: string; value: string; change: (id: string) => void }) {
  const id = useId()
  return (
    <div className="grid gap-1">
      <label htmlFor={id}>{label}</label>
      <RefPicker id={id} field={{ name: 'id', type: 'ref', label, options: { href: list, value: 'id' } }} value={value} empty onChange={change} />
    </div>
  )
}

function History({ href, record }: { href: string; record: string }) {
  const read = useCallback((hm: Hypermedia, path: string, signal: AbortSignal) => hm.flowSkips({ method: 'POST', href: path }, { record_id: record }, { signal }), [record])
  const result = useLoad(href, read)
  if (result.state === 'loading') return <output>{t('record.loading')}</output>
  if (result.state === 'failed') return <p>{t('review.unknown')}</p>
  if (result.data.items.length === 0) return <p>{t('skips.empty')}</p>
  return (
    <ul className="grid gap-2">
      {result.data.items.map(({ at, reason }, index) => (
        <li key={JSON.stringify([at, index])}><time className="text-muted-foreground" dateTime={at}>{timeText(at)}</time> {t(reason === 'live_run' ? 'skips.live' : reason === 'not_matched' ? 'skips.conditions' : 'skips.unread')}</li>
      ))}
    </ul>
  )
}

function Results({ version, record }: { version: Doc; record: string }) {
  const control = version._controls?.['skips']
  const { id } = use(MeContext)
  return control?.method === 'POST' ? <History key={JSON.stringify([id, control.href, record])} href={control.href} record={record} /> : null
}

export function VersionSkips({ version }: { version: Doc }) {
  const [record, setRecord] = useState('')
  const list = use(FactsContext).called.get(startedBy(triggerOf(member(version, 'definition'))))
  if (list === undefined || version._controls?.['skips']?.method !== 'POST') return null
  return (
    <section className="grid gap-2">
      <h3 className="font-medium">{t('skips.title')}</h3>
      <Choose list={list.path} label={t('skips.choose', { name: list.one })} value={record} change={setRecord} />
      {record !== '' && <Results version={version} record={record} />}
    </section>
  )
}

const getVersion = (hm: Hypermedia, path: string, signal: AbortSignal) => hm.get(path, { signal })

function OnVersion({ path, record }: { path: string; record: string }) {
  const result = useLoad(path, getVersion)
  if (result.state === 'loading') return <output>{t('record.loading')}</output>
  if (result.state === 'failed' || result.data._controls?.['skips'] === undefined) return <p>{t('review.unknown')}</p>
  return <><Results version={result.data} record={record} /><Link className="py-1 underline" to={path}>{t('skips.open')}</Link></>
}

function Versions({ flow, resource, record }: { flow: string; resource: string; record: string }) {
  const read = useLoad(`/flows/${flow}`, readRule)
  const [chosen, choose] = useState('')
  if (read.state === 'loading') return <output>{t('record.loading')}</output>
  if (read.state === 'failed' || read.data.versions === undefined) return <p>{t('review.unknown')}</p>
  const versions = read.data.versions.filter(({ doc }) => startedBy(triggerOf(member(doc, 'definition'))) === resource)
  const id = chosen || versions.find((v) => v.id === read.data.active?.id)?.id || versions[0]?.id
  if (id === undefined) return <p>{t('skips.empty')}</p>
  return (
    <>
      <NativeSelect aria-label={t('skips.version')} value={id} onChange={(event) => { choose(event.target.value) }}>
        {versions.map((v) => {
          const label = v.number === undefined ? t('skips.when', { time: timeText(textOf(v.doc, 'created_at')) }) : t('skips.number', { number: v.number })
          return <option key={v.id} value={v.id}>{v.id === read.data.active?.id ? `${label} · ${t('rule.in-force')}` : label}</option>
        })}
      </NativeSelect>
      <OnVersion path={`/flow_versions/${id}`} record={record} />
    </>
  )
}

export function RecordSkips({ path, record }: { path: string; record: string }) {
  const { lists, id } = use(MeContext)
  const resource = resourceAt(use(FactsContext), path.slice(0, path.lastIndexOf('/')))
  if (!lists.has('/flows') || resource === undefined) return null
  return <Related key={JSON.stringify([id, resource])} resource={resource} record={record} />
}

const flowLabel = (doc: Doc) => textOf(doc, 'title') || textOf(doc, 'name')
const readFlows = (hm: Hypermedia, path: string, signal: AbortSignal) => hm.list(path, { signal })

function Related({ resource, record }: { resource: string; record: string }) {
  const [flow, select] = useState('')
  const result = useLoad('/flows?limit=200', readFlows)
  if (result.state !== 'ready') return null
  const flows = result.data.items.filter((doc) => startedBy(textOf(doc, 'trigger_type')) === resource)
  if (flows.length === 0) return null
  return (
    <details className="text-sm">
      <summary className="cursor-pointer py-2 font-medium">{t('skips.title')}</summary>
      <div className="grid gap-3">
        <NativeSelect aria-label={t('skips.flow')} value={flow} onChange={(event) => { select(event.target.value) }}>
          <option value="">{t('skips.flow')}</option>
          {flows.map((doc) => <option key={textOf(doc, 'id')} value={textOf(doc, 'id')}>{flowLabel(doc)}</option>)}
        </NativeSelect>
        {flow !== '' && <Versions key={flow} flow={flow} resource={resource} record={record} />}
      </div>
    </details>
  )
}
