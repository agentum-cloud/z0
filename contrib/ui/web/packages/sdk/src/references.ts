// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { ReadSite } from './condition.ts'
import { canonicalJson, isRecord, parseJson, pointer } from './json.ts'
import { spansOf, spliced } from './rewrite.ts'

const stepName = (id: string) => id !== 'undo' && /^[a-z][a-z0-9_]{0,39}$/.test(id)
const stepOf = (name: string) => name.startsWith('$steps.') ? name.split('.')[1] : undefined
const callKeys = ['operationId', 'parameters', 'requestBody', 'signature']
const bodyKeys = [...callKeys, 'stepId', 'when', 'compute', 'outputs', 'expect', 'compensate']
const stepKeys = [...bodyKeys, 'end', 'delay', 'wait', 'each', 'steps']

type Visit = (site: ReadSite) => void

function read(name: string, path: string, role: ReadSite['role'], visit: Visit) {
  if (!/^\$(?:steps\.[a-z][a-z0-9_]*|input|item|old|new)\.[a-z][a-z0-9_]*$/.test(name)) throw new SyntaxError()
  visit({ pointer: path, name, role })
}

function objectOf(value: unknown, keys?: readonly string[]): Readonly<Record<string, unknown>> {
  if (!isRecord(value) || (keys && Object.keys(value).some(key => !keys.includes(key)))) throw new SyntaxError()
  return value
}

function items(value: unknown): readonly unknown[] {
  if (!Array.isArray(value)) throw new SyntaxError()
  return value
}

// Inside a term a ref alone reads a source: any other string is a text, one that looks like a reference too.
function term(node: unknown, path: string, visit: Visit) {
  if (!isRecord(node)) {
    if (Array.isArray(node)) throw new SyntaxError()
    return
  }
  const [name = '', ...more] = Object.keys(node)
  if (more.length > 0) throw new SyntaxError()
  const at = path + pointer(name)
  if (name === 'ref' && typeof node.ref === 'string') read(node.ref, at, 'ref', visit)
  else if (name === 'size') term(node.size, at, visit)
  else if (name !== 'now') items(node[name]).forEach((arg, i) => { term(arg, at + '/' + String(i), visit) })
}

/** The reads of a condition of any shape the service takes in a flow. An unknown one throws. */
export function conditionReads(node: unknown, path: string, visit: Visit) {
  const keys = Object.keys(objectOf(node))
  const { all, any, not, field } = objectOf(node)
  if (keys.length === 1 && not !== undefined) conditionReads(not, path + '/not', visit)
  else if (keys.length === 1 && (all ?? any) !== undefined) {
    items(all ?? any).forEach((child, i) => { conditionReads(child, path + pointer(keys[0] ?? '', String(i)), visit) })
  } else {
    const op = keys.find(key => key !== 'field')
    if (keys.length !== 2 || typeof field !== 'string' || op === undefined) throw new SyntaxError()
    if (field.startsWith('$')) read(field, path + '/field', 'field', visit)
    const right = objectOf(node)[op]
    if (Array.isArray(right)) right.forEach((one, i) => { term(one, path + pointer(op, String(i)), visit) })
    else term(right, path + pointer(op), visit)
  }
}

// What a step sends has a direct reference too, and a literal that reads nothing.
function valueReads(value: unknown, path: string, visit: Visit) {
  if (typeof value === 'string') {
    if (value.startsWith('$')) read(value, path, 'direct', visit)
  } else if (!isRecord(value) || Object.keys(value).length !== 1 || !Object.hasOwn(value, 'literal')) term(value, path, visit)
}

function callReads(call: Readonly<Record<string, unknown>>, at: string, visit: Visit) {
  for (const part of ['parameters', 'requestBody']) {
    if (call[part] === undefined) continue
    for (const [name, value] of Object.entries(objectOf(call[part]))) {
      const path = at + pointer(part, name)
      // (the inputs and the new of an evaluate are objects of values, whatever their names)
      if (part === 'requestBody' && call.operationId === 'evaluate_decision' && (name === 'inputs' || name === 'new')) {
        for (const [column, arg] of Object.entries(objectOf(value))) valueReads(arg, path + pointer(column), visit)
      } else valueReads(value, path, visit)
    }
  }
}

