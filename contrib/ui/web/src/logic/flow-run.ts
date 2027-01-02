// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A run of a flow as its rows tell it (docs/flow.md, "A run"): how it stands, why it stopped, which record a step was about, and the one thing to do next. The rows
// say it and not the code of the run alone: the run keeps "outcome unknown" after somebody has said what became of the step.
import { t } from '../i18n'
import type { Doc } from '../sdk'
import { type FlowTerms, type Step, flat } from './flow-words'
import { member, textOf } from './fields'
import { isObject, seconds } from './words'

type Json = Readonly<Record<string, unknown>>

/** One try of one step. */
export interface StepRow {
  readonly doc: Doc
  readonly node: string
  readonly try: number
  readonly status: string
  /** Why it was not done; empty when nothing says so. */
  readonly code: string
  readonly failure?: { cell: string; alias: string }
  /** The line of a rule that refused it, when the engine names one. */
  readonly row: string
  /** The title it had then. */
  readonly title: string
  readonly faults: readonly string[]
  /** What it keeps of the answer. */
  readonly ok: Json
  readonly sentAt: string
  readonly lastSentAt: string
  readonly at: string
  readonly ended: string
}

export function stepRowOf(doc: Doc): StepRow {
  const outcome = member(doc, 'outcome')
  const [ok, no] = isObject(outcome) ? [outcome['ok'], outcome['no']] : []
  const refused = isObject(no) ? no : {}
  const errors = Array.isArray(refused['errors']) ? (refused['errors'] as unknown[]).filter(isObject) : []
  const tries = member(doc, 'try')
  return {
    doc,
    node: textOf(doc, 'node'),
    try: typeof tries === 'number' ? tries : 1,
    status: textOf(doc, 'status'),
    code: textOf(refused, 'code'),
    ...(textOf(refused, 'code') === 'value' && textOf(refused, 'cell') !== '' ? { failure: { cell: textOf(refused, 'cell'), alias: textOf(refused, 'alias') } } : {}),
    row: textOf(refused, 'row'),
    title: textOf(refused, 'row_title'),
    faults: errors.map((one) => textOf(one, 'code')).filter((code) => code !== ''),
    ok: isObject(ok) ? ok : {},
    sentAt: textOf(doc, 'sent_at'),
    lastSentAt: textOf(doc, 'last_sent_at'),
    at: textOf(doc, 'created_at'),
    ended: textOf(doc, 'updated_at'),
  }
}

/** The engine marks a matched rule row. A state refusal or timeout is
 * expected only by its exact code in this version. */
export function expectedBy(step: Step, row: StepRow): boolean {
  if (row.status !== 'failed') return false
  const outcome = member(row.doc, 'outcome')
  const no = isObject(outcome) ? outcome['no'] : undefined
  const listed = step.is['expect']
  if (row.code === 'not_allowed') return isObject(no) && no['expected'] === true && row.row !== '' && Array.isArray(listed) && listed.some((item) => isObject(item) && item['row'] === row.row)
  return row.code !== '' && Array.isArray(listed) && listed.includes(row.code)
}

/** The tries of each step, the first first. */
export function triesOf(rows: readonly StepRow[]): ReadonlyMap<string, readonly StepRow[]> {
  const all = new Map<string, StepRow[]>()
  for (const row of rows) all.set(row.node, [...(all.get(row.node) ?? []), row])
  return new Map([...all].map(([node, tries]) => [node, tries.toSorted((a, b) => a.try - b.try)]))
}
export const last = (tries: ReadonlyMap<string, readonly StepRow[]>, node: string): StepRow | undefined => tries.get(node)?.at(-1)

/** It was sent, and no answer is kept: it may have been done. While there is such a one nothing is sent again (docs/flow.md, "Settle"). */
export const isOpen = ({ status, code, sentAt }: StepRow): boolean => (status === 'active' && sentAt !== '') || (status === 'failed' && code === 'outcome_unknown')

/** How long after its last send a request of a step may still arrive: until then nobody can say that it was not done (docs/flow.md, "The sends of a step"). */
const LANDS_MS = 60_000
export const settledFrom = ({ lastSentAt }: StepRow): number => (Date.parse(lastSentAt) || 0) + LANDS_MS

/** Where in a flow a row is: `pay`, `slips:3:pay`, `slips:items`, and any of them behind `undo:`. */
export interface At {
  readonly undo: boolean
  readonly step: string
  /** Of a step that is done for each record of a list: which record, and the step that has the list. */
  readonly item?: number
  readonly each?: string
}
export function atOf(node: string): At {
  const undo = node.startsWith('undo:')
  const [each = '', item = '', sub] = (undo ? node.slice('undo:'.length) : node).split(':')
  return sub === undefined ? { undo, step: each } : { undo, step: sub, item: Number(item), each }
}

