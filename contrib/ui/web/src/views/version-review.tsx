// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ReactNode, use } from 'react'
import { Link } from '../components/link'
import { Button } from '../components/ui/button'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import { useHypermedia } from '../logic/client'
import { MeContext, useNames, who } from '../logic/actors'
import { FactsContext, titleOfRule } from '../logic/facts'
import { readVersion } from '../logic/rule-read'
import { member, spaced, textOf } from '../logic/fields'
import { useLoad } from '../logic/load'
import { isObject } from '../logic/words'
import type { Doc, Hypermedia } from '../sdk'

const runList = '/flow_runs'
const dependencies = ['flows', 'handlers']
const wire = { rule_version_id: 'rule_version_id', phase: 'phase', operation: 'operation', resource: 'resource', fields: 'fields', reason: 'reason', verdict: 'verdict', version_id: 'version_id', name: 'name', before: 'before', after: 'after' }
const items = (of: object, key: string): readonly unknown[] => {
  const rows = member(of, key)
  return Array.isArray(rows) ? rows : []
}
const names = (of: object, key: string) => items(of, key).filter((name) => typeof name === 'string').join(', ')
const read = async (hm: Hypermedia, href: string, signal: AbortSignal) => hm.requirements({ method: 'POST', href }, { signal })
const linkStyle = 'inline-block min-h-7 py-1 underline underline-offset-4'

function verdictOf(value: string) {
  return t(`review.${value === 'allowed' || value === 'denied' ? value : 'unknown'}`)
}

function afterOf(value: string) {
  return t(value === 'allowed' ? 'review.would-allow' : value === 'denied' ? 'review.would-deny' : 'review.unknown')
}

function phaseOf(value: string) {
  switch (value) {
    case 'before':
    case 'manual':
    case 'each':
    case 'step':
    case 'wait':
    case 'compensate':
      return t(`review.phase-${value}`)
    default:
      return ''
  }
}

function EffectiveRule({ id }: { id: string }) {
  const path = `/decision_versions/${id}`
  const facts = use(FactsContext)
  const loaded = useLoad(path, readVersion)
  const of = loaded.state === 'ready' ? loaded.data.of : undefined
  const number = of?.versions?.find((version) => version.id === id)?.number
  const title = of === undefined ? t('review.rule') : titleOfRule(of.rule, facts)
  return <Link className={linkStyle} to={path}>{number === undefined ? title : t('rule.version', { name: title, number })}</Link>
}

const useReport = (href: string) => useLoad(href, read)
function Requirements({ report }: { report: ReturnType<typeof useReport> }) {
  if (report.state === 'loading') return <output>{t('record.loading')}</output>
  if (report.state === 'failed') return <p>{t('review.unknown')}</p>
  const next = textOf(report.data, 'next')
  const rows = items(report.data, 'requirements').filter(isObject)
  const distinct = new Map(rows.map((row) => [JSON.stringify(row), row]))
  const rules = new Set(rows.map((row) => textOf(row, wire.rule_version_id)).filter(Boolean))
  return (
    <>
      {next !== '' && <p>{t('review.next', { time: timeText(next) })}</p>}
      <ul className="flex flex-col gap-3">
        {[...distinct].map(([key, row]) => {
          const verdict = textOf(row, wire.verdict)
          return (
            <li key={key}>
              <strong>{verdictOf(verdict)}</strong>
              <p>{[phaseOf(textOf(row, wire.phase)), spaced(textOf(row, wire.operation)), spaced(textOf(row, wire.resource)), spaced(names(row, wire.fields))].filter(Boolean).join(' · ')}</p>
              <p>{textOf(row, wire.reason)}</p>
            </li>
          )
        })}
      </ul>
      {rules.size > 0 && <h3 className="font-medium">{t('review.rule')}</h3>}
      {[...rules].map((id) => <EffectiveRule key={id} id={id} />)}
    </>
  )
}

type Activation = (current?: () => Promise<boolean>) => ReactNode
interface ReviewProps { version: Doc; active: { id: string; title: string } | undefined; again: () => void; activate: Activation }

function Checked({ href, activate, again }: { href: string; activate: Activation; again: () => void }) {
  const report = useReport(href)
  const hm = useHypermedia()
  const current = async () => {
    const latest = await hm.requirements({ method: 'POST', href })
    const same = report.state === 'ready' && latest.ok && JSON.stringify(report.data.requirements) === JSON.stringify(latest.data.requirements)
    if (!same && report.state !== 'loading') report.again()
    return same
  }
  return (
    <>
      <Button type="button" variant="outline" className="self-start" disabled={report.state === 'loading'} onClick={() => {
        again()
        if (report.state !== 'loading') report.again()
      }}>{t('review.refresh')}</Button>
      <Requirements report={report} />
      {report.state !== 'loading' && activate(report.state === 'ready' ? current : undefined)}
    </>
  )
}