/** Whether a condition asks the time, which each step has of its own. */
export const readsNow = (x: unknown): boolean => Array.isArray(x) ? x.some(readsNow) : isRecord(x) && (Object.hasOwn(x, 'now') || Object.values(x).some(readsNow))

const limit = 262144 // (what the service takes of a definition)

/** What surely holds when a step runs: its `when` and every member of an `all` in it, by their JSON, and whether that is the same in another step. `parts` are those that are no `all`. */
interface Guard {
  readonly holds: ReadonlyMap<string, boolean>
  readonly parts: readonly string[]
}
const always: Guard = { holds: new Map(), parts: [] }

function withWhen({ holds: outer, parts: before }: Guard, when: unknown): Guard {
  const holds = new Map(outer)
  const parts = [...before]
  const add = (node: unknown) => {
    const key = canonicalJson(node)
    holds.set(key, !readsNow(node))
    if (isRecord(node) && Array.isArray(node.all)) node.all.forEach(add)
    else parts.push(key)
  }
  if (when !== undefined) add(when)
  return { holds, parts }
}
const denies = (g: Guard, h: Guard) => [...g.holds].some(([key, still]) => still && h.holds.get('{"not":' + key + '}') === true)
const ranWith = (g: Guard, source: Guard) => source.parts.every(key => g.holds.get(key) === true)

/** The places without which a condition is never true: those of each comparison that has to hold. One beside others in a list may be needed or not. */
function needed(when: unknown, at: string, out: Set<string>) {
  if (!isRecord(when)) return
  if (Array.isArray(when.all)) when.all.forEach((one, i) => { needed(one, at + '/all/' + String(i), out) })
  if (when.field === undefined) return
  const isList = ['in', 'not_in', 'has', 'lacks'].some(op => Object.hasOwn(when, op))
  conditionReads(when, at, site => { if (!isList || site.role === 'field') out.add(site.pointer) })
}

/** A reference of a definition. */
export interface FlowReference extends ReadSite {
  /**
   * What is wrong with it, by the code of the service: there is nothing of that name before it (`unknown_path`), the step it reads never ran when this one runs
   * (`step_never_ran`), or that step may have been skipped (`step_may_be_skipped`), which a save takes with a warning.
   */
  readonly code?: 'unknown_path' | 'step_never_ran' | 'step_may_be_skipped'
}

/** The steps of a definition and what they read of each other. */
export interface FlowDraft {
  /** The names of the steps, those of the body of an each behind it. */
  readonly steps: readonly string[]
  readonly reads: readonly FlowReference[]
  /** The places that hold what is not known here, whose references nobody can list. */
  readonly unread: readonly string[]
  /** The steps before the step `i` that have run wherever `when` holds there. */
  readonly ranBefore: (i: number, when: unknown) => readonly string[]
  /** Rename one computed cell and every reference to it, keeping all other bytes. */
  readonly renameCell: (step: string, from: string, to: string) => string | undefined
  /** The text with a step under another name, in every place that reads it. Undefined for a name that is taken or not allowed, and where a place that is not known here has the old one. */
  readonly rename: (from: string, to: string) => { readonly edits: readonly { readonly pointer: string; readonly before: string; readonly after: string }[]; readonly text: string } | undefined
}

/**
 * Reads the text of a definition as far as it is known: a part of it that is not known here, or is not finished, stands in `unread` and stops nothing else. Undefined
 * for a text that is no JSON, that has a member twice, or that has no list of steps. What a field is and who may do what is the service's to say.
 */