/** What a run is read with. */
export interface RunParts {
  readonly run: Doc
  readonly definition: unknown
  readonly steps: readonly Step[]
  readonly tries: ReadonlyMap<string, readonly StepRow[]>
  /** Whether this person may read the steps of the run. */
  readonly seen: boolean
  /** Not all of its rows were read: the oldest are missing. */
  readonly more: boolean
  /** The step that a wait of it is still waiting at. */
  readonly waitsAt?: string | undefined
}

/** The records of the list of an each, as the run keeps them. */
export function itemsOf({ tries }: Pick<RunParts, 'tries'>, each: string): readonly Json[] {
  const items = last(tries, `${each}:items`)?.ok['items']
  return Array.isArray(items) ? (items as unknown[]).filter(isObject) : []
}

/** A value of a step that names a record, as this run had it; undefined when it cannot be told from what this person sees. */
function idAt(parts: RunParts, { item, each }: At, value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const [, slot = '', name = ''] = /^\$(steps\.\w+|\w+)\.(\w+)$/.exec(value) ?? []
  if (slot === '') return value.startsWith('$') ? undefined : value
  const read = (of: unknown): string | undefined => (isObject(of) && textOf(of, name) !== '' ? textOf(of, name) : undefined)
  if (slot === 'input') return read(member(parts.run, 'input')) ?? (name === 'id' && textOf(parts.run, 'record_id') !== '' ? textOf(parts.run, 'record_id') : undefined)
  if (slot === 'item') return each === undefined || item === undefined ? undefined : read(itemsOf(parts, each)[item])
  const id = slot.replace('steps.', '')
  return read(last(parts.tries, `${each ?? ''}:${String(item ?? '')}:${id}`)?.ok ?? last(parts.tries, id)?.ok)
}

/** What a step calls, on which record. */
export interface Call {
  readonly operation: string
  readonly name: string
  readonly resource: string
  /** The record it is about: `made` for one that it makes, whose id nobody knows before the answer; `unknown` when this page cannot tell. */
  readonly record: { readonly id: string } | 'made' | 'unknown'
}

export function stepAt({ steps, tries }: Pick<RunParts, 'steps'> & Partial<Pick<RunParts, 'tries'>>, { step, each, item, undo }: At): Step | undefined {
  const found = flat(steps).find(({ id }) => id === step)
  const node = each === undefined || item === undefined ? step : `${each}:${String(item)}:${step}`
  const row = tries && !undo ? last(tries, node) : undefined
  return found && row?.status === 'failed' && row.failure ? { ...found, failure: row.failure } : found
}

export function callAt(parts: RunParts, node: string, operationOf: FlowTerms['operationOf']): Call | undefined {
  const at = atOf(node)
  const step = stepAt(parts, at)
  const [operation, parameters] = at.undo ? [step?.undo?.operation, step?.undo?.parameters] : [step?.body === undefined ? step?.operation : undefined, step?.parameters]
  if (operation === undefined) {
    if (step?.wait === undefined) return undefined
    const id = idAt(parts, at, step.wait.id)
    return { operation: '', name: 'wait', resource: step.wait.resource, record: id === undefined ? 'unknown' : { id } }
  }
  const of = operationOf(operation)
  const given = parameters?.['id']
  const id = idAt(parts, at, given)
  return { operation, name: of?.name ?? '', resource: of?.resource ?? '', record: given === undefined ? 'made' : id === undefined ? 'unknown' : { id } }
}

/** What a person can do about a run now. */
export type Next =
  /** Nobody knows whether this step was done: whoever has looked says it, and nothing is tried again before. */
  | { readonly kind: 'settle'; readonly row: StepRow }
  /**
   * This person's documents do not tell enough to try it again or to undo it from here: what became of a step that may have been done (`step`), any of the steps
   * (`steps`), or whether the run goes forward or is being undone (`way`).
   */
  | { readonly kind: 'unseen'; readonly of: 'step' | 'steps' | 'way'; readonly node: string }
  | { readonly kind: 'again' | 'undo-on' | 'resume' | 'none' }

/** Something is known for certain of what became of it: it was done, or it was not. */
const isSettled = (row: StepRow): boolean => row.status === 'completed' || row.status === 'compensated' || (row.status === 'failed' && row.code !== '' && !isOpen(row))