export function FlowReview({ version, active, again, activate }: ReviewProps) {
  const control = version._controls?.['requirements']
  const definition = member(version, 'definition')
  const clock = isObject(definition) && isObject(definition['trigger']) && isObject(definition['trigger']['schedule'])
  const { lists } = use(MeContext)
  return (
    <section className="flex flex-col gap-3 text-sm wrap-anywhere">
      <h2 className="text-lg font-semibold">{t('review.title')}</h2>
      <p>{t('review.check')}</p>
      {clock && <p>{t('review.clock')}</p>}
      {active !== undefined && <Link className={linkStyle} to={`/flow_versions/${active.id}`}>{t('review.flow', { title: active.title })}</Link>}
      <p>{t('review.recover')}</p>
      {lists.has(runList) && <Link className={linkStyle} to="/flow_runs">{t('review.runs')}</Link>}
      {control?.method === 'POST' ? <Checked href={control.href} activate={activate} again={again} /> : <><Button type="button" variant="outline" className="self-start" onClick={again}>{t('review.refresh')}</Button><p>{t('review.unknown')}</p>{activate()}</>}
    </section>
  )
}

function answer(value: string) {
  return t(value === 'denied' ? 'review.never' : value === 'allowed' ? 'review.always' : 'review.may')
}

function Touched({ report }: { report: object }) {
  const rows = items(report, 'touched').filter(isObject)
  const label = useNames(rows.filter((row) => row['who'] === 'named').map((row) => who(textOf(row, 'actor'))))
  if (!Array.isArray(member(report, 'touched')) || textOf(report, wire.verdict) === 'unknown') return <p>{t('review.unchecked')}</p>
  const groups = new Map<string, { line: string; fields: string; contexts: string[]; count: number }>()
  for (const row of rows) {
    const caller = row['who']
    if (caller === 'visitor' && member(report, 'visitors') !== true) continue
    const id = textOf(row, 'actor')
    const name = caller === 'named' ? label(who(id)).start : t(caller === 'visitor' ? 'review.visitor' : caller === 'no_actor' ? 'review.module' : 'review.others')
    const kind = textOf(row, 'kind')
    const by = t(kind === 'person' || kind === 'agent' || kind === 'service' ? `review.${kind}` : 'review.unspecified')
    const signed = caller === 'named' || caller === 'others'
    const context = signed ? [by, t(row['owner'] === true ? 'review.owner' : 'review.non-owner')].join(' · ') : by
    const line = t('review.touched', { who: name, actions: spaced(names(row, 'actions')), before: answer(textOf(row, wire.before)), after: answer(textOf(row, wire.after)) })
    const fields = spaced(names(row, wire.fields))
    const key = JSON.stringify([caller, id, line, fields])
    const entry = groups.get(key)
    if (entry === undefined) groups.set(key, { line, fields, contexts: [context], count: signed ? 8 : 4 })
    else entry.contexts.push(context)
  }
  return <>
    {[...groups].map(([key, { line, fields, contexts, count }]) => (
      <div key={key}>
        <p><bdi>{line}</bdi></p>
        {contexts.length < count && <p>{contexts.join(', ')}</p>}
        {fields !== '' && <p>{t('review.fields', { fields })}</p>}
      </div>
    ))}
    {!rows.some((row) => row['who'] === 'others') && <p>{t('review.no-others')}</p>}
  </>
}

export function Replacement({ version }: { version: Doc }) {
  const report = member(version, '_replacement')
  if (!isObject(report)) return null
  return (
    <section className="flex flex-col gap-2 text-sm wrap-anywhere">
      <h2 className="text-lg font-semibold">{t('review.loss')}</h2>
      <p>{t('review.limits')}</p>
      <Touched report={report} />
      {dependencies.map((part) => {
        if (!Array.isArray(member(report, part))) return <p key={part}>{t(`review.unchecked-${part}`)}</p>
        const rows = items(report, part).filter(isObject)
        const distinct = new Map(rows.map((row) => [JSON.stringify(row), row]))
        return [...distinct].map(([key, row]) => {
          const id = textOf(row, wire.version_id)
          return (
            <p key={key}>
              {id !== '' ? <Link className={linkStyle} to={`/flow_versions/${id}`}>{textOf(row, wire.name)}</Link> : textOf(row, wire.name)}
              {row['older'] === true && t('review.older')}
              {(row['before'] === 'unknown' || row['after'] === 'unknown') && <> · {t(`review.unchecked-${part}`)}</>}
              {' · '}{[phaseOf(textOf(row, wire.phase)), spaced(textOf(row, wire.operation)), verdictOf(textOf(row, wire.before)), t('review.after', { verdict: afterOf(textOf(row, wire.after)) })].filter(Boolean).join(' · ')}
            </p>
          )
        })
      })}
    </section>
  )
}