export function readFlow(text: string): FlowDraft | undefined {
  if (text.length > limit) return
  try {
    const doc = objectOf(parseJson(text))
    const spans = spansOf(text)
    const ids = new Map<string, string>()
    const reads: FlowReference[] = []
    const unread: string[] = []
    const attempt = (at: string, run: () => void) => {
      const before = reads.length
      try {
        run()
      } catch {
        reads.length = before
        unread.push(at)
      }
    }
    const { trigger } = doc
    const starts = isRecord(trigger) ? trigger : {}
    const event = typeof starts.type === 'string' ? starts.type.split('.')[1] : undefined
    const hasRecord = event !== undefined || starts.at !== undefined
    if (trigger !== undefined) attempt('/trigger', () => { objectOf(trigger, ['type', 'criteria', 'fields', 'schedule', 'at']) })
    if (starts.criteria !== undefined) attempt('/trigger/criteria', () => {
      const has: Readonly<Record<string, boolean>> = { $input: hasRecord, $old: event !== undefined && event !== 'create', $new: event !== undefined && event !== 'delete' }
      conditionReads(starts.criteria, '/trigger/criteria', site => { reads.push(has[site.name.split('.')[0] ?? ''] === true ? site : { ...site, code: 'unknown_path' }) })
    })

    const given = new Map<string, { readonly names: ReadonlySet<string>; readonly guard: Guard }>()
    const list: { readonly id: string; readonly guard: Guard }[] = []
    const walk = (steps: unknown, base: string, outer: Guard, body: boolean) => {
      const here: string[] = []
      items(steps).forEach((one, i) => {
        const at = base + '/' + String(i)
        if (!isRecord(one)) {
          unread.push(at)
          return
        }
        const step = one
        const id = typeof step.stepId === 'string' ? step.stepId : ''
        const guard = withWhen(outer, step.when)
        const sure = new Set<string>()
        attempt(at + '/when', () => { needed(step.when, at + '/when', sure) })
        const visit = (site: ReadSite) => {
          const source = stepOf(site.name)
          const found = source === undefined ? undefined : given.get(source)
          const isThere = site.name.startsWith('$input.') ? hasRecord : site.name.startsWith('$item.') ? body : found?.names.has(site.name) === true
          const isValue = !site.pointer.startsWith(at + '/when') && !site.pointer.startsWith(at + '/end')
          const code = !isThere ? 'unknown_path'
            : found === undefined || source === id || ranWith(guard, found.guard) ? undefined
              : (isValue || sure.has(site.pointer)) && (denies(found.guard, guard) || denies(guard, found.guard)) ? 'step_never_ran' : 'step_may_be_skipped'
          reads.push(code === undefined ? site : { ...site, code })
        }
        const values = (call: Readonly<Record<string, unknown>>, from: string) => {
          for (const part of ['parameters', 'requestBody']) {
            if (call[part] === undefined) continue
            if (!isRecord(call[part])) unread.push(from + pointer(part))
            else for (const name of Object.keys(call[part])) attempt(from + pointer(part, name), () => { callReads({ operationId: call.operationId, [part]: { [name]: (call[part] as Readonly<Record<string, unknown>>)[name] } }, from, visit) })
          }
        }
        if (Object.keys(step).some(key => !(body ? bodyKeys : stepKeys).includes(key)) || !stepName(id) || ids.has(id)) unread.push(at)
        const isNew = id !== '' && !ids.has(id)
        if (isNew) ids.set(id, at + '/stepId')
        if (step.when !== undefined) attempt(at + '/when', () => { conditionReads(step.when, at + '/when', visit) })
        const cells = isRecord(step.compute) ? step.compute : {}
        if (step.compute !== undefined && !isRecord(step.compute)) unread.push(at + '/compute')
        for (const [name, value] of Object.entries(cells)) {
          const path = at + pointer('compute', name)
          attempt(path, () => { valueReads(value, path, visit) })
        }
        values(step, at)
        if (step.wait !== undefined) {
          attempt(at + '/wait', () => { objectOf(step.wait, ['record', 'until', 'timeout', 'deadline']) })
          const { record, until, deadline } = isRecord(step.wait) ? step.wait : {}
          attempt(at + '/wait/record', () => { valueReads(objectOf(record, ['resource', 'id']).id, at + '/wait/record/id', visit) })
          attempt(at + '/wait/until', () => { conditionReads(until, at + '/wait/until', visit) })
          if (deadline !== undefined) attempt(at + '/wait/deadline', () => { valueReads(deadline, at + '/wait/deadline', visit) })
        }
        if (step.each !== undefined) {
          attempt(at + '/each', () => { objectOf(step.each, ['operationId', 'parameters']) })
          if (isRecord(step.each)) values(step.each, at + '/each')
          attempt(at + '/steps', () => { walk(step.steps, at + '/steps', guard, true) })
        }
        const names = Object.keys(isRecord(step.outputs) ? step.outputs : {})
        names.push(...Object.keys(cells))
        if (step.expect !== undefined) names.push('code', 'row')
        if (step.each !== undefined) names.push('count', 'failed')
        if (step.outputs === undefined && step.operationId !== undefined) names.push('ids', 'first') // (of a list: the text does not say which call is one)
        if (isNew) {
          given.set(id, { names: new Set(names.map(name => '$steps.' + id + '.' + name)), guard })
          here.push(id)
          if (!body) list[i] = { id, guard }
        }
        if (step.end !== undefined) attempt(at + '/end', () => { conditionReads(step.end, at + '/end', visit) })
        if (step.compensate !== undefined) {
          attempt(at + '/compensate', () => { objectOf(step.compensate, callKeys) })
          if (isRecord(step.compensate)) values(step.compensate, at + '/compensate')
        }
      })
      if (body) for (const id of here) given.delete(id) // a body is read in the body alone
    }
    walk(doc.steps, '/steps', always, false)
    return {
      steps: [...ids.keys()], reads, unread,
      ranBefore: (i, when) => list.slice(0, i).flatMap(one => ranWith(withWhen(always, when), one.guard) ? [one.id] : []),
      renameCell(step, from, to) {
        const id = ids.get(step)
        if (!id || !/^[a-z][a-z0-9_]{0,39}$/.test(to)) return
        const at = id.slice(0, -'/stepId'.length) + '/compute'
        const key = spans.get(at + pointer(from))?.key
        if (!key || spans.has(at + pointer(to))) return
        const before = '$steps.' + step + '.' + from
        const after = '$steps.' + step + '.' + to
        if (reads.some(site => site.name === after)) return
        for (const path of unread) {
          const span = spans.get(path)
          if (!span) return
          const raw = JSON.stringify(parseJson(text.slice(span.start, span.end)))
          if (raw.includes(before) || raw.includes(after) || raw.includes('"stepId":' + JSON.stringify(step))) return
        }
        const patches = [{ ...key, text: JSON.stringify(to) }]
        for (const site of reads) {
          if (site.name !== before) continue
          const span = spans.get(site.pointer)
          if (!span) return
          patches.push({ ...span, text: JSON.stringify(after) })
        }
        return spliced(text, patches)
      },
      rename(from, to) {
        const declaration = ids.get(from)
        const written = (at: string) => { const span = spans.get(at); return span === undefined ? '' : text.slice(span.start, span.end) }
        if (!declaration || !stepName(to) || ids.has(to) || unread.some(at => written(at).includes('$steps.' + from + '.'))) return
        const edits = [{ pointer: declaration, before: from, after: to }]
        for (const site of reads) {
          if (stepOf(site.name) !== from) continue
          edits.push({ pointer: site.pointer, before: site.name, after: '$steps.' + to + site.name.slice(('$steps.' + from).length) })
        }
        const patches = []
        for (const edit of edits) {
          const span = spans.get(edit.pointer)
          if (!span || JSON.parse(written(edit.pointer)) !== edit.before) return
          patches.push({ ...span, text: JSON.stringify(edit.after) })
        }
        return { edits, text: spliced(text, patches) }
      },
    }
  } catch {
    return
  }
}