/**
 * Whether the row says too little to know. A failed one always has its reason. One that is active was sent or was not, and a document has no member for a field
 * that is empty and none for one this person may not see, so without the time of its send nobody can tell here; but a step that only waits for a time sends nothing.
 */
function isUntold(row: StepRow, steps: readonly Step[]): boolean {
  if (row.status === '' || row.status === 'failed') return row.code === ''
  return row.status === 'active' && row.sentAt === '' && stepAt({ steps }, atOf(row.node))?.is['delay'] === undefined
}

/** The codes that the engine writes where nothing that was sent is open: over the refusal or the end of a step, or before it made a row of one. For any other the steps have to be read. */
const NOTHING_OPEN: ReadonlySet<string> = new Set(['not_allowed', 'read_refused', 'when', 'end', 'chain', 'wait_timeout', 'wait_read_refused', 'wait_record_gone', 'wait_deadline_invalid', 'each_too_many', 'each_too_large'])

/** `seen`: this person may read the steps of the run. */
export function nextOf({ run, tries, steps, seen }: Pick<RunParts, 'run' | 'tries' | 'steps' | 'seen'>): Next {
  const [status, node, code] = [textOf(run, 'status'), textOf(run, 'node'), textOf(run, 'incident_code')]
  if (status === 'paused') return { kind: 'resume' }
  if (status !== 'incident') return { kind: 'none' }
  const rows = [...tries.values()].flatMap((all) => all.at(-1) ?? [])
  const open = rows.filter(isOpen)
  const row = open.find((one) => one.node === node) ?? open[0]
  if (row !== undefined) return { kind: 'settle', row }
  const untold = rows.find((one) => isUntold(one, steps))
  if (untold !== undefined) return { kind: 'unseen', of: 'step', node: untold.node }
  const own = last(tries, node)
  // (the run keeps the word "unknown" after somebody has said what became of the step: its row alone says that they have)
  if (code === 'outcome_unknown' && (own === undefined || !isSettled(own))) return { kind: 'unseen', of: 'step', node }
  const undoing = [member(run, 'compensation_started'), member(run, 'planned')]
  if (undoing.includes(true) || code === 'undo' || code === 'nothing_to_undo') return { kind: 'undo-on' }
  if (undoing.includes(undefined)) return { kind: 'unseen', of: 'way', node } // (every run says both, one way or the other)
  return seen || NOTHING_OPEN.has(code) ? { kind: 'again' } : { kind: 'unseen', of: 'steps', node }
}

export interface Why {
  /** The keys of the sentence, and of the shorter one for a line of a list. */
  readonly key: string
  readonly brief: string
  /** The step it speaks of; empty when it is of none. */
  readonly node: string
  /** The refusal that stopped it, when a row has it. */
  readonly refusal: StepRow | undefined
}

/**
 * Why a run stopped. The code that the run keeps decides, for the engine writes it when it stops; the row of the step gives the line and the faults of the refusal
 * that this code is, and of no older one. An undo that was refused is kept under the step it is of, and its refusal in a row of its own.
 */
export function whyOf({ run, tries }: Pick<RunParts, 'run' | 'tries'>, next: Next): Why {
  const [node, kept] = [next.kind === 'settle' ? next.row.node : textOf(run, 'node'), next.kind === 'settle' ? 'outcome_unknown' : textOf(run, 'incident_code')]
  const has = (key: string) => t(key) !== key
  const why = (code: string, of: string, refusal?: StepRow): Why => {
    const said = [...(refusal?.faults ?? []), code].find((one) => has(`run.why-${one}`)) ?? (code === '' ? 'unseen' : 'call')
    return { key: `run.why-${said}`, brief: `run.brief-${has(`run.brief-${said}`) ? said : 'call'}`, node: of, refusal }
  }
  if (kept === 'undo') return why('undo', `undo:${node}`, last(tries, `undo:${node}`))
  const row = last(tries, node) ?? last(tries, `${node}:items`)
  if (kept === 'outcome_unknown') return row === undefined || !isSettled(row) || next.kind === 'settle' ? why(kept, node) : why(row.status === 'failed' ? row.code : 'done', node)
  // (the run keeps the first 40 characters of a code)
  const refusal = row?.status === 'failed' && row.code !== '' && (kept === '' || row.code.startsWith(kept)) ? row : undefined
  return why(refusal?.code ?? kept, node, refusal)
}

/** Whether "it was done" can be said of a step: what a call made is not read back, so when a later step needs it the run cannot go on with it (docs/flow.md, "Settle"). */
export function canHaveLanded({ definition }: Pick<RunParts, 'definition'>, { node }: StepRow, call: Call | undefined): boolean {
  const { undo, step } = atOf(node)
  const blind = call === undefined || typeof call.record !== 'object' || ['delete', 'erase', ''].includes(call.name)
  return undo || !blind || !JSON.stringify(definition ?? null).includes(`$steps.${step}.`)
}

