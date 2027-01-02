// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ReactNode, use, useMemo } from 'react'
import { useComing } from '../components/coming'
import { Link } from '../components/link'
import { StackedTable } from '../components/stacked-table'
import { Button } from '../components/ui/button'
import { timeText } from '../components/waits'
import { listText, t } from '../i18n'
import { useFieldsOf } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { MeContext, useNames, who } from '../logic/actors'
import { FactsContext, titleOfRule } from '../logic/facts'
import { editOfRule, mayEdit, readVersion } from '../logic/rule-read'
import { capital, member, spaced, textOf, words } from '../logic/fields'
import { VersionSkips } from './flow-skips'
import { useFlowTerms } from '../logic/flow-read'
import { flat, flowWords, stepsOf } from '../logic/flow-words'
import { useLoad } from '../logic/load'
import { actionNames, fieldWord, isObject } from '../logic/words'
import type { Doc, Hypermedia } from '../sdk'

const runList = '/flow_runs'
const dependencies = ['flows', 'handlers']
const wire = { sources: 'sources', step: 'step_id', rule_version_id: 'rule_version_id', phase: 'phase', operation: 'operation', resource: 'resource', fields: 'fields', reason: 'reason', field: 'field', from: 'from', verdict: 'verdict', version_id: 'version_id', name: 'name', before: 'before', after: 'after' }
const items = (of: object, key: string): readonly unknown[] => {
  const rows = member(of, key)
  return Array.isArray(rows) ? rows : []
}
const names = (of: object, key: string) => items(of, key).filter((name) => typeof name === 'string').join(', ')
const read = async (hm: Hypermedia, href: string, signal: AbortSignal) => hm.requirements({ method: 'POST', href }, { signal })
const linkStyle = 'inline-block min-w-6 min-h-7 py-1 underline underline-offset-4'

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

