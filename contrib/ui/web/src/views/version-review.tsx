// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ReactNode, use, useMemo } from 'react'
import { useComing } from '../components/coming'
import { Link } from '../components/link'
import { Button } from '../components/ui/button'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import { useFieldsOf } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { MeContext, useNames, who } from '../logic/actors'
import { FactsContext, titleOfRule } from '../logic/facts'
import { editOfRule, mayEdit, readVersion } from '../logic/rule-read'
import { member, spaced, textOf, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { actionWords, fieldWord, isObject, joined, plain } from '../logic/words'
import { type Doc, type Hypermedia, type TimedCall, inspectTimedCall } from '../sdk'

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
  useComing(loaded.state === 'loading')
  const of = loaded.state === 'ready' ? loaded.data.of : undefined
  const number = of?.versions?.find((version) => version.id === id)?.number
  const title = of === undefined ? t('review.rule') : titleOfRule(of.rule, facts)
  return (
    <p className="flex flex-wrap gap-x-4">
      <Link className={linkStyle} to={path}>{number === undefined ? title : t('rule.version', { name: title, number })}</Link>
      {of !== undefined && mayEdit(of) && <Link className={linkStyle} to={editOfRule(textOf(of.rule, 'id'))}>{t('review.edit', { title })}</Link>}
    </p>
  )
}

const useReport = (href: string) => useLoad(href, read)
// Only a recognized pair has exactly one wait and one action. Other phases can refer to several steps.
function StepLink({ plan, phase }: { plan: TimedCall | undefined; phase: string }) {
  const id = phase === 'wait' ? plan?.waitId : phase === 'step' ? plan?.callId : undefined
  if (!id) return null
  return <a className={linkStyle} href={`#flow-step-${id}`}>{t('timed.see', { number: phase === 'wait' ? 1 : 2, name: words(id) })}</a>
}

function Requirements({ report, plan }: { plan: TimedCall | undefined; report: ReturnType<typeof useReport> }) {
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
              <StepLink plan={plan} phase={textOf(row, wire.phase)} />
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

function Checked({ href, activate, again, plan }: { plan: TimedCall | undefined; href: string; activate: Activation; again: () => void }) {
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
      <Requirements report={report} plan={plan} />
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
      {control?.method === 'POST' ? <Checked plan={isObject(definition) ? inspectTimedCall(JSON.stringify(definition)) : undefined} href={control.href} activate={activate} again={again} /> : <><Button type="button" variant="outline" className="self-start" onClick={again}>{t('review.refresh')}</Button><p>{t('review.unknown')}</p>{activate()}</>}
    </section>
  )
}

function answer(value: string) {
  return t(value === 'denied' ? 'review.never' : value === 'allowed' ? 'review.always' : 'review.may')
}

/** One kind of caller, as an owner of the app or not. */
interface As {
  readonly kind: string
  readonly owner: boolean
}

const KINDS = ['person', 'agent', 'service', 'unknown']

/**
 * Who of `every` these are: "Bob in person or through an AI, not an owner"; the name alone where they are all of them. A sign-in that does not say what comes is
 * named only where its answer is another than that of all the rest.
 */
function asText(name: string, some: readonly As[], every: number, isSentence = false): string {
  if (some.length === every) return name
  const kindsOf = (owner: boolean) => KINDS.filter((kind) => some.some((one) => one.owner === owner && one.kind === kind))
  const by = (kinds: readonly string[]) => (kinds.length === KINDS.length ? '' : plain(joined(kinds.filter((kind) => kind !== 'unknown' || kinds.length === 1).map((kind) => [t(`review.by-${kind}`)]), 'or')))
  const [others, owners] = [kindsOf(false), kindsOf(true)]
  const part = (kinds: readonly string[], as: readonly string[]) => [by(kinds), ...as].filter(Boolean).join(', ')
  const isAll = others.join() === owners.join()
  const parts = isAll ? [part(others, [])] : [...(others.length === 0 ? [] : [part(others, [t('review.non-owner')])]), ...(owners.length === 0 ? [] : [part(owners, [t('review.owner')])])]
  // ("Bob in person", but "Everybody who signs in, in person")
  return by(others.length === 0 ? owners : others) !== '' && !isSentence ? t('review.by', { who: name, by: parts.join('; ') }) : t('review.of', { who: name, as: parts.join('; ') })
}