/** Every call of a flow that a run has a row of, in the order it was done, each once for all the records of a list. */
export function callsIn(parts: RunParts): readonly { readonly step: Step & { readonly within?: Step }; readonly nodes: readonly string[] }[] {
  return flat(parts.steps)
    .filter((step) => step.operation !== undefined && step.body === undefined)
    .map((step) => {
      const { within } = step
      return { step, nodes: within === undefined ? [step.id] : itemsOf(parts, within.id).map((_, i) => `${within.id}:${String(i)}:${step.id}`) }
    })
}

const READS: ReadonlySet<string> = new Set(['get', 'list', 'evaluate'])
/** It looked at something and changed nothing. */
export const isRead = ({ operation = '' }: Step, operationOf: FlowTerms['operationOf']): boolean => READS.has(operationOf(operation)?.name ?? '') || operation === 'evaluate_decision'

/** The codes of a run that stopped at a step which may have no row yet. */
const BEFORE_ITS_ROW: ReadonlySet<string> = new Set(['when', 'value', 'operation_gone', 'driver'])

/** The rows of a run in the order the engine makes them: of a step with a list first the list, then each step of each record, then its own. */
function nodesOf({ steps, tries }: Pick<RunParts, 'steps' | 'tries'>): readonly string[] {
  return steps.flatMap(({ id, body }) => {
    if (body === undefined || last(tries, id)?.status === 'skipped') return [id]
    return [`${id}:items`, ...itemsOf({ tries }, id).flatMap((_, i) => body.map((one) => `${id}:${String(i)}:${one.id}`)), id]
  })
}

/**
 * Whether the rows say all that the run has done, so that a question may say what is undone and what stays. A rule may show a person some of the rows, or leave a
 * field out of them, and nothing says so; but the engine goes in order, and no step has its row before every one in front of it has one.
 */
export function saysAll(parts: Pick<RunParts, 'run' | 'steps' | 'tries' | 'more' | 'waitsAt'>): boolean {
  const { run, tries, more, waitsAt = '' } = parts
  const isWhole = ({ node, status, ok }: StepRow) => node !== '' && status !== '' && !(node.endsWith(':items') && status === 'completed' && !Array.isArray(ok['items']))
  if (more || ![...tries.values()].flatMap((all) => all.at(-1) ?? []).every(isWhole)) return false
  const [nodes, node] = [nodesOf(parts), textOf(run, 'node').replace(/^undo:/, '')]
  if (node !== '' && !tries.has(node) && !tries.has(`${node}:items`) && !BEFORE_ITS_ROW.has(textOf(run, 'incident_code'))) return false
  // (a step with a list that could not be read stopped at the list, which is the first of its rows)
  const at = (one: string) => (nodes.includes(`${one}:items`) && !tries.has(one) ? nodes.indexOf(`${one}:items`) : nodes.indexOf(one))
  const reached = Math.max(at(node), at(waitsAt), nodes.findLastIndex((one) => tries.has(one)))
  return nodes.slice(0, Math.max(0, reached)).every((one) => tries.has(one))
}

/** What "undo" would undo, the last first, and what stays done all the same because the flow does not say how to undo it. */
export function undoOf(parts: RunParts, operationOf: FlowTerms['operationOf']): { readonly undone: ReturnType<typeof callsIn>; readonly stays: ReturnType<typeof callsIn> } {
  const done = callsIn(parts)
    .map(({ step, nodes }) => ({ step, nodes: nodes.filter((node) => last(parts.tries, node)?.status === 'completed' && last(parts.tries, `undo:${node}`)?.status !== 'completed') }))
    .filter(({ nodes }) => nodes.length > 0)
  return { undone: done.filter(({ step }) => step.undo !== undefined).toReversed(), stays: done.filter(({ step }) => step.undo === undefined && !isRead(step, operationOf)) }
}

const [MINUTE_MS, HOUR_MS, DAY_MS] = [60_000, 3_600_000, 86_400_000]
/** How long something took, as a person says it: to the minute, and to the hour once it is days. */
export function spanText(from: string, to: string): string {
  const ms = Math.max(0, Date.parse(to) - Date.parse(from))
  const step = ms >= 2 * DAY_MS ? DAY_MS : ms >= DAY_MS ? HOUR_MS : ms >= MINUTE_MS ? MINUTE_MS : 1000
  return seconds(String((Math.round(ms / step) * step) / 1000))
}
