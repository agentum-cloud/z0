// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A formula edits one value. Only the host changes the definition or sends a trial.
import { type ReactNode, useState } from 'react'
import { t } from '../i18n'
import { type Name, NUMBERS, calledUnder, nameInFlow, otherNames } from '../logic/condition'
import { type Cell, type Samples, type Source, formula, operatorsFor, parseFormula, typedSamples } from '../logic/expression'
import { spaced, words } from '../logic/fields'
import { isLiteral, typedValue } from '../logic/flow-faults'
import { fits } from '../logic/flow-names'
import { taken } from '../logic/rule-edit'
import { type Place, SUMS, isObject, operand, says } from '../logic/words'
import { type ExpressionCapability, type FieldDoc, computeFields, previewNumber } from '../sdk'
import { Draw } from './drawn'
import { FormulaEditor } from './expression'
import { ChangingContext } from './rule-value'
import { Input } from './ui/input'

interface Props {
  label: string
  value: unknown
  names: readonly Name[]
  place: Place
  field?: FieldDoc
  onTake: (value: unknown) => void
  comparison?: { name: Name; op: string }
  scale?: number | undefined
  children?: ReactNode
}

export interface Context {
  cell: Cell
  capability: ExpressionCapability
  sources: readonly Source[]
  version: string
}

interface InputName { name: string; group: string; type: string; ref: string; choice?: boolean }

function named(inputs: readonly InputName[]) {
  const refs = new Map<string, string>()
  const labels = new Map<string, string>()
  const sources = inputs.map(({ ref: field, name, group, type, choice }) => {
    const label = inputs.some(s => s.ref !== field && s.name === name) ? `${name} · ${group}` : name
    const base = label.replaceAll('\\', '\\\\').replaceAll(']', '\\]')
    let ref = `[${base}]`
    for (let i = 2; refs.has(ref); i++) ref = `[${base} ${String(i)}]`
    labels.set(field, ref)
    refs.set(ref, field)
    return { field, name, label, group, ref, type, detail: t(`build.kind-${choice ? 'choice' : type}`) }
  })
  return { sources, refs, labels }
}

function trial(result: string, hasResult: boolean, sources: ReturnType<typeof named>['sources'], samples: Samples, change: (next: Samples) => void, invalid: ReadonlySet<string>, table = false, disabled = false) {
  return <>
    <div className="min-w-0 rounded-lg border bg-muted/40 p-3 wrap-anywhere">
      <h3 className="text-sm text-muted-foreground">{t(table ? 'expr.preview' : 'formula.result')}</h3>
      <output className={hasResult ? 'font-mono text-lg font-semibold' : 'text-sm'} aria-live="polite">{result}</output>
    </div>
    {sources.length > 0 && <fieldset disabled={disabled} className="grid min-w-0 gap-3">
      <legend className="mb-2 text-sm text-muted-foreground">{t(table ? 'expr.samples' : 'formula.sample')}</legend>
      {sources.map(({ field, label, type, detail }) => (
        <label key={field} className="min-w-0 text-sm wrap-anywhere">
          {label} · {detail}
          <Input value={samples[field] ?? ''} inputMode={NUMBERS.has(type) ? 'decimal' : 'text'} aria-invalid={invalid.has(field)} onChange={event => { change({ ...samples, [field]: event.target.value }) }} />
        </label>
      ))}
    </fieldset>}
  </>
}

/** A table needs all its inputs for the server trial, including those used only in other rows. */
export function tableField({ cell, capability, sources, version }: Context) {
  const { refs, labels, sources: names } = named(sources.map(s => ({ ...s, name: words(s.name), group: t('expr.table-inputs') })))
  const check = (text: string, samples: Samples, change: (next: Samples) => void, disabled = false) => {
    const { trial: sample, invalid, inputs } = typedSamples(sources, samples, capability)
    const parsed = parseFormula(text, capability, refs)
    const preview = parsed.ok ? previewNumber(parsed.value, sources, sample, cell.pointer, cell.type) : undefined
    const allowed = !!preview && (preview.ok || preview.phase === 'sample' || (preview.phase === 'runtime' && names.some(s => text.includes(s.ref))))
    const answer = !parsed.ok ? t('expr.syntax', { position: parsed.at + 1 }) : invalid.size ? t('expr.sample-invalid')
      : !preview || preview.ok ? preview?.value ?? '' : t(`expr.${preview.phase}`, { code: preview.code, pointer: preview.pointer })
    return { parsed, allowed, inputs, result: trial(answer, preview?.ok === true && !invalid.size, names, samples, change, invalid, true, disabled) }
  }
  return { labels, check, sources: names, operators: capability.operators, at: cell.pointer, label: t('expr.open'), title: t('expr.title', { row: cell.row, column: cell.name }), about: t('expr.about', { version, type: cell.type }) }
}