/** Why the report says so, by its code. */
const REASONS: ReadonlySet<string> = new Set(['every_record', 'field_changes', 'field_from', 'refused', 'each_record'])
function reasonText(row: object): string {
  const code = textOf(row, wire.reason)
  return t(`review.why-${REASONS.has(code) ? code.replace('_', '-') : 'unseen'}`, { field: words(textOf(row, wire.field)), from: listText(items(row, wire.from).map((one) => words(String(one))), 'or') })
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
/** The note that displays the value at a source pointer, including a
 * reference nested inside an expression. The operation is the step title. */
function sourceNote(field: string): string | undefined {
  const path = field.replace(/^\/definition(?:\/steps\/\d+)+\//, '')
  const undo = path.startsWith('compensate/')
  const [kind, key, input] = path.replace(/^(compensate|each)\//, '').split('/')
  const prefix = undo ? 'undo-' : ''
  switch (kind) {
    case 'requestBody': return `${prefix}body-${key === 'inputs' && input !== undefined ? `inputs-${input}` : String(key)}`
    case 'parameters': return path.startsWith('each/') ? key === 'sort' ? 'sort' : `only-${String(key)}` : `${prefix}with-${String(key)}`
    case 'compute': return `cell-${String(key)}`
    case 'wait': return key === 'record' ? 'which' : key === 'until' ? 'until' : 'at-most'
    case 'when': case 'end': return kind
    default: return undo ? 'undo' : undefined
  }
}

function Sources({ definition, row, labels }: { definition: unknown; row: object; labels: ReadonlyMap<string, string> }) {
  const steps = flat(stepsOf(definition))
  return <p className="flex flex-wrap gap-x-4">{items(row, wire.sources).filter(isObject).map((source) => {
    const id = textOf(source, wire.step)
    const field = textOf(source, wire.field)
    if (id === '' && field.startsWith('/definition/trigger')) return <a className={linkStyle} key={field} href="#flow-trigger" title={field}>{t('skips.trigger')}</a>
    if (!steps.some((step) => step.id === id)) return null
    const number = [...field.matchAll(/\/steps\/(\d+)/g)].map((match) => Number(match[1]) + 1).join('.')
    const note = sourceNote(field)
    const target = `${id}-${String(note)}`
    const label = labels.get(target)
    return (
      <span key={field}>
        <a className={linkStyle} href={`#flow-step-${id}`} title={field}>{t('review.see', { number, name: words(id) })}</a>
        {label !== undefined && <> · <a className={linkStyle} href={`#flow-field-${target}`} title={field}>{label}</a></>}
      </span>
    )
  })}</p>
}

function Requirements({ report, definition }: { definition: unknown; report: ReturnType<typeof useReport> }) {
  const terms = useFlowTerms(useMemo(() => [definition], [definition]))
  const labels = useMemo(() => {
    const result = new Map<string, string>()
    if (terms === undefined) return result
    const steps = flowWords(definition, terms).steps.flatMap((step) => [step, ...step.steps])
    for (const { notes } of steps) {
      for (const note of notes.flatMap((one) => one.drawn.kind === 'list' ? [one, ...one.drawn.of] : [one])) {
        result.set(note.name.replaceAll(' ', '-'), note.said)
      }
    }
    return result
  }, [definition, terms])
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
              <p>{[phaseOf(textOf(row, wire.phase)), actionNames([textOf(row, wire.operation)])[0] ?? '', spaced(textOf(row, wire.resource)), spaced(names(row, wire.fields))].filter(Boolean).join(' · ')}</p>
              <p>{reasonText(row)}</p>
              <Sources definition={definition} row={row} labels={labels} />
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

function Checked({ href, activate, again, definition }: { definition: unknown; href: string; activate: Activation; again: () => void }) {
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
      <Requirements report={report} definition={definition} />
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
      <VersionSkips key={textOf(version, 'id')} version={version} />
      <p>{t('review.recover')}</p>
      {lists.has(runList) && <Link className={linkStyle} to="/flow_runs">{t('review.runs')}</Link>}
      {control?.method === 'POST' ? <Checked definition={definition} href={control.href} activate={activate} again={again} /> : <><Button type="button" variant="outline" className="self-start" onClick={again}>{t('review.refresh')}</Button><p>{t('review.unknown')}</p>{activate()}</>}
    </section>
  )
}

function answer(value: string) {
  return t(value === 'denied' ? 'review.never' : value === 'allowed' ? 'review.always' : 'review.may')
}
const KINDS = ['person', 'agent', 'service', 'unknown']
/** How some callers come: the kinds of them, and whether as an owner of the app; no word of that where it is the same. */
interface Ways {
  readonly kinds: readonly string[]
  readonly isOwner?: boolean
}
/** The kinds of caller whose answer goes the same way, in as few rows as tell them: one where it is the same for an owner, else one for each. */
function waysOf(some: readonly { readonly kind: string; readonly owner: boolean }[]): readonly Ways[] {
  const [others, owners] = [false, true].map((owner) => KINDS.filter((kind) => some.some((one) => one.owner === owner && one.kind === kind)))
  if (others?.join() === owners?.join()) return [{ kinds: others ?? [] }]
  return [{ kinds: others ?? [], isOwner: false }, { kinds: owners ?? [], isOwner: true }].filter(({ kinds }) => kinds.length > 0)
}
/** (a sign-in that does not say what comes is named only where its answer is another than that of the rest) */
const calledKinds = (kinds: readonly string[]): string => (kinds.length === KINDS.length ? t('review.by-any') : capital(listText(kinds.filter((kind) => kind !== 'unknown' || kinds.length === 1).map((kind) => t(`review.by-${kind}`)), 'or')))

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
  const lines = new Map<string, { readonly name: string; readonly actions: string; readonly before: string; readonly after: string; readonly fields: string; readonly one: boolean; readonly some: { readonly kind: string; readonly owner: boolean }[] }>()
  for (const row of all) {
    const [caller, id] = [textOf(row, 'who'), textOf(row, 'actor')]
    const called = caller === 'named' ? label(who(id)) : undefined
    const as = { kind: KINDS.find((kind) => kind === row['kind']) ?? 'unknown', owner: row['owner'] === true }
    if ((caller === 'visitor' && member(report, 'visitors') !== true) || (called?.isFlow === true && (as.owner || as.kind !== 'service'))) continue
    const [before, after] = [textOf(row, wire.before), textOf(row, wire.after)]
    const fields = items(row, wire.fields).map((name) => fieldWord(labelled, String(name))).join(', ')
    const actions = actionNames(items(row, 'actions').map(String)).map(capital).join(', ')
    const key = JSON.stringify([caller, id, before, after, fields, actions])
    // (a flow is a program and no owner, and nobody without an id comes in more than one way)
    const line = lines.get(key) ?? { name: called?.start ?? t(caller === 'visitor' ? 'review.visitor' : caller === 'no_actor' ? 'review.module' : isNamed ? 'review.others' : 'review.everybody'), actions, before, after, fields, one: called?.isFlow === true || !['named', 'others'].includes(caller), some: [] }
    line.some.push(as)
    lines.set(key, line)
  }
  if (lines.size === 0) return <p>{t(all.some((row) => row['who'] === 'visitor') ? 'review.no-visitors' : 'review.nobody')}</p>
  return (
    <>
      <StackedTable
        label={t('review.loss')}
        heads={[t('cell.who'), t('review.how'), t('cell.does'), t('rule.now'), t('rule.after')]}
        rows={[...lines].flatMap(([key, { name, actions, before, after, fields, one, some }]) =>
          waysOf(some).map(({ kinds, isOwner }) => ({
            key: `${key} ${kinds.join()}`,
            cells: [
              <bdi key="who">{name}</bdi>,
              one ? null : <>{calledKinds(kinds)}{isOwner !== undefined && <Small>{t(isOwner ? 'review.owner' : 'review.non-owner')}</Small>}</>,
              <>{actions}{before === after && fields !== '' && <Small>{t('review.fields', { fields })}</Small>}</>,
              answer(before),
              <>{answer(after)}{before === after && after !== 'allowed' && <Small>{t('review.conditions')}</Small>}{before !== after && fields !== '' && <Small>{t('review.only-fields', { fields })}</Small>}</>,
            ],
          })))}
      />
      {!all.some((row) => row['who'] === 'others') && <p>{t(isNamed ? 'review.no-others' : 'review.nobody-signed')}</p>}
    </>
  )
}
const Small = ({ children }: { children: ReactNode }) => <span className="block text-xs text-muted-foreground">{children}</span>

/** The flows, or the modules, whose step has another answer. */
function Affected({ rows, part }: { rows: readonly object[]; part: string }) {
  const distinct = new Map(rows.map((row) => [JSON.stringify(row), row]))
  if (distinct.size === 0) return null
  return (
    <StackedTable
      label={t(part === 'flows' ? 'review.flows' : 'review.modules')}
      heads={[t(part === 'flows' ? 'review.flow-one' : 'review.module-one'), t('review.step'), t('cell.does'), t('rule.now'), t('rule.after')]}
      rows={[...distinct].map(([key, row]) => {
        const [id, name, before, after] = [textOf(row, wire.version_id), textOf(row, wire.name), textOf(row, wire.before), textOf(row, wire.after)]
        return {
          key,
          cells: [
            <>
              {id !== '' ? <Link className={linkStyle} to={`/flow_versions/${id}`}>{name}</Link> : name}
              {member(row, 'older') === true && <Small>{t('review.older')}</Small>}
              {(before === 'unknown' || after === 'unknown') && <Small>{t(`review.unchecked-${part}`)}</Small>}
            </>,
            phaseOf(textOf(row, wire.phase)) || null,
            textOf(row, wire.operation) === '' ? null : capital(actionNames([textOf(row, wire.operation)])[0] ?? ''),
            afterOf(before),
            afterOf(after),
          ],
        }
      })}
    />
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
        return <Affected key={part} part={part} rows={items(report, part).filter(isObject)} />
      })}
    </section>
  )
}