interface Line {
  readonly name: string
  /** It is no name, but some words that end in a verb. */
  readonly isSentence: boolean
  readonly before: string
  readonly after: string
  readonly fields: string
  /** How many callers there are of this one: a flow is a program and no owner, and nobody without an id has a kind. */
  readonly every: number
  /** Who may do what, by what that is. */
  readonly parts: Map<string, As[]>
}

function said({ name, isSentence, before, after, fields, every, parts }: Line): string {
  const [[actions, some] = ['', []], ...more] = parts
  const places = { who: asText(name, some, every, isSentence), actions, before: answer(before), after: answer(after), fields }
  const isOther = before !== after
  return [
    t(isOther ? (fields === '' ? 'review.touched' : 'review.touched-some') : after === 'allowed' ? 'review.touched-always' : 'review.touched-may', places),
    ...(isOther || fields === '' ? [] : [t('review.fields', { fields })]),
    ...more.map(([others, one]) => t('review.touched-too', { who: asText(others, one, every) })),
  ].join(' ')
}

const NONE: readonly never[] = []

/** Whom the change touches: a line for everybody whose answer goes from one word to another, and one that nobody else is. */
function Touched({ report, resource }: { report: object; resource: string | undefined }) {
  const all = useMemo(() => items(report, 'touched').filter(isObject), [report])
  const ids = useMemo(() => all.filter((row) => row['who'] === 'named').map((row) => who(textOf(row, 'actor'))), [all])
  const label = useNames(ids)
  const withFields = useMemo(() => (resource !== undefined && all.some((row) => items(row, wire.fields).length > 0) ? [resource] : NONE), [all, resource])
  const fieldsIn = useFieldsOf(withFields)
  const labelled = fieldsIn?.get(resource ?? '') ?? NONE
  useComing(fieldsIn === undefined || ids.some((id) => label(id).state === 'pending'))
  if (!Array.isArray(member(report, 'touched')) || textOf(report, wire.verdict) === 'unknown') return <p>{t('review.unchecked')}</p>
  const isNamed = all.some((row) => row['who'] === 'named')
  const lines = new Map<string, Line>()
  for (const row of all) {
    const [caller, id] = [textOf(row, 'who'), textOf(row, 'actor')]
    const called = caller === 'named' ? label(who(id)) : undefined
    const as: As = { kind: KINDS.find((kind) => kind === row['kind']) ?? 'unknown', owner: row['owner'] === true }
    if ((caller === 'visitor' && member(report, 'visitors') !== true) || (called?.isFlow === true && (as.owner || as.kind !== 'service'))) continue
    const [before, after] = [textOf(row, wire.before), textOf(row, wire.after)]
    const fields = items(row, wire.fields).map((name) => fieldWord(labelled, String(name))).join(', ')
    const key = JSON.stringify([caller, id, before, after, fields])
    const line = lines.get(key) ?? {
      name: called?.start ?? t(caller === 'visitor' ? 'review.visitor' : caller === 'no_actor' ? 'review.module' : isNamed ? 'review.others' : 'review.everybody'),
      isSentence: caller === 'others', before, after, fields, every: called?.isFlow === true || !['named', 'others'].includes(caller) ? 1 : 2 * KINDS.length, parts: new Map<string, As[]>(),
    }
    const actions = actionWords(items(row, 'actions').map(String)).map((one) => plain(one)).join(', ')
    line.parts.set(actions, [...(line.parts.get(actions) ?? []), as])
    lines.set(key, line)
  }
  if (lines.size === 0) return <p>{t(all.some((row) => row['who'] === 'visitor') ? 'review.no-visitors' : 'review.nobody')}</p>
  return (
    <>
      {[...lines].map(([key, line]) => (
        <p key={key}>
          <bdi>{said(line)}</bdi>
        </p>
      ))}
      {!all.some((row) => row['who'] === 'others') && <p>{t(isNamed ? 'review.no-others' : 'review.nobody-signed')}</p>}
    </>
  )
}

export function Replacement({ version, resource }: { version: Doc; /** What its rule is of. */ resource: string | undefined }) {
  const report = member(version, '_replacement')
  if (!isObject(report)) return null
  return (
    <section className="flex flex-col gap-2 text-sm wrap-anywhere">
      <h2 className="text-lg font-semibold">{t('review.loss')}</h2>
      <p>{t('review.limits')}</p>
      <Touched report={report} resource={resource} />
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