type TableProps = { table: ReturnType<typeof tableField>; initial: string; samples: Samples; value: unknown; apply: (value: unknown, samples: Samples) => void }
export function FormulaField(props: Props | TableProps) {
  const [samples, setSamples] = useState<Samples>({})
  const [chosen, choose] = useState(false)
  if ('table' in props) return <FormulaEditor {...props.table} {...props} />
  const { label, value, names, place, field, scale, onTake, comparison, children } = props
  const flow = place.flow !== undefined && !comparison
  const type = field?.type ?? comparison?.name.kind
  const others = comparison && otherNames(comparison.name, comparison.op, names, place)
  const usable = (one: Name) => field ? fits(field, one) : !others || others.includes(one)
  const scope = names.filter(one => !['record', 'judged'].includes(one.from) && !one.kind.startsWith('[]') && !['json', 'file'].includes(one.kind))
  const inputs = scope.toSorted((a, b) => Number(usable(b)) - Number(usable(a))).map(one => {
    const given = nameInFlow(place, one.field)
    const group = given?.step?.replace(/[“”]/g, '') ?? (one.from === 'input' && given?.resource ? t('build.from-start', { one: spaced(given.resource) }) : t(`read.from-${one.from}`))
    const name = given?.step && given.name && (!given.resource || given.name === 'id') ? words(given.name) : calledUnder(place, one)
    return { ref: one.field, name, group, type: one.kind, choice: !!one.among }
  })
  const { sources, refs, labels } = named(inputs)
  const term = !flow ? value : typeof value === 'string' && value.startsWith('$') ? { ref: value } : isLiteral(value) && !isObject(value.literal) ? value.literal : value
  const initial = formula(term, 0, labels)
  const operators = operatorsFor(place)
  const accepts = (node: unknown, kind: string) => {
    if (field && node === null) return false
    if (!kind || !type) return !!kind
    if (isObject(node) && 'ref' in node) return scope.some(one => one.field === node['ref'] && usable(one))
    if (isObject(node) || node === null) return fits(field ?? { name: label, type, required: true }, { kind, computed: true })
    if (typeof node === 'string') {
      if (type === 'date' || type === 'time') return (type !== 'time' || /T.*(Z|[+-]\d\d:\d\d)$/.test(node)) && !('fault' in taken({ at: '', is: type }, node, undefined))
      return type === kind && !(comparison && /[\r\n]/.test(node))
    }
    return NUMBERS.has(type) && NUMBERS.has(kind) && !('fault' in taken({ at: '', is: 'number', type, scale: field?.scale ?? scale }, formula(node), undefined))
  }
  const compute = (node: unknown, sample: Readonly<Record<string, unknown>> = {}) => computeFields({ stepId: '', compute: { value: typedValue(node) } }, scope, sample)[0]
  function fault(node: unknown): string {
    const [op = '', args] = isObject(node) ? Object.entries(node)[0] ?? [] : []
    if (Array.isArray(args)) for (const arg of args) if (isObject(arg) && !compute(arg)?.kind) return fault(arg)
    return op && operators.includes(op) ? t('formula.arguments', { name: SUMS[op] ?? op }) : t('formula.wrong')
  }
  function check(text: string, held: Samples, change: (next: Samples) => void) {
    const parsed = parseFormula(text, undefined, refs, operators)
    const node = parsed.ok ? parsed.value : undefined
    const used = sources.filter(s => s.type !== 'null' && text.includes(s.ref))
    const { trial: sample, invalid } = typedSamples(inputs.filter(s => used.some(one => one.field === s.ref)), held)
    const cell = compute(node, sample)
    const allowed = parsed.ok && accepts(node, cell?.kind ?? '')
    const answer = cell?.result ?? 'unknown'
    const preview = !parsed.ok ? t('expr.syntax', { position: parsed.at + 1 })
      : field && node === null ? t('formula.null-cell')
      : !cell?.kind ? fault(node)
      : !allowed ? t('formula.kind', { name: label })
      : invalid.size ? t('formula.sample-invalid')
      : answer === 'unknown' ? t('formula.unknown')
      : answer === 'hidden' ? t('formula.hidden')
      : answer === 'error' ? t('formula.error') : answer
    if (parsed.ok) parsed.value = formula(node, 0, labels) === initial ? value : flow ? typedValue(node) : node
    return { parsed, allowed, result: trial(preview, allowed && preview === answer, used, held, change, invalid), summary: allowed && answer !== 'unknown' ? preview : undefined }
  }
  const unknown = !initial && !(value === undefined || (isObject(value) && !Object.keys(value).length))
  const summary = !children && initial ? check(initial, samples, setSamples).summary : undefined
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 wrap-anywhere *:max-w-full"
      onFocusCapture={() => { choose(true) }}
      onBlurCapture={event => {
        const next = event.relatedTarget
        if (next instanceof Element && !event.currentTarget.contains(next) && next.closest('[role="dialog"]') === event.currentTarget.closest('[role="dialog"]')) choose(false)
      }}>
      {children ?? <div className="min-w-0 flex-1 leading-7"><ChangingContext value={undefined}><Draw of={says(...operand(place, term))} /></ChangingContext></div>}
      {unknown ? <span className="text-xs text-muted-foreground">{t('build.as-written')}</span> :
        (!children || place.flow || chosen) && <FormulaEditor label={t('formula.edit', { name: label })} title={label} about={t('formula.about')} value={value} sources={sources} operators={operators} initial={initial} samples={samples} check={check}
          apply={(next, held) => { setSamples(held); if (next !== value) onTake(next) }} />}
      {summary !== undefined && <output aria-label={t('formula.preview', { name: label })} className="w-full rounded-md bg-muted/50 px-2 py-1 font-mono text-sm">{summary}</output>}
    </div>
  )
}
